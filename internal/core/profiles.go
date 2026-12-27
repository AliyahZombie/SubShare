package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/zalando/go-keyring"
)

const stateFile = "profiles-v2.json"
const Local = "local"

var profileName = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,80}$`)

func ValidName(name string) bool {
	return profileName.MatchString(name) && name != "." && name != ".." && name != Local
}

type Profile struct {
	Name   string `json:"name"`
	Server string `json:"server"`
	Label  string `json:"label"`
}
type Profiles struct {
	Active   string    `json:"active_profile"`
	Profiles []Profile `json:"profiles"`
	Revision string    `json:"revision"`
}

type entry struct {
	Profile
	KeyID string `json:"key_id"`
}
type state struct {
	Version  int                   `json:"version"`
	Entries  map[string]entry      `json:"profiles"`
	Selected map[ClientKind]string `json:"selected"`
}

// Callers hold the state lock to prevent a Windows rename colliding with an open reader.
func (c *Core) read() (state, error) {
	var d state
	b, err := c.dir.Read(stateFile, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return state{Version: 2, Entries: map[string]entry{}, Selected: map[ClientKind]string{CLI: Local, Desktop: Local}}, nil
	}
	if err != nil {
		return d, err
	}
	if err = json.Unmarshal(b, &d); err != nil || d.Version != 2 || d.Entries == nil || len(d.Selected) != 2 {
		return state{}, errors.New("profile_state_invalid: invalid or unsupported profile file, preserved for recovery")
	}
	for name, p := range d.Entries {
		origin, err := serverURL(p.Server)
		if !ValidName(name) || p.Name != name || err != nil || origin != p.Server || !profileName.MatchString(p.KeyID) || !validLabel(p.Label) {
			return state{}, errors.New("profile_entry_invalid: invalid stored profile, refusing to overwrite")
		}
	}
	for _, k := range []ClientKind{CLI, Desktop} {
		name := d.Selected[k]
		if _, ok := d.Entries[name]; !ok && name != Local {
			return state{}, fmt.Errorf("profile_selection_invalid: %s references absent profile", k)
		}
	}
	return d, nil
}
func validLabel(v string) bool {
	return len(v) > 0 && len(v) <= 256 && strings.IndexFunc(v, unicode.IsControl) == -1
}
func (c *Core) save(d *state) error {
	b, e := json.MarshalIndent(d, "", "  ")
	if e != nil {
		return e
	}
	if len(b)+1 > 1<<20 {
		return errors.New("profile_limit: too many stored servers")
	}
	return c.dir.Write(stateFile, append(b, '\n'))
}

// The selected entry changes on replacement or removal. Editing the other
// client's selection must not clear this client's request or billing cache.
func (d state) revision(kind ClientKind) string {
	p, ok := d.Entries[d.Selected[kind]]
	if !ok {
		return ""
	}
	digest := sha256.Sum256([]byte(p.account()))
	return hex.EncodeToString(digest[:16])
}
func (c *Core) snapshot(d state) Profiles {
	list := make([]Profile, 0, len(d.Entries))
	for _, p := range d.Entries {
		list = append(list, p.Profile)
	}
	slices.SortFunc(list, func(a, b Profile) int { return strings.Compare(a.Name, b.Name) })
	return Profiles{Active: d.Selected[c.kind], Profiles: list, Revision: d.revision(c.kind)}
}
func (c *Core) load() (state, error) {
	unlock, err := c.dir.Lock()
	if err != nil {
		return state{}, err
	}
	defer unlock()
	return c.read()
}
func (c *Core) Profiles() (Profiles, error) {
	d, e := c.load()
	if e != nil {
		return Profiles{}, e
	}
	return c.snapshot(d), nil
}
func (c *Core) Select(name string) (Profiles, error) {
	unlock, e := c.dir.Lock()
	if e != nil {
		return Profiles{}, e
	}
	defer unlock()
	d, e := c.read()
	if e != nil {
		return Profiles{}, e
	}
	if _, ok := d.Entries[name]; !ok && name != Local {
		return Profiles{}, fmt.Errorf("profile_not_found: no profile named %q", name)
	}
	if d.Selected[c.kind] != name {
		d.Selected[c.kind] = name
		if e = c.save(&d); e != nil {
			return Profiles{}, e
		}
	}
	return c.snapshot(d), nil
}

// Keyring items are scoped to this state directory, server and random revision.
// A change of origin can never re-use a key belonging to another server.
func (p entry) account() string {
	sum := sha256.Sum256([]byte(p.Server + "\x00" + p.Name))
	return hex.EncodeToString(sum[:16]) + "-" + p.KeyID
}
func (c *Core) discard(p entry) error {
	if p.KeyID == "" {
		return nil
	}
	e := c.vault.Delete(c.service, p.account())
	if e != nil && !errors.Is(e, keyring.ErrNotFound) {
		c.log.Warn("keyring cleanup failed")
		return errors.New("keyring_cleanup: profile saved but the obsolete key could not be removed from the system keyring")
	}
	return nil
}

func (c *Core) Login(ctx context.Context, name, server, key string, replace bool) (Profiles, error) {
	if !ValidName(name) {
		return Profiles{}, errors.New("invalid_profile_name: use 1-80 letters, digits, dots, underscores or hyphens, excluding local, . and ..")
	}
	d, e := c.load()
	if e != nil {
		return Profiles{}, e
	}
	old, exists := d.Entries[name]
	if exists && !replace {
		return Profiles{}, errors.New("profile_exists: edit the existing server or choose another name")
	}
	if replace && !exists {
		return Profiles{}, errors.New("profile_missing: the server to edit no longer exists")
	}
	session, e := c.Direct(server, key)
	if e != nil {
		return Profiles{}, e
	}
	if strings.Contains(name, session.key) || strings.Contains(session.origin, session.key) {
		return Profiles{}, errors.New("invalid_profile: use a server and profile name without the API key")
	}
	user, e := session.Me(ctx)
	if e != nil {
		return Profiles{}, e
	}
	unlock, e := c.dir.Lock()
	if e != nil {
		return Profiles{}, e
	}
	defer unlock()
	d, e = c.read()
	if e != nil {
		return Profiles{}, e
	}
	if err := ctx.Err(); err != nil {
		return Profiles{}, err
	}
	if d.Entries[name].KeyID != old.KeyID {
		return Profiles{}, errors.New("profile_changed: profile was updated during login, refresh and try again")
	}
	next := entry{Profile: Profile{Name: name, Label: user.Username, Server: session.origin}, KeyID: rand.Text()}
	if err := c.vault.Set(c.service, next.account(), session.key); err != nil {
		return Profiles{}, errors.New("keyring_unavailable: unlock the system keyring or use the CLI with --key-stdin and --server")
	}
	d.Entries[name] = next
	d.Selected[c.kind] = name
	if err := c.save(&d); err != nil {
		return Profiles{}, errors.Join(err, c.discard(next))
	}
	c.log.Info("server profile saved", "replace", replace)
	return c.snapshot(d), c.discard(old)
}

// An empty name removes the calling client's selection. If another client
// selected that same server, both switch to local in the same atomic write.
func (c *Core) Remove(name string) (Profiles, error) {
	unlock, e := c.dir.Lock()
	if e != nil {
		return Profiles{}, e
	}
	defer unlock()
	d, e := c.read()
	if e != nil {
		return Profiles{}, e
	}
	if name == "" {
		name = d.Selected[c.kind]
	}
	p, ok := d.Entries[name]
	if !ok {
		return Profiles{}, errors.New("profile_not_found: choose a saved server to remove")
	}
	delete(d.Entries, name)
	for k, selected := range d.Selected {
		if selected == name {
			d.Selected[k] = Local
		}
	}
	if e = c.save(&d); e != nil {
		return Profiles{}, e
	}
	c.log.Info("server profile removed")
	return c.snapshot(d), c.discard(p)
}

func (c *Core) Direct(server, key string) (*Session, error) {
	origin, err := serverURL(strings.TrimSpace(server))
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	b, e := base64.RawURLEncoding.DecodeString(key)
	if len(key) != 43 || e != nil || len(b) != 32 {
		return nil, errors.New("invalid_api_key: expected a 43-character SubShare API key")
	}
	return &Session{origin: origin, key: key, client: c.http}, nil
}

// A session pins a single server during an operation. revision is supplied by
// the desktop so a delayed click cannot apply to a newly selected server.
func (c *Core) Session(revision string) (*Session, error) {
	unlock, err := c.dir.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	d, e := c.read()
	if e != nil {
		return nil, e
	}
	if revision != "" && d.revision(c.kind) != revision {
		return nil, errors.New("stale_profile: refresh before accessing the new selection")
	}
	p, ok := d.Entries[d.Selected[c.kind]]
	if !ok {
		return nil, errors.New("login_required: select a server profile first")
	}
	key, e := c.vault.Get(c.service, p.account())
	if e != nil {
		return nil, errors.New("keyring_locked: key unavailable, unlock the system keyring or sign in again")
	}
	return c.Direct(p.Server, key)
}

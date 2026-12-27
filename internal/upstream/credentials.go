package upstream

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/store"
)

type Secret struct {
	AccessToken   string          `json:"access_token"`
	RefreshToken  string          `json:"refresh_token"`
	NativeProfile json.RawMessage `json:"native_profile,omitempty"`
	ProxyURL      string          `json:"proxy_url,omitempty"`
}

func (Secret) String() string   { return "[secret redacted]" }
func (Secret) GoString() string { return "[secret redacted]" }

type Credential struct {
	ID             string   `json:"id"`
	Provider       string   `json:"provider"`
	GroupID        string   `json:"billing_group_id"`
	Status         string   `json:"status"`
	Version        int64    `json:"version"`
	AliasEmail     string   `json:"alias_email"`
	AliasName      string   `json:"alias_name"`
	Subject        string   `json:"subject"`
	EgressMode     string   `json:"egress_mode"`
	Models         []string `json:"models"`
	MaxConcurrency int      `json:"max_concurrency"`
	Priority       int      `json:"priority"`
	BackoffUntil   int64    `json:"backoff_until"`
	QuotaState     string   `json:"quota_state"`
}
type CredentialInput struct {
	Credential
	Secret Secret `json:"secret"`
}

func (CredentialInput) String() string { return "[credential input redacted]" }

type Repository struct {
	Store *store.Store
	Keys  *Keyring
	// AfterSave queues bounded background work after a successful commit.
	AfterSave func(string)
	// AfterDelete cleans up in-memory state after a successful revocation commit.
	AfterDelete func(string)
	// DiscoverModels uses the new credential's own token and account egress.
	// When unavailable, creation falls back to the configured price directory.
	DiscoverModels func(context.Context, Credential, Secret) ([]string, error)
}

// CheckImport validates all configuration and root/group authority before an
// interactive native login can start. No credential or revision is created.
func (r *Repository) CheckImport(ctx context.Context, actor string, c Credential, s Secret) error {
	if c.ID != "" && !validCredentialID(c.ID) {
		return fmt.Errorf("%w: imported credential id %q must be 1-64 ASCII letters, digits, '-' or '_'", auth.ErrInput, c.ID)
	}
	if err := validate(c, s); err != nil {
		return err
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		var group string
		if tx.Row(ctx, "SELECT id FROM billing_groups WHERE id=?", c.GroupID).Scan(&group) != nil {
			return fmt.Errorf("%w: credential import references nonexistent billing_group_id %q", auth.ErrInput, c.GroupID)
		}
		if c.ID != "" {
			var existing string
			if tx.Row(ctx, "SELECT id FROM upstream_credentials WHERE id=?", c.ID).Scan(&existing) == nil {
				return fmt.Errorf("%w: cannot import credential %s because it already exists", auth.ErrConflict, c.ID)
			}
		}
		return nil
	})
}

func validCredentialID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func validAliases(c Credential) bool {
	return c.AliasEmail != "" && c.AliasName != "" && len(c.AliasEmail) <= 254 && len(c.AliasName) <= 128 && !strings.ContainsAny(c.AliasEmail+c.AliasName, "\r\n\x00")
}

func validate(c Credential, s Secret) error {
	if _, err := provider.Resolve(c.Provider); err != nil {
		return fmt.Errorf("%w: credential provider %q is unsupported (expected agy)", auth.ErrInput, c.Provider)
	}
	if c.GroupID == "" {
		return fmt.Errorf("%w: credential billing_group_id is required", auth.ErrInput)
	}
	if !validAliases(c) {
		return fmt.Errorf("%w: credential alias_name and alias_email must be non-empty safe strings (<=128/254 bytes)", auth.ErrInput)
	}
	if c.MaxConcurrency < 1 || c.MaxConcurrency > 1000 {
		return fmt.Errorf("%w: credential max_concurrency %d must be between 1 and 1000", auth.ErrInput, c.MaxConcurrency)
	}
	if len(c.Models) > maxModels {
		return fmt.Errorf("%w: credential models list length %d exceeds maximum of %d", auth.ErrInput, len(c.Models), maxModels)
	}
	if c.Status != "active" && c.Status != "disabled" && c.Status != "reauth" && c.Status != "revoked" {
		return fmt.Errorf("%w: credential status %q must be one of active, disabled, reauth, revoked", auth.ErrInput, c.Status)
	}
	if c.QuotaState != "unknown" && c.QuotaState != "available" && c.QuotaState != "exhausted" {
		return fmt.Errorf("%w: credential quota_state %q must be one of unknown, available, exhausted", auth.ErrInput, c.QuotaState)
	}
	if s.AccessToken == "" || len(s.AccessToken) > 16384 || strings.ContainsAny(s.AccessToken, "\r\n\x00") {
		return fmt.Errorf("%w: credential secret.access_token must be non-empty and up to 16384 bytes without control characters", auth.ErrInput)
	}
	if len(s.RefreshToken) > 16384 || len(s.NativeProfile) > 65536 {
		return fmt.Errorf("%w: credential secret.refresh_token or secret.native_profile exceeds maximum size limit", auth.ErrInput)
	}
	for _, m := range c.Models {
		if !modelname.ValidRule(m) {
			return fmt.Errorf("%w: credential models entry %q is not a valid model ID or trailing-* rule", auth.ErrInput, m)
		}
	}
	if c.EgressMode == "direct" {
		if s.ProxyURL != "" {
			return fmt.Errorf("%w: credential proxy_url must be empty when egress_mode is \"direct\"", auth.ErrInput)
		}
		return nil
	}
	if c.EgressMode != "http" && c.EgressMode != "https" && c.EgressMode != "socks5" {
		return fmt.Errorf("%w: credential egress_mode %q must be direct, http, https, or socks5", auth.ErrInput, c.EgressMode)
	}
	u, e := url.Parse(s.ProxyURL)
	if e != nil || u.Scheme != c.EgressMode || u.Hostname() == "" || u.Port() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: credential proxy_url must be a valid %s://host:port URL without path, query, or fragment", auth.ErrInput, c.EgressMode)
	}
	return nil
}

const credentialCols = "id,provider,billing_group_id,status,version,alias_email,alias_name,subject,egress_mode,models,max_concurrency,priority,backoff_until,quota_state"

func scanCredential(row interface{ Scan(...any) error }) (Credential, error) {
	var c Credential
	var models string
	e := row.Scan(&c.ID, &c.Provider, &c.GroupID, &c.Status, &c.Version, &c.AliasEmail, &c.AliasName, &c.Subject, &c.EgressMode, &models, &c.MaxConcurrency, &c.Priority, &c.BackoffUntil, &c.QuotaState)
	if e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return c, fmt.Errorf("%w: upstream credential record not found", auth.ErrNotFound)
		}
		return c, e
	}
	if json.Unmarshal([]byte(models), &c.Models) != nil {
		return c, fmt.Errorf("%w: stored models JSON for credential %s is corrupt", ErrSecret, c.ID)
	}
	return c, nil
}
func (r *Repository) Get(ctx context.Context, id string) (Credential, error) {
	return scanCredential(r.Store.QueryRow(ctx, "SELECT "+credentialCols+" FROM upstream_credentials WHERE id=?", id))
}
func (r *Repository) List(ctx context.Context, actor string) ([]Credential, error) {
	var out = []Credential{}
	e := r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		rows, e := tx.Rows(ctx, "SELECT "+credentialCols+" FROM upstream_credentials ORDER BY id")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			c, e := scanCredential(rows)
			if e != nil {
				return e
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, e
}
func (r *Repository) Save(ctx context.Context, actor, id string, in CredentialInput) (Credential, error) {
	c := in.Credential
	if id == "" {
		if c.ID == "" {
			c.ID = store.ID()
		} else if !validCredentialID(c.ID) {
			return Credential{}, fmt.Errorf("%w: credential id %q must be 1-64 ASCII letters, digits, '-' or '_'", auth.ErrInput, c.ID)
		}
		c.Version = 1
		c.Subject = "ss-" + store.ID()
	} else {
		c.ID = id
	}
	// Omitted group means the stable default; an explicit invalid/nonexistent group fails the FK.
	if c.GroupID == "" {
		c.GroupID = "default"
	}
	if c.QuotaState == "" {
		c.QuotaState = "unknown"
	}

	if id == "" && len(c.Models) == 0 {
		// Authorize before any upstream call, outside the database write lock.
		if e := r.CheckImport(ctx, actor, c, in.Secret); e != nil {
			return Credential{}, e
		}
		models, err := r.defaultModels(ctx, c, in.Secret)
		if err != nil {
			return Credential{}, err
		}
		c.Models = models
	}
	if id != "" {
		old, e := r.Get(ctx, id)
		if e != nil {
			return c, e
		}
		if old.Version != c.Version {
			return Credential{}, fmt.Errorf("%w: credential %s version mismatch (submitted v%d, current v%d)", auth.ErrConflict, id, c.Version, old.Version)
		}
		c.Subject = old.Subject
		if c.Models == nil {
			c.Models = old.Models
		}
		if in.Secret.AccessToken == "" && in.Secret.RefreshToken == "" && len(in.Secret.NativeProfile) == 0 {
			prior := old
			prior.AliasName, prior.AliasEmail = c.AliasName, c.AliasEmail
			if in.Secret.ProxyURL == "" && reflect.DeepEqual(prior, c) {
				return c, r.saveAliases(ctx, actor, old, c)
			}
			if c.Provider != old.Provider {
				return Credential{}, fmt.Errorf("%w: cannot change credential %s provider from %q to %q without supplying new secret", auth.ErrInput, id, old.Provider, c.Provider)
			}
			proxy := in.Secret.ProxyURL
			in.Secret, e = r.Secret(ctx, old)
			if e != nil {
				return Credential{}, e
			}
			if c.EgressMode == "direct" || proxy != "" {
				in.Secret.ProxyURL = proxy
			}
		}
		c.Version++
	}
	if err := validate(c, in.Secret); err != nil {
		return Credential{}, err
	}
	key, encrypted, e := r.Keys.Seal(c.ID, c.Version, in.Secret)
	if e != nil {
		return Credential{}, e
	}
	models, _ := json.Marshal(c.Models)
	e = r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		var group string
		if e := tx.Row(ctx, "SELECT id FROM billing_groups WHERE id=?", c.GroupID).Scan(&group); e != nil {
			return fmt.Errorf("%w: credential %s references nonexistent billing_group_id %q", auth.ErrInput, c.ID, c.GroupID)
		}
		if id == "" {
			var existing string
			if tx.Row(ctx, "SELECT id FROM upstream_credentials WHERE id=?", c.ID).Scan(&existing) == nil {
				return fmt.Errorf("%w: credential %s already exists", auth.ErrConflict, c.ID)
			}
			_, e = tx.Exec(ctx, "INSERT INTO upstream_credentials("+credentialCols+",key_id,secret_cipher,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", c.ID, c.Provider, c.GroupID, c.Status, c.Version, c.AliasEmail, c.AliasName, c.Subject, c.EgressMode, string(models), c.MaxConcurrency, c.Priority, c.BackoffUntil, c.QuotaState, key, encrypted, time.Now().Unix())
		} else {
			var res sql.Result
			res, e = tx.Exec(ctx, "UPDATE upstream_credentials SET provider=?,billing_group_id=?,status=?,version=?,alias_email=?,alias_name=?,egress_mode=?,models=?,max_concurrency=?,priority=?,backoff_until=?,quota_state=?,key_id=?,secret_cipher=? WHERE id=? AND version=?", c.Provider, c.GroupID, c.Status, c.Version, c.AliasEmail, c.AliasName, c.EgressMode, string(models), c.MaxConcurrency, c.Priority, c.BackoffUntil, c.QuotaState, key, encrypted, c.ID, in.Version)
			if e == nil {
				n, _ := res.RowsAffected()
				if n != 1 {
					return fmt.Errorf("%w: credential %s was modified concurrently during save (expected v%d)", auth.ErrConflict, c.ID, in.Version)
				}
			}
		}
		if e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, "INSERT INTO quota_schedules(credential_id,due_at) VALUES(?,0) ON CONFLICT(credential_id) DO UPDATE SET due_at=0", c.ID); e != nil {
			return e
		}
		if e := recordRevision(ctx, tx, actor, c.ID); e != nil {
			return e
		}
		return auth.Audit(ctx, tx, actor, fmt.Sprintf("credential_saved_v%d", c.Version), c.ID, time.Now().Unix())
	})
	if e == nil && r.AfterSave != nil {
		r.AfterSave(c.ID)
	}
	return c, e
}

func (r *Repository) saveAliases(ctx context.Context, actor string, old, c Credential) error {
	if !validAliases(c) {
		return fmt.Errorf("%w: credential %s alias update has invalid alias_name or alias_email", auth.ErrInput, c.ID)
	}
	if old.AliasName == c.AliasName && old.AliasEmail == c.AliasEmail {
		var active int
		if err := r.Store.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=? AND role='root' AND disabled=0", actor).Scan(&active); err != nil {
			return err
		}
		if active != 1 {
			return fmt.Errorf("%w: actor %q must be an active root user to update credential %s aliases", auth.ErrForbidden, actor, c.ID)
		}
		return nil
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if err := auth.AssertRoot(ctx, tx, actor); err != nil {
			return err
		}
		res, err := tx.Exec(ctx, "UPDATE upstream_credentials SET alias_name=?,alias_email=? WHERE id=? AND version=?", c.AliasName, c.AliasEmail, c.ID, c.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("%w: credential %s version v%d changed concurrently during alias update", auth.ErrConflict, c.ID, c.Version)
		}
		return auth.Audit(ctx, tx, actor, "credential_aliases_updated", c.ID, time.Now().Unix())
	})
}

// Delete is a versioned tombstone: attempts and leases retain foreign-key history.
func (r *Repository) Delete(ctx context.Context, actor, id string, version int64) error {
	e := r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		res, e := tx.Exec(ctx, "UPDATE upstream_credentials SET status='revoked',version=version+1,secret_cipher='',key_id='' WHERE id=? AND version=? AND status<>'revoked'", id, version)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return fmt.Errorf("%w: credential %s not found at version v%d for revocation", auth.ErrConflict, id, version)
		}
		if e := recordRevision(ctx, tx, actor, id); e != nil {
			return e
		}
		return auth.Audit(ctx, tx, actor, "credential_deleted", id, time.Now().Unix())
	})
	if e == nil && r.AfterDelete != nil {
		r.AfterDelete(id)
	}
	return e
}
func (r *Repository) Secret(ctx context.Context, c Credential) (Secret, error) {
	var key, encrypted string
	var v int64
	e := r.Store.QueryRow(ctx, "SELECT key_id,secret_cipher,version FROM upstream_credentials WHERE id=?", c.ID).Scan(&key, &encrypted, &v)
	if e != nil {
		return Secret{}, fmt.Errorf("%w: failed loading encrypted secret row for credential %s: %v", ErrSecret, c.ID, e)
	}
	if v != c.Version {
		return Secret{}, fmt.Errorf("%w: credential %s secret version mismatch (db v%d != expected v%d)", ErrSecret, c.ID, v, c.Version)
	}
	return r.Keys.Open(c.ID, key, v, encrypted)
}

func recordRevision(ctx context.Context, tx *store.Tx, actor, id string) error {
	_, e := tx.Exec(ctx, "INSERT INTO credential_revisions(credential_id,version,billing_group_id,group_version,multiplier,status,actor_id,created_at) SELECT c.id,c.version,c.billing_group_id,g.version,g.multiplier,c.status,?,? FROM upstream_credentials c JOIN billing_groups g ON g.id=c.billing_group_id WHERE c.id=?", actor, time.Now().Unix(), id)
	return e
}

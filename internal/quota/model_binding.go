package quota

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/store"
)

var ErrUnproven = errors.New("quota_group_unproven")
var ErrNotObserved = errors.New("quota_group_not_observed")
var groupPattern = regexp.MustCompile(`^[\pL\pN ._:/()+-]{1,256}$`)
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ValidID(s string) bool     { return idPattern.MatchString(s) }
func ValidNative(s string) bool { return modelname.Valid(s) }
func ValidGroup(s string) bool {
	return text(s) && strings.TrimSpace(s) == s && groupPattern.MatchString(s)
}

type Binding struct {
	Credential string          `json:"credential_id"`
	Native     string          `json:"native"`
	Normalized string          `json:"normalized_native"`
	Group      string          `json:"quota_group"`
	Source     string          `json:"source"`
	Confidence string          `json:"confidence"`
	Active     bool            `json:"active"`
	Version    int64           `json:"version"`
	Evidence   json.RawMessage `json:"evidence_json"`
	CreatedAt  int64           `json:"created_at"`
}
type Bindings struct{ Store *store.Store }

func LoadBindings(ctx context.Context, query func(context.Context, string, ...any) (*sql.Rows, error), id string) ([]Binding, error) {
	rows, e := query(ctx, `SELECT credential_id,native,normalized_native,quota_group,source,confidence,active,version,evidence_json,created_at FROM quota_model_groups WHERE (?='' OR credential_id=?) ORDER BY version DESC,native`, id, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Binding{}
	seen := map[string]bool{}
	for rows.Next() {
		var b Binding
		var ev string
		if e = rows.Scan(&b.Credential, &b.Native, &b.Normalized, &b.Group, &b.Source, &b.Confidence, &b.Active, &b.Version, &ev, &b.CreatedAt); e != nil {
			return nil, e
		}
		if b.Normalized == "" {
			b.Normalized = modelname.Identity(b.Native)
		}
		identity := b.Native
		if b.Source == "auto" {
			var evidence struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal([]byte(ev), &evidence)
			if evidence.Reason != "explicit_model_group" {
				identity = "identity:" + b.Normalized
			} else {
				identity = "native:" + b.Native
			}
		}
		k := b.Credential + "\x00" + identity + "\x00" + b.Source
		if seen[k] {
			continue
		}
		seen[k] = true
		b.Evidence = json.RawMessage(ev)
		out = append(out, b)
	}
	return out, rows.Err()
}
func (r Bindings) List(ctx context.Context, id string) ([]Binding, error) {
	return LoadBindings(ctx, r.Store.Query, id)
}

// selectBinding gives manual history authority over all auto history, including tombstones.
func selectBinding(all []Binding, match func(Binding) bool) (Binding, error) {
	candidates := []Binding{}
	manual := false
	for _, b := range all {
		if !match(b) {
			continue
		}
		if b.Source == "manual" {
			if !manual {
				candidates = nil
				manual = true
			}
			candidates = append(candidates, b)
		} else if !manual {
			candidates = append(candidates, b)
		}
	}
	if len(candidates) == 0 {
		return Binding{}, fmt.Errorf("%w: no quota group binding candidates matched model", ErrUnproven)
	}
	var chosen Binding
	for _, b := range candidates {
		if !b.Active || b.Confidence != "confirmed" || b.Group == "" {
			return b, fmt.Errorf("%w: matched quota binding for %q is inactive or unconfirmed (active=%v, confidence=%q)", ErrUnproven, b.Native, b.Active, b.Confidence)
		}
		if chosen.Group != "" && chosen.Group != b.Group {
			return Binding{}, fmt.Errorf("%w: conflicting quota group bindings (%q vs %q) for %q", ErrUnproven, chosen.Group, b.Group, b.Native)
		}
		if chosen.Group == "" || b.Version > chosen.Version {
			chosen = b
		}
	}
	return chosen, nil
}
func Resolve(all []Binding, matcher modelname.Matcher, native string) (Binding, error) {
	// An older exact auto variant must not bypass a later manual family tombstone.
	manual := []Binding{}
	for _, b := range all {
		if b.Source == "manual" && matcher.Equal(b.Native, native) {
			manual = append(manual, b)
		}
	}
	if len(manual) > 0 {
		return resolveLevel(manual, matcher, native)
	}
	return resolveLevel(all, matcher, native)
}
func resolveLevel(all []Binding, matcher modelname.Matcher, native string) (Binding, error) {
	for _, b := range all {
		if b.Native == native {
			return selectBinding(all, func(b Binding) bool { return b.Native == native })
		}
	}
	// Explicit mappings precede the verified suffix convention. Matcher never uses arbitrary prefixes.
	exactMapped := func(b Binding) bool {
		a, ok := matcher[modelname.Manufacturer(native)]
		if !ok {
			return false
		}
		return modelname.Identity(b.Native) == a || matcher[modelname.Manufacturer(b.Native)] == a
	}
	for _, b := range all {
		if exactMapped(b) {
			return selectBinding(all, exactMapped)
		}
	}
	return selectBinding(all, func(b Binding) bool { return matcher.Equal(b.Native, native) })
}
func (r Bindings) ResolveBinding(ctx context.Context, id, native string) (Binding, error) {
	all, e := r.List(ctx, id)
	if e != nil {
		return Binding{}, e
	}
	m, e := modelname.LoadMatcher(ctx, r.Store.Query)
	if e != nil {
		return Binding{}, e
	}
	return Resolve(all, m, native)
}

func appendBinding(ctx context.Context, tx *store.Tx, b *Binding) error {
	b.Normalized = modelname.Identity(b.Native)
	if e := tx.Row(ctx, "SELECT COALESCE(MAX(version),0)+1 FROM quota_model_groups WHERE credential_id=? AND (native=? OR normalized_native=?)", b.Credential, b.Native, b.Normalized).Scan(&b.Version); e != nil {
		return e
	}
	b.CreatedAt = time.Now().UnixMilli()
	if len(b.Evidence) == 0 {
		b.Evidence = json.RawMessage(`{}`)
	}
	_, e := tx.Exec(ctx, `INSERT INTO quota_model_groups(credential_id,native,quota_group,evidence,version,normalized_native,source,confidence,active,evidence_json,created_at) VALUES(?,?,?,'',?,?,?,?,?,?,?)`, b.Credential, b.Native, b.Group, b.Version, b.Normalized, b.Source, b.Confidence, b.Active, string(b.Evidence), b.CreatedAt)
	return e
}
func latestSuccess(ctx context.Context, s *store.Store, id string) (Observation, error) {
	var slot string
	e := s.QueryRow(ctx, "SELECT slot FROM quota_observations WHERE credential_id=? AND status='success' ORDER BY sequence DESC LIMIT 1", id).Scan(&slot)
	if e != nil {
		return Observation{}, e
	}
	return bySlot(ctx, s, id, slot)
}
func (r Bindings) Manual(ctx context.Context, actor, id, native, group string, active bool) (Binding, error) {
	b := Binding{Credential: id, Native: native, Group: group, Source: "manual", Confidence: "confirmed", Active: active}
	if !ValidID(id) || !ValidNative(native) || ((active || group != "") && !ValidGroup(group)) {
		return b, fmt.Errorf("%w: invalid manual quota binding parameters (credential=%q, native=%q, group=%q)", auth.ErrInput, id, native, group)
	}
	if active {
		var n int
		e := r.Store.QueryRow(ctx, `SELECT count(*) FROM quota_observations WHERE credential_id=? AND status='success'`, id).Scan(&n)
		if e != nil {
			return b, e
		}
		if n == 0 {
			return b, fmt.Errorf("%w: credential %q has no successful quota observations to verify group %q", ErrNotObserved, id, group)
		}
		// All successful observations are valid manual evidence; groups match exactly.
		rows, e := r.Store.Query(ctx, "SELECT snapshots_json FROM quota_observations WHERE credential_id=? AND status='success'", id)
		if e != nil {
			return b, e
		}
		found := false
		for rows.Next() {
			var raw string
			if e = rows.Scan(&raw); e != nil {
				break
			}
			var snaps []Snapshot
			if json.Unmarshal([]byte(raw), &snaps) != nil {
				e = fmt.Errorf("%w: stored quota observation snapshots_json is corrupt for credential %q", ErrStructure, id)
				break
			}
			for _, s := range snaps {
				if s.Group == group && !s.Disabled {
					found = true
				}
			}
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
		if e != nil {
			return b, e
		}
		if !found {
			return b, fmt.Errorf("%w: quota group %q has never been observed as enabled on credential %q", ErrNotObserved, group, id)
		}
	}
	e := r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		var n int
		if e := tx.Row(ctx, "SELECT count(*) FROM upstream_credentials WHERE id=?", id).Scan(&n); e != nil {
			return e
		}
		if n == 0 {
			return fmt.Errorf("%w: credential %q not found when writing manual quota group binding", auth.ErrNotFound, id)
		}
		if e := appendBinding(ctx, tx, &b); e != nil {
			return e
		}
		action := "quota_model_group_bound"
		if !active {
			action = "quota_model_group_deleted"
		}
		return auth.Audit(ctx, tx, actor, action, id, time.Now().Unix())
	})
	return b, e
}

type SyncItem struct {
	Native string `json:"native"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Group  string `json:"quota_group"`
}
type SyncResult struct {
	Items   []SyncItem `json:"items"`
	Bound   int        `json:"bound"`
	Pending int        `json:"pending"`
	Skipped int        `json:"skipped"`
}

func family(s string) string {
	s = strings.ToLower(s)
	s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(s, "google/"), "anthropic/"), "openai/")
	switch {
	case strings.HasPrefix(s, "gemini"):
		return "gemini"
	case strings.HasPrefix(s, "claude"):
		return "claude"
	case strings.HasPrefix(s, "gpt"), strings.HasPrefix(s, "o1"), strings.HasPrefix(s, "o3"), strings.HasPrefix(s, "o4"), strings.HasPrefix(s, "chatgpt"):
		return "openai"
	}
	return ""
}

// ModelFamily returns the canonical model family ("gemini", "claude", "openai", or "")
// for a native or mapped model name.
func ModelFamily(native string, matcher modelname.Matcher) string {
	if f := family(native); f != "" {
		return f
	}
	if matcher != nil {
		m := modelname.Manufacturer(native)
		if mapped, ok := matcher[m]; ok {
			if f := family(mapped); f != "" {
				return f
			}
		}
		if mapped, ok := matcher[modelname.Base(m)]; ok {
			if f := family(mapped); f != "" {
				return f
			}
		}
	}
	return ""
}

func groupFamilies(s string) []string {
	s = strings.ToLower(s)
	out := []string{}
	for _, f := range []string{"gemini", "claude", "openai"} {
		if strings.Contains(s, f) || (f == "openai" && strings.Contains(s, "gpt")) {
			out = append(out, f)
		}
	}
	return out
}

// GroupFamilies returns the model families explicitly named in a quota group title.
func GroupFamilies(group string) []string {
	return groupFamilies(group)
}
func groups(o Observation) []string {
	m := map[string]bool{}
	for _, s := range o.Snapshots {
		if !s.Disabled {
			m[s.Group] = true
		}
	}
	v := []string{}
	for g := range m {
		v = append(v, g)
	}
	sort.Strings(v)
	return v
}

func (r Bindings) Sync(ctx context.Context, id string, force bool) (SyncResult, error) {
	out := SyncResult{Items: []SyncItem{}}
	o, e := latestSuccess(ctx, r.Store, id)
	if errors.Is(e, sql.ErrNoRows) {
		return out, fmt.Errorf("%w: credential %q has no successful quota observation for auto-sync", ErrUnproven, id)
	}
	if e != nil {
		return out, e
	}
	e = r.Store.Write(ctx, func(tx *store.Tx) error {
		var version int64
		var raw, provider string
		if e := tx.Row(ctx, "SELECT version,models,provider FROM upstream_credentials WHERE id=?", id).Scan(&version, &raw, &provider); e != nil {
			return e
		}
		var models []string
		if json.Unmarshal([]byte(raw), &models) != nil {
			return fmt.Errorf("%w: credential %q has corrupt models JSON during quota sync", ErrStructure, id)
		}
		if o.Version != version || len(models) == 0 {
			return fmt.Errorf("%w: latest quota observation version %d does not match credential %q version %d (or models list is empty)", ErrUnproven, o.Version, id, version)
		}
		all, e := LoadBindings(ctx, tx.Rows, id)
		if e != nil {
			return e
		}
		matcher, e := modelname.LoadMatcher(ctx, tx.Rows)
		if e != nil {
			return e
		}
		gs := groups(o)
		for _, native := range models {
			if !ValidNative(native) {
				continue
			}
			item := SyncItem{Native: native}
			manual := false
			tombstone := false
			exactManualActive := false
			// Protect every equivalent manual record, including a specific variant tombstone.
			for _, b := range all {
				if b.Source == "manual" && matcher.Equal(b.Native, native) {
					manual = true
					if b.Native == native && b.Active {
						exactManualActive = true
					}
					if !b.Active {
						tombstone = true
					}
				}
			}
			if manual && (!force || !tombstone || exactManualActive) {
				item.Status = "skipped"
				item.Reason = "manual_protected"
				out.Skipped++
				out.Items = append(out.Items, item)
				continue
			}
			b := Binding{Credential: id, Native: native, Source: "auto", Confidence: "pending", Active: false}
			reason := "multiple_quota_groups"
			candidates := gs
			explicit := map[string]bool{}
			for _, exact := range []bool{true, false} {
				for _, snap := range o.Snapshots {
					if snap.Disabled {
						continue
					}
					for _, n := range snap.Models {
						if (exact && n == native) || (!exact && matcher.Equal(n, native)) {
							explicit[snap.Group] = true
						}
					}
				}
				if len(explicit) > 0 {
					break
				}
			}
			if len(explicit) > 0 {
				candidates = []string{}
				for g := range explicit {
					candidates = append(candidates, g)
				}
				sort.Strings(candidates)
				reason = "conflicting_model_groups"
				if len(candidates) == 1 {
					b.Group = candidates[0]
					b.Active = true
					b.Confidence = "confirmed"
					reason = "explicit_model_group"
				}
			}
			if len(explicit) == 0 && len(gs) == 1 && provider == "agy" {
				b.Group = gs[0]
				fs := groupFamilies(gs[0])
				nf := ModelFamily(native, matcher)
				matched := len(fs) == 0
				for _, f := range fs {
					if f == nf {
						matched = true
						break
					}
				}
				if matched {
					b.Active = true
					b.Confidence = "confirmed"
					reason = "single_shared_group"
				} else {
					reason = "family_mismatch"
				}
			}
			if len(explicit) == 0 && len(gs) > 1 && provider == "agy" {
				nf := ModelFamily(native, matcher)
				if nf != "" {
					matched := []string{}
					for _, g := range gs {
						for _, gf := range groupFamilies(g) {
							if gf == nf {
								matched = append(matched, g)
								break
							}
						}
					}
					if len(matched) == 1 {
						b.Group = matched[0]
						b.Active = true
						b.Confidence = "confirmed"
						reason = "auto_bound"
						candidates = matched
					}
				}
			}
			if len(gs) == 0 {
				reason = "no_enabled_quota_groups"
			}
			limits, windows := []string{}, []string{}
			for _, s := range o.Snapshots {
				if !s.Disabled && (b.Group == "" || s.Group == b.Group) {
					limits = append(limits, s.Limit)
					windows = append(windows, s.Window)
				}
			}
			b.Evidence = json.RawMessage(enc(map[string]any{"observation_slot": o.Slot, "observed_at": o.ObservedAt, "quota_group": b.Group, "limit_ids": limits, "window_kinds": windows, "reason": reason, "candidates": candidates}))
			item.Group = b.Group
			item.Reason = reason
			item.Status = "pending"
			if b.Active {
				item.Status = "bound"
			}
			// Force is an explicit administrator rebind: append a manual record to supersede its tombstone.
			if force && tombstone && b.Active {
				b.Source = "manual"
			}
			same := false
			current := Binding{}
			found := false
			if reason == "explicit_model_group" {
				for _, old := range all {
					if old.Native == native && old.Source == b.Source {
						current = old
						found = true
						break
					}
				}
			}
			if !found {
				for _, old := range all {
					if modelname.Identity(old.Native) == modelname.Identity(native) && old.Source == b.Source {
						current = old
						found = true
						break
					}
				}
			}
			if found {
				same = current.Group == b.Group && current.Confidence == b.Confidence && current.Active == b.Active
			}
			if same {
				item.Status = "skipped"
				item.Reason = "unchanged"
				out.Skipped++
			} else {
				if e := appendBinding(ctx, tx, &b); e != nil {
					return e
				}
				all = append([]Binding{b}, all...)
				if b.Active {
					out.Bound++
				} else {
					out.Pending++
				}
			}
			out.Items = append(out.Items, item)
		}
		if out.Bound+out.Pending > 0 {
			_, e := tx.Exec(ctx, "INSERT INTO audit_events(id,actor_id,action,target_id,created_at) VALUES(?,NULL,'quota_groups_auto_synced',?,?)", store.ID(), id, time.Now().Unix())
			return e
		}
		return nil
	})
	return out, e
}

type GroupView struct {
	Credential  string       `json:"credential_id"`
	Bindings    []Binding    `json:"bindings"`
	Pending     []Binding    `json:"pending"`
	Unbound     []string     `json:"unbound"`
	Available   []string     `json:"available_groups"`
	Observation *Observation `json:"observation"`
}

func (r Bindings) View(ctx context.Context, id string) (GroupView, error) {
	v := GroupView{Credential: id, Bindings: []Binding{}, Pending: []Binding{}, Unbound: []string{}, Available: []string{}}
	var raw string
	if e := r.Store.QueryRow(ctx, "SELECT models FROM upstream_credentials WHERE id=?", id).Scan(&raw); errors.Is(e, sql.ErrNoRows) {
		return v, fmt.Errorf("%w: credential %q not found when viewing quota groups", auth.ErrNotFound, id)
	} else if e != nil {
		return v, e
	}
	var models []string
	if json.Unmarshal([]byte(raw), &models) != nil {
		return v, fmt.Errorf("%w: credential %q has corrupt models JSON when viewing quota groups", ErrStructure, id)
	}
	all, e := r.List(ctx, id)
	if e != nil {
		return v, e
	}
	m, e := modelname.LoadMatcher(ctx, r.Store.Query)
	if e != nil {
		return v, e
	}
	for _, n := range models {
		if !ValidNative(n) {
			continue
		}
		b, e := Resolve(all, m, n)
		if e != nil {
			v.Unbound = append(v.Unbound, n)
		} else {
			b.Native = n
			v.Bindings = append(v.Bindings, b)
		}
	}
	for _, b := range all {
		if b.Source == "auto" && b.Confidence == "pending" {
			protected := false
			for _, manual := range all {
				if manual.Source == "manual" && m.Equal(manual.Native, b.Native) {
					protected = true
				}
			}
			if !protected {
				v.Pending = append(v.Pending, b)
			}
		}
	}
	o, e := latestSuccess(ctx, r.Store, id)
	if e == nil {
		v.Observation = &o
		v.Available = groups(o)
	} else if !errors.Is(e, sql.ErrNoRows) {
		return v, e
	}
	return v, nil
}

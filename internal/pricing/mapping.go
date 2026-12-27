package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/store"
	"slices"
	"strings"
	"time"
)

type Mapping struct {
	Native           string   `json:"native"`
	Version          int64    `json:"version"`
	Canonical        string   `json:"canonical"`
	Evidence         string   `json:"evidence"`
	Fixture          bool     `json:"fixture"`
	ResponseModels   []string `json:"response_models"`
	CacheInInput     bool     `json:"cache_in_input"`
	ThoughtsInOutput bool     `json:"thoughts_in_output"`
	MaxOutput        int64    `json:"max_output"`
	Rule             string   `json:"rule,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	CatalogHash      string   `json:"mapping_catalog_hash,omitempty"`
}
type Snapshot struct {
	CatalogHash    string  `json:"catalog_hash"`
	FetchedAt      int64   `json:"fetched_at"`
	Mapping        Mapping `json:"mapping"`
	Model          Model   `json:"model"`
	ProviderModels []Model `json:"response_identity_catalog,omitempty"`
}

const AGYEffortRule = "agy-exact-effort-suffix-v1"

func knownEffort(s string) bool {
	switch s {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// AGYEffortMapping implements the user's explicit naming convention. Only a
// catalog-declared effort on an exact manufacturer parent is accepted. The
// opaque backend enum and similar display names play no role in this rule.
func AGYEffortMapping(c Catalog, native, nativeProvider, evidence string, version int64, thoughtsInOutput bool) (Mapping, error) {
	m := Mapping{}
	if nativeProvider != "API_PROVIDER_GOOGLE_GEMINI" || evidence == "" || c.Hash == "" {
		return m, fmt.Errorf("%w: AGY effort mapping for %q requires API_PROVIDER_GOOGLE_GEMINI, non-empty evidence, and catalog hash", ErrPrice, native)
	}
	i := strings.LastIndexByte(native, '-')
	if i < 1 || !knownEffort(native[i+1:]) {
		return m, fmt.Errorf("%w: native model %q does not end with a recognized AGY effort suffix", ErrPrice, native)
	}
	parent, effort := native[:i], native[i+1:]
	model, ok := c.Models["google/"+parent]
	if !ok || model.Canonical != "google/"+parent || !slices.Contains(model.Efforts, effort) {
		return m, fmt.Errorf("%w: catalog model google/%s does not declare effort suffix %q", ErrPrice, parent, effort)
	}
	// Never peel a second suffix, search another provider or repair spelling.
	m = Mapping{Native: native, Version: version, Canonical: model.Canonical, Evidence: evidence, ResponseModels: []string{}, ThoughtsInOutput: thoughtsInOutput, MaxOutput: model.Output, Rule: AGYEffortRule, Effort: effort, CatalogHash: c.Hash}
	if err := Required(model, m); err != nil {
		return Mapping{}, fmt.Errorf("%w: derived AGY effort mapping for %q failed required price checks: %v", ErrPrice, native, err)
	}
	return m, nil
}

func (r Repository) AddMapping(ctx context.Context, m Mapping) error { return r.addMapping(ctx, m, "") }
func (r Repository) AddMappingAs(ctx context.Context, actor string, m Mapping) error {
	return r.addMapping(ctx, m, actor)
}
func (r Repository) addMapping(ctx context.Context, m Mapping, actor string) error {
	if m.Native == "" || len(m.Native) > 256 || m.Version < 1 || m.Evidence == "" || len(m.Evidence) > 1000 || m.MaxOutput < 1 || m.MaxOutput > 1000000 || (len(m.ResponseModels) == 0 && m.Rule != AGYEffortRule) || !strings.HasPrefix(m.Canonical, "google/") {
		return fmt.Errorf("%w: model mapping for %q failed field constraints (version=%d, max_output=%d, canonical=%q)", ErrPrice, m.Native, m.Version, m.MaxOutput, m.Canonical)
	}
	if !modelname.Valid(m.Native) || len(m.ResponseModels) > 64 {
		return fmt.Errorf("%w: model mapping native name %q is invalid or response_models count %d exceeds 64", ErrPrice, m.Native, len(m.ResponseModels))
	}
	for _, name := range m.ResponseModels {
		if !modelname.Valid(name) {
			return fmt.Errorf("%w: model mapping for %q contains invalid response_model %q", ErrPrice, m.Native, name)
		}
	}
	c, e := r.Latest(ctx)
	if e != nil {
		return e
	}
	if m.Rule != "" {
		if m.Rule != AGYEffortRule || m.Fixture || m.CatalogHash != c.Hash {
			return fmt.Errorf("%w: model mapping rule %q for %q requires non-fixture current catalog hash", ErrPrice, m.Rule, m.Native)
		}
		derived, err := AGYEffortMapping(c, m.Native, "API_PROVIDER_GOOGLE_GEMINI", m.Evidence, m.Version, m.ThoughtsInOutput)
		if err != nil || derived.Canonical != m.Canonical || derived.Effort != m.Effort || derived.MaxOutput < m.MaxOutput {
			return fmt.Errorf("%w: model mapping for %q does not match derived AGY effort mapping", ErrPrice, m.Native)
		}
	} else if m.Effort != "" || m.CatalogHash != "" {
		return fmt.Errorf("%w: model mapping for %q must not specify effort or catalog_hash without rule", ErrPrice, m.Native)
	}
	model, ok := c.Models[m.Canonical]
	if !ok {
		return fmt.Errorf("%w: canonical model %q for mapping %q not found in latest pricing catalog", ErrPrice, m.Canonical, m.Native)
	}
	if e = Required(model, m); e != nil {
		return e
	}
	if model.Output > 0 && m.MaxOutput > model.Output {
		return fmt.Errorf("%w: mapping max_output %d for %q exceeds catalog limit %d", ErrPrice, m.MaxOutput, m.Native, model.Output)
	}
	b, _ := json.Marshal(m.ResponseModels)
	fixture, cache, thought := 0, 0, 0
	if m.Fixture {
		fixture = 1
	}
	if m.CacheInInput {
		cache = 1
	}
	if m.ThoughtsInOutput {
		thought = 1
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if actor != "" {
			if e := auth.AssertRoot(ctx, tx, actor); e != nil {
				return e
			}
		}
		var version int64
		if e := tx.Row(ctx, "SELECT COALESCE(MAX(version),0) FROM model_mappings WHERE native=?", m.Native).Scan(&version); e != nil {
			return e
		}
		if m.Version <= version {
			return fmt.Errorf("%w: mapping version %d for %q must be strictly greater than existing version %d", ErrPrice, m.Version, m.Native, version)
		}
		_, e := tx.Exec(ctx, "INSERT INTO model_mappings(native,version,canonical,evidence,fixture,response_models,cache_in_input,thoughts_in_output,max_output,mapping_rule,effort,catalog_hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", m.Native, m.Version, m.Canonical, m.Evidence, fixture, string(b), cache, thought, m.MaxOutput, m.Rule, m.Effort, m.CatalogHash)
		if e == nil && actor != "" {
			return auth.Audit(ctx, tx, actor, "model_mapping_added", m.Native, time.Now().Unix())
		}
		return e
	})
}
func Required(m Model, a Mapping) error {
	if m.Context < 1 || m.Output < 1 {
		return fmt.Errorf("%w: model %q requires positive context (%d) and output (%d) limits", ErrPrice, m.Canonical, m.Context, m.Output)
	}
	for _, input := range []int64{0, 9223372036854775807} {
		p, _ := m.At(input)
		if _, ok := p["input"]; !ok {
			return fmt.Errorf("%w: model %q is missing required \"input\" price bucket", ErrPrice, m.Canonical)
		}
		if _, ok := p["output"]; !ok {
			return fmt.Errorf("%w: model %q is missing required \"output\" price bucket", ErrPrice, m.Canonical)
		}
		if _, ok := p["cache_read"]; !ok && !a.CacheInInput {
			return fmt.Errorf("%w: model %q is missing required \"cache_read\" price bucket (and cache_in_input is false)", ErrPrice, m.Canonical)
		}
		if _, ok := p["reasoning"]; !ok && !a.ThoughtsInOutput {
			return fmt.Errorf("%w: model %q is missing required \"reasoning\" price bucket (and thoughts_in_output is false)", ErrPrice, m.Canonical)
		}
	}
	for _, tier := range m.Tiers {
		base, _ := m.At(tier.Above + 1)
		if _, ok := base["input"]; !ok {
			return fmt.Errorf("%w: model %q tier >%d is missing \"input\" price bucket", ErrPrice, m.Canonical, tier.Above)
		}
		if _, ok := base["output"]; !ok {
			return fmt.Errorf("%w: model %q tier >%d is missing \"output\" price bucket", ErrPrice, m.Canonical, tier.Above)
		}
	}
	return nil
}
func (r Repository) Resolve(ctx context.Context, native string, allowFixture bool) (Snapshot, error) {
	var s Snapshot
	var f, c, t int
	var models string
	m := &s.Mapping
	e := r.Store.QueryRow(ctx, "SELECT native,version,canonical,evidence,fixture,response_models,cache_in_input,thoughts_in_output,max_output,mapping_rule,effort,catalog_hash FROM model_mappings WHERE native=? ORDER BY version DESC LIMIT 1", native).Scan(&m.Native, &m.Version, &m.Canonical, &m.Evidence, &f, &models, &c, &t, &m.MaxOutput, &m.Rule, &m.Effort, &m.CatalogHash)
	if e != nil {
		return s, fmt.Errorf("%w: no explicit model_mappings row found for %q", ErrPrice, native)
	}
	if f == 1 && !allowFixture {
		return s, fmt.Errorf("%w: model %q mapping is marked fixture-only and disallowed in production", ErrPrice, native)
	}
	m.Fixture = f == 1
	m.CacheInInput = c == 1
	m.ThoughtsInOutput = t == 1
	if json.Unmarshal([]byte(models), &m.ResponseModels) != nil {
		return s, fmt.Errorf("%w: stored response_models JSON for mapping %q is corrupt", ErrPrice, native)
	}
	catalog, e := r.Latest(ctx)
	if e != nil {
		return s, e
	}
	if m.Rule == AGYEffortRule {
		var raw string
		if e = r.Store.QueryRow(ctx, "SELECT parsed_json FROM pricing_catalogs WHERE hash=?", m.CatalogHash).Scan(&raw); e != nil || json.Unmarshal([]byte(raw), &catalog) != nil {
			return s, fmt.Errorf("%w: pinned pricing catalog %q for AGY effort mapping %q is missing or corrupt", ErrPrice, m.CatalogHash, native)
		}
		derived, err := AGYEffortMapping(catalog, m.Native, "API_PROVIDER_GOOGLE_GEMINI", m.Evidence, m.Version, m.ThoughtsInOutput)
		if err != nil || derived.Canonical != m.Canonical || derived.Effort != m.Effort {
			return s, fmt.Errorf("%w: stored AGY effort mapping %q failed re-derivation verification", ErrPrice, native)
		}
		for name, model := range catalog.Models {
			if strings.HasPrefix(name, "google/") {
				s.ProviderModels = append(s.ProviderModels, model)
			}
		}
		slices.SortFunc(s.ProviderModels, func(a, b Model) int { return strings.Compare(a.Canonical, b.Canonical) })
	} else if m.Rule != "" {
		return s, fmt.Errorf("%w: model mapping %q has unrecognized mapping_rule %q", ErrPrice, native, m.Rule)
	}
	model, ok := catalog.Models[m.Canonical]
	if !ok {
		return s, fmt.Errorf("%w: resolved canonical model %q for %q is absent from catalog", ErrPrice, m.Canonical, native)
	}
	s.CatalogHash = catalog.Hash
	s.FetchedAt = catalog.FetchedAt
	s.Model = model
	return s, Required(model, *m)
}
func (s Snapshot) Matches(response string) bool {
	if response == "" {
		return true
	}
	if s.Mapping.Rule == AGYEffortRule && len(s.Mapping.ResponseModels) == 0 {
		// Unrecognized response labels remain observed metadata, not fabricated
		// manufacturer aliases. Explicit known model/effort conflicts reject.
		for _, model := range s.ProviderModels {
			parent := strings.TrimPrefix(model.Canonical, "google/")
			if response == parent || response == model.Canonical {
				return model.Canonical == s.Mapping.Canonical
			}
			for _, effort := range model.Efforts {
				if response == parent+"-"+effort {
					return model.Canonical == s.Mapping.Canonical && effort == s.Mapping.Effort
				}
			}
		}
		return true
	}
	for _, m := range s.Mapping.ResponseModels {
		if response == m {
			return true
		}
	}
	return false
}
func (r Repository) Directory(ctx context.Context, allowFixture bool) ([]Snapshot, error) {
	rows, e := r.Store.Query(ctx, "SELECT native FROM model_mappings UNION SELECT model_name FROM custom_model_prices UNION SELECT source_model FROM model_name_mappings ORDER BY 1")
	if e != nil {
		return nil, e
	}
	var names []string
	for rows.Next() {
		var n string
		if e = rows.Scan(&n); e != nil {
			rows.Close()
			return nil, e
		}
		if modelname.Valid(n) {
			names = append(names, n)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	resolve, e := r.Resolver(ctx, allowFixture)
	if e != nil {
		return nil, e
	}
	out := []Snapshot{}
	for _, n := range names {
		if s, e := resolve(n); e == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

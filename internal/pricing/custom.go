package pricing

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/store"
)

type CustomPrice struct {
	ModelName string `json:"model_name"`
	Prices    Prices `json:"prices"`
	Context   int64  `json:"context"`
	Output    int64  `json:"output"`
}
type NameMapping struct {
	Source string `json:"source_model"`
	Target string `json:"target_model"`
}
type PriceView struct {
	ModelName     string       `json:"model_name"`
	Original      *Model       `json:"original_default,omitempty"`
	Custom        *CustomPrice `json:"custom,omitempty"`
	Effective     *Model       `json:"effective,omitempty"`
	Source        string       `json:"source"`
	MatchedRule   string       `json:"matched_rule,omitempty"`
	MappedTo      string       `json:"mapped_to,omitempty"`
	AutoMatchedTo string       `json:"auto_matched_to,omitempty"`
}

func applyCustom(model Model, c CustomPrice) Model {
	model.Prices = clonePrices(model.Prices)
	model.Tiers = append([]Tier(nil), model.Tiers...)
	for i := range model.Tiers {
		model.Tiers[i].Prices = clonePrices(model.Tiers[i].Prices)
	}
	if model.Prices == nil {
		model.Prices = Prices{}
	}
	for key, value := range c.Prices {
		model.Prices[key] = value
	}
	if model.Context < 1 {
		model.Context = c.Context
	}
	if model.Output < 1 {
		model.Output = c.Output
	}
	return model
}

func clonePrices(in Prices) Prices {
	out := Prices{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (r Repository) custom(ctx context.Context, name string) (CustomPrice, bool) {
	var c CustomPrice
	var raw string
	err := r.Store.QueryRow(ctx, "SELECT model_name,prices_json,context_limit,output_limit FROM custom_model_prices WHERE model_name=?", name).Scan(&c.ModelName, &raw, &c.Context, &c.Output)
	if err != nil || json.Unmarshal([]byte(raw), &c.Prices) != nil {
		return CustomPrice{}, false
	}
	return c, true
}

type aliases map[string]string

func loadAliases(ctx context.Context, query func(context.Context, string, ...any) (*sql.Rows, error)) (aliases, error) {
	rows, err := query(ctx, "SELECT source_model,target_model FROM model_name_mappings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	a := aliases{}
	for rows.Next() {
		var source, target string
		if err := rows.Scan(&source, &target); err != nil {
			return nil, err
		}
		a[source] = target
	}
	return a, rows.Err()
}

// An empty source denotes effort fallback, used only without an exact price.
func (a aliases) next(name string) (source, target string) {
	if target, ok := a[name]; ok {
		return name, target
	}
	for i := len(name); i > 0; i-- {
		rule := name[:i] + "*"
		if target, ok := a[rule]; ok {
			return rule, target
		}
	}
	if base := modelname.Base(name); base != name {
		return "", base
	}
	return "", ""
}

func checkAliases(ctx context.Context, tx *store.Tx) error {
	a, err := loadAliases(ctx, tx.Rows)
	if err != nil {
		return err
	}
	// Every cycle contains a concrete alias target. Prices may disappear, so
	// include fallback edges even when today's prices mask them.
	done := map[string]bool{}
	for _, target := range a {
		path := map[string]bool{}
		for target != "" && !done[target] {
			if path[target] {
				return fmt.Errorf("%w: model name alias cycle detected involving %q", ErrPrice, target)
			}
			path[target] = true
			_, target = a.next(target)
		}
		for name := range path {
			done[name] = true
		}
	}
	return nil
}
func (r Repository) SaveCustomPrice(ctx context.Context, actor string, c CustomPrice) error {
	if !modelname.Valid(c.ModelName) {
		return fmt.Errorf("%w: custom price model_name %q is invalid", ErrPrice, c.ModelName)
	}
	if c.Context < 1 || c.Context > 100000000 {
		return fmt.Errorf("%w: custom price context %d for %q must be between 1 and 100000000", ErrPrice, c.Context, c.ModelName)
	}
	if c.Output < 1 || c.Output > 1000000 {
		return fmt.Errorf("%w: custom price output %d for %q must be between 1 and 1000000", ErrPrice, c.Output, c.ModelName)
	}
	if len(c.Prices) == 0 {
		return fmt.Errorf("%w: custom price for %q must specify at least one price bucket", ErrPrice, c.ModelName)
	}
	for k, v := range c.Prices {
		found := false
		for _, b := range buckets {
			if b == k {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%w: custom price for %q has unknown price bucket %q", ErrPrice, c.ModelName, k)
		}
		if _, e := rat(v); e != nil {
			return fmt.Errorf("%w: custom price for %q bucket %q has invalid rate %q", ErrPrice, c.ModelName, k, v)
		}
	}
	var original Model
	var found bool
	if catalog, e := r.Latest(ctx); e == nil {
		original, found = catalog.Models[c.ModelName]
	}
	model := Model{Canonical: c.ModelName, Prices: c.Prices, Context: c.Context, Output: c.Output}
	if found {
		model = applyCustom(original, c)
	}
	if e := Required(model, Mapping{}); e != nil {
		return fmt.Errorf("%w: custom price for %q missing required pricing buckets: %v", ErrPrice, c.ModelName, e)
	}
	b, _ := json.Marshal(c.Prices)
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, "INSERT INTO custom_model_prices(model_name,prices_json,context_limit,output_limit,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(model_name) DO UPDATE SET prices_json=excluded.prices_json,context_limit=excluded.context_limit,output_limit=excluded.output_limit,updated_at=excluded.updated_at", c.ModelName, string(b), c.Context, c.Output, time.Now().Unix())
		if e == nil {
			e = auth.Audit(ctx, tx, actor, "custom_model_price_saved", c.ModelName, time.Now().Unix())
		}
		return e
	})
}
func (r Repository) DeleteCustomPrice(ctx context.Context, actor, name string) error {
	if !modelname.Valid(name) {
		return fmt.Errorf("%w: delete custom price model_name %q is invalid", ErrPrice, name)
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		res, e := tx.Exec(ctx, "DELETE FROM custom_model_prices WHERE model_name=?", name)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return fmt.Errorf("%w: custom price override for model %q not found", auth.ErrNotFound, name)
		}
		return auth.Audit(ctx, tx, actor, "custom_model_price_deleted", name, time.Now().Unix())
	})
}
func (r Repository) PriceDetails(ctx context.Context, name string) (PriceView, error) {
	if !modelname.Valid(name) {
		return PriceView{}, fmt.Errorf("%w: query model name %q is not a valid model identifier", ErrPrice, name)
	}
	a, err := loadAliases(ctx, r.Store.Query)
	if err != nil {
		return PriceView{}, err
	}
	_, view, _ := r.resolveConfigured(ctx, name, false, a, map[string]bool{})
	return view, nil
}

func cloneModel(m Model) Model {
	m.Prices = clonePrices(m.Prices)
	m.Tiers = append([]Tier(nil), m.Tiers...)
	for i := range m.Tiers {
		m.Tiers[i].Prices = clonePrices(m.Tiers[i].Prices)
	}
	return m
}
func (r Repository) SaveNameMapping(ctx context.Context, actor string, m NameMapping) error {
	if !modelname.ValidRule(m.Source) {
		return fmt.Errorf("%w: model name mapping source_model %q is not a valid model ID or trailing-* rule", ErrPrice, m.Source)
	}
	if !modelname.Valid(m.Target) {
		return fmt.Errorf("%w: model name mapping target_model %q is not a valid concrete model ID", ErrPrice, m.Target)
	}
	if m.Source == m.Target || (strings.HasSuffix(m.Source, "*") && strings.HasPrefix(m.Target, strings.TrimSuffix(m.Source, "*"))) {
		return fmt.Errorf("%w: model name mapping %q -> %q is self-referential", ErrPrice, m.Source, m.Target)
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, "INSERT INTO model_name_mappings(source_model,target_model,updated_at) VALUES(?,?,?) ON CONFLICT(source_model) DO UPDATE SET target_model=excluded.target_model,updated_at=excluded.updated_at", m.Source, m.Target, time.Now().Unix())
		if e == nil {
			if err := checkAliases(ctx, tx); err != nil {
				return err
			}
			e = auth.Audit(ctx, tx, actor, "model_name_mapping_saved", m.Source, time.Now().Unix())
		}
		return e
	})
}
func (r Repository) DeleteNameMapping(ctx context.Context, actor, source string) error {
	if !modelname.ValidRule(source) {
		return fmt.Errorf("%w: delete model name mapping source_model %q is invalid", ErrPrice, source)
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		res, e := tx.Exec(ctx, "DELETE FROM model_name_mappings WHERE source_model=?", source)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return fmt.Errorf("%w: model name mapping for source %q not found", auth.ErrNotFound, source)
		}
		if err := checkAliases(ctx, tx); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, actor, "model_name_mapping_deleted", source, time.Now().Unix())
	})
}
func (r Repository) NameMappings(ctx context.Context) ([]NameMapping, error) {
	rows, e := r.Store.Query(ctx, "SELECT source_model,target_model FROM model_name_mappings ORDER BY source_model")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []NameMapping{}
	for rows.Next() {
		var m NameMapping
		if e = rows.Scan(&m.Source, &m.Target); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ResolveConfigured preserves exact overrides before falling back to a single
// recognized variant suffix. The same resolver supplies the admin price view.
func (r Repository) ResolveConfigured(ctx context.Context, name string, allowFixture bool) (Snapshot, error) {
	resolve, err := r.Resolver(ctx, allowFixture)
	if err != nil {
		return Snapshot{}, err
	}
	return resolve(name)
}

// Resolver shares one alias snapshot across a catalog projection.
func (r Repository) Resolver(ctx context.Context, allowFixture bool) (func(string) (Snapshot, error), error) {
	a, err := loadAliases(ctx, r.Store.Query)
	if err != nil {
		return nil, err
	}
	return func(name string) (Snapshot, error) {
		snap, _, err := r.resolveConfigured(ctx, name, allowFixture, a, map[string]bool{})
		return snap, err
	}, nil
}

func (r Repository) directorySnapshot(ctx context.Context, name string, allowFixture bool) (Snapshot, error) {
	// Verified native mappings keep their immutable semantics and price snapshot.
	if snap, err := r.Resolve(ctx, name, allowFixture); err == nil {
		return snap, nil
	}
	// A disabled fixture mapping must not be reinterpreted as a catalog alias.
	var n int
	if err := r.Store.QueryRow(ctx, "SELECT count(*) FROM model_mappings WHERE native=?", name).Scan(&n); err != nil || n > 0 {
		return Snapshot{}, fmt.Errorf("%w: model %q has a disabled or unresolved explicit mapping row", ErrPrice, name)
	}
	cat, err := r.Latest(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("%w: cannot resolve directory price for %q without synced catalog: %v", ErrPrice, name, err)
	}
	model, ok := cat.Models[name]
	if !ok {
		model, ok = cat.Models[modelname.Manufacturer(name)]
	}
	if !ok {
		return Snapshot{}, fmt.Errorf("%w: model %q not found in official pricing catalog", ErrPrice, name)
	}
	// Manufacturer output prices include reasoning unless a separate bucket exists;
	// cache pricing is still required, never silently treated as free.
	mapping := Mapping{Native: name, Canonical: model.Canonical, MaxOutput: model.Output, ThoughtsInOutput: true, ResponseModels: []string{name, model.Canonical}}
	snap := Snapshot{CatalogHash: cat.Hash, FetchedAt: cat.FetchedAt, Model: model, Mapping: mapping}
	return snap, Required(model, mapping)
}

func (r Repository) resolveConfigured(ctx context.Context, name string, allowFixture bool, a aliases, seen map[string]bool) (Snapshot, PriceView, error) {
	view := PriceView{ModelName: name, Source: "unpriced"}
	if !modelname.Valid(name) || seen[name] {
		return Snapshot{}, view, fmt.Errorf("%w: model %q is invalid or forms a pricing resolution cycle", ErrPrice, name)
	}
	seen[name] = true
	defer delete(seen, name)
	original, originalErr := r.directorySnapshot(ctx, name, allowFixture)
	if originalErr == nil {
		m := cloneModel(original.Model)
		view.Original = &m
	}
	if c, ok := r.custom(ctx, name); ok {
		model := Model{Canonical: name, Prices: c.Prices, Context: c.Context, Output: c.Output}
		mapping := Mapping{Native: name, Canonical: name, MaxOutput: model.Output, ResponseModels: []string{name}}
		if originalErr == nil {
			model = applyCustom(original.Model, c)
			mapping = original.Mapping
		}
		snap := Snapshot{Model: model, Mapping: mapping}
		view.Custom = &c
		view.Effective = &model
		view.Source = "custom"
		return snap, view, Required(model, mapping)
	}
	rule, target := a.next(name)
	if rule != "" {
		view.MatchedRule = rule
		snap, mapped, err := r.resolveConfigured(ctx, target, allowFixture, a, seen)
		view.MappedTo = target
		if err != nil {
			return Snapshot{}, view, err
		}
		snap.Mapping.Native = name
		snap.Mapping.ResponseModels = append(append([]string{}, snap.Mapping.ResponseModels...), name)
		view.Custom = mapped.Custom
		view.Effective = mapped.Effective
		view.Source = "mapped"
		if view.Original == nil {
			view.Original = mapped.Original
		}
		view.AutoMatchedTo = mapped.AutoMatchedTo
		return snap, view, nil
	}
	if originalErr == nil {
		view.Effective = view.Original
		view.Source = "default"
		return original, view, nil
	}
	if base := target; base != "" {
		snap, parent, err := r.resolveConfigured(ctx, base, allowFixture, a, seen)
		if err != nil {
			return Snapshot{}, view, err
		}
		snap.Mapping.Native = name
		snap.Mapping.ResponseModels = append(append([]string{}, snap.Mapping.ResponseModels...), name, base)
		view.Original = parent.Original
		view.Custom = parent.Custom
		view.Effective = parent.Effective
		view.Source = "automatic"
		view.AutoMatchedTo = base
		view.MappedTo = parent.MappedTo
		view.MatchedRule = parent.MatchedRule
		return snap, view, nil
	}
	return Snapshot{}, view, fmt.Errorf("%w: no configured custom price, alias, or catalog price found for model %q", ErrPrice, name)
}

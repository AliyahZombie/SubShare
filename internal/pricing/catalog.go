// Package pricing persists official USD-per-million prices without floating point.
package pricing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/store"
)

const OfficialURL = "https://models.dev/api.json"
const CatalogLimit = 16 << 20

var ErrPrice = errors.New("price_unavailable")

type Prices map[string]string
type Tier struct {
	Above  int64  `json:"above"`
	Prices Prices `json:"prices"`
}
type Model struct {
	Canonical string   `json:"canonical"`
	Prices    Prices   `json:"prices"`
	Tiers     []Tier   `json:"tiers"`
	Context   int64    `json:"context"`
	Output    int64    `json:"output"`
	Efforts   []string `json:"efforts,omitempty"`
}
type Catalog struct {
	Hash      string           `json:"hash"`
	Source    string           `json:"source"`
	FetchedAt int64            `json:"fetched_at"`
	Models    map[string]Model `json:"models"`
}
type Repository struct{ Store *store.Store }

var buckets = []string{"input", "output", "reasoning", "cache_read", "cache_write", "input_audio", "output_audio"}
var priceDecimalRe = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]{1,2})?$`)

func rat(s string) (*big.Rat, error) {
	if len(s) == 0 || len(s) > 100 || !priceDecimalRe.MatchString(s) {
		return nil, fmt.Errorf("%w: price decimal %q does not match allowed numeric syntax", ErrPrice, s)
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		n, e := strconv.Atoi(s[i+1:])
		if e != nil || n > 36 || n < -36 {
			return nil, fmt.Errorf("%w: price decimal %q exponent out of range [-36, 36]", ErrPrice, s)
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return nil, fmt.Errorf("%w: price decimal %q must be a non-negative rational", ErrPrice, s)
	}
	return r, nil
}
func parsePrices(v map[string]json.RawMessage) (Prices, error) {
	p := Prices{}
	for key := range v {
		known := key == "tiers" || key == "context_over_200k" || key == "tier"
		for _, b := range buckets {
			known = known || key == b
		}
		if !known {
			return nil, fmt.Errorf("%w: unrecognized pricing cost key %q in catalog", ErrPrice, key)
		}
	}
	for _, k := range buckets {
		if b, ok := v[k]; ok {
			var n json.Number
			if len(b) == 0 || b[0] == '"' || json.Unmarshal(b, &n) != nil || string(b) == "null" {
				return nil, fmt.Errorf("%w: catalog pricing bucket %q must be an unquoted JSON number", ErrPrice, k)
			}
			if _, e := rat(n.String()); e != nil {
				return nil, e
			}
			p[k] = n.String()
		}
	}
	return p, nil
}
func Parse(raw []byte, at time.Time) (Catalog, error) {
	c := Catalog{Source: OfficialURL, FetchedAt: at.Unix(), Models: map[string]Model{}}
	if len(raw) > CatalogLimit || len(raw) == 0 {
		return c, fmt.Errorf("%w: pricing catalog payload size %d must be between 1 and %d bytes", ErrPrice, len(raw), CatalogLimit)
	}
	if err := jsonsafe.Validate(raw); err != nil {
		return c, fmt.Errorf("%w: pricing catalog JSON failed strict validation: %v", ErrPrice, err)
	}
	var providers map[string]struct {
		ID     string `json:"id"`
		Models map[string]struct {
			ID               string                     `json:"id"`
			Cost             map[string]json.RawMessage `json:"cost"`
			ReasoningOptions []struct {
				Type   string   `json:"type"`
				Values []string `json:"values"`
			} `json:"reasoning_options"`
			Limit struct {
				Context int64 `json:"context"`
				Output  int64 `json:"output"`
			} `json:"limit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &providers); err != nil {
		return c, fmt.Errorf("%w: failed decoding pricing catalog providers map: %v", ErrPrice, err)
	}
	// API manufacturers only. Reseller/provider costs are never selected.
	for _, name := range []string{"google", "anthropic", "openai"} {
		provider, ok := providers[name]
		if !ok {
			continue
		}
		if provider.ID != name {
			return c, fmt.Errorf("%w: catalog provider entry %q has mismatched id %q", ErrPrice, name, provider.ID)
		}
		for key, m := range provider.Models {
			if m.ID != key || key == "" || m.Limit.Context < 0 || m.Limit.Output < 0 {
				return c, fmt.Errorf("%w: catalog model %s/%s has invalid id or negative limits (context=%d, output=%d)", ErrPrice, name, key, m.Limit.Context, m.Limit.Output)
			}
			p, e := parsePrices(m.Cost)
			if e != nil {
				return c, e
			}
			model := Model{Canonical: name + "/" + key, Prices: p, Context: m.Limit.Context, Output: m.Limit.Output}
			for _, option := range m.ReasoningOptions {
				if option.Type == "effort" {
					for _, effort := range option.Values {
						if !knownEffort(effort) || slices.Contains(model.Efforts, effort) {
							return c, fmt.Errorf("%w: catalog model %s has unknown or duplicate reasoning effort %q", ErrPrice, model.Canonical, effort)
						}
						model.Efforts = append(model.Efforts, effort)
					}
				}
			}
			var tiers []map[string]json.RawMessage
			if b, ok := m.Cost["tiers"]; ok {
				if err := json.Unmarshal(b, &tiers); err != nil {
					return c, fmt.Errorf("%w: catalog model %s has malformed tiers array: %v", ErrPrice, model.Canonical, err)
				}
			}
			for _, t := range tiers {
				var boundary struct {
					Type string `json:"type"`
					Size int64  `json:"size"`
				}
				if json.Unmarshal(t["tier"], &boundary) != nil || boundary.Type != "context" || boundary.Size <= 0 {
					return c, fmt.Errorf("%w: catalog model %s has invalid tier boundary (type=%q, size=%d)", ErrPrice, model.Canonical, boundary.Type, boundary.Size)
				}
				prices, e := parsePrices(t)
				if e != nil {
					return c, e
				}
				model.Tiers = append(model.Tiers, Tier{boundary.Size, prices})
			}
			if b, ok := m.Cost["context_over_200k"]; ok {
				var t map[string]json.RawMessage
				if err := json.Unmarshal(b, &t); err != nil {
					return c, fmt.Errorf("%w: catalog model %s has malformed context_over_200k object: %v", ErrPrice, model.Canonical, err)
				}
				prices, e := parsePrices(t)
				if e != nil {
					return c, e
				}
				found := false
				for _, tier := range model.Tiers {
					if tier.Above == 200000 {
						if !equalPrices(tier.Prices, prices) {
							return c, fmt.Errorf("%w: catalog model %s context_over_200k conflicts with 200000 tier", ErrPrice, model.Canonical)
						}
						found = true
					}
				}
				if !found {
					model.Tiers = append(model.Tiers, Tier{200000, prices})
				}
			}
			sort.Slice(model.Tiers, func(i, j int) bool { return model.Tiers[i].Above < model.Tiers[j].Above })
			for i := 1; i < len(model.Tiers); i++ {
				if model.Tiers[i-1].Above == model.Tiers[i].Above {
					return c, fmt.Errorf("%w: catalog model %s has duplicate context tier boundary %d", ErrPrice, model.Canonical, model.Tiers[i].Above)
				}
			}
			c.Models[model.Canonical] = model
		}
	}
	if len(c.Models) == 0 {
		return c, fmt.Errorf("%w: pricing catalog contains zero supported google/anthropic/openai models", ErrPrice)
	}
	h := sha256.Sum256(raw)
	c.Hash = hex.EncodeToString(h[:])
	return c, nil
}
func (r Repository) Save(ctx context.Context, raw []byte, at time.Time) (Catalog, error) {
	c, e := Parse(raw, at)
	if e != nil {
		return c, e
	}
	b, _ := json.Marshal(c)
	e = r.Store.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO pricing_catalogs(hash,source,fetched_at,raw_json,parsed_json) VALUES(?,?,?,?,?) ON CONFLICT(hash) DO NOTHING", c.Hash, c.Source, c.FetchedAt, string(raw), string(b))
		if e != nil {
			return e
		}
		_, e = tx.Exec(ctx, "INSERT INTO pricing_fetches(hash,fetched_at) VALUES(?,?)", c.Hash, c.FetchedAt)
		return e
	})
	return c, e
}
func (r Repository) Latest(ctx context.Context) (Catalog, error) {
	var c Catalog
	var b string
	var fetched int64
	e := r.Store.QueryRow(ctx, "SELECT c.parsed_json,f.fetched_at FROM pricing_fetches f JOIN pricing_catalogs c ON c.hash=f.hash ORDER BY f.sequence DESC LIMIT 1").Scan(&b, &fetched)
	if e != nil {
		return c, fmt.Errorf("%w: no synced pricing catalog stored in database: %v", ErrPrice, e)
	}
	if err := json.Unmarshal([]byte(b), &c); err != nil {
		return c, fmt.Errorf("%w: stored pricing catalog JSON is corrupt: %v", ErrPrice, err)
	}
	c.FetchedAt = fetched
	return c, nil
}

// Sync has a fixed public destination, timeout, bounded decompression and no redirect.
// Its failure never deletes last-good. Freshness is based on the snapshot fetch time.
func (r Repository) Sync(ctx context.Context) (Catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", OfficialURL, nil)
	if e != nil {
		return Catalog{}, e
	}
	req.Header.Set("User-Agent", "SubShare-pricing/1.0")
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("pricing catalog HTTP redirect denied") }}
	res, e := client.Do(req)
	if e != nil {
		return Catalog{}, fmt.Errorf("%w: HTTP GET %s failed: %v", ErrPrice, OfficialURL, e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return Catalog{}, fmt.Errorf("%w: HTTP GET %s returned unexpected status %d", ErrPrice, OfficialURL, res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, CatalogLimit+1))
	if e != nil {
		return Catalog{}, fmt.Errorf("%w: failed reading response body from %s: %v", ErrPrice, OfficialURL, e)
	}
	return r.Save(ctx, b, time.Now())
}
func (c Catalog) Age(now time.Time) int64 {
	n := now.Unix() - c.FetchedAt
	if n < 0 {
		return 0
	}
	return n
}
func (m Model) At(input int64) (Prices, int64) {
	p := Prices{}
	for k, v := range m.Prices {
		p[k] = v
	}
	var tier int64
	for _, t := range m.Tiers {
		if input > t.Above {
			for k, v := range t.Prices {
				p[k] = v
			}
			tier = t.Above
		}
	}
	return p, tier
}

// Worst returns per-bucket maxima across all applicable context tiers.
func (m Model) Worst() Prices {
	p, _ := m.At(0)
	for _, t := range m.Tiers {
		for k, v := range t.Prices {
			n, _ := rat(v)
			old, ok := p[k]
			if !ok {
				p[k] = v
				continue
			}
			o, _ := rat(old)
			if n.Cmp(o) > 0 {
				p[k] = v
			}
		}
	}
	return p
}

func equalPrices(a, b Prices) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		n, ok := b[k]
		if !ok {
			return false
		}
		x, _ := rat(v)
		y, _ := rat(n)
		if x == nil || y == nil || x.Cmp(y) != 0 {
			return false
		}
	}
	return true
}

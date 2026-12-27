// Package quota keeps subscription observations separate from wallet accounting.
package quota

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"
)

var ErrStructure = errors.New("unknown_quota_structure")

// Structure contains only JSON type counts, never unknown names or values.
type Structure struct{ Objects, Arrays, Strings, Numbers, Booleans, Nulls int }

func Shape(raw []byte) Structure {
	var out Structure
	if len(raw) > 1<<20 {
		return out
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return out
	}
	var walk func(any, int)
	walk = func(v any, depth int) {
		if depth > 32 {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			out.Objects++
			for _, v := range x {
				walk(v, depth+1)
			}
		case []any:
			out.Arrays++
			for _, v := range x {
				walk(v, depth+1)
			}
		case string:
			out.Strings++
		case json.Number:
			out.Numbers++
		case bool:
			out.Booleans++
		case nil:
			out.Nulls++
		}
	}
	walk(v, 0)
	return out
}

type Snapshot struct {
	Group     string   `json:"quota_group"`
	Models    []string `json:"models,omitempty"`
	Limit     string   `json:"limit_id"`
	Window    string   `json:"window_kind"`
	WindowID  string   `json:"window_id"`
	ResetAt   string   `json:"reset_at"`
	Unit      string   `json:"unit"`
	Remaining string   `json:"remaining"`
	Total     string   `json:"total,omitempty"`
	Quantum   string   `json:"quantum"`
	Disabled  bool     `json:"disabled"`
}

func text(s string) bool { return len(s) > 0 && len(s) <= 256 && !strings.ContainsAny(s, "@\r\n\x00") }
func numeric(raw json.RawMessage, fraction bool) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	if len(raw) > 128 || raw[0] == '"' {
		return "", fmt.Errorf("%w: quota numeric field must be an unquoted JSON number up to 128 bytes", ErrStructure)
	}
	var n json.Number
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&n) != nil {
		return "", fmt.Errorf("%w: quota numeric field failed JSON number decoding", ErrStructure)
	}
	r, ok := new(big.Rat).SetString(string(n))
	if !ok || r.Sign() < 0 || (fraction && r.Cmp(big.NewRat(1, 1)) > 0) {
		return "", fmt.Errorf("%w: quota numeric value %q out of valid non-negative/unit range (fraction=%v)", ErrStructure, string(n), fraction)
	}
	return r.RatString(), nil
}
// InferWindowKind classifies a quota bucket as "5h", "weekly", or "unknown".
// Precedence:
//  1. Explicit window ("5h" or "weekly", case-insensitive).
//  2. Keyword inference from limitID / name.
//  3. Duration fallback ONLY when sourceAt > 0, resetAt > sourceAt, and
//     resetAt - sourceAt > 6h -> "weekly" (never infer "5h" from <= 6h alone,
//     since a weekly window in its final 6 hours also has <= 6h remaining).
//  4. Otherwise "unknown".
func InferWindowKind(explicit, limitID, name string, sourceAt, resetAt int64) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case "5h":
		return "5h"
	case "weekly":
		return "weekly"
	}
	combined := strings.ToLower(limitID + " " + name)
	for _, kw := range []string{"weekly", "7d", "week"} {
		if strings.Contains(combined, kw) {
			return "weekly"
		}
	}
	for _, kw := range []string{"5h", "five-hour", "five_hour", "five hour", "5-hour", "5_hour", "5 hour"} {
		if strings.Contains(combined, kw) {
			return "5h"
		}
	}
	if sourceAt > 0 && resetAt > sourceAt && resetAt-sourceAt > (6*time.Hour).Milliseconds() {
		return "weekly"
	}
	return "unknown"
}

func Normalize(raw []byte) ([]Snapshot, Structure, error) {
	return NormalizeAt(raw, time.Now().UnixMilli())
}

func NormalizeAt(raw []byte, sourceAt int64) ([]Snapshot, Structure, error) {
	shape := Shape(raw)
	if len(raw) > 1<<20 {
		return nil, shape, fmt.Errorf("%w: quota payload size %d exceeds 1 MiB limit", ErrStructure, len(raw))
	}
	var v struct {
		Groups []struct {
			Name    string   `json:"name"`
			Models  []string `json:"models"`
			Buckets []struct {
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Window   string          `json:"window"`
				Reset    string          `json:"reset_time"`
				Fraction json.RawMessage `json:"remaining_fraction"`
				Amount   json.RawMessage `json:"remaining_amount"`
				Total    json.RawMessage `json:"total_amount"`
				Disabled bool            `json:"disabled"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&v); err != nil {
		return nil, shape, fmt.Errorf("%w: failed decoding quota JSON structure: %v", ErrStructure, err)
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, shape, fmt.Errorf("%w: quota JSON payload has unexpected trailing tokens", ErrStructure)
	}
	if len(v.Groups) == 0 || len(v.Groups) > 100 {
		return nil, shape, fmt.Errorf("%w: quota groups count %d must be between 1 and 100", ErrStructure, len(v.Groups))
	}
	out := []Snapshot{}
	seen := map[string]bool{}
	for _, g := range v.Groups {
		if !text(g.Name) || len(g.Buckets) == 0 || len(g.Buckets) > 1000 {
			return nil, shape, fmt.Errorf("%w: quota group %q has invalid name or bucket count %d (expected 1..1000)", ErrStructure, g.Name, len(g.Buckets))
		}
		for _, n := range g.Models {
			if !ValidNative(n) {
				return nil, shape, fmt.Errorf("%w: quota group %q contains invalid native model identifier %q", ErrStructure, g.Name, n)
			}
		}
		if len(g.Models) > 100 {
			return nil, shape, fmt.Errorf("%w: quota group %q model count %d exceeds limit of 100", ErrStructure, g.Name, len(g.Models))
		}
		for _, b := range g.Buckets {
			if !text(b.ID) || seen[g.Name+"\x00"+b.ID] {
				return nil, shape, fmt.Errorf("%w: quota bucket %q in group %q is invalid or duplicated", ErrStructure, b.ID, g.Name)
			}
			seen[g.Name+"\x00"+b.ID] = true
			s := Snapshot{Models: g.Models, Group: g.Name, Limit: b.ID, Window: "unknown", WindowID: "unknown", Quantum: "unknown", Disabled: b.Disabled}
			var resetAt int64
			if b.Reset != "" {
				t, e := time.Parse(time.RFC3339Nano, b.Reset)
				if e != nil {
					return nil, shape, fmt.Errorf("%w: quota bucket %q in group %q has invalid RFC3339 reset_time", ErrStructure, b.ID, g.Name)
				}
				s.ResetAt = t.UTC().Format(time.RFC3339Nano)
				s.WindowID = s.ResetAt
				resetAt = t.UnixMilli()
			}
			s.Window = InferWindowKind(b.Window, b.ID, b.Name, sourceAt, resetAt)
			var e error
			if len(b.Fraction) > 0 && len(b.Amount) > 0 {
				return nil, shape, fmt.Errorf("%w: quota bucket %q in group %q specifies both remaining_fraction and remaining_amount", ErrStructure, b.ID, g.Name)
			}
			if len(b.Fraction) > 0 {
				s.Unit = "fraction"
				s.Total = "1"
				s.Remaining, e = numeric(b.Fraction, true)
			} else {
				s.Unit = "count"
				s.Remaining, e = numeric(b.Amount, false)
				s.Total, _ = numeric(b.Total, false)
			}
			if e != nil || s.Remaining == "" {
				return nil, shape, fmt.Errorf("%w: quota bucket %q in group %q lacks valid remaining quantity", ErrStructure, b.ID, g.Name)
			}
			if len(b.Total) > 0 {
				total, e := numeric(b.Total, false)
				if e != nil {
					return nil, shape, fmt.Errorf("%w: quota bucket %q in group %q has invalid total_amount", ErrStructure, b.ID, g.Name)
				}
				if s.Unit == "count" {
					s.Total = total
				}
			}
			if s.Total != "" {
				a, _ := new(big.Rat).SetString(s.Remaining)
				bRat, _ := new(big.Rat).SetString(s.Total)
				if bRat.Sign() <= 0 || a.Cmp(bRat) > 0 {
					return nil, shape, fmt.Errorf("%w: quota bucket %q in group %q has remaining > total or non-positive total", ErrStructure, b.ID, g.Name)
				}
			}
			// Native floating fractions have unknown resolution; conservative minimum delta.
			if s.Unit == "fraction" {
				// Native JSON exposes float32-derived fractions; 1e-7 is a
				// conservative lower bound above their greatest unit-interval ULP.
				s.Quantum = "1/10000000"
			} else {
				s.Quantum = "1"
			}
			out = append(out, s)
		}
	}
	return out, shape, nil
}

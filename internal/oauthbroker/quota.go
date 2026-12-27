package oauthbroker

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

var ErrQuota = errors.New("native_quota_unavailable")

// Native usage JSON is a command envelope. Only its typed quota data survives;
// response text, emails, arbitrary native logs and token usage totals do not.
func quotaData(raw []byte) (json.RawMessage, error) {
	if len(raw) > 1<<20 {
		return nil, fmt.Errorf("%w: native usage --json output size %d exceeds 1 MiB cap", ErrQuota, len(raw))
	}
	var v struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string                       `json:"name"`
					Buckets []map[string]json.RawMessage `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("%w: native usage --json output failed JSON decoding: %v", ErrQuota, err)
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("%w: native usage --json output contains unexpected trailing tokens", ErrQuota)
	}
	if v.Status != "SUCCESS" || v.Command.Name != "usage" || len(v.Command.Data.Groups) == 0 || len(v.Command.Data.Groups) > 100 {
		return nil, fmt.Errorf("%w: native usage envelope invalid (status=%q, command=%q, groups=%d)", ErrQuota, v.Status, v.Command.Name, len(v.Command.Data.Groups))
	}
	groups := []any{}
	for _, g := range v.Command.Data.Groups {
		if !quotaText(g.Name) || len(g.Buckets) > 1000 {
			return nil, fmt.Errorf("%w: native usage group has invalid name or bucket count %d", ErrQuota, len(g.Buckets))
		}
		buckets := []any{}
		for _, b := range g.Buckets {
			out := map[string]any{}
			for _, key := range []string{"id", "name", "window"} {
				if raw, ok := b[key]; ok {
					var s string
					if json.Unmarshal(raw, &s) != nil || !quotaText(s) {
						return nil, fmt.Errorf("%w: native usage bucket string field %q failed text validation", ErrQuota, key)
					}
					out[key] = s
				}
			}
			if out["id"] == nil {
				return nil, fmt.Errorf("%w: native usage bucket is missing required \"id\" field", ErrQuota)
			}
			for _, key := range []string{"remaining_fraction", "remaining_amount"} {
				if raw, ok := b[key]; ok {
					var n json.Number
					nd := json.NewDecoder(bytes.NewReader(raw))
					nd.UseNumber()
					if nd.Decode(&n) != nil {
						return nil, fmt.Errorf("%w: native usage bucket numeric field %q failed JSON number decode", ErrQuota, key)
					}
					r, ok := new(big.Rat).SetString(string(n))
					if !ok || r.Sign() < 0 || key == "remaining_fraction" && r.Cmp(big.NewRat(1, 1)) > 0 {
						return nil, fmt.Errorf("%w: native usage bucket numeric field %q out of valid range", ErrQuota, key)
					}
					out[key] = n
				}
			}
			if raw, ok := b["reset_time"]; ok {
				var s string
				if json.Unmarshal(raw, &s) != nil {
					return nil, fmt.Errorf("%w: native usage bucket reset_time is not a JSON string", ErrQuota)
				}
				if _, e := time.Parse(time.RFC3339Nano, s); e != nil {
					return nil, fmt.Errorf("%w: native usage bucket reset_time is not valid RFC3339", ErrQuota)
				}
				out["reset_time"] = s
			}
			if raw, ok := b["disabled"]; ok {
				var v bool
				if json.Unmarshal(raw, &v) != nil {
					return nil, fmt.Errorf("%w: native usage bucket disabled field is not a JSON boolean", ErrQuota)
				}
				out["disabled"] = v
			}
			buckets = append(buckets, out)
		}
		groups = append(groups, map[string]any{"name": g.Name, "buckets": buckets})
	}
	out, e := json.Marshal(map[string]any{"groups": groups})
	return out, e
}
func quotaText(s string) bool {
	return len(s) > 0 && len(s) <= 256 && !strings.ContainsAny(s, "@\r\n\x00")
}

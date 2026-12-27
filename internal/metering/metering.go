// Package metering reduces native cumulative usage and keeps content-free progress.
package metering

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"unicode/utf8"
)

var ErrUsage = errors.New("invalid_usage")

var modelVersionRe = regexp.MustCompile(`^[A-Za-z0-9._:/@-]+$`)

type Counts struct {
	ASCII   int64 `json:"ascii_bytes"`
	Unicode int64 `json:"unicode_runes"`
}

func Text(s string) (Counts, error) {
	if !utf8.ValidString(s) {
		return Counts{}, fmt.Errorf("%w: metered text chunk is not valid UTF-8", ErrUsage)
	}
	var c Counts
	for _, r := range s {
		if r < 128 {
			c.ASCII++
		} else {
			c.Unicode++
		}
	}
	return c, nil
}
func (c Counts) Tokens() int64 { return c.ASCII/4 + boolInt(c.ASCII%4 != 0) + c.Unicode }
func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
func (c *Counts) Add(n Counts) error {
	if n.ASCII < 0 || n.Unicode < 0 || c.ASCII > math.MaxInt64-n.ASCII || c.Unicode > math.MaxInt64-n.Unicode {
		return fmt.Errorf("%w: metered text count addition overflows or is negative (ascii=%d+%d, unicode=%d+%d)", ErrUsage, c.ASCII, n.ASCII, c.Unicode, n.Unicode)
	}
	c.ASCII += n.ASCII
	c.Unicode += n.Unicode
	return nil
}

type Usage struct {
	Prompt     *int64 `json:"prompt"`
	Candidates *int64 `json:"candidates"`
	Thoughts   *int64 `json:"thoughts"`
	Cache      *int64 `json:"cache_read"`
	Total      *int64 `json:"total"`
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	Final      bool   `json:"final"`
}

func Ptr(n int64) *int64 { return &n }
func (u Usage) Reliable() bool {
	for _, v := range []*int64{u.Prompt, u.Input, u.Cache, u.Candidates, u.Thoughts} {
		if v != nil && *v > 0 {
			return true
		}
	}
	return false
}

type Progress struct {
	EstimatorVersion string `json:"estimator_version"`
	Seq              int64  `json:"seq"`
	Usage            Usage  `json:"usage"`
	Output           Counts `json:"output_counts"`
	Model            string `json:"response_model"`
	Final            bool   `json:"final"`
	InvalidUsage     bool   `json:"invalid_usage"`
}
type Reducer struct {
	Progress Progress
}

func number(m map[string]json.RawMessage, k string) (*int64, error) {
	b, ok := m[k]
	if !ok {
		return nil, nil
	}
	var n int64
	if json.Unmarshal(b, &n) != nil || bytes.Equal(b, []byte("null")) || n < 0 {
		return nil, fmt.Errorf("%w: usageMetadata field %q must be a non-negative integer", ErrUsage, k)
	}
	return &n, nil
}

// parseRawUsage extracts raw non-negative counters from Google usageMetadata
// without filling proto3 zero defaults yet so cumulative merges preserve
// earlier observed fields.
func parseRawUsage(raw json.RawMessage) (Usage, error) {
	var m map[string]json.RawMessage
	var u Usage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return u, fmt.Errorf("%w: usageMetadata must be a JSON object", ErrUsage)
	}
	var e error
	for k, d := range map[string]**int64{
		"promptTokenCount":        &u.Prompt,
		"candidatesTokenCount":    &u.Candidates,
		"thoughtsTokenCount":      &u.Thoughts,
		"cachedContentTokenCount": &u.Cache,
		"totalTokenCount":         &u.Total,
	} {
		*d, e = number(m, k)
		if e != nil {
			return u, e
		}
	}
	return u, nil
}

// deriveUsage applies proto3 zero defaults for omitted cachedContentTokenCount
// and thoughtsTokenCount and derives uncached input and total output buckets.
func deriveUsage(u *Usage, final bool) error {
	if u.Prompt != nil {
		cache := int64(0)
		if u.Cache != nil {
			cache = *u.Cache
		}
		if cache > *u.Prompt {
			return fmt.Errorf("%w: cachedContentTokenCount (%d) exceeds promptTokenCount (%d)", ErrUsage, cache, *u.Prompt)
		}
		u.Cache = Ptr(cache)
		u.Input = Ptr(*u.Prompt - cache)
	}
	if u.Candidates != nil || u.Thoughts != nil {
		cand := int64(0)
		if u.Candidates != nil {
			cand = *u.Candidates
		}
		thoughts := int64(0)
		if u.Thoughts != nil {
			thoughts = *u.Thoughts
		}
		if cand > math.MaxInt64-thoughts {
			return fmt.Errorf("%w: candidatesTokenCount (%d) + thoughtsTokenCount (%d) overflows int64", ErrUsage, cand, thoughts)
		}
		u.Candidates = Ptr(cand)
		u.Thoughts = Ptr(thoughts)
		u.Output = Ptr(cand + thoughts)
	} else if final && u.Prompt != nil && u.Total != nil && *u.Total == *u.Prompt {
		u.Candidates = Ptr(0)
		u.Thoughts = Ptr(0)
		u.Output = Ptr(0)
	}
	if u.Total != nil && u.Prompt != nil {
		out := int64(0)
		if u.Output != nil {
			out = *u.Output
		}
		if out > math.MaxInt64-*u.Prompt || *u.Prompt+out > *u.Total {
			return fmt.Errorf("%w: promptTokenCount (%d) + output (%d) exceeds totalTokenCount (%d)", ErrUsage, *u.Prompt, out, *u.Total)
		}
	}
	u.Final = final && u.Prompt != nil && u.Input != nil && u.Output != nil
	return nil
}

// Observe consumes one Google event. Google content parts are deltas; usage is
// cumulative. Replaying a sequence is a no-op.
func (r *Reducer) Observe(seq int64, b []byte, jsonFinal bool) (Progress, error) {
	if seq <= r.Progress.Seq {
		return r.Progress, nil
	}
	if seq != r.Progress.Seq+1 {
		return r.Progress, fmt.Errorf("%w: out-of-order usage event sequence %d (expected %d)", ErrUsage, seq, r.Progress.Seq+1)
	}
	var v struct {
		Response   json.RawMessage `json:"response"`
		Usage      json.RawMessage `json:"usageMetadata"`
		Model      string          `json:"modelVersion"`
		Candidates []struct {
			Index   int    `json:"index"`
			Finish  string `json:"finishReason"`
			Content struct {
				Parts []map[string]json.RawMessage `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return r.Progress, fmt.Errorf("%w: malformed upstream response event JSON at seq %d: %v", ErrUsage, seq, err)
	}
	if len(v.Response) > 0 {
		return r.Observe(seq, v.Response, jsonFinal)
	}
	p := r.Progress
	p.EstimatorVersion = "text-v1"
	p.Seq = seq
	final := jsonFinal || p.Final
	for _, c := range v.Candidates {
		if c.Finish != "" && c.Finish != "FINISH_REASON_UNSPECIFIED" {
			final = true
		}
		for _, part := range c.Content.Parts {
			for k, value := range part {
				switch k {
				case "text":
					var s string
					if json.Unmarshal(value, &s) == nil {
						if n, e := Text(s); e == nil {
							_ = p.Output.Add(n)
						}
					}
				case "functionCall":
					var compact bytes.Buffer
					if json.Compact(&compact, value) == nil {
						if n, e := Text(compact.String()); e == nil {
							_ = p.Output.Add(n)
						}
					}
				}
			}
		}
	}
	if v.Model != "" && len(v.Model) <= 256 && modelVersionRe.MatchString(v.Model) {
		p.Model = v.Model
	}
	p.Final = p.Final || final
	if len(v.Usage) > 0 {
		raw, e := parseRawUsage(v.Usage)
		if e != nil {
			p.InvalidUsage = true
		} else {
			// Check validity of raw snapshot first.
			check := raw
			if deriveUsage(&check, p.Final) != nil {
				p.InvalidUsage = true
			} else if check.Reliable() {
				// Cumulative merge: nil fields in the new snapshot preserve earlier
				// reliable observations; non-nil fields must be monotonic.
				old := p.Usage
				merged := raw
				if merged.Prompt == nil {
					merged.Prompt = old.Prompt
				}
				if merged.Cache == nil {
					merged.Cache = old.Cache
				}
				if merged.Candidates == nil {
					merged.Candidates = old.Candidates
				}
				if merged.Thoughts == nil {
					merged.Thoughts = old.Thoughts
				}
				if merged.Total == nil {
					merged.Total = old.Total
				}
				valid := deriveUsage(&merged, p.Final) == nil
				if valid {
					for _, pair := range [][2]*int64{
						{old.Prompt, merged.Prompt},
						{old.Cache, merged.Cache},
						{old.Candidates, merged.Candidates},
						{old.Thoughts, merged.Thoughts},
						{old.Output, merged.Output},
						{old.Total, merged.Total},
					} {
						if pair[0] != nil && pair[1] != nil && *pair[1] < *pair[0] {
							valid = false
						}
					}
				}
				if valid {
					p.Usage = merged
				} else {
					p.InvalidUsage = true
				}
			}
		}
	}
	r.Progress = p
	return p, nil
}

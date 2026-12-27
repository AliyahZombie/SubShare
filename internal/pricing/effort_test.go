package pricing

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/testutil"
)

const effortCatalog = `{"google":{"id":"google","models":{"gemini-parent":{"id":"gemini-parent","reasoning_options":[{"type":"effort","values":["low","medium","high","xhigh"]}],"limit":{"context":1048576,"output":65536},"cost":{"input":1.5,"output":7.5,"cache_read":0.075}},"gemini-other":{"id":"gemini-other","limit":{"context":1000,"output":100},"cost":{"input":1,"output":2,"cache_read":0.1}}}},"anthropic":{"id":"anthropic","models":{"gemini-parent":{"id":"gemini-parent","limit":{"context":1,"output":1},"cost":{"input":1,"output":1}}}}}`

func TestAGYEffortSuffixMapping(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			s := testutil.Open(t, dialect)
			if e := s.Migrate(ctx); e != nil {
				t.Fatal(e)
			}
			r := Repository{Store: s}
			c, e := r.Save(ctx, []byte(effortCatalog), time.Now())
			if e != nil {
				t.Fatal(e)
			}
			for _, bad := range []string{"geminj-parent-low", "gemini-parent-LOW", "gemini-parent-extra", "gemini-parent-low-low", "gemini-other-low", "gemini-parent"} {
				if _, e = AGYEffortMapping(c, bad, "API_PROVIDER_GOOGLE_GEMINI", "user-rule and exact directory", 1, true); e == nil {
					t.Fatal("invalid suffix accepted", bad)
				}
			}
			if _, e = AGYEffortMapping(c, "gemini-parent-low", "API_PROVIDER_ANTHROPIC", "provider mismatch", 1, true); e == nil {
				t.Fatal("cross-provider accepted")
			}
			m, e := AGYEffortMapping(c, "gemini-parent-low", "API_PROVIDER_GOOGLE_GEMINI", "user-approved suffix convention; exact native catalog", 1, true)
			if e != nil {
				t.Fatal(e)
			}
			if m.Effort != "low" || m.Canonical != "google/gemini-parent" || m.CatalogHash != c.Hash || len(m.ResponseModels) != 0 {
				t.Fatal(m)
			}
			if e = r.AddMapping(ctx, m); e != nil {
				t.Fatal(e)
			}
			for _, mutate := range []func(*Mapping){func(v *Mapping) { v.CatalogHash = "wrong" }, func(v *Mapping) { v.Canonical = "google/gemini-other" }, func(v *Mapping) { v.Effort = "high" }, func(v *Mapping) { v.Rule = "unknown" }} {
				bad := m
				bad.Version = 2
				mutate(&bad)
				if e = r.AddMapping(ctx, bad); e == nil {
					t.Fatal("forged rule accepted")
				}
			}
			// New public prices cannot silently reinterpret an existing rule version.
			if _, e = r.Save(ctx, []byte(strings.ReplaceAll(effortCatalog, "1.5", "3.0")), time.Now().Add(time.Second)); e != nil {
				t.Fatal(e)
			}
			got, e := r.Resolve(ctx, m.Native, false)
			if e != nil {
				t.Fatal(e)
			}
			if got.CatalogHash != c.Hash || got.Model.Prices["input"] != "1.5" || got.Mapping.Effort != "low" {
				t.Fatal("mapping snapshot drift", got)
			}
			for _, label := range []string{"", "opaque-new-official-label", "gemini-parent", "google/gemini-parent", "gemini-parent-low"} {
				if !got.Matches(label) {
					t.Fatal("unsupported fabricated label restriction", label)
				}
			}
			for _, label := range []string{"gemini-other", "google/gemini-other", "gemini-parent-high"} {
				if got.Matches(label) {
					t.Fatal("explicit response conflict accepted", label)
				}
			}
			b, _ := json.Marshal(got)
			var restored Snapshot
			if json.Unmarshal(b, &restored) != nil || restored.Matches("gemini-other") {
				t.Fatal("conflict evidence lost in frozen snapshot")
			}
			t.Log("exact manufacturer parent + declared effort; no fuzzy/provider fallback; empty observed-label allowlist; immutable price/effort version; explicit conflicts rejected")
		})
	}
}

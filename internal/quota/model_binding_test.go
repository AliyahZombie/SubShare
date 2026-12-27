package quota_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func observation(t *testing.T, s *store.Store, models []string, groups ...quota.Snapshot) {
	t.Helper()
	b, _ := json.Marshal(models)
	if _, e := s.DB.Exec(s.SQL("UPDATE upstream_credentials SET models=? WHERE id='credential'"), string(b)); e != nil {
		t.Fatal(e)
	}
	b, _ = json.Marshal(groups)
	id := store.ID()
	if _, e := s.DB.Exec(s.SQL(`INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,'credential',1,?,1,1,'success','','fixture','{}',?)`), id, id, string(b)); e != nil {
		t.Fatal(e)
	}
}
func TestAutoGroupFamilyGuard(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			for _, tc := range []struct {
				name           string
				groups         []quota.Snapshot
				models         []string
				bound, pending int
				reason         string
			}{
				{"single", []quota.Snapshot{{Group: "Gemini Models", Window: "5h"}}, []string{"gemini-4-neon"}, 1, 0, "single_shared_group"},
				{"two_windows", []quota.Snapshot{{Group: "Gemini Models", Window: "5h"}, {Group: "Gemini Models", Window: "weekly"}}, []string{"google/gemini-4-neon"}, 1, 0, "single_shared_group"},
				{"family_mismatch", []quota.Snapshot{{Group: "Gemini Models"}}, []string{"claude-opus-5-5"}, 0, 1, "family_mismatch"},
				{"generic", []quota.Snapshot{{Group: "Default"}}, []string{"gemini-4-neon", "anthropic/claude-opus-5-5", "o3"}, 3, 0, "single_shared_group"},
				{"multiple_distinct_families", []quota.Snapshot{{Group: "Gemini Models"}, {Group: "Claude and GPT models"}}, []string{"gemini-4-neon", "claude-opus-5-5", "gpt-5"}, 3, 0, "auto_bound"},
				{"multiple_ambiguous", []quota.Snapshot{{Group: "Pool A"}, {Group: "Pool B"}}, []string{"gemini-4-neon", "claude-opus-5-5"}, 0, 2, "multiple_quota_groups"},
				{"multiple_same_family_ambiguous", []quota.Snapshot{{Group: "Gemini Fast"}, {Group: "Gemini Pro"}}, []string{"gemini-4-neon"}, 0, 1, "multiple_quota_groups"},
				{"disabled_ignored", []quota.Snapshot{{Group: "Gemini Models"}, {Group: "Claude Models", Disabled: true}}, []string{"gemini-4-neon"}, 1, 0, "single_shared_group"},
				{"case_prefix", []quota.Snapshot{{Group: "GEMINI Models"}}, []string{"google/gemini-4-neon-low"}, 1, 0, "single_shared_group"},
				{"openai", []quota.Snapshot{{Group: "GPT Pool"}}, []string{"openai/gpt-5", "o1", "o3-mini", "o4-mini"}, 4, 0, "single_shared_group"},
				{"explicit", []quota.Snapshot{{Group: "Gemini Models", Models: []string{"claude-opus-5-5"}}, {Group: "Other"}}, []string{"claude-opus-5-5"}, 1, 0, "explicit_model_group"},
				{"explicit_conflict", []quota.Snapshot{{Group: "One", Models: []string{"gemini-4-neon"}}, {Group: "Two", Models: []string{"gemini-4-neon"}}}, []string{"gemini-4-neon"}, 0, 1, "conflicting_model_groups"},
				{"normalized_idempotence", []quota.Snapshot{{Group: "Default"}}, []string{"gemini-4-neon", "gemini-4-neon-low"}, 1, 0, "single_shared_group"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					s := testutil.Attempt(t, d)
					observation(t, s, tc.models, tc.groups...)
					r := quota.Bindings{Store: s}
					ctx := context.Background()
					got, e := r.Sync(ctx, "credential", false)
					if e != nil || got.Bound != tc.bound || got.Pending != tc.pending {
						t.Fatal(got, e)
					}
					for _, i := range got.Items {
						if i.Status != "skipped" && i.Reason != tc.reason {
							t.Fatal(i)
						}
					}
					all, e := r.List(ctx, "credential")
					if e != nil {
						t.Fatal(e)
					}
					for _, b := range all {
						if b.Source != "auto" || b.Active != (b.Confidence == "confirmed") || !strings.Contains(string(b.Evidence), tc.reason) {
							t.Fatal(b)
						}
					}
					repeat, e := r.Sync(ctx, "credential", false)
					if e != nil || repeat.Bound != 0 || repeat.Pending != 0 || repeat.Skipped != len(tc.models) {
						t.Fatal("not idempotent", repeat, e)
					}
					var n int
					if e = s.QueryRow(ctx, "SELECT count(*) FROM quota_model_groups").Scan(&n); e != nil || n != tc.bound+tc.pending {
						t.Fatal(n, e)
					}
					for _, native := range tc.models {
						b, e := r.ResolveBinding(ctx, "credential", native)
						if tc.pending > 0 {
							if !errors.Is(e, quota.ErrUnproven) {
								t.Fatal(b, e)
							}
						} else if e != nil || !b.Active {
							t.Fatal(b, e)
						}
					}
				})
			}
		})
	}
}

func TestBindingResolutionAndManualProtection(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			ctx := context.Background()
			s := testutil.Attempt(t, d)
			observation(t, s, []string{"gemini-4-neon"}, quota.Snapshot{Group: "Gemini Models"}, quota.Snapshot{Group: "Other"})
			r := quota.Bindings{Store: s}
			manual := func(n, g string, active bool) {
				t.Helper()
				if _, e := r.Manual(ctx, "root", "credential", n, g, active); e != nil {
					t.Fatal(e)
				}
			}
			manual("gemini-4-neon", "Gemini Models", true)
			b, e := r.ResolveBinding(ctx, "credential", "gemini-4-neon-low")
			if e != nil || b.Group != "Gemini Models" {
				t.Fatal(b, e)
			}
			manual("gemini-4-neon-low", "Other", true)
			b, e = r.ResolveBinding(ctx, "credential", "gemini-4-neon-low")
			if e != nil || b.Group != "Other" {
				t.Fatal("exact precedence", b, e)
			}
			manual("gemini-4-neon-low", "", false)
			if _, e = r.ResolveBinding(ctx, "credential", "gemini-4-neon-low"); !errors.Is(e, quota.ErrUnproven) {
				t.Fatal("variant tombstone", e)
			}
			// Explicit verified mapping resolves an otherwise unrelated native name.
			_, e = s.DB.Exec(`INSERT INTO model_mappings(native,version,canonical,evidence,fixture,response_models,cache_in_input,thoughts_in_output,max_output) VALUES('native-alias',1,'google/gemini-4-neon','verified',0,'[]',0,1,100)`)
			if e != nil {
				t.Fatal(e)
			}
			// Conflicting manual family overrides remain unproven, including a variant tombstone.
			if _, e = r.ResolveBinding(ctx, "credential", "native-alias"); !errors.Is(e, quota.ErrUnproven) {
				t.Fatal("ambiguous mapped family", e)
			}
			manual("gemini-4-neon-low", "Gemini Models", true)
			b, e = r.ResolveBinding(ctx, "credential", "native-alias")
			if e != nil || b.Group != "Gemini Models" {
				t.Fatal("mapping", b, e)
			}
			if _, e = r.ResolveBinding(ctx, "credential", "gemini-4-neonish"); !errors.Is(e, quota.ErrUnproven) {
				t.Fatal("arbitrary prefix", e)
			}
			// Auto records can never outrank the latest manual record.
			_, e = s.DB.Exec(s.SQL(`INSERT INTO quota_model_groups(credential_id,native,quota_group,evidence,version,source,confidence,active) VALUES('credential','gemini-4-neon','Other','',99,'auto','confirmed',?)`), true)
			if e != nil {
				t.Fatal(e)
			}
			b, e = r.ResolveBinding(ctx, "credential", "gemini-4-neon")
			if e != nil || b.Source != "manual" || b.Group != "Gemini Models" {
				t.Fatal(b, e)
			}
			manual("gemini-4-neon", "", false)
			if _, e = r.ResolveBinding(ctx, "credential", "gemini-4-neon"); !errors.Is(e, quota.ErrUnproven) {
				t.Fatal("old auto resurrected", e)
			}
			got, e := r.Sync(ctx, "credential", false)
			if e != nil || got.Skipped != 1 || got.Items[0].Reason != "manual_protected" {
				t.Fatal(got, e)
			}
			// Force only rebinds after current unambiguous upstream proof.
			observation(t, s, []string{"gemini-4-neon"}, quota.Snapshot{Group: "Gemini Models"})
			got, e = r.Sync(ctx, "credential", true)
			if e != nil || got.Bound != 1 {
				t.Fatal(got, e)
			}
			b, e = r.ResolveBinding(ctx, "credential", "gemini-4-neon")
			if e != nil || b.Source != "manual" || !b.Active {
				t.Fatal(b, e)
			}
		})
	}
}

func TestAutoGroupPreconditions(t *testing.T) {
	s := testutil.Attempt(t, "sqlite")
	ctx := context.Background()
	r := quota.Bindings{Store: s}
	if _, e := r.Sync(ctx, "credential", false); !errors.Is(e, quota.ErrUnproven) {
		t.Fatal(e)
	}
	observation(t, s, []string{}, quota.Snapshot{Group: "Default"})
	if _, e := r.Sync(ctx, "credential", false); !errors.Is(e, quota.ErrUnproven) {
		t.Fatal("empty models", e)
	}
	observation(t, s, []string{"gemini-4-neon"}, quota.Snapshot{Group: "Default"})
	if _, e := s.DB.Exec("UPDATE upstream_credentials SET version=2"); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Sync(ctx, "credential", false); !errors.Is(e, quota.ErrUnproven) {
		t.Fatal("stale version", e)
	}
}

func TestAutoBindingNormalizedCurrentVersion(t *testing.T) {
	s := testutil.Attempt(t, "sqlite")
	ctx := context.Background()
	r := quota.Bindings{Store: s}
	observation(t, s, []string{"gemini-4-neon"}, quota.Snapshot{Group: "Default"})
	if _, e := r.Sync(ctx, "credential", false); e != nil {
		t.Fatal(e)
	}
	observation(t, s, []string{"gemini-4-neon-low", "gemini-4-neon"}, quota.Snapshot{Group: "Global"})
	result, e := r.Sync(ctx, "credential", false)
	if e != nil || result.Bound != 1 || result.Skipped != 1 {
		t.Fatal(result, e)
	}
	result, e = r.Sync(ctx, "credential", false)
	if e != nil || result.Skipped != 2 {
		t.Fatal(result, e)
	}
	b, e := r.ResolveBinding(ctx, "credential", "gemini-4-neon-high")
	if e != nil || b.Group != "Global" {
		t.Fatal(b, e)
	}
	if _, e = r.Manual(ctx, "root", "credential", "gemini-4-neon", "", false); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ResolveBinding(ctx, "credential", "gemini-4-neon-low"); !errors.Is(e, quota.ErrUnproven) {
		t.Fatal("exact auto bypassed manual family tombstone", e)
	}
}

func TestExplicitVariantAttribution(t *testing.T) {
	s := testutil.Attempt(t, "sqlite")
	ctx := context.Background()
	r := quota.Bindings{Store: s}
	observation(t, s, []string{"google/gemini-4-neon", "google/gemini-4-neon-low", "google/gemini-4-neon-high"}, quota.Snapshot{Group: "One", Models: []string{"google/gemini-4-neon"}}, quota.Snapshot{Group: "Two", Models: []string{"google/gemini-4-neon-low"}})
	result, e := r.Sync(ctx, "credential", false)
	if e != nil || result.Bound != 2 || result.Pending != 1 {
		t.Fatal(result, e)
	}
	for native, group := range map[string]string{"google/gemini-4-neon": "One", "google/gemini-4-neon-low": "Two"} {
		b, e := r.ResolveBinding(ctx, "credential", native)
		if e != nil || b.Group != group {
			t.Fatal(b, e)
		}
	}
	if _, e := r.ResolveBinding(ctx, "credential", "google/gemini-4-neon-high"); !errors.Is(e, quota.ErrUnproven) {
		t.Fatal(e)
	}
	result, e = r.Sync(ctx, "credential", false)
	if e != nil || result.Skipped != 3 {
		t.Fatal("explicit decisions not idempotent", result, e)
	}
}
func TestPatternsExcludedFromQuota(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			s := testutil.Attempt(t, d)
			observation(t, s, []string{"gemini-*", "x@y"}, quota.Snapshot{Group: "Default"})
			r := quota.Bindings{Store: s}
			ctx := context.Background()
			view, err := r.View(ctx, "credential")
			if err != nil || len(view.Unbound) != 1 || view.Unbound[0] != "x@y" {
				t.Fatal(view, err)
			}
			got, err := r.Sync(ctx, "credential", false)
			if err != nil || got.Bound != 1 || len(got.Items) != 1 || got.Items[0].Native != "x@y" {
				t.Fatal(got, err)
			}
			all, err := r.List(ctx, "credential")
			if err != nil || len(all) != 1 || all[0].Native != "x@y" {
				t.Fatal(all, err)
			}
		})
	}
}

func TestTwoGroupAGYAutoBinding(t *testing.T) {
	s := testutil.Attempt(t, "sqlite")
	ctx := context.Background()
	observation(t, s,
		[]string{"gemini-3-pro", "google/gemini-2.5-flash", "claude-opus-4-6", "anthropic/claude-sonnet-4-6", "gpt-5", "openai/o3-mini"},
		quota.Snapshot{Group: "Gemini Models", Limit: "gemini-weekly", Window: "weekly"},
		quota.Snapshot{Group: "Gemini Models", Limit: "gemini-5h", Window: "5h"},
		quota.Snapshot{Group: "Claude and GPT models", Limit: "cg-weekly", Window: "weekly"},
		quota.Snapshot{Group: "Claude and GPT models", Limit: "cg-5h", Window: "5h"},
	)
	r := quota.Bindings{Store: s}
	got, err := r.Sync(ctx, "credential", false)
	if err != nil || got.Bound != 6 || got.Pending != 0 {
		t.Fatalf("expected 6 auto-bound models, got %+v err=%v", got, err)
	}
	want := map[string]string{
		"gemini-3-pro":                "Gemini Models",
		"google/gemini-2.5-flash":     "Gemini Models",
		"claude-opus-4-6":             "Claude and GPT models",
		"anthropic/claude-sonnet-4-6": "Claude and GPT models",
		"gpt-5":                       "Claude and GPT models",
		"openai/o3-mini":              "Claude and GPT models",
	}
	for native, wantGroup := range want {
		b, err := r.ResolveBinding(ctx, "credential", native)
		if err != nil || !b.Active || b.Group != wantGroup {
			t.Fatalf("ResolveBinding(%q) = (%+v, %v), want active group %q", native, b, err, wantGroup)
		}
	}
}

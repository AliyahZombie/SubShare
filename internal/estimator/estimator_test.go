package estimator

import (
	"context"
	"encoding/json"
	"github.com/AliyahZombie/SubShare/internal/billing"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"testing"
	"time"
)

func TestValuePerWindow(t *testing.T) {
	a := quota.Observation{ID: "a", Credential: "cred", Version: 1, SourceAt: 1800000000000, Status: "success"}
	b := a
	b.ID = "b"
	b.SourceAt = a.SourceAt + 600000
	x := quota.Snapshot{Group: "Gemini", Limit: "five", Window: "5h", WindowID: "2030-01-01T05:00:00Z", Unit: "fraction", Remaining: "1", Total: "1", Quantum: "1/1000000"}
	y := x
	y.Remaining = "1/2"
	usage := metering.Usage{Prompt: metering.Ptr(1000000), Input: metering.Ptr(900000), Cache: metering.Ptr(100000), Candidates: metering.Ptr(500000), Thoughts: metering.Ptr(0), Total: metering.Ptr(1500000), Final: true}
	p := pricing.Snapshot{CatalogHash: "sha", Mapping: pricing.Mapping{Native: "m", Version: 2, Canonical: "google/m", Evidence: "fixture", CacheInInput: false, ThoughtsInOutput: true}, Model: pricing.Model{Canonical: "google/m", Context: 2e6, Output: 2e6, Prices: pricing.Prices{"input": "2", "cache_read": "0.5", "output": "4"}}}
	usd, e := USD(p, usage)
	if e != nil || usd.RatString() != "77/20" {
		t.Fatal(usd, e)
	}
	src := []Source{{Attempt: "q", Group: "Gemini", Price: billing.Snapshot{Price: p}, Usage: usage, USD: usd.RatString()}}
	s := Compute(a, b, x, y, src)
	if s.Reason != "" || s.Delta != "1/2" || s.Value == nil || *s.Value != "77/10" || *s.PerUnit != "77/10" {
		t.Fatal(s)
	}
	if Average([]Sample{s}).N != 1 || *Average([]Sample{s}).Mean != "77/10" {
		t.Fatal(Average([]Sample{s}))
	}
	avg := Average([]Sample{s, s})
	if avg.N != 2 || *avg.Variance != "0" {
		t.Fatal(avg)
	}
	estimated := usage
	estimated.Final = false
	if _, e = USD(p, estimated); e == nil {
		t.Fatal("partial accepted")
	}
	partial := src[0]
	partial.Reason = "partial_usage"
	if Average([]Sample{Compute(a, b, x, y, []Source{partial})}).N != 0 {
		t.Fatal("partial entered average")
	}
	wrong := y
	wrong.Group = "other"
	if s = Compute(a, b, x, wrong, src); s.Reason != "group_or_limit_changed" {
		t.Fatal(s)
	}
	reset := y
	reset.WindowID = "new"
	if s = Compute(a, b, x, reset, src); s.Reason != "window_reset" {
		t.Fatal(s)
	}
	zero := y
	zero.Remaining = x.Remaining
	if s = Compute(a, b, x, zero, src); s.Reason != "nonpositive_delta_or_replenishment" {
		t.Fatal(s)
	}
	// Fresh 100% start (unknown -> known reset_time) is ALLOWED.
	unknownFull := x
	unknownFull.WindowID = "unknown"
	unknownFull.Remaining = "1"
	if s = Compute(a, b, unknownFull, y, src); s.Reason != "" || s.Value == nil || *s.Value != "77/10" {
		t.Fatalf("fresh 100%% start should succeed, got %+v", s)
	}
	// Partial unknown start (< Total) and unknown end remain rejected.
	unknownPartial := x
	unknownPartial.WindowID = "unknown"
	unknownPartial.Remaining = "3/4"
	if s = Compute(a, b, unknownPartial, y, src); s.Reason != "window_generation_unknown" {
		t.Fatal(s)
	}
	unknownEnd := y
	unknownEnd.WindowID = "unknown"
	if s = Compute(a, b, x, unknownEnd, src); s.Reason != "window_generation_unknown" {
		t.Fatal(s)
	}
	// OAuth token refresh (credential version bump) does NOT reject the interval.
	bRefreshed := b
	bRefreshed.Version = 2
	if s = Compute(a, bRefreshed, x, y, src); s.Reason != "" || s.Value == nil || *s.Value != "77/10" {
		t.Fatalf("OAuth version refresh should not reject interval, got %+v", s)
	}
	// toolUsePromptTokenCount > 0 (prompt + candidates + thoughts < total) is accepted.
	toolUsage := usage
	toolUsage.Total = metering.Ptr(1600000)
	if gotUSD, err := USD(p, toolUsage); err != nil || gotUSD.RatString() != "77/20" {
		t.Fatalf("toolUsePromptTokenCount > 0 should be accepted: got %v err=%v", gotUSD, err)
	}
	// Exceeding totalTokenCount is still rejected.
	badUsage := usage
	badUsage.Total = metering.Ptr(1400000)
	if _, err := USD(p, badUsage); err == nil {
		t.Fatal("prompt+output > total must fail")
	}
	failed := a
	failed.Status = "failed"
	if s = Compute(failed, b, x, y, src); s.Reason != "observation_failed" {
		t.Fatal(s)
	}
	data, _ := json.Marshal(s)
	_ = data
	if Average(nil).Mean != nil || Average(nil).N != 0 {
		t.Fatal("fake zero average")
	}
	t.Log("exact USD_base, full observed final only, per-unit and conditional full-window value, average/variance, and exclusion reasons passed")
}

func persist(t *testing.T, d string) {
	t.Helper()
	db := testutil.Attempt(t, d)
	ctx := context.Background()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	a := quota.Observation{ID: "one", Credential: "credential", Version: 1, Slot: "one", ObservedAt: now, SourceAt: now, Status: "success", Snapshots: []quota.Snapshot{{Group: "Gemini", Limit: "five", Window: "5h", WindowID: "reset", Unit: "fraction", Remaining: "1", Total: "1", Quantum: "1/10000000"}}}
	b := a
	b.Snapshots = append([]quota.Snapshot(nil), a.Snapshots...)
	b.ID = "two"
	b.Slot = "two"
	b.SourceAt += 600000
	b.ObservedAt += 600000
	b.Snapshots[0].Remaining = "1/2"
	for _, o := range []quota.Observation{a, b} {
		_, e := db.DB.Exec(db.SQL("INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,?,?,?,?,?,'success','','fixture','{}',?)"), o.ID, o.Credential, o.Version, o.Slot, o.ObservedAt, o.SourceAt, string(rawSnapshots(o.Snapshots)))
		if e != nil {
			t.Fatal(e)
		}
	}
	if e := db.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO quota_model_groups(credential_id,native,quota_group,evidence,version) VALUES('credential','native','Gemini','explicit-test-evidence',1)")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	repo := Repository{Store: db}
	if e := repo.Refresh(ctx, "credential"); e != nil {
		t.Fatal(e)
	}
	list, e := repo.List(ctx, "credential", Filter{LimitRows: 10})
	if e != nil || len(list) != 1 || list[0].Reason != "no_gateway_usage" || list[0].Value != nil {
		t.Fatal(list, e)
	}
	summary, e := repo.Summary(ctx, "credential", Filter{LimitRows: 1})
	if e != nil || summary.N != 0 || summary.Mean != nil {
		t.Fatal(summary, e)
	}
	t.Log("immutable estimator samples persist excluded reasons; all-history summary remains null/N0")
}
func rawSnapshots(v []quota.Snapshot) string     { b, _ := json.Marshal(v); return string(b) }
func TestSamplePersistence(t *testing.T)         { persist(t, "sqlite") }
func TestPostgresSamplePersistence(t *testing.T) { persist(t, "postgres") }

func TestAutoBindingVariantEstimatorAndTombstone(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			s := testutil.Attempt(t, d)
			ctx := context.Background()
			now := time.Now().Unix()
			for _, q := range []string{`UPDATE upstream_credentials SET models='["gemini-4-neon"]' WHERE id='credential'`} {
				if _, e := s.DB.Exec(q); e != nil {
					t.Fatal(e)
				}
			}
			testutil.AddAttempt(t, s, "variant-request")
			if _, e := s.DB.Exec("UPDATE request_attempts SET model='gemini-4-neon-low' WHERE id='variant-request'"); e != nil {
				t.Fatal(e)
			}
			p := pricing.Snapshot{CatalogHash: "fixture", Mapping: pricing.Mapping{Native: "gemini-4-neon-low", Canonical: "google/gemini-4-neon", Version: 1, MaxOutput: 100, ThoughtsInOutput: true}, Model: pricing.Model{Canonical: "google/gemini-4-neon", Context: 10000, Output: 100, Prices: pricing.Prices{"input": "1", "output": "2", "cache_read": "0.1"}}}
			bill := billing.New(s)
			if _, e := bill.Reserve(ctx, "variant-request", 1, p, metering.Input{Tokens: 100, Upper: 100, MaxOutput: 100, Version: "fixture"}); e != nil {
				t.Fatal(e)
			}
			usage := metering.Usage{Prompt: metering.Ptr(100), Input: metering.Ptr(100), Cache: metering.Ptr(0), Candidates: metering.Ptr(50), Thoughts: metering.Ptr(0), Total: metering.Ptr(150), Final: true}
			if _, e := bill.Settle(ctx, "variant-request", billing.SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: usage}}); e != nil {
				t.Fatal(e)
			}
			if _, e := s.DB.Exec(s.SQL("UPDATE request_attempts SET created_at=?,finished_at=? WHERE id='variant-request'"), now-1, now); e != nil {
				t.Fatal(e)
			}
			for i, remaining := range []string{"1", "1/2"} {
				snaps := []quota.Snapshot{{Group: "Gemini Models", Limit: "five", Window: "5h", WindowID: "future", Remaining: remaining, Total: "1", Unit: "fraction", Quantum: "1/10000000"}}
				id := store.ID()
				at := (now - 10 + int64(i)*20) * 1000
				if _, e := s.DB.Exec(s.SQL(`INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,'credential',1,?,?,?,'success','','fixture','{}',?)`), id, id, at, at, rawSnapshots(snaps)); e != nil {
					t.Fatal(e)
				}
			}
			result, e := (quota.Bindings{Store: s}).Sync(ctx, "credential", false)
			if e != nil || result.Bound != 1 {
				t.Fatal(result, e)
			}
			repo := Repository{Store: s}
			// Start with an empty interval. A new source must invalidate the pending evaluation.
			if _, e = s.DB.Exec(s.SQL("UPDATE request_attempts SET created_at=?,finished_at=? WHERE id='variant-request'"), now-30, now-20); e != nil {
				t.Fatal(e)
			}
			raceRefresh := func(change func()) {
				t.Helper()
				ready, release := make(chan struct{}), make(chan struct{})
				done := make(chan error, 1)
				go func() { done <- repo.refresh(ctx, "credential", func() { close(ready); <-release }) }()
				select {
				case <-ready:
				case err := <-done:
					t.Fatal("refresh stopped early", err)
				}
				func() {
					defer close(release)
					change()
					if err := repo.Refresh(ctx, "credential"); err != nil {
						t.Fatal(err)
					}
				}()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			raceRefresh(func() {
				if _, e = s.DB.Exec(s.SQL("UPDATE request_attempts SET created_at=?,finished_at=? WHERE id='variant-request'"), now-1, now); e != nil {
					t.Fatal(e)
				}
			})
			if e = repo.Refresh(ctx, "credential"); e != nil {
				t.Fatal(e)
			}
			list, e := repo.List(ctx, "credential", Filter{})
			if e != nil || len(list) != 1 || list[0].Reason != "" || list[0].Value == nil || list[0].Sources[0].Group != "Gemini Models" {
				t.Fatal(list, e)
			}
			summary, e := repo.Summary(ctx, "credential", Filter{})
			if e != nil || summary.N != 1 {
				t.Fatal(summary, e)
			}
			// Leave an unpublished active version for the old refresh.
			bind := func(active bool) {
				group := ""
				if active {
					group = "Gemini Models"
				}
				if _, err := (quota.Bindings{Store: s}).Manual(ctx, "root", "credential", "gemini-4-neon", group, active); err != nil {
					t.Fatal(err)
				}
			}
			bind(true)
			raceRefresh(func() { bind(false) })
			if e = repo.Refresh(ctx, "credential"); e != nil {
				t.Fatal(e)
			}
			summary, e = repo.Summary(ctx, "credential", Filter{})
			if e != nil || summary.N != 0 {
				t.Fatal("superseded estimate counted", summary, e)
			}
			list, e = repo.List(ctx, "credential", Filter{})
			if e != nil || len(list) != 1 || list[0].Reason != "quota_group_unproven" {
				t.Fatal(list, e)
			}
			var total int
			if e = s.QueryRow(ctx, "SELECT count(*) FROM estimator_samples").Scan(&total); e != nil || total != 2 {
				t.Fatal("audit evaluations lost", total, e)
			}
			bind(false)
			raceRefresh(func() { bind(true) })
			summary, e = repo.Summary(ctx, "credential", Filter{})
			if e != nil || summary.N != 1 {
				t.Fatal(summary, e)
			}
			if e = s.QueryRow(ctx, "SELECT count(*) FROM estimator_samples").Scan(&total); e != nil || total != 3 {
				t.Fatal("stale binding published", total, e)
			}
			// A late final revision belongs to the original interval.
			testutil.AddAttempt(t, s, "late")
			if _, e = s.DB.Exec("UPDATE request_attempts SET model='gemini-4-neon-low' WHERE id='late'"); e != nil {
				t.Fatal(e)
			}
			if _, e = bill.Reserve(ctx, "late", 1, p, metering.Input{Tokens: 100, Upper: 100, MaxOutput: 100, Version: "fixture"}); e != nil {
				t.Fatal(e)
			}
			calls := 0
			bill.AfterSettlement = func(ctx context.Context, id string) {
				calls++
				if err := repo.Refresh(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			raceRefresh(func() {
				for range 2 {
					if _, err := bill.Settle(ctx, "late", billing.SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: usage}}); err != nil {
						t.Fatal(err)
					}
				}
				if calls < 1 {
					t.Fatal("refreshes", calls)
				}
			})
			if _, e = s.DB.Exec(s.SQL("UPDATE request_attempts SET created_at=?,finished_at=? WHERE id='late'"), now-1, now); e != nil {
				t.Fatal(e)
			}
			if e = repo.Refresh(ctx, "credential"); e != nil {
				t.Fatal(e)
			}
			list, e = repo.List(ctx, "credential", Filter{})
			if e != nil || len(list) != 1 || len(list[0].Sources) != 2 {
				t.Fatal(list, e)
			}
		})
	}
}

func TestSeparateBucketsAndPooledRatioEstimator(t *testing.T) {
	db := testutil.Attempt(t, "sqlite")
	ctx := context.Background()
	repo := Repository{Store: db}

	// Insert weekly ($120 true value) and 5h ($24 true value) samples side-by-side.
	// Weekly has two noisy small/large-Δu intervals with accounting lag:
	//   interval 1: Δu=0.01, USD=$0.50  (per-interval value = $50)
	//   interval 2: Δu=0.19, USD=$23.50 (per-interval value = $2350/19 ≈ $123.68)
	//   Unweighted arithmetic mean ≈ $86.84 (inaccurate),
	//   Pooled Ratio Estimator = ($0.50 + $23.50) / (0.01 + 0.19) = $24 / 0.20 = $120 (exact!).
	// 5h has two intervals:
	//   interval 1: Δu=0.10, USD=$2.00  (per-interval value = $20)
	//   interval 2: Δu=0.40, USD=$10.00 (per-interval value = $25)
	//   Pooled Ratio Estimator = ($2 + $10) / (0.10 + 0.40) = $12 / 0.50 = $24 (exact!).
	// Also omit window_kind on legacy rows to verify on-read backfill from limit_id.
	rows := []struct {
		pairKey, group, limit, winID string
		at                           int64
		sampleJSON                   string
	}{
		{"w-1", "Gemini Models", "gemini-weekly", "2030-01-07T00:00:00Z", 1000,
			`{"credential_id":"credential","quota_group":"Gemini Models","limit_id":"gemini-weekly","window_id":"2030-01-07T00:00:00Z","From":"o1","To":"o2","from_at_ms":500,"observed_at_ms":1000,"delta_u":"1/100","usd_base":"1/2","window_value_usd":"50","unit_value_usd":"50","exclusion_reason":"","model_mix":"gemini-3-pro@1","price_version":"v1","sources":[]}`},
		{"w-2", "Gemini Models", "gemini-weekly", "2030-01-07T00:00:00Z", 2000,
			`{"credential_id":"credential","quota_group":"Gemini Models","limit_id":"gemini-weekly","window_id":"2030-01-07T00:00:00Z","From":"o2","To":"o3","from_at_ms":1000,"observed_at_ms":2000,"delta_u":"19/100","usd_base":"47/2","window_value_usd":"2350/19","unit_value_usd":"2350/19","exclusion_reason":"","model_mix":"gemini-3-pro@1","price_version":"v1","sources":[]}`},
		{"h-1", "Gemini Models", "gemini-5h", "2030-01-01T05:00:00Z", 1000,
			`{"credential_id":"credential","quota_group":"Gemini Models","limit_id":"gemini-5h","window_id":"2030-01-01T05:00:00Z","From":"o1","To":"o2","from_at_ms":500,"observed_at_ms":1000,"delta_u":"1/10","usd_base":"2","window_value_usd":"20","unit_value_usd":"20","exclusion_reason":"","model_mix":"gemini-3-pro@1","price_version":"v1","sources":[]}`},
		{"h-2", "Gemini Models", "gemini-5h", "2030-01-01T05:00:00Z", 2000,
			`{"credential_id":"credential","quota_group":"Gemini Models","limit_id":"gemini-5h","window_id":"2030-01-01T05:00:00Z","From":"o2","To":"o3","from_at_ms":1000,"observed_at_ms":2000,"delta_u":"2/5","usd_base":"10","window_value_usd":"25","unit_value_usd":"25","exclusion_reason":"","model_mix":"gemini-3-pro@1","price_version":"v1","sources":[]}`},
		{"h-excl", "Gemini Models", "gemini-5h", "2030-01-01T05:00:00Z", 3000,
			`{"credential_id":"credential","quota_group":"Gemini Models","limit_id":"gemini-5h","window_id":"2030-01-01T05:00:00Z","From":"o3","To":"o4","from_at_ms":2000,"observed_at_ms":3000,"delta_u":"0","usd_base":"0","window_value_usd":null,"unit_value_usd":null,"exclusion_reason":"nonpositive_delta_or_replenishment","model_mix":"","price_version":"","sources":[]}`},
	}
	for _, r := range rows {
		if _, err := db.DB.Exec(db.SQL(`INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES(?,'credential',?,?,?,?,?)`),
			r.pairKey, r.group, r.limit, r.winID, r.at, r.sampleJSON); err != nil {
			t.Fatal(err)
		}
	}

	report, err := repo.UIReport(ctx, "credential", 0, 20, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Buckets) != 2 {
		t.Fatalf("expected 2 separate buckets (weekly & 5h), got %+v", report.Buckets)
	}
	// Deterministic order: weekly before 5h.
	wk, h5 := report.Buckets[0], report.Buckets[1]
	if wk.WindowKind != "weekly" || wk.Limit != "gemini-weekly" || wk.N != 2 || wk.PooledValueUSD != "120" || wk.TotalUSD != "24" || wk.TotalDeltaU != "1/5" || wk.LatestFromAt != 1000 || wk.LatestToAt != 2000 {
		t.Fatalf("unexpected weekly bucket: %+v", wk)
	}
	if h5.WindowKind != "5h" || h5.Limit != "gemini-5h" || h5.N != 2 || h5.ExcludedCount != 1 || h5.PooledValueUSD != "24" || h5.TotalUSD != "12" || h5.TotalDeltaU != "1/2" || h5.MeanUSD != "45/2" || h5.MedianUSD != "45/2" {
		t.Fatalf("unexpected 5h bucket: %+v", h5)
	}
	// Unfiltered Summary must NOT mix weekly ($120) and 5h ($24) into a single $72 mean!
	if report.Summary.N != 4 || report.Summary.Mean != nil || report.Summary.PooledValueUSD != nil {
		t.Fatalf("unfiltered multi-bucket summary must keep scalar Mean/PooledValueUSD nil, got %+v", report.Summary)
	}

	// Filtering to window_kind=weekly isolates the weekly bucket and populates scalar PooledValueUSD.
	wkReport, err := repo.UIReportFiltered(ctx, "credential", Filter{WindowKind: "weekly", LimitRows: 20}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(wkReport.Buckets) != 1 || wkReport.Summary.N != 2 || wkReport.Summary.PooledValueUSD == nil || *wkReport.Summary.PooledValueUSD != "120" {
		t.Fatalf("unexpected weekly filtered report: %+v", wkReport)
	}

	// Filtering to window_kind=5h isolates the 5h bucket.
	h5Sum, err := repo.Summary(ctx, "credential", Filter{WindowKind: "5h"})
	if err != nil {
		t.Fatal(err)
	}
	if h5Sum.N != 2 || h5Sum.PooledValueUSD == nil || *h5Sum.PooledValueUSD != "24" || len(h5Sum.Buckets) != 1 {
		t.Fatalf("unexpected 5h filtered summary: %+v", h5Sum)
	}
}

func TestRelaxedFilteringSpanMergingAndCrossGroupIsolation(t *testing.T) {
	s := testutil.Attempt(t, "sqlite")
	ctx := context.Background()
	baseSec := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	if _, err := s.DB.Exec(`UPDATE upstream_credentials SET models='["gemini-4-neon","claude-opus-4-6","alias-gemini"]' WHERE id='credential'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE wallets SET balance_nanos=100000000000000`); err != nil {
		t.Fatal(err)
	}
	// Bind ONLY gemini-4-neon to Gemini Models (leave claude-opus-4-6 unbound to verify cross-group isolation!).
	if _, err := s.DB.Exec(`INSERT INTO quota_model_groups(credential_id,native,normalized_native,quota_group,evidence,version,source,confidence,active,evidence_json,created_at) VALUES('credential','gemini-4-neon','google/gemini-4-neon','Gemini Models','',1,'auto','confirmed',1,'{}',1)`); err != nil {
		t.Fatal(err)
	}

	bill := billing.New(s)
	pGem := pricing.Snapshot{
		CatalogHash: "cat-1",
		Mapping:     pricing.Mapping{Native: "gemini-4-neon", Canonical: "google/gemini-4-neon", Version: 1, MaxOutput: 1000, ThoughtsInOutput: true},
		Model:       pricing.Model{Canonical: "google/gemini-4-neon", Context: 100000, Output: 1000, Prices: pricing.Prices{"input": "1000", "output": "2000", "cache_read": "100"}},
	}
	pAlias := pricing.Snapshot{
		CatalogHash: "cat-1",
		Mapping:     pricing.Mapping{Native: "alias-gemini", Canonical: "google/gemini-4-neon", Version: 1, MaxOutput: 1000, ThoughtsInOutput: true},
		Model:       pricing.Model{Canonical: "google/gemini-4-neon", Context: 100000, Output: 1000, Prices: pricing.Prices{"input": "1000", "output": "2000", "cache_read": "100"}},
	}
	pClaude := pricing.Snapshot{
		CatalogHash: "cat-1",
		Mapping:     pricing.Mapping{Native: "claude-opus-4-6", Canonical: "anthropic/claude-opus-4-6", Version: 1, MaxOutput: 1000, ThoughtsInOutput: true},
		Model:       pricing.Model{Canonical: "anthropic/claude-opus-4-6", Context: 100000, Output: 1000, Prices: pricing.Prices{"input": "1000", "output": "2000", "cache_read": "100"}},
	}

	addSettled := func(id, model string, p pricing.Snapshot, startSec, endSec int64, settle billing.SettleInput, errCode string) {
		t.Helper()
		testutil.AddAttempt(t, s, id)
		if _, err := s.DB.Exec(s.SQL("UPDATE request_attempts SET model=? WHERE id=?"), model, id); err != nil {
			t.Fatal(err)
		}
		if _, err := bill.Reserve(ctx, id, 1, p, metering.Input{Tokens: 100, Upper: 100, MaxOutput: 100, Version: "fixture"}); err != nil {
			t.Fatal(err)
		}
		if _, err := bill.Settle(ctx, id, settle); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(s.SQL("UPDATE request_attempts SET created_at=?,finished_at=?,error_code=? WHERE id=?"), startSec, endSec, errCode, id); err != nil {
			t.Fatal(err)
		}
	}

	// Token pricing: input=1000/1M, output=2000/1M.
	// 5000 input + 500 output = $5 + $1 = $6.00 (with toolUsePromptTokenCount -> Total=6000 > 5500).
	uFull := metering.Usage{Prompt: metering.Ptr(5000), Input: metering.Ptr(5000), Cache: metering.Ptr(0), Candidates: metering.Ptr(500), Thoughts: metering.Ptr(0), Total: metering.Ptr(6000), Final: true}
	// Partial cancelled observed stream: 5000 input + 500 output = $6.00, Final=false.
	uPartial := metering.Usage{Prompt: metering.Ptr(5000), Input: metering.Ptr(5000), Cache: metering.Ptr(0), Candidates: metering.Ptr(500), Thoughts: metering.Ptr(0), Total: metering.Ptr(5500), Final: false}

	// Observations timeline for Gemini Models / gemini-5h:
	//   obs0 (t=0.450s, v1, unknown, rem=1.0)      -- fresh 100% start with mid-second ms!
	//   obs1 (t=10.0s,  v1, FAILED)                -- intermediate failed observation (must be bridged)
	//   obs2 (t=20.0s,  v2, 2030-01-01T05:00:00Z, rem=1.0) -- OAuth version bumped to v2, Δu==0 accounting lag after req1
	//   obs3 (t=30.0s,  v2, 2030-01-01T05:00:00Z, rem=0.75) -- mid-flight reqMid straddles t=30s (28s..33s)
	//   obs4 (t=40.0s,  v2, 2030-01-01T05:00:00Z, rem=0.50) -- clean end! Total Δu = 0.50 across merged span obs0->obs4.
	insertObs := func(id string, ver int64, sourceAtMs int64, status string, snaps []quota.Snapshot) {
		t.Helper()
		if _, err := s.DB.Exec(s.SQL(`INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,'credential',?,?,?,?,?,?,'fixture','{}',?)`),
			id, ver, id, sourceAtMs, sourceAtMs, status, "", rawSnapshots(snaps)); err != nil {
			t.Fatal(err)
		}
	}
	resetStr := "2030-01-01T05:00:00Z"
	snap := func(winID, rem string) []quota.Snapshot {
		return []quota.Snapshot{{Group: "Gemini Models", Limit: "gemini-5h", Window: "5h", WindowID: winID, ResetAt: resetStr, Unit: "fraction", Remaining: rem, Total: "1", Quantum: "1/10000000"}}
	}
	obs0Snap := []quota.Snapshot{{Group: "Gemini Models", Limit: "gemini-5h", Window: "5h", WindowID: "unknown", Unit: "fraction", Remaining: "1", Total: "1", Quantum: "1/10000000"}}

	insertObs("obs0", 1, baseSec*1000+450, "success", obs0Snap)
	insertObs("obs1", 1, (baseSec+10)*1000, "failed", []quota.Snapshot{})
	insertObs("obs2", 2, (baseSec+20)*1000, "success", snap(resetStr, "1"))
	insertObs("obs3", 2, (baseSec+30)*1000, "success", snap(resetStr, "3/4"))
	insertObs("obs4", 2, (baseSec+40)*1000, "success", snap(resetStr, "1/2"))

	// req1: started in same second as obs0 (1s truncation: created_at=baseSec < baseSec+0.450s), finished at baseSec+5 -> $6
	addSettled("req-1-trunc", "gemini-4-neon", pGem, baseSec, baseSec+5, billing.SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: uFull}}, "")
	// req2: unbilled 429 rate-limit error (source == "none") -> $0, MUST NOT fail interval!
	addSettled("req-2-429", "gemini-4-neon", pGem, baseSec+6, baseSec+7, billing.SettleInput{Reason: "failed", Dispatched: true, ErrorCode: "upstream_rate_limited", Bytes: 0}, "upstream_rate_limited")
	// req3: cancelled stream with observed partial tokens -> $6, MUST be included!
	addSettled("req-3-partial", "gemini-4-neon", pGem, baseSec+12, baseSec+15, billing.SettleInput{Reason: "cancelled", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: uPartial}}, "client_cancelled")
	// req4: mid-flight across obs3 (28s..33s) using aliased native model whose Canonical matches bound gemini-4-neon -> $6!
	addSettled("req-4-midflight-alias", "alias-gemini", pAlias, baseSec+28, baseSec+33, billing.SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: uFull}}, "")
	// req5: unbound claude-opus-4-6 request in the same span -> MUST NOT poison Gemini Models interval!
	addSettled("req-5-other-family", "claude-opus-4-6", pClaude, baseSec+22, baseSec+24, billing.SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: uFull}}, "")

	repo := Repository{Store: s}
	if err := repo.Refresh(ctx, "credential"); err != nil {
		t.Fatal(err)
	}
	list, err := repo.List(ctx, "credential", Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 merged clean span (obs0->obs4), got %d: %+v", len(list), list)
	}
	got := list[0]
	// Total USD from req1 ($6) + req3 ($6) + req4 ($6) = $18; Δu = 1/2 -> full-window value = $36!
	if got.Reason != "" || got.From != "obs0" || got.To != "obs4" || got.WindowKind != "5h" || got.USD != "18" || got.Delta != "1/2" || got.Value == nil || *got.Value != "36" {
		t.Fatalf("unexpected merged sample: %+v", got)
	}
}

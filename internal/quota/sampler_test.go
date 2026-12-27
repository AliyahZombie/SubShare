package quota_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const raw = `{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.9,"reset_time":"2030-01-07T00:00:00Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":1}]}]}`

type reader func(context.Context, string, bool) (upstream.NativeSnapshot, error)

func (f reader) Read(c context.Context, id string, b bool) (upstream.NativeSnapshot, error) {
	return f(c, id, b)
}
func TestNormalize(t *testing.T) {
	s, shape, e := quota.Normalize([]byte(raw))
	if e != nil || len(s) != 2 || s[0].Remaining != "9/10" || s[1].WindowID != "unknown" || shape.Numbers != 2 {
		t.Fatal(s, shape, e)
	}
	for _, v := range []string{strings.Replace(raw, "0.9", "1.1", 1), strings.Replace(raw, "0.9", "-1", 1), `{"groups":[]}`, strings.Replace(raw, "Gemini Models", "real@example.invalid", 1), strings.Replace(raw, "2030-01-07T00:00:00Z", "bad", 1)} {
		if _, _, e := quota.Normalize([]byte(v)); e == nil {
			t.Fatal("accepted invalid quota")
		}
	}
	count := `{"groups":[{"name":"Count","buckets":[{"id":"units","remaining_amount":12,"total_amount":100,"reset_time":"2030-01-01T05:00:00+05:00"}]}]}`
	s, _, e = quota.Normalize([]byte(count))
	if e != nil || s[0].Unit != "count" || s[0].ResetAt != "2030-01-01T00:00:00Z" || s[0].Total != "100" {
		t.Fatal(s, e)
	}
	s, _, e = quota.Normalize([]byte(strings.Replace(count, `,"total_amount":100`, "", 1)))
	if e != nil || s[0].Total != "" {
		t.Fatal(s, e)
	}
	_, shape, e = quota.Normalize([]byte(`{"unknown_secret":"private-token"}`))
	b, _ := json.Marshal(shape)
	if e == nil || strings.Contains(string(b), "private") {
		t.Fatal(shape, e)
	}
}

func TestInferWindowKindAndNormalizeAt(t *testing.T) {
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	baseMs := base.UnixMilli()
	cases := []struct {
		name     string
		explicit string
		limitID  string
		label    string
		sourceAt int64
		resetAt  int64
		want     string
	}{
		{"explicit_5h_case", "5H", "bucket-x", "", baseMs, base.Add(48 * time.Hour).UnixMilli(), "5h"},
		{"explicit_weekly_case", "WEEKLY", "bucket-x", "", baseMs, base.Add(2 * time.Hour).UnixMilli(), "weekly"},
		{"keyword_limit_weekly", "", "gemini-weekly", "", baseMs, 0, "weekly"},
		{"keyword_limit_7d", "", "quota-7d", "", baseMs, 0, "weekly"},
		{"keyword_name_week", "", "b1", "Weekly Limit", baseMs, 0, "weekly"},
		{"keyword_limit_5h", "", "gemini-5h", "", baseMs, 0, "5h"},
		{"keyword_limit_five_hour", "", "quota-five_hour", "", baseMs, 0, "5h"},
		{"keyword_name_five_hours", "", "b2", "Five hours", baseMs, 0, "5h"},
		{"duration_gt_6h_weekly", "", "opaque-id", "Quota", baseMs, base.Add(7 * time.Hour).UnixMilli(), "weekly"},
		{"duration_le_6h_unknown", "", "opaque-id", "Quota", baseMs, base.Add(3 * time.Hour).UnixMilli(), "unknown"},
		{"duration_exact_6h_unknown", "", "opaque-id", "Quota", baseMs, base.Add(6 * time.Hour).UnixMilli(), "unknown"},
		{"zero_source_at_unknown", "", "opaque-id", "Quota", 0, base.Add(48 * time.Hour).UnixMilli(), "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := quota.InferWindowKind(tc.explicit, tc.limitID, tc.label, tc.sourceAt, tc.resetAt); got != tc.want {
				t.Fatalf("InferWindowKind(%q,%q,%q,%d,%d) = %q, want %q", tc.explicit, tc.limitID, tc.label, tc.sourceAt, tc.resetAt, got, tc.want)
			}
		})
	}
	payload := `{"groups":[{"name":"Gemini Models","buckets":[
		{"id":"b-week","name":"Weekly","remaining_fraction":0.8,"reset_time":"2030-01-06T00:00:00Z"},
		{"id":"b-5h","name":"Five hours","remaining_fraction":0.9,"reset_time":"2030-01-01T04:00:00Z"},
		{"id":"b-dur","name":"Generic","remaining_fraction":0.7,"reset_time":"2030-01-03T00:00:00Z"},
		{"id":"b-short","name":"Generic","remaining_fraction":0.7,"reset_time":"2030-01-01T02:00:00Z"}
	]}]}`
	snaps, _, err := quota.NormalizeAt([]byte(payload), baseMs)
	if err != nil || len(snaps) != 4 {
		t.Fatalf("NormalizeAt failed: snaps=%+v err=%v", snaps, err)
	}
	want := []string{"weekly", "5h", "weekly", "unknown"}
	for i, w := range want {
		if snaps[i].Window != w {
			t.Fatalf("snap[%d] (%s) window_kind = %q, want %q", i, snaps[i].Limit, snaps[i].Window, w)
		}
	}
}
func sampler(t *testing.T, d string) {
	ctx := context.Background()
	db := testutil.Attempt(t, d)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	var calls atomic.Int64
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	r := reader(func(context.Context, string, bool) (upstream.NativeSnapshot, error) {
		calls.Add(1)
		once.Do(func() { close(entered); <-release })
		return upstream.NativeSnapshot{ObservedAt: now.UnixMilli(), NativeVersion: "fixture", Data: json.RawMessage(raw)}, nil
	})
	a := quota.Sampler{Store: db, Reader: r, Now: func() time.Time { return now }}
	b := a
	done := make(chan error, 1)
	go func() { _, e := a.Sample(ctx, "credential", "", false); done <- e }()
	<-entered
	if _, e := b.Sample(ctx, "credential", "", false); !errors.Is(e, quota.ErrBusy) {
		t.Fatal(e)
	}
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if e := b.Tick(ctx); e != nil || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
	now = now.Add(10 * time.Minute)
	if e := b.Tick(ctx); e != nil || calls.Load() != 2 {
		t.Fatal(e, calls.Load())
	}
	manual, e := b.Sample(ctx, "credential", "manual-key", true)
	if e != nil {
		t.Fatal(e)
	}
	replay, e := b.Sample(ctx, "credential", "manual-key", true)
	if e != nil || replay.ID != manual.ID {
		t.Fatal("manual idempotent replay", replay, e)
	}
	b.Reader = reader(func(context.Context, string, bool) (upstream.NativeSnapshot, error) {
		return upstream.NativeSnapshot{}, errors.New("secret-must-not-persist")
	})
	if o, e := b.Sample(ctx, "credential", "failure-key", true); e != nil || o.Status != "failed" {
		t.Fatal(o, e)
	}
	b.Reader = reader(func(context.Context, string, bool) (upstream.NativeSnapshot, error) {
		return upstream.NativeSnapshot{Data: json.RawMessage(`{"secret":"must-not-persist"}`)}, nil
	})
	if o, e := b.Sample(ctx, "credential", "unknown-key", true); e != nil || o.Status != "unknown" {
		t.Fatal(o, e)
	}
	history, e := quota.History(ctx, db, "credential", 0, 200)
	if e != nil || len(history) != 5 {
		t.Fatal(len(history), e)
	}
	data, _ := json.Marshal(history)
	if strings.Contains(string(data), "must-not-persist") {
		t.Fatal("secret persisted")
	}
	// Actual restart/takeover leaves an event and fences the old owner.
	if _, e := db.DB.Exec(db.SQL("UPDATE quota_schedules SET owner='crashed',expires_at=?,due_at=0"), now.Add(-time.Second).UnixMilli()); e != nil {
		t.Fatal(e)
	}
	if _, e := a.Sample(ctx, "credential", "takeover-key", true); e != nil {
		t.Fatal(e)
	}
	history, e = quota.History(ctx, db, "credential", 0, 200)
	if e != nil || len(history) != 7 {
		t.Fatal(len(history), e)
	}
	if _, e := db.DB.Exec("DELETE FROM quota_observations"); e == nil {
		t.Fatal("history mutable")
	}
	if _, e := db.DB.Exec("UPDATE upstream_credentials SET status='revoked'"); e != nil {
		t.Fatal(e)
	}
	history, e = quota.History(ctx, db, "credential", 0, 2)
	if e != nil || len(history) != 2 {
		t.Fatal(e)
	}
	t.Log("dual instance lease, 10-minute scheduling, manual idempotency, failure/unknown retention, crash takeover, tombstone history passed")
}
func TestSamplerLease(t *testing.T)         { sampler(t, "sqlite") }
func TestPostgresSamplerLease(t *testing.T) { sampler(t, "postgres") }

func TestSamplerHandlesConcurrentVersionRefreshAndRevocation(t *testing.T) {
	t.Run("active_version_bump_preserved", func(t *testing.T) {
		s := testutil.Attempt(t, "sqlite")
		ctx := context.Background()
		if _, e := s.DB.Exec(`UPDATE upstream_credentials SET models='["gemini-4-neon"]' WHERE id='credential'`); e != nil {
			t.Fatal(e)
		}
		sample := quota.Sampler{Store: s, Reader: reader(func(context.Context, string, bool) (upstream.NativeSnapshot, error) {
			// Simulate concurrent OAuth token refresh bumping credential version while still active.
			if _, e := s.DB.Exec("UPDATE upstream_credentials SET version=2"); e != nil {
				t.Fatal(e)
			}
			return upstream.NativeSnapshot{ObservedAt: time.Now().UnixMilli(), Data: json.RawMessage(raw)}, nil
		})}
		o, e := sample.Sample(ctx, "credential", "version-refresh", true)
		if e != nil || o.Status != "success" || o.Error != "" || o.Version != 2 || len(o.Snapshots) != 2 {
			t.Fatalf("expected active version refresh to succeed under v2, got %+v err=%v", o, e)
		}
		var n int
		if e = s.QueryRow(ctx, "SELECT count(*) FROM quota_model_groups WHERE active=1").Scan(&n); e != nil || n != 1 {
			t.Fatalf("expected auto-bind to succeed under refreshed v2, got n=%d err=%v", n, e)
		}
	})

	t.Run("revoked_during_sample_rejected", func(t *testing.T) {
		s := testutil.Attempt(t, "sqlite")
		ctx := context.Background()
		sample := quota.Sampler{Store: s, Reader: reader(func(context.Context, string, bool) (upstream.NativeSnapshot, error) {
			if _, e := s.DB.Exec("UPDATE upstream_credentials SET status='revoked',version=2"); e != nil {
				t.Fatal(e)
			}
			return upstream.NativeSnapshot{ObservedAt: time.Now().UnixMilli(), Data: json.RawMessage(raw)}, nil
		})}
		o, e := sample.Sample(ctx, "credential", "revoked-race", true)
		if e != nil || o.Status != "failed" || o.Error != "credential_not_active" || len(o.Snapshots) != 0 {
			t.Fatalf("expected revoked credential observation to fail, got %+v err=%v", o, e)
		}
		var n int
		if e = s.QueryRow(ctx, "SELECT count(*) FROM quota_model_groups").Scan(&n); e != nil || n != 0 {
			t.Fatalf("revoked observation auto-bound: n=%d err=%v", n, e)
		}
	})
}

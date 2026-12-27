package billing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

func fixture(t *testing.T, d string) (*Service, pricing.Snapshot, metering.Input) {
	t.Helper()
	s := testutil.Attempt(t, d)
	b := New(s)
	p := pricing.Snapshot{CatalogHash: "fixture-hash", FetchedAt: 1, Mapping: pricing.Mapping{Native: "fixture-model", Version: 1, Canonical: "google/fixture", Evidence: "fixture only", Fixture: true, ResponseModels: []string{"fixture-version"}, ThoughtsInOutput: true, MaxOutput: 1000}, Model: pricing.Model{Canonical: "google/fixture", Context: 1000000, Output: 1000, Prices: pricing.Prices{"input": "1", "output": "4", "cache_read": "0.1"}}}
	in := metering.Input{Tokens: 100, Upper: 200, Method: "local-bytes-v1", Version: "local-bytes-v1", MaxOutput: 50}
	return b, p, in
}
func reserve(t *testing.T, b *Service, p pricing.Snapshot, in metering.Input, id string) Reservation {
	t.Helper()
	testutil.AddAttempt(t, b.Store, id)
	r, e := b.Reserve(context.Background(), id, 1, p, in)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func posted(t *testing.T, s *store.Store) (money.Amount, money.Amount) {
	t.Helper()
	var b, h money.Amount
	if e := s.QueryRow(context.Background(), "SELECT balance_nanos,open_holds_nanos FROM wallets WHERE user_id='user'").Scan(&b, &h); e != nil {
		t.Fatal(e)
	}
	return b, h
}
func reconcile(t *testing.T, s *store.Store) {
	t.Helper()
	var balance, ledger, hold, open int64
	if e := s.QueryRow(context.Background(), "SELECT balance_nanos,open_holds_nanos FROM wallets WHERE user_id='user'").Scan(&balance, &hold); e != nil {
		t.Fatal(e)
	}
	if e := s.QueryRow(context.Background(), "SELECT COALESCE(SUM(delta_nanos),0) FROM wallet_entries WHERE user_id='user'").Scan(&ledger); e != nil {
		t.Fatal(e)
	}
	if e := s.QueryRow(context.Background(), "SELECT COALESCE(SUM(hold_nanos),0) FROM billing_reservations WHERE user_id='user' AND phase<>'settled'").Scan(&open); e != nil {
		t.Fatal(e)
	}
	if balance != ledger || hold != open {
		t.Fatalf("invariant balance=%d ledger=%d hold=%d open=%d", balance, ledger, hold, open)
	}
}
func checkReserve(t *testing.T, d string) {
	ctx := context.Background()
	b, p, in := fixture(t, d)
	r := reserve(t, b, p, in, "a")
	if r.Hold != 400000 {
		t.Fatal("units", r.Hold)
	}
	again, e := b.Reserve(ctx, "a", 1, p, in)
	if e != nil || again.Hold != r.Hold {
		t.Fatal("idempotent", e)
	}
	if _, e = b.Store.DB.Exec("UPDATE installation_config SET fx_usd_to_base='7',fx_version=2"); e != nil {
		t.Fatal(e)
	}
	old, e := b.Get(ctx, "a")
	if e != nil || old.Snapshot.FX != "1.0" {
		t.Fatal("snapshot changed", e)
	}
	if _, _, e = (&wallet.Service{Store: b.Store}).Adjust(ctx, wallet.Adjustment{ActorID: "root", UserID: "user", Delta: -999500000, Currency: "CNY", Reason: "fixture admission budget", Key: "admission-budget"}); e != nil {
		t.Fatal(e)
	}
	var wins int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		id := fmt.Sprint("r", i)
		testutil.AddAttempt(t, b.Store, id)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := b.Reserve(ctx, id, 1, p, in)
			if e == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			} else if !errors.Is(e, ErrBalance) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if wins != 0 {
		t.Fatal("overspent available", wins)
	}
	_, h := posted(t, b.Store)
	if h != r.Hold {
		t.Fatal("orphan hold")
	}
	if _, e = b.Settle(ctx, "a", SettleInput{Reason: "completed", Dispatched: false}); e != nil {
		t.Fatal(e)
	}
	_, h = posted(t, b.Store)
	if h != 0 {
		t.Fatal("refund")
	}
	reconcile(t, b.Store)
}
func TestReserveConcurrentAdmissionSnapshotFreezeReservationRollback(t *testing.T) {
	checkReserve(t, "sqlite")
}
func TestPostgresReserve(t *testing.T) { checkReserve(t, "postgres") }

func checkSettle(t *testing.T, d string) {
	ctx := context.Background()
	b, p, in := fixture(t, d)
	reserve(t, b, p, in, "a")
	u := metering.Usage{Prompt: metering.Ptr(100), Input: metering.Ptr(80), Cache: metering.Ptr(20), Candidates: metering.Ptr(30), Thoughts: metering.Ptr(10), Output: metering.Ptr(40), Final: true}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, e := b.Settle(ctx, "a", SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: u}})
			if e != nil || o.Charge != 242000 || o.Source != "observed" || o.Completeness != "final" {
				t.Error(o, e)
			}
		}()
	}
	wg.Wait()
	balance, hold := posted(t, b.Store)
	if balance != 1000000000-242000 || hold != 0 {
		t.Fatal(balance, hold)
	}
	reconcile(t, b.Store)

	// Partial observed usage settles accurately without augmenting missing buckets.
	reserve(t, b, p, in, "partial")
	o, e := b.Settle(ctx, "partial", SettleInput{Reason: "cancelled", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: metering.Usage{Input: metering.Ptr(50)}, Output: metering.Counts{ASCII: 100}}})
	if e != nil || o.Charge != 50000 || o.Usage.Candidates != nil || o.Basis != "last_known" {
		t.Fatal(o, e)
	}
	reconcile(t, b.Store)

	// Native actual usage may exceed the bounded prepayment and create debt.
	reserve(t, b, p, in, "debt")
	if _, e = b.Settle(ctx, "debt", SettleInput{Reason: "completed", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: metering.Usage{Candidates: metering.Ptr(1000000), Final: true}}}); e != nil {
		t.Fatal(e)
	}
	balance, hold = posted(t, b.Store)
	if balance >= 0 || hold != 0 {
		t.Fatal("debt truncated")
	}
	testutil.AddAttempt(t, b.Store, "blocked")
	if _, e = b.Reserve(ctx, "blocked", 1, p, in); !errors.Is(e, ErrBalance) {
		t.Fatal("debt admitted", e)
	}
	w := wallet.Service{Store: b.Store}
	if _, _, e = w.Adjust(ctx, wallet.Adjustment{ActorID: "root", UserID: "user", Delta: 5000000000, Currency: "CNY", Reason: "fixture recharge", Key: "recharge-fixture"}); e != nil {
		t.Fatal(e)
	}
	if _, e = b.Reserve(ctx, "blocked", 1, p, in); e != nil {
		t.Fatal("recharge no recovery", e)
	}
	_, _ = b.Settle(ctx, "blocked", SettleInput{Reason: "cancelled", Dispatched: false})
	reconcile(t, b.Store)
}
func TestSettleChargeDifferenceNegativeBalanceRechargeRecovery(t *testing.T) {
	checkSettle(t, "sqlite")
}
func TestPostgresSettle(t *testing.T) { checkSettle(t, "postgres") }

func TestBoundedReservationNoCacheEstimateNotSentRefund(t *testing.T) {
	ctx := context.Background()
	b, p, in := fixture(t, "sqlite")
	reserve(t, b, p, in, "not-sent")
	o, e := b.Settle(ctx, "not-sent", SettleInput{Reason: "failed", Dispatched: false})
	if e != nil || o.Basis != "not_sent" || o.Charge != 0 {
		t.Fatal(o, e)
	}
	reserve(t, b, p, in, "uncertain")
	o, e = b.Settle(ctx, "uncertain", SettleInput{Reason: "failed", Dispatched: true})
	if e != nil || o.Charge != 100000 || o.Basis != "estimate_no_cache" || !o.DispatchUncertain || *o.Usage.Cache != 0 || *o.Usage.Candidates != 0 {
		t.Fatal(o, e)
	}
	reserve(t, b, p, in, "output")
	o, e = b.Settle(ctx, "output", SettleInput{Reason: "cancelled", Dispatched: true, Bytes: 42, Progress: metering.Progress{Seq: 1, Output: metering.Counts{ASCII: 40, Unicode: 2}}})
	if e != nil || o.Charge != 148000 || *o.Usage.Candidates != 12 {
		t.Fatal(o, e)
	}
	reconcile(t, b.Store)
}

func TestCancelCrashRecoveryTerminalRace(t *testing.T) {
	ctx := context.Background()
	b, p, in := fixture(t, "sqlite")
	reserve(t, b, p, in, "a")
	cancelled := false
	b.RegisterCancel("a", func() { cancelled = true })
	defer b.UnregisterCancel("a")
	if e := b.Cancel(ctx, "other", "a"); e == nil {
		t.Fatal("other cancelled")
	}
	if e := b.Cancel(ctx, "root", "a"); e != nil {
		t.Fatal(e)
	}
	if !cancelled {
		t.Fatal("in-memory cancel not invoked")
	}
	if _, e := b.Settle(ctx, "a", SettleInput{Reason: "cancelled", Dispatched: false}); e != nil {
		t.Fatal(e)
	}
	r, _ := b.Get(ctx, "a")
	if r.Phase != "settled" {
		t.Fatal(r)
	}
	reserve(t, b, p, in, "live")
	if e := b.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	r, _ = b.Get(ctx, "live")
	if r.Phase == "settled" {
		t.Fatal("live recovered")
	}
	now := time.Now()
	b.Now = func() time.Time { return now.Add(time.Hour) }
	if e := b.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	r, _ = b.Get(ctx, "live")
	if r.Phase != "settled" {
		t.Fatal("expired frozen")
	}
	reconcile(t, b.Store)
}

func checkFaultAndFrozenPricing(t *testing.T, d string) {
	ctx := context.Background()
	b, p, in := fixture(t, d)
	if _, e := b.Store.DB.Exec("INSERT INTO billing_groups VALUES('paid','paid','2.0',1)"); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Store.DB.Exec("INSERT INTO credential_revisions VALUES('credential',2,'paid',1,'2.0','active','root',0)"); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Store.DB.Exec("UPDATE upstream_credentials SET version=2 WHERE id='credential'"); e != nil {
		t.Fatal(e)
	}

	testutil.AddAttempt(t, b.Store, "frozen")
	_, _ = b.Store.DB.Exec("UPDATE request_attempts SET credential_version=2 WHERE id='frozen'")
	p.Model.Tiers = []pricing.Tier{{Above: 150, Prices: pricing.Prices{"input": "2", "output": "8", "cache_read": "0.2"}}}
	r, e := b.Reserve(ctx, "frozen", 2, p, in)
	if e != nil || r.Hold != 1600000 {
		t.Fatal(r, e)
	}
	_, _ = b.Store.DB.Exec("UPDATE billing_groups SET multiplier='3',version=2 WHERE id='paid'")
	_, _ = b.Store.DB.Exec("UPDATE installation_config SET fx_usd_to_base='7',fx_version=2")
	progress := metering.Progress{Seq: 1, Usage: metering.Usage{Prompt: metering.Ptr(100), Input: metering.Ptr(80), Cache: metering.Ptr(20), Candidates: metering.Ptr(40), Final: true}}
	q := "CREATE TRIGGER fail_settle BEFORE INSERT ON billing_settlements BEGIN SELECT RAISE(ABORT,'fixture_settle_failure'); END;"
	if d == "postgres" {
		q = "CREATE TRIGGER fail_settle BEFORE INSERT ON billing_settlements FOR EACH ROW EXECUTE FUNCTION reject_mutation()"
	}
	if _, e = b.Store.DB.Exec(q); e != nil {
		t.Fatal(e)
	}
	if _, e = b.Settle(ctx, "frozen", SettleInput{Reason: "completed", Dispatched: true, Progress: progress}); e == nil {
		t.Fatal("failure committed")
	}
	balance, holds := posted(t, b.Store)
	if balance != 1000000000 || holds != 1600000 {
		t.Fatal("partial mutation", balance, holds)
	}
	reconcile(t, b.Store)
	q = "DROP TRIGGER fail_settle"
	if d == "postgres" {
		q += " ON billing_settlements"
	}
	if _, e = b.Store.DB.Exec(q); e != nil {
		t.Fatal(e)
	}
	o, e := b.Settle(ctx, "frozen", SettleInput{Reason: "completed", Dispatched: true, Progress: progress})
	if e != nil || o.Charge != 484000 || o.Tier != 0 {
		t.Fatal("old multiplier/fx/price tier changed", o, e)
	}
	if _, e = b.Store.DB.Exec("UPDATE billing_reservations SET snapshot_json='{}'"); e == nil {
		t.Fatal("snapshot mutable")
	}
	if _, e = b.Store.DB.Exec("DELETE FROM billing_settlements"); e == nil {
		t.Fatal("settlement mutable")
	}
	reconcile(t, b.Store)
}
func TestSettlementRollbackSnapshotFreezeTierGroupFX(t *testing.T) {
	checkFaultAndFrozenPricing(t, "sqlite")
}
func TestPostgresSettlementRollbackSnapshotFreezeTierGroupFX(t *testing.T) {
	checkFaultAndFrozenPricing(t, "postgres")
}

func TestOnceRoundingAndOverflow(t *testing.T) {
	a, b := int64(1), int64(1)
	n, e := Price(pricing.Prices{"input": "0.0005", "output": "0.0005"}, map[string]*int64{"input": &a, "output": &b}, "1", "1", money.HalfEven)
	if e != nil || n != 1 {
		t.Fatal("rounded buckets separately", n, e)
	}
	n, e = Price(pricing.Prices{"input": "0.0005"}, map[string]*int64{"input": &a}, "1", "1", money.HalfEven)
	if e != nil || n != 0 {
		t.Fatal("half even", n, e)
	}
	if _, e = Price(pricing.Prices{"input": "9999999999999999999999999999999"}, map[string]*int64{"input": &a}, "1", "1", money.HalfEven); e == nil {
		t.Fatal("overflow accepted")
	}
}

func TestWildcardReservationFreeze(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			ctx := context.Background()
			b, _, in := fixture(t, d)
			r := pricing.Repository{Store: b.Store}
			if err := r.SaveCustomPrice(ctx, "root", pricing.CustomPrice{ModelName: "base", Context: 1000000, Output: 1000, Prices: pricing.Prices{"input": "1", "output": "4", "cache_read": "0.1", "reasoning": "4"}}); err != nil {
				t.Fatal(err)
			}
			if err := r.SaveNameMapping(ctx, "root", pricing.NameMapping{Source: "fixture-*", Target: "base"}); err != nil {
				t.Fatal(err)
			}
			p, err := r.ResolveConfigured(ctx, "fixture-model", false)
			if err != nil {
				t.Fatal(err)
			}
			testutil.AddAttempt(t, b.Store, "wild")
			if _, err = b.Store.DB.Exec(`UPDATE upstream_credentials SET models='["base"]'`); err != nil {
				t.Fatal(err)
			}
			if _, err = b.Reserve(ctx, "wild", 1, p, in); err == nil {
				t.Fatal("price alias granted access")
			}
			if _, err = b.Store.DB.Exec(`UPDATE upstream_credentials SET models='["fixture-*"]'`); err != nil {
				t.Fatal(err)
			}
			if _, err = b.Reserve(ctx, "wild", 1, p, in); err != nil {
				t.Fatal(err)
			}
			if err = r.DeleteNameMapping(ctx, "root", "fixture-*"); err != nil {
				t.Fatal(err)
			}
			o, err := b.Settle(ctx, "wild", SettleInput{Reason: "cancelled", Dispatched: true, Bytes: 42, Progress: metering.Progress{Seq: 1, Output: metering.Counts{ASCII: 40, Unicode: 2}}})
			if err != nil || o.Charge != 148000 {
				t.Fatal(o, err)
			}
		})
	}
}

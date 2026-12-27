package wallet_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

const password = "Test-only long password 83!"

func walletSuite(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	root, e := a.Bootstrap(ctx, "root", password)
	if e != nil {
		t.Fatal(e)
	}
	u, e := a.Register(ctx, "alice", password)
	if e != nil {
		t.Fatal(e)
	}
	w := &wallet.Service{Store: s}
	other := w
	if dialect == "sqlite" {
		var seq int
		var name, path string
		if e := s.QueryRow(ctx, "PRAGMA database_list").Scan(&seq, &name, &path); e != nil {
			t.Fatal(e)
		}
		second, e := store.Open(ctx, "sqlite", path)
		if e != nil {
			t.Fatal(e)
		}
		defer second.Close()
		other = &wallet.Service{Store: second}
	}
	base := wallet.Adjustment{ActorID: root.ID, UserID: u.ID, Delta: 100, Currency: "CNY", Reason: "manual test", Key: "manual-key-0001"}
	first, replayed, e := w.Adjust(ctx, base)
	if e != nil || replayed || first.Before != 0 || first.After != 100 {
		t.Fatal(first, replayed, e)
	}
	again, replayed, e := w.Adjust(ctx, base)
	if e != nil || !replayed || again.ID != first.ID {
		t.Fatal("idempotency", e)
	}
	for _, field := range []string{"actor", "target", "amount", "reason", "currency"} {
		changed := base
		switch field {
		case "actor":
			changed.ActorID = u.ID
		case "target":
			changed.UserID = root.ID
		case "amount":
			changed.Delta++
		case "reason":
			changed.Reason = "different"
		case "currency":
			changed.Currency = "USD"
		}
		if _, _, e = w.Adjust(ctx, changed); e == nil {
			t.Fatal("reused key accepted changed", field)
		}
	}
	// A second valid root still cannot reuse another actor's key.
	if _, e = a.SetUser(ctx, root.ID, u.ID, "root", false); e != nil {
		t.Fatal(e)
	}
	changed := base
	changed.ActorID = u.ID
	if _, _, e = w.Adjust(ctx, changed); !errors.Is(e, wallet.ErrIdempotency) {
		t.Fatal("actor not bound", e)
	}
	if _, e = a.SetUser(ctx, root.ID, u.ID, "user", false); e != nil {
		t.Fatal(e)
	}
	if _, e = w.Get(ctx, u.ID, root.ID); !errors.Is(e, auth.ErrForbidden) {
		t.Fatal("other wallet visible", e)
	}
	const n = 32
	var wg sync.WaitGroup
	errs := make(chan error, n*2)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			in := base
			in.Delta = 1
			in.Key = fmt.Sprintf("parallel-%04d", i)
			writer := w
			if i%2 == 1 {
				writer = other
			}
			_, _, e := writer.Adjust(ctx, in)
			errs <- e
		}(i)
	}
	// Concurrent retries on the original key must add nothing.
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, e := w.Adjust(ctx, base); errs <- e }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	balance, e := w.Get(ctx, u.ID, u.ID)
	if e != nil || balance.Posted != 100+n || balance.Available != balance.Posted || balance.OpenHolds != 0 {
		t.Fatal(balance, e)
	}
	entries, e := w.Ledger(ctx, u.ID, u.ID, 0, 100)
	if e != nil || len(entries) != n+1 {
		t.Fatal(len(entries), e)
	}
	// Descending ledger must form a continuous before/after chain.
	expected := balance.Posted
	for _, entry := range entries {
		if entry.After != expected {
			t.Fatal("lost posting", entry)
		}
		expected = entry.Before
	}
	if expected != 0 {
		t.Fatal("chain did not start at zero")
	}
	page, e := w.Ledger(ctx, u.ID, u.ID, entries[0].Version, 2)
	if e != nil || len(page) != 2 || page[0].Version != entries[0].Version-1 {
		t.Fatal(page, e)
	}
	// Ledger is append-only in both dialects.
	if _, e = s.DB.ExecContext(ctx, "UPDATE wallet_entries SET reason='changed'"); e == nil {
		t.Fatal("ledger mutable")
	}
	if _, e = s.DB.ExecContext(ctx, "DELETE FROM wallet_entries"); e == nil {
		t.Fatal("ledger deletable")
	}
	if _, e = s.DB.ExecContext(ctx, "DELETE FROM audit_events"); e == nil {
		t.Fatal("audit deletable")
	}
	// Checked overflow does not append or change balance.
	max := base
	max.UserID = root.ID
	max.Delta = money.Amount(math.MaxInt64)
	max.Key = "maximum-0001"
	if _, _, e = w.Adjust(ctx, max); e != nil {
		t.Fatal(e)
	}
	max.Key = "overflow-0001"
	max.Delta = 1
	if _, _, e = w.Adjust(ctx, max); !errors.Is(e, money.ErrOverflow) {
		t.Fatal("overflow", e)
	}
	max.Key = "reverse-00001"
	max.Delta = -money.Amount(math.MaxInt64)
	if _, _, e = w.Adjust(ctx, max); e != nil {
		t.Fatal(e)
	}
	max.Key = "negative-0001"
	max.Delta = -1
	if _, _, e = w.Adjust(ctx, max); e != nil {
		t.Fatal(e)
	}
	balance, e = w.Get(ctx, root.ID, root.ID)
	if e != nil || balance.Posted != -1 {
		t.Fatal("negative ledger read", balance, e)
	}
	if s.Configure(ctx, "USD") == nil {
		t.Fatal("currency changed with postings")
	}
}
func TestAdjustmentLedgerConcurrencyIsolation(t *testing.T)         { walletSuite(t, "sqlite") }
func TestPostgresAdjustmentLedgerConcurrencyIsolation(t *testing.T) { walletSuite(t, "postgres") }
func rollback(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	root, e := a.Bootstrap(ctx, "root", password)
	if e != nil {
		t.Fatal(e)
	}
	trigger := "CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'injected'); END;"
	drop := "DROP TRIGGER fail_audit"
	if dialect == "postgres" {
		trigger = "CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_mutation()"
		drop += " ON audit_events"
	}
	if _, e = s.DB.ExecContext(ctx, trigger); e != nil {
		t.Fatal(e)
	}
	w := &wallet.Service{Store: s}
	in := wallet.Adjustment{ActorID: root.ID, UserID: root.ID, Delta: 5, Currency: "CNY", Reason: "fault injection", Key: "fault-key-0001"}
	if _, _, e = w.Adjust(ctx, in); e == nil {
		t.Fatal("injected DB error missing")
	}
	b, e := w.Get(ctx, root.ID, root.ID)
	if e != nil || b.Posted != 0 || b.Version != 0 {
		t.Fatal("partial wallet commit", b, e)
	}
	entries, e := w.Ledger(ctx, root.ID, root.ID, 0, 100)
	if e != nil || len(entries) != 0 {
		t.Fatal("partial ledger commit", len(entries), e)
	}
	if _, e = s.DB.ExecContext(ctx, drop); e != nil {
		t.Fatal(e)
	}
	if _, _, e = w.Adjust(ctx, in); e != nil {
		t.Fatal("retry after rollback", e)
	}
}
func TestAdjustmentRollback(t *testing.T)         { rollback(t, "sqlite") }
func TestPostgresAdjustmentRollback(t *testing.T) { rollback(t, "postgres") }

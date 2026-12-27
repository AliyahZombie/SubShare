package store_test

import (
	"context"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"testing"
)

func settings(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		if e := s.Configure(ctx, "CNY"); e != nil {
			t.Fatal(e)
		}
	}
	c, e := s.Settings(ctx)
	if e != nil || c.Currency != "CNY" || c.USDToBase != "1.0" {
		t.Fatal(c, e)
	}
	if e = s.Configure(ctx, "USD"); e != nil {
		t.Fatal(e)
	}
	var n int
	s.QueryRow(ctx, "SELECT count(*) FROM billing_groups").Scan(&n)
	if n != 1 {
		t.Fatal(n)
	}
	if _, e = s.DB.ExecContext(ctx, "DELETE FROM billing_groups WHERE id='default'"); e == nil {
		t.Fatal("deleted default")
	}
	if _, e = s.DB.ExecContext(ctx, "UPDATE billing_groups SET multiplier='2' WHERE id='default'"); e == nil {
		t.Fatal("changed default")
	}
	e = s.Write(ctx, func(tx *store.Tx) error {
		if _, e := tx.Exec(ctx, "INSERT INTO users(id,username,password_hash,role,created_at) VALUES('funded','funded','x','user',0)"); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, "INSERT INTO wallets(user_id,balance_nanos) VALUES('funded',1)")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	if s.Configure(ctx, "CNY") == nil {
		t.Fatal("currency reinterpreted funded wallet")
	}
	if _, e = s.DB.ExecContext(ctx, "UPDATE wallets SET balance_nanos=0"); e != nil {
		t.Fatal(e)
	}
	e = s.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO wallet_entries(id,user_id,actor_id,delta_nanos,before_nanos,after_nanos,currency,reason,idempotency_key,request_hash,version,created_at) VALUES('entry','funded','funded',1,0,1,'USD','test','key','hash',1,0)")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	if s.Configure(ctx, "CNY") == nil {
		t.Fatal("currency reinterpreted after entries")
	}
}
func TestDefaultBillingGroupCurrencyConfig(t *testing.T)         { settings(t, "sqlite") }
func TestPostgresDefaultBillingGroupCurrencyConfig(t *testing.T) { settings(t, "postgres") }

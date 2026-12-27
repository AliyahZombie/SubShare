package billing

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

func TestDebtDoesNotBlockSettlement(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			b, p, in := fixture(t, d)
			ctx := context.Background()
			reserve(t, b, p, in, "live")
			w := wallet.Service{Store: b.Store}
			if _, _, e := w.Adjust(ctx, wallet.Adjustment{ActorID: "root", UserID: "user", Delta: -1000000000, Currency: "CNY", Reason: "fixture debit during dispatch", Key: "debit-live"}); e != nil {
				t.Fatal(e)
			}
			settled, e := b.Settle(ctx, "live", SettleInput{
				Reason:     "completed",
				Dispatched: true,
				Progress:   metering.Progress{Seq: 1, Usage: metering.Usage{Input: metering.Ptr(200), Candidates: metering.Ptr(200), Final: true}},
			})
			if e != nil || settled.Charge != 1000000 {
				t.Fatal("real usage truncated", settled, e)
			}
			bal, hold := posted(t, b.Store)
			if bal != -1000000 || hold != 0 {
				t.Fatal(bal, hold)
			}
			reconcile(t, b.Store)
		})
	}
}

func TestRecoveryLegacyNullKeyAndEOFRace(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			b, p, in := fixture(t, d)
			ctx := context.Background()
			testutil.AddAttempt(t, b.Store, "legacy")
			if _, e := b.Store.DB.Exec("UPDATE request_attempts SET api_key_id=NULL,state='streaming',lease_expires_at=0 WHERE id='legacy'"); e != nil {
				t.Fatal(e)
			}
			snapshot := Snapshot{Price: p, GroupID: "default", GroupVersion: 1, Multiplier: "1.0", Currency: "CNY", FX: "1.0", FXVersion: 1}
			if _, e := b.Store.DB.Exec(b.Store.SQL("INSERT INTO billing_reservations(attempt_id,user_id,api_key_id,credential_id,credential_version,hold_nanos,snapshot_json,input_json,phase,expires_at,created_at) VALUES('legacy','user',NULL,'credential',1,0,?,?,'streaming',0,0)"), encode(snapshot), encode(in)); e != nil {
				t.Fatal(e)
			}
			if _, e := b.Store.DB.Exec("UPDATE api_keys SET revoked_at=1"); e != nil {
				t.Fatal(e)
			}
			if _, e := b.Store.DB.Exec("UPDATE users SET disabled=1 WHERE id='user'"); e != nil {
				t.Fatal(e)
			}
			var wg sync.WaitGroup
			for n := 0; n < 12; n++ {
				wg.Add(1)
				go func(n int) {
					defer wg.Done()
					if n%2 == 0 {
						if e := b.Recover(ctx); e != nil {
							t.Error(e)
						}
					} else {
						if _, e := b.Settle(ctx, "legacy", SettleInput{Reason: "completed", Dispatched: true}); e != nil {
							t.Error(e)
						}
					}
				}(n)
			}
			wg.Wait()
			r, events, e := b.Bill(ctx, "root", "legacy")
			if e != nil || r.APIKey != nil || len(events) != 1 || events[0].Charge != 100000 {
				t.Fatal("legacy recovery/EOF", events, e)
			}
			reconcile(t, b.Store)
		})
	}
}

func TestReservationRequiresCurrentCredentialVersionAndModel(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			b, p, in := fixture(t, d)
			ctx := context.Background()
			testutil.AddAttempt(t, b.Store, "rotating")
			if _, e := b.Store.DB.Exec("UPDATE upstream_credentials SET version=2 WHERE id='credential'"); e != nil {
				t.Fatal(e)
			}
			if _, e := b.Store.DB.Exec("INSERT INTO credential_revisions VALUES('credential',2,'default',1,'1.0','active','root',0)"); e != nil {
				t.Fatal(e)
			}
			if _, e := b.Reserve(ctx, "rotating", 1, p, in); e == nil {
				t.Fatal("stale version admitted")
			}
			r, e := b.Reserve(ctx, "rotating", 2, p, in)
			if e != nil || r.CredentialVersion != 2 {
				t.Fatal("current version not frozen", r, e)
			}
		})
		for _, model := range []any{nil, ""} {
			t.Run(d+"/"+fmt.Sprint(model), func(t *testing.T) {
				b, p, in := fixture(t, d)
				ctx := context.Background()
				testutil.AddAttempt(t, b.Store, "missing-model")
				if _, e := b.Store.DB.Exec(b.Store.SQL("UPDATE request_attempts SET model=? WHERE id='missing-model'"), model); e != nil {
					t.Fatal(e)
				}
				if _, e := b.Reserve(ctx, "missing-model", 1, p, in); e == nil {
					t.Fatal("inference admitted without a model")
				}
				_, holds := posted(t, b.Store)
				if holds != 0 {
					t.Fatal("failed admission froze money", holds)
				}
			})
		}
	}
}

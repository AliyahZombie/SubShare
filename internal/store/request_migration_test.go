package store_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestRequestMigration(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			s := testutil.Open(t, dialect)
			var schema []byte
			for n := 1; n <= 12; n++ {
				b, e := os.ReadFile(fmt.Sprintf("migrations/%03d_%s.sql", n, dialect))
				if e != nil {
					t.Fatal(e)
				}
				schema = append(schema, b...)
				if _, e = s.DB.ExecContext(ctx, string(b)); e != nil {
					t.Fatal(e)
				}
			}
			sum := sha256.Sum256(schema)
			exec := func(q string, args ...any) {
				t.Helper()
				if _, e := s.DB.ExecContext(ctx, s.SQL(q), args...); e != nil {
					t.Fatal(e)
				}
			}
			exec("CREATE TABLE schema_migrations(id INTEGER PRIMARY KEY,version INTEGER NOT NULL,checksum TEXT NOT NULL)")
			exec("INSERT INTO schema_migrations VALUES(1,12,?)", hex.EncodeToString(sum[:]))
			if e := s.Configure(ctx, "USD"); e != nil {
				t.Fatal(e)
			}
			exec("INSERT INTO users VALUES('u','username','hash','root',0,1)")
			exec("INSERT INTO wallets(user_id,balance_nanos,open_holds_nanos,version) VALUES('u',990,20,1)")
			exec("INSERT INTO wallet_entries VALUES('w','u','u',990,0,990,'USD','funding','fund','hash',1,1)")
			exec(`INSERT INTO upstream_credentials VALUES('c','agy','default','active',1,'alias@example.invalid','Alias','subject','direct','["run-model"]',10,0,0,'unknown','key','cipher',1)`)
			exec("INSERT INTO credential_revisions VALUES('c',1,'default',1,'1','active','u',1)")
			exec("INSERT INTO sessions VALUES('s','f','u','bearer','a','r','c',9999999999,9999999999,NULL,NULL,1,0)")
			exec("INSERT INTO sessions VALUES('browser','browser','u','cookie','cookie-access','cookie-refresh','cookie-csrf',9999999999,9999999999,NULL,NULL,1,0)")
			browser := dumpRows(t, s, "SELECT * FROM sessions WHERE id='browser'")
			for n, state := range []string{"prepared", "dispatching", "streaming", "completed", "completed"} {
				id := fmt.Sprint(n)
				model := "run-model"
				if n == 2 {
					model = ""
				}
				exec("INSERT INTO run_sessions VALUES(?,'u','s','c',1,?,?,1,9999999999,NULL)", id, model, "token"+id)
				exec("INSERT INTO credential_leases VALUES(?,?,'c','owner',?,NULL)", id, id, 9999999999-int64(n)*9999999999)
				exec("INSERT INTO request_attempts VALUES(?,?,'u','c',1,'inference','agy-v1',?,'','pending',42,1,NULL,?)", id, id, state, id)
				if n != 2 {
					phase := "prepared"
					if n == 1 {
						phase = "streaming"
					}
					if n >= 3 {
						phase = "settled"
					}
					snapshot := `{"price":{"mapping":{"native":"frozen-model"}}}`
					if n == 1 {
						snapshot = `{"price":{}}`
					}
					if n == 4 {
						// Legacy TEXT had no JSON constraint; preserve even corrupt snapshots.
						snapshot = `{"price":`
					}
					exec("INSERT INTO billing_reservations VALUES(?,'u',10,?,'{}',?,9999999999,0,0,0,?,1)", id, snapshot, phase, n)
					exec("INSERT INTO usage_checkpoints VALUES(?,1,?,1)", id, `{"seq":1,"output":{"bytes":19}}`)
				}
			}
			exec("INSERT INTO billing_settlements VALUES('3',3,'terminal:3','u','completed',17,17,'observed','final','upstream_final',0,'{}',0,1)")
			exec("INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES('q','c',1,'slot',1,1,'ok','','v','{}','[{\"value\":42}]')")
			exec("INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES('pair','c','g','l','w',1,'{\"sample\":42}')")
			tables := []string{"request_attempts", "billing_reservations", "usage_checkpoints", "billing_settlements", "wallet_entries", "estimator_samples", "quota_observations"}
			queries := map[string]string{}
			for _, table := range tables {
				queries[table] = "SELECT * FROM " + table + " ORDER BY 1"
			}
			queries["request_attempts"] = "SELECT id,user_id,credential_id,credential_version,route,profile_version,state,error_code,metering_state,bytes_received,created_at,finished_at FROM request_attempts ORDER BY id"
			queries["billing_reservations"] = "SELECT attempt_id,user_id,hold_nanos,snapshot_json,input_json,phase,expires_at,cancel_requested,charge_nanos,rank,revision,created_at FROM billing_reservations ORDER BY attempt_id"
			before := map[string]string{}
			for table, q := range queries {
				before[table] = dumpRows(t, s, q)
			}
			if e := s.Migrate(ctx); e != nil {
				t.Fatal(e)
			}
			if e := s.Migrate(ctx); e != nil {
				t.Fatal("retry", e)
			}
			for table, q := range queries {
				if after := dumpRows(t, s, q); after != before[table] {
					t.Fatalf("changed %s: %s != %s", table, after, before[table])
				}
			}
			if after := dumpRows(t, s, "SELECT * FROM sessions WHERE id='browser'"); after != browser {
				t.Fatal("browser session changed")
			}
			var revoked sql.NullInt64
			if e := s.QueryRow(ctx, "SELECT revoked_at FROM sessions WHERE id='s'").Scan(&revoked); e != nil || !revoked.Valid {
				t.Fatal("legacy bearer retained", e)
			}
			for id, want := range map[string]string{"0": "frozen-model", "1": "run-model", "2": "", "3": "frozen-model", "4": "run-model"} {
				var model, key sql.NullString
				var expiry int64
				if e := s.QueryRow(ctx, "SELECT model,api_key_id,lease_expires_at FROM request_attempts WHERE id=?", id).Scan(&model, &key, &expiry); e != nil {
					t.Fatal(e)
				}
				if model.String != want || key.Valid || expiry != 0 || (id == "2" && model.Valid) {
					t.Fatal(id, model, key, expiry)
				}
			}
			// Query an original bill through the authenticated history API.
			api := httpapi.New(s, httpapi.Options{Keys: &upstream.Keyring{Active: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}}})
			defer api.Gateway.Factory.Close()
			key := testutil.APIKey(t, s, "u")
			req := httptest.NewRequest("GET", "/api/attempts/3/bill", nil)
			req.Header.Set("Authorization", "Bearer "+key)
			response := httptest.NewRecorder()
			api.ServeHTTP(response, req)
			var bill struct {
				Reservation struct {
					Credential string  `json:"credential_id"`
					APIKey     *string `json:"api_key_id"`
					Snapshot   struct {
						Price struct {
							Mapping struct {
								Native string `json:"native"`
							} `json:"mapping"`
						} `json:"price"`
					} `json:"snapshot"`
				} `json:"reservation"`
				Settlements []struct {
					Revision int64  `json:"revision"`
					Charge   string `json:"charge_nanos"`
				} `json:"settlements"`
			}
			if e := json.Unmarshal(response.Body.Bytes(), &bill); e != nil || response.Code != 200 || bill.Reservation.APIKey != nil || bill.Reservation.Credential != "c" || bill.Reservation.Snapshot.Price.Mapping.Native != "frozen-model" || len(bill.Settlements) != 1 || bill.Settlements[0].Revision != 3 || bill.Settlements[0].Charge != "17" {
				t.Fatal("history bill changed", response.Code, response.Body.String(), e)
			}
			for _, q := range []string{
				"INSERT INTO billing_reservations SELECT * FROM billing_reservations WHERE attempt_id='0'",
				"INSERT INTO billing_settlements SELECT * FROM billing_settlements WHERE attempt_id='3'",
				"INSERT INTO wallet_entries SELECT * FROM wallet_entries",
				"INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) SELECT pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json FROM estimator_samples",
				"INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) SELECT 'other',credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json FROM quota_observations",
				"UPDATE billing_reservations SET credential_version=2", "UPDATE billing_reservations SET api_key_id=NULL", "UPDATE billing_reservations SET credential_id='c'", "UPDATE billing_reservations SET snapshot_json='{}'",
				"DELETE FROM request_attempts WHERE id='3'", "UPDATE estimator_samples SET sample_json='{}'", "UPDATE quota_observations SET snapshots_json='{}'",
			} {
				if _, e := s.DB.ExecContext(ctx, q); e == nil {
					t.Fatal("constraint lost:", q)
				}
			}
			if dialect == "sqlite" {
				var enabled int
				if e := s.QueryRow(ctx, "PRAGMA foreign_keys").Scan(&enabled); e != nil || enabled != 1 {
					t.Fatal("FK enforcement", enabled, e)
				}
				if got := dumpRows(t, s, "PRAGMA foreign_key_check"); got != "" {
					t.Fatal("committed foreign keys", got)
				}
				for _, q := range []string{"SELECT count(*) FROM request_attempts WHERE credential_id='c' AND state IN('prepared','dispatching','streaming') AND lease_expires_at>0", "SELECT id FROM request_attempts WHERE lease_expires_at<=0 AND state IN('prepared','dispatching','streaming')"} {
					plan := dumpRows(t, s, "EXPLAIN QUERY PLAN "+q)
					if !strings.Contains(plan, "attempts_") {
						t.Fatal("index unused", plan)
					}
				}
			} else {
				exec("SET enable_seqscan=off")
				for _, q := range []string{"SELECT count(*) FROM request_attempts WHERE credential_id='c' AND state IN('prepared','dispatching','streaming') AND lease_expires_at>0", "SELECT id FROM request_attempts WHERE lease_expires_at<=0 AND state IN('prepared','dispatching','streaming')"} {
					if plan := dumpRows(t, s, "EXPLAIN "+q); !strings.Contains(plan, "attempts_") {
						t.Fatal("active index unused", plan)
					}
				}
				exec("SET enable_seqscan=on")
				var n int
				if e := s.QueryRow(ctx, "SELECT count(*) FROM information_schema.table_constraints WHERE table_schema=current_schema() AND constraint_type='FOREIGN KEY' AND table_name IN('usage_checkpoints','billing_reservations','billing_settlements')").Scan(&n); e != nil || n != 7 {
					t.Fatal("incoming FKs", n, e)
				}
			}
		})
	}
}
func dumpRows(t *testing.T, s *store.Store, q string) string {
	t.Helper()
	rows, e := s.Query(context.Background(), q)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	cols, e := rows.Columns()
	if e != nil {
		t.Fatal(e)
	}
	var out strings.Builder
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if e = rows.Scan(ptrs...); e != nil {
			t.Fatal(e)
		}
		fmt.Fprintln(&out, values)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return out.String()
}

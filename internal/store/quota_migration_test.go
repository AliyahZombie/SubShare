package store_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestQuotaBindingMigration(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			s := testutil.Open(t, d)
			ctx := context.Background()
			var schema []byte
			for n := 1; n <= 10; n++ {
				b, e := os.ReadFile(fmt.Sprintf("migrations/%03d_%s.sql", n, d))
				if e != nil {
					t.Fatal(e)
				}
				schema = append(schema, b...)
				if _, e = s.DB.ExecContext(ctx, string(b)); e != nil {
					t.Fatal(e)
				}
			}
			h := sha256.Sum256(schema)
			if _, e := s.DB.Exec("CREATE TABLE schema_migrations(id INTEGER PRIMARY KEY,version INTEGER NOT NULL,checksum TEXT NOT NULL)"); e != nil {
				t.Fatal(e)
			}
			if _, e := s.DB.Exec(s.SQL("INSERT INTO schema_migrations VALUES(1,10,?)"), hex.EncodeToString(h[:])); e != nil {
				t.Fatal(e)
			}
			if e := s.Configure(ctx, "CNY"); e != nil {
				t.Fatal(e)
			}
			if _, e := s.DB.Exec(`INSERT INTO upstream_credentials(id,provider,billing_group_id,status,version,alias_email,alias_name,subject,egress_mode,models,max_concurrency,priority,backoff_until,quota_state,key_id,secret_cipher,created_at) VALUES('cred','agy','default','active',1,'alias@example.invalid','alias','subject','direct','[]',1,0,0,'unknown','key','cipher',0)`); e != nil {
				t.Fatal(e)
			}
			names := []string{"gemini-4-neon-low", "google/gemini-4-neon", "claude-opus-5-5-thinking", "gpt-5-high", "gemini-4-neon-low-high", "unknown-preview", "Gemini-4-neon-LOW"}
			for _, n := range names {
				if _, e := s.DB.Exec(s.SQL("INSERT INTO quota_model_groups(credential_id,native,quota_group,evidence,version) VALUES('cred',?,'Gemini Models',?,1)"), n, `legacy "quoted" evidence`); e != nil {
					t.Fatal(e)
				}
			}
			if e := s.Migrate(ctx); e != nil {
				t.Fatal(e)
			}
			if e := s.Ready(ctx); e != nil {
				t.Fatal(e)
			}
			for _, n := range names {
				var norm, source, confidence, ev string
				var active bool
				if e := s.QueryRow(ctx, "SELECT normalized_native,source,confidence,active,evidence_json FROM quota_model_groups WHERE native=?", n).Scan(&norm, &source, &confidence, &active, &ev); e != nil {
					t.Fatal(e)
				}
				var evidence map[string]string
				if e := json.Unmarshal([]byte(ev), &evidence); e != nil {
					t.Fatal(e)
				}
				if norm != modelname.Identity(n) || source != "manual" || confidence != "confirmed" || !active || evidence["legacy_evidence"] != `legacy "quoted" evidence` {
					t.Fatal(n, norm, source, confidence, active, ev)
				}
			}
			for _, table := range []string{"quota_model_groups", "quota_model_groups_legacy"} {
				for _, stmt := range []string{"UPDATE " + table + " SET evidence='changed'", "DELETE FROM " + table} {
					if _, e := s.DB.Exec(stmt); e == nil {
						t.Fatal("immutable trigger missing", stmt)
					}
				}
			}
		})
	}
}
func TestUpgradeBatchTen(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 10) }
func TestPostgresUpgradeBatchTen(t *testing.T) { checkUpgradeVersion(t, "postgres", 10) }

package store_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"os"
	"testing"
)

func checkUpgrade(t *testing.T, d string) { checkUpgradeVersion(t, d, 1) }
func checkUpgradeVersion(t *testing.T, d string, from int) {
	ctx := context.Background()
	s := testutil.Open(t, d)
	b, e := os.ReadFile("migrations/001_" + d + ".sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.DB.ExecContext(ctx, string(b)); e != nil {
		t.Fatal(e)
	}
	for n := 2; n <= from; n++ {
		next, e := os.ReadFile(fmt.Sprintf("migrations/%03d_%s.sql", n, d))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.DB.ExecContext(ctx, string(next)); e != nil {
			t.Fatal(e)
		}
		b = append(b, next...)
	}
	h := sha256.Sum256(b)
	if _, e = s.DB.ExecContext(ctx, "CREATE TABLE schema_migrations(id INTEGER PRIMARY KEY,version INTEGER NOT NULL,checksum TEXT NOT NULL)"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.DB.ExecContext(ctx, s.SQL("INSERT INTO schema_migrations VALUES(1,?,?)"), from, hex.EncodeToString(h[:])); e != nil {
		t.Fatal(e)
	}
	if e = s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.DB.ExecContext(ctx, "INSERT INTO users(id,username,password_hash,role,created_at) VALUES('preserved','preserved','hash','user',0)"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.DB.ExecContext(ctx, "INSERT INTO wallets(user_id,balance_nanos) VALUES('preserved',123456789)"); e != nil {
		t.Fatal(e)
	}
	if from == 11 {
		if _, e = s.DB.ExecContext(ctx, "INSERT INTO sessions(id,family_id,user_id,mode,access_hash,refresh_hash,csrf_hash,access_expires_at,refresh_expires_at,created_at) VALUES('legacy','legacy','preserved','bearer','legacy-access','legacy-refresh','legacy-csrf',4102444800,4102444800,0)"); e != nil {
			t.Fatal(e)
		}
	}
	if e = s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e = s.Ready(ctx); e != nil {
		t.Fatal(e)
	}
	if from == 11 {
		var clientOnly int
		if e = s.QueryRow(ctx, "SELECT client_only FROM sessions WHERE id='legacy'").Scan(&clientOnly); e != nil || clientOnly != 0 {
			t.Fatal("legacy session scope changed", e)
		}
	}
	var n int64
	if e = s.QueryRow(ctx, "SELECT balance_nanos FROM wallets WHERE user_id='preserved'").Scan(&n); e != nil || n != 123456789 {
		t.Fatal("migration lost funds", n, e)
	}
	if e = s.QueryRow(ctx, "SELECT count(*) FROM upstream_credentials").Scan(&n); e != nil || n != 0 {
		t.Fatal("new table", e)
	}
}
func TestUpgradeBatchOne(t *testing.T)         { checkUpgrade(t, "sqlite") }
func TestPostgresUpgradeBatchOne(t *testing.T) { checkUpgrade(t, "postgres") }

func TestUpgradeBatchTwo(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 2) }
func TestPostgresUpgradeBatchTwo(t *testing.T) { checkUpgradeVersion(t, "postgres", 2) }

func TestUpgradeBatchThree(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 3) }
func TestPostgresUpgradeBatchThree(t *testing.T) { checkUpgradeVersion(t, "postgres", 3) }

func TestUpgradeBatchFour(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 4) }
func TestPostgresUpgradeBatchFour(t *testing.T) { checkUpgradeVersion(t, "postgres", 4) }

func TestUpgradeBatchFive(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 5) }
func TestPostgresUpgradeBatchFive(t *testing.T) { checkUpgradeVersion(t, "postgres", 5) }

func TestUpgradeBatchSix(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 6) }
func TestPostgresUpgradeBatchSix(t *testing.T) { checkUpgradeVersion(t, "postgres", 6) }

func TestUpgradeBatchNine(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 9) }
func TestPostgresUpgradeBatchNine(t *testing.T) { checkUpgradeVersion(t, "postgres", 9) }

func TestUpgradeClientSessionScope(t *testing.T)         { checkUpgradeVersion(t, "sqlite", 11) }
func TestPostgresUpgradeClientSessionScope(t *testing.T) { checkUpgradeVersion(t, "postgres", 11) }

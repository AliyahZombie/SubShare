package store_test

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestPostgresBackupRestore(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.DSN(t, "postgres")
	base, schema := splitTestDSN(t, dsn)
	db, e := store.Open(ctx, "postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e = db.Configure(ctx, "USD"); e != nil {
		t.Fatal(e)
	}
	if e = db.Write(ctx, func(tx *store.Tx) error {
		for _, q := range []string{"INSERT INTO users(id,username,password_hash,role,created_at) VALUES('root','root','fixture','root',0)", "INSERT INTO wallets(user_id,balance_nanos,version) VALUES('root',987654321,1)", "INSERT INTO pricing_catalogs(hash,source,fetched_at,raw_json,parsed_json) VALUES('restore-price','fixture',1,'{}','{}')", "INSERT INTO model_mappings(native,version,canonical,evidence,fixture,response_models,cache_in_input,thoughts_in_output,max_output) VALUES('native-fixture',2,'google/fixture','backup-fixture',1,'[]',1,1,100)", "INSERT INTO upstream_credentials(id,provider,billing_group_id,status,version,alias_email,alias_name,subject,egress_mode,models,max_concurrency,priority,backoff_until,quota_state,key_id,secret_cipher,created_at) VALUES('cred','agy','default','active',4,'alias@example.invalid','alias','subject','direct','[]',1,0,0,'unknown','key','cipher',0)", "INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES('obs','cred',4,'slot',1,1,'success','','native','{}','[]')", "INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES('sample','cred','Gemini','five','reset',1,'{}')"} {
			if _, e := tx.Exec(ctx, q); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	backup := filepath.Join(t.TempDir(), "pg.dump")
	dump := pgTool("pg_dump")
	restore := pgTool("pg_restore")
	cmd := exec.CommandContext(ctx, dump, "--format=custom", "--no-owner", "--no-acl", "--schema", schema, "--file", backup, "--dbname", base)
	cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH=/tmp/subshare-pg-tools/usr/lib/x86_64-linux-gnu")
	out, e := cmd.CombinedOutput()
	if e != nil {
		db.Close()
		t.Fatal("actual PostgreSQL backup command failed: ", strings.ReplaceAll(string(out), base, "[private DSN]"))
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	admin, e := store.Open(ctx, "postgres", base)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = admin.DB.Exec("DROP SCHEMA " + schema + " CASCADE"); e != nil {
		admin.Close()
		t.Fatal("isolated restore schema reset failed")
	}
	admin.Close()
	cmd = exec.CommandContext(ctx, restore, "--exit-on-error", "--no-owner", "--no-acl", "--dbname", base, backup)
	cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH=/tmp/subshare-pg-tools/usr/lib/x86_64-linux-gnu")
	out, e = cmd.CombinedOutput()
	if e != nil {
		t.Fatal("actual PostgreSQL restore command failed: ", strings.ReplaceAll(string(out), base, "[private DSN]"))
	}
	db, e = store.Open(ctx, "postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = db.Ready(ctx); e != nil {
		t.Fatal(e)
	}
	var balance int64
	var version int64
	var price, obs, samples int
	var mappings int
	if e = db.QueryRow(ctx, "SELECT balance_nanos FROM wallets WHERE user_id='root'").Scan(&balance); e != nil || balance != 987654321 {
		t.Fatal(balance, e)
	}
	if e = db.QueryRow(ctx, "SELECT version FROM upstream_credentials WHERE id='cred'").Scan(&version); e != nil || version != 4 {
		t.Fatal(version, e)
	}
	for q, p := range map[string]*int{"SELECT count(*) FROM pricing_catalogs WHERE hash='restore-price'": &price, "SELECT count(*) FROM quota_observations": &obs, "SELECT count(*) FROM estimator_samples": &samples} {
		if e = db.QueryRow(ctx, q).Scan(p); e != nil {
			t.Fatal(e)
		}
	}
	if e = db.QueryRow(ctx, "SELECT count(*) FROM model_mappings WHERE native='native-fixture'").Scan(&mappings); e != nil {
		t.Fatal(e)
	}
	if price != 1 || mappings != 1 || obs != 1 || samples != 1 {
		t.Fatal(price, mappings, obs, samples)
	}
	t.Log("actual PostgreSQL16.16 pg_dump/pg_restore recovered wallet, credential version, immutable prices and quota/sample history; required actual PG, no SQLite substitution")
}
func splitTestDSN(t *testing.T, dsn string) (string, string) {
	t.Helper()
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, e := url.Parse(dsn)
		if e != nil {
			t.Fatal("invalid private test connection")
		}
		q := u.Query()
		schema := q.Get("search_path")
		q.Del("search_path")
		u.RawQuery = q.Encode()
		return u.String(), schema
	}
	i := strings.LastIndex(dsn, " search_path=")
	if i < 0 {
		t.Fatal("private test schema missing")
	}
	schema := strings.TrimSpace(dsn[i+len(" search_path="):])
	if !regexp.MustCompile(`^ss_test_[0-9a-f]{32}$`).MatchString(schema) {
		t.Fatal("unsafe temporary schema identifier")
	}
	return dsn[:i], schema
}
func pgTool(name string) string {
	p := filepath.Join("/tmp/subshare-pg-tools/usr/lib/postgresql/16/bin", name)
	if _, e := os.Stat(p); e == nil {
		return p
	}
	return name
}

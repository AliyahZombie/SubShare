package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestSQLiteBackupRestore(t *testing.T) {
	ctx := context.Background()
	src := testutil.Attempt(t, "sqlite")
	if _, e := src.DB.Exec("INSERT INTO pricing_catalogs(hash,source,fetched_at,raw_json,parsed_json) VALUES('restore-price','fixture',1,'{}','{}')"); e != nil {
		t.Fatal(e)
	}
	if _, e := src.DB.Exec("INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES('restore-observation','credential',1,'restore',1,1,'success','','fixture','{}','[]')"); e != nil {
		t.Fatal(e)
	}
	if _, e := src.DB.Exec("INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES('restore-sample','credential','Gemini','five','reset',1,'{}')"); e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	backup := filepath.Join(dir, "state.backup.db")
	if e := src.BackupSQLite(ctx, backup); e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(backup)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("backup permission", e)
	}
	if e := src.BackupSQLite(ctx, backup); e == nil {
		t.Fatal("overwrote existing backup")
	}
	if e := src.BackupSQLite(ctx, filepath.Join(os.TempDir(), "subshare-not-private.db")); e == nil {
		t.Fatal("accepted public backup directory")
	}
	destPath := filepath.Join(dir, "restored.db")
	dst, e := store.Open(ctx, "sqlite", destPath)
	if e != nil {
		t.Fatal(e)
	}
	if e = dst.RestoreSQLite(ctx, backup); e != nil {
		t.Fatal(e)
	}
	if e = dst.Ready(ctx); e != nil {
		t.Fatal(e)
	}
	var balance int64
	var credVersion int64
	var price, observations, samples int
	if e = dst.QueryRow(ctx, "SELECT balance_nanos FROM wallets WHERE user_id='user'").Scan(&balance); e != nil || balance != 1000000000 {
		t.Fatal(balance, e)
	}
	if e = dst.QueryRow(ctx, "SELECT version FROM upstream_credentials WHERE id='credential'").Scan(&credVersion); e != nil || credVersion != 1 {
		t.Fatal(credVersion, e)
	}
	for q, p := range map[string]*int{"SELECT count(*) FROM pricing_catalogs WHERE hash='restore-price'": &price, "SELECT count(*) FROM quota_observations": &observations, "SELECT count(*) FROM estimator_samples": &samples} {
		if e = dst.QueryRow(ctx, q).Scan(p); e != nil {
			t.Fatal(e)
		}
	}
	if price != 1 || observations != 1 || samples != 1 {
		t.Fatal(price, observations, samples)
	}
	t.Log("actual on-disk SQLite online backup restored wallet, credential version, immutable price and quota/sample history; private mode and existing path checks passed")
}

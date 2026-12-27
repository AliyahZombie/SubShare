// Package testutil creates disposable databases/schemas, never production data.
package testutil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/store"
)

// DSN creates an isolated test location. Never include its return in test logs.
func DSN(t *testing.T, dialect string) string {
	t.Helper()
	if dialect == "sqlite" {
		return filepath.Join(t.TempDir(), "test.db")
	}
	dsn := os.Getenv("SUBSHARE_TEST_POSTGRES")
	if dsn == "" {
		if os.Getenv("SUBSHARE_REQUIRE_POSTGRES") == "1" {
			t.Fatal("SUBSHARE_TEST_POSTGRES required")
		}
		t.Skip("real PostgreSQL not configured; set SUBSHARE_TEST_POSTGRES")
	}
	ctx := context.Background()
	admin, e := store.Open(ctx, "postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	schema := "ss_test_" + store.ID()
	if _, e = admin.DB.ExecContext(ctx, "CREATE SCHEMA "+schema); e != nil {
		admin.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if _, e := admin.DB.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); e != nil {
			t.Error("test schema cleanup failed")
		}
		admin.Close()
	})
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return withSearchPath(dsn, schema)
	}
	return dsn + " search_path=" + schema
}
func Open(t *testing.T, dialect string) *store.Store {
	t.Helper()
	s, e := store.Open(context.Background(), dialect, DSN(t, dialect))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

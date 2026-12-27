package store_test

import (
	"context"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentMigrate(t *testing.T)         { concurrentMigrate(t, "sqlite") }
func TestPostgresConcurrentMigrate(t *testing.T) { concurrentMigrate(t, "postgres") }
func concurrentMigrate(t *testing.T, dialect string) {
	s := testutil.Open(t, dialect)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.Migrate(context.Background()) }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}
func TestMigrateTwoSQLiteHandles(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "two.db")
	a, e := store.Open(ctx, "sqlite", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := store.Open(ctx, "sqlite", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, s := range []*store.Store{a, b} {
		wg.Add(1)
		go func(s *store.Store) { defer wg.Done(); errs <- s.Migrate(ctx) }(s)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}

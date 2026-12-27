package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func checkStore(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if s.Ready(ctx) == nil {
		t.Fatal("empty DB ready")
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("rollback")
	err := s.Write(ctx, func(tx *store.Tx) error {
		if _, e := tx.Exec(ctx, "INSERT INTO users(id,username,password_hash,role,created_at) VALUES('rollback','rollback','hash','user',0)"); e != nil {
			return e
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	var n int
	s.QueryRow(ctx, "SELECT count(*) FROM users").Scan(&n)
	if n != 0 {
		t.Fatal("rollback leaked row")
	}
	if err = s.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO wallets(user_id) VALUES('missing')")
		return e
	}); err == nil {
		t.Fatal("FK not enforced")
	}
	if err = s.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO users(id,username,password_hash,role,created_at) VALUES('bad','bad','x','admin',0)")
		return e
	}); err == nil {
		t.Fatal("role constraint missing")
	}
	if dialect == "sqlite" {
		var fk int
		var mode string
		s.QueryRow(ctx, "PRAGMA foreign_keys").Scan(&fk)
		s.QueryRow(ctx, "PRAGMA journal_mode").Scan(&mode)
		if fk != 1 || mode != "wal" {
			t.Fatalf("pragmas %d %s", fk, mode)
		}
	}
	if _, err = s.DB.ExecContext(ctx, "UPDATE schema_migrations SET version=99"); err != nil {
		t.Fatal(err)
	}
	if s.Migrate(ctx) == nil || s.Ready(ctx) == nil {
		t.Fatal("accepted newer schema")
	}
	if _, err = s.DB.ExecContext(ctx, "UPDATE schema_migrations SET version=1,checksum='corrupted'"); err != nil {
		t.Fatal(err)
	}
	if s.Migrate(ctx) == nil || s.Ready(ctx) == nil {
		t.Fatal("accepted corrupted checksum")
	}
}
func TestMigrateConstraintsRollback(t *testing.T)         { checkStore(t, "sqlite") }
func TestPostgresMigrateConstraintsRollback(t *testing.T) { checkStore(t, "postgres") }
func TestMissingInstallationLock(t *testing.T)            { missingLock(t, "sqlite") }
func TestPostgresMissingInstallationLock(t *testing.T)    { missingLock(t, "postgres") }
func missingLock(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := s.DB.ExecContext(ctx, "DELETE FROM installation_lock"); e != nil {
		t.Fatal(e)
	}
	called := false
	if e := s.Write(ctx, func(tx *store.Tx) error { called = true; return nil }); e == nil || called {
		t.Fatal("executed without DB lock")
	}
	if s.Ready(ctx) == nil {
		t.Fatal("ready without DB lock")
	}
}

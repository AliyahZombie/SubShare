// Package store owns database dialects, migrations and transaction boundaries.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

type Store struct {
	DB      *sql.DB
	Dialect string
	DSN     string
}
type Tx struct {
	*sql.Tx
	store *Store
}

func Open(ctx context.Context, dialect, dsn string) (*Store, error) {
	driver := dialect
	switch dialect {
	case "postgres":
		driver = "pgx"
	case "sqlite":
		// Applied on every connection. A single handle is suitable for this portable,
		// single-server backend; SQLite's writer lock also covers other processes.
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn += sep + "_pragma=" + url.QueryEscape("foreign_keys(1)") + "&_pragma=" + url.QueryEscape("busy_timeout(10000)") + "&_pragma=" + url.QueryEscape("journal_mode(WAL)") + "&_txlock=immediate"
	default:
		return nil, fmt.Errorf("store.Open: unsupported database driver %q (expected sqlite or postgres)", dialect)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("store.Open: failed to open %s database driver %q: %w", dialect, driver, err)
	}
	if dialect == "sqlite" {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(12)
	}
	s := &Store{DB: db, Dialect: dialect, DSN: dsn}
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store.Open: %s database ping failed: %w", dialect, err)
	}
	return s, nil
}
func (s *Store) Close() error { return s.DB.Close() }
func (s *Store) SQL(q string) string {
	if s.Dialect != "postgres" {
		return q
	}
	var b strings.Builder
	n := 1
	// Queries are fixed repository SQL; '?' never occurs inside a SQL literal.
	for _, r := range q {
		if r == '?' {
			fmt.Fprintf(&b, "$%d", n)
			n++
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func (s *Store) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return s.DB.QueryRowContext(ctx, s.SQL(q), args...)
}
func (s *Store) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.DB.QueryContext(ctx, s.SQL(q), args...)
}
func (t *Tx) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, t.store.SQL(q), args...)
}
func (t *Tx) Row(ctx context.Context, q string, args ...any) *sql.Row {
	return t.Tx.QueryRowContext(ctx, t.store.SQL(q), args...)
}
func (t *Tx) Rows(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(ctx, t.store.SQL(q), args...)
}

// Read runs a read-only transaction without acquiring the installation write lock.
func (s *Store) Read(ctx context.Context, fn func(*Tx) error) error {
	raw, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer raw.Rollback()
	if err = fn(&Tx{Tx: raw, store: s}); err != nil {
		return err
	}
	return raw.Commit()
}

// Write serializes installation mutations in the database, including competing
// service processes. Later high-volume paths can use finer PostgreSQL row locks.
// Callbacks must not do network I/O. An error always rolls back the whole unit.
func (s *Store) Write(ctx context.Context, fn func(*Tx) error) error {
	raw, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer raw.Rollback()
	t := &Tx{Tx: raw, store: s}
	result, err := t.Exec(ctx, "UPDATE installation_lock SET marker=marker WHERE id=1")
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("store.Write: installation_lock row id=1 missing (affected=%d); run subshare-server migrate", count)
	}
	if err = fn(t); err != nil {
		return err
	}
	return raw.Commit()
}
func ID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("secure random unavailable")
	}
	return hex.EncodeToString(b[:])
}

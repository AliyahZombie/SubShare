package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

//go:embed migrations/001_sqlite.sql
var sqliteSchema string

//go:embed migrations/001_postgres.sql
var postgresSchema string

//go:embed migrations/002_sqlite.sql
var sqliteSchema2 string

//go:embed migrations/002_postgres.sql
var postgresSchema2 string

//go:embed migrations/003_sqlite.sql
var sqliteSchema3 string

//go:embed migrations/003_postgres.sql
var postgresSchema3 string

//go:embed migrations/004_sqlite.sql
var sqliteSchema4 string

//go:embed migrations/004_postgres.sql
var postgresSchema4 string

//go:embed migrations/005_sqlite.sql
var sqliteSchema5 string

//go:embed migrations/005_postgres.sql
var postgresSchema5 string

//go:embed migrations/006_sqlite.sql
var sqliteSchema6 string

//go:embed migrations/006_postgres.sql
var postgresSchema6 string

//go:embed migrations/007_sqlite.sql
var sqliteSchema7 string

//go:embed migrations/007_postgres.sql
var postgresSchema7 string

//go:embed migrations/008_sqlite.sql
var sqliteSchema8 string

//go:embed migrations/008_postgres.sql
var postgresSchema8 string

//go:embed migrations/009_sqlite.sql
var sqliteSchema9 string

//go:embed migrations/009_postgres.sql
var postgresSchema9 string

//go:embed migrations/010_sqlite.sql
var sqliteSchema10 string

//go:embed migrations/010_postgres.sql
var postgresSchema10 string

//go:embed migrations/011_sqlite.sql
var sqliteSchema11 string

//go:embed migrations/011_postgres.sql
var postgresSchema11 string

//go:embed migrations/012_sqlite.sql
var sqliteSchema12 string

//go:embed migrations/012_postgres.sql
var postgresSchema12 string

//go:embed migrations/013_sqlite.sql
var sqliteSchema13 string

//go:embed migrations/013_postgres.sql
var postgresSchema13 string

const SchemaVersion = 13

func (s *Store) schema13() string {
	if s.Dialect == "postgres" {
		return postgresSchema13
	}
	return sqliteSchema13
}

func (s *Store) schema12() string {
	if s.Dialect == "postgres" {
		return postgresSchema12
	}
	return sqliteSchema12
}

func (s *Store) schema11() string {
	if s.Dialect == "postgres" {
		return postgresSchema11
	}
	return sqliteSchema11
}

func (s *Store) schema10() string {
	if s.Dialect == "postgres" {
		return postgresSchema10
	}
	return sqliteSchema10
}

func (s *Store) schema9() string {
	if s.Dialect == "postgres" {
		return postgresSchema9
	}
	return sqliteSchema9
}

func (s *Store) schema8() string {
	if s.Dialect == "postgres" {
		return postgresSchema8
	}
	return sqliteSchema8
}

func (s *Store) schema7() string {
	if s.Dialect == "postgres" {
		return postgresSchema7
	}
	return sqliteSchema7
}

func (s *Store) schema6() string {
	if s.Dialect == "postgres" {
		return postgresSchema6
	}
	return sqliteSchema6
}

func (s *Store) schema5() string {
	if s.Dialect == "postgres" {
		return postgresSchema5
	}
	return sqliteSchema5
}

func (s *Store) schema4() string {
	if s.Dialect == "postgres" {
		return postgresSchema4
	}
	return sqliteSchema4
}
func (s *Store) schemas() []string {
	return []string{s.schema(), s.schema2(), s.schema3(), s.schema4(), s.schema5(), s.schema6(), s.schema7(), s.schema8(), s.schema9(), s.schema10(), s.schema11(), s.schema12(), s.schema13()}
}

func (s *Store) schema3() string {
	if s.Dialect == "postgres" {
		return postgresSchema3
	}
	return sqliteSchema3
}

func (s *Store) schema2() string {
	if s.Dialect == "postgres" {
		return postgresSchema2
	}
	return sqliteSchema2
}
func digestSchema(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }

func (s *Store) schema() string {
	if s.Dialect == "postgres" {
		return postgresSchema
	}
	return sqliteSchema
}
func (s *Store) checksum() string {
	return digestSchema(strings.Join(s.schemas(), ""))
}
func (s *Store) Migrate(ctx context.Context) (result error) {
	// Rebuilding the referenced SQLite parent requires disabling FK enforcement
	// before BEGIN, on the very connection which owns the migration transaction.
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if s.Dialect == "sqlite" {
		if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
			return err
		}
		defer func() {
			_, restore := conn.ExecContext(context.Background(), "PRAGMA foreign_keys=ON")
			result = errors.Join(result, restore)
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if s.Dialect == "postgres" {
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(731274338)"); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (id INTEGER PRIMARY KEY CHECK (id=1), version INTEGER NOT NULL, checksum TEXT NOT NULL)"); err != nil {
		return err
	}
	var version int
	var checksum string
	err = tx.QueryRowContext(ctx, "SELECT version,checksum FROM schema_migrations WHERE id=1").Scan(&version, &checksum)

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	exists := err == nil
	schemas := s.schemas()
	if exists && (version < 1 || version > SchemaVersion || checksum != digestSchema(strings.Join(schemas[:min(max(version, 0), SchemaVersion)], ""))) {
		return fmt.Errorf("store.Migrate: schema version/checksum mismatch (recorded version=%d, supported=%d)", version, SchemaVersion)
	}
	if !exists {
		version = 0
	}
	for n := version; n < SchemaVersion; n++ {
		if _, err = tx.ExecContext(ctx, schemas[n]); err != nil {
			return fmt.Errorf("store.Migrate: executing migration %03d (%s) failed: %w", n+1, s.Dialect, err)
		}
	}
	if exists {
		_, err = tx.ExecContext(ctx, s.SQL("UPDATE schema_migrations SET version=?,checksum=? WHERE id=1"), SchemaVersion, s.checksum())
	} else {
		_, err = tx.ExecContext(ctx, s.SQL("INSERT INTO schema_migrations(id,version,checksum) VALUES(1,?,?)"), SchemaVersion, s.checksum())
	}
	if err != nil {
		return err
	}
	if s.Dialect == "sqlite" {
		rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			return err
		}
		invalid := rows.Next()
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if invalid {
			return fmt.Errorf("store.Migrate: SQLite PRAGMA foreign_key_check reported constraint violations after migrating to schema %d", SchemaVersion)
		}
	}
	return tx.Commit()
}
func (s *Store) Ready(ctx context.Context) error {
	if err := s.DB.PingContext(ctx); err != nil {
		return fmt.Errorf("store.Ready: database ping failed: %w", err)
	}
	var version int
	var checksum string
	if err := s.QueryRow(ctx, "SELECT version,checksum FROM schema_migrations WHERE id=1").Scan(&version, &checksum); err != nil {
		return fmt.Errorf("store.Ready: read schema_migrations failed (database may be unmigrated): %w", err)
	}
	if version != SchemaVersion || checksum != s.checksum() {
		return fmt.Errorf("store.Ready: schema version/checksum mismatch (db version=%d, expected=%d)", version, SchemaVersion)
	}
	var count int
	if err := s.QueryRow(ctx, "SELECT count(*) FROM installation_lock WHERE id=1").Scan(&count); err != nil {
		return fmt.Errorf("store.Ready: query installation_lock failed: %w", err)
	}
	if count != 1 {
		return fmt.Errorf("store.Ready: installation_lock row id=1 missing (count=%d)", count)
	}
	return nil
}

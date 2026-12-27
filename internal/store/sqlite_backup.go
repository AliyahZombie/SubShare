package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"
)

type sqliteBackupConn interface {
	NewBackup(string) (*sqlite.Backup, error)
	NewRestore(string) (*sqlite.Backup, error)
}

func secureParent(path string) error {
	parent := filepath.Dir(path)
	st, e := os.Stat(parent)
	if e != nil {
		return fmt.Errorf("store.secureParent: stat parent directory %q failed: %w", parent, e)
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("store.secureParent: directory %q must be a private directory with mode 0700 (got %s)", parent, st.Mode())
	}
	return nil
}
func (s *Store) sqlitePath() (string, error) {
	dsn := s.DSN
	if strings.HasPrefix(dsn, "file:") {
		u, e := url.Parse(dsn)
		if e != nil {
			return "", fmt.Errorf("store.sqlitePath: invalid file URI DSN: %w", e)
		}
		dsn = u.Path
	} else {
		dsn = strings.SplitN(dsn, "?", 2)[0]
	}
	if dsn == ":memory:" || dsn == "" {
		return "", fmt.Errorf("store.sqlitePath: file-backed SQLite database is required (got %q)", dsn)
	}
	return filepath.Abs(dsn)
}
func sqliteURI(path string) string {
	u := url.URL{Path: filepath.ToSlash(path)}
	return "file:" + u.EscapedPath()
}

// BackupSQLite takes an online consistent SQLite snapshot. The destination's
// parent must be private so the database is never visible with ambient perms.
func (s *Store) BackupSQLite(ctx context.Context, destination string) error {
	if s.Dialect != "sqlite" {
		return fmt.Errorf("store.BackupSQLite: requested SQLite backup on %q database", s.Dialect)
	}
	dst, e := filepath.Abs(destination)
	if e != nil {
		return e
	}
	src, e := s.sqlitePath()
	if e != nil {
		return e
	}
	if src == dst {
		return fmt.Errorf("store.BackupSQLite: backup destination %q must differ from active database path", dst)
	}
	if e = secureParent(dst); e != nil {
		return e
	}
	// Reserve the final path privately and atomically before SQLite opens it.
	file, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		if errors.Is(e, os.ErrExist) {
			return fmt.Errorf("store.BackupSQLite: backup destination %q already exists", dst)
		}
		return fmt.Errorf("store.BackupSQLite: create backup file %q failed: %w", dst, e)
	}
	if e = file.Close(); e != nil {
		_ = os.Remove(dst)
		return e
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(dst)
		}
	}()
	conn, e := s.DB.Conn(ctx)
	if e != nil {
		return e
	}
	defer conn.Close()
	var backup *sqlite.Backup
	e = conn.Raw(func(raw any) error {
		c, ok := raw.(sqliteBackupConn)
		if !ok {
			return fmt.Errorf("store.BackupSQLite: underlying SQLite connection driver does not expose online backup API")
		}
		var er error
		backup, er = c.NewBackup(sqliteURI(dst))
		return er
	})
	if e != nil {
		return e
	}
	finished := false
	defer func() {
		if !finished {
			_ = backup.Finish()
		}
	}()
	for {
		more, er := backup.Step(-1)
		if er != nil {
			return er
		}
		if !more {
			break
		}
	}
	if e = backup.Finish(); e != nil {
		return e
	}
	finished = true
	if e = os.Chmod(dst, 0600); e != nil {
		return e
	}
	complete = true
	return nil
}

// RestoreSQLite restores a previously verified snapshot into an open SQLite
// store. Production runs this only in maintenance mode with the service stopped.
func (s *Store) RestoreSQLite(ctx context.Context, source string) error {
	if s.Dialect != "sqlite" {
		return fmt.Errorf("store.RestoreSQLite: requested SQLite restore on %q database", s.Dialect)
	}
	src, e := filepath.Abs(source)
	if e != nil {
		return e
	}
	databasePath, e := s.sqlitePath()
	if e != nil {
		return e
	}
	if databasePath == src {
		return fmt.Errorf("store.RestoreSQLite: restore source %q must differ from active database path", src)
	}
	if e = secureParent(src); e != nil {
		return e
	}
	st, e := os.Stat(src)
	if e != nil {
		return fmt.Errorf("store.RestoreSQLite: stat restore source %q failed: %w", src, e)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("store.RestoreSQLite: restore source %q must be a private regular file with mode 0600/0400 (got %s)", src, st.Mode())
	}
	conn, e := s.DB.Conn(ctx)
	if e != nil {
		return e
	}
	defer conn.Close()
	var backup *sqlite.Backup
	e = conn.Raw(func(raw any) error {
		c, ok := raw.(sqliteBackupConn)
		if !ok {
			return fmt.Errorf("store.RestoreSQLite: underlying SQLite connection driver does not expose online restore API")
		}
		var er error
		backup, er = c.NewRestore(sqliteURI(src))
		return er
	})
	if e != nil {
		return e
	}
	finished := false
	defer func() {
		if !finished {
			_ = backup.Finish()
		}
	}()
	for {
		more, er := backup.Step(-1)
		if er != nil {
			return er
		}
		if !more {
			break
		}
	}
	e = backup.Finish()
	finished = true
	return e
}

// Package nativeprofile journals a temporary change to one native credential
// file. Multiple concurrent sessions sharing the same managed profile are
// reference-counted with OS-enforced per-session locks; the original file is
// restored only when the final active session exits (or on recovery after a
// crash).
package nativeprofile

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

const limit = 1 << 20
const sessionsDirName = "sessions"

type journal struct {
	Version  int    `json:"version"`
	Path     string `json:"path"`
	Existed  bool   `json:"existed"`
	Original string `json:"original_sha256"`
	Managed  string `json:"managed_sha256"`
}

type Lease struct {
	dir         *privatefs.Dir
	root        *os.Root
	sessionLock *os.File
	sessionName string
	allowed     []string
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func openRuntimeDir(home, id string) (*os.Root, *privatefs.Dir, error) {
	if !filepath.IsAbs(home) || id == "" || strings.ContainsAny(id, "/\\.") {
		return nil, nil, errors.New("native_profile_root: invalid native runtime home or application identifier")
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, nil, fmt.Errorf("native_profile_home: cannot open native user home: %w", err)
	}
	info, err := root.Lstat(".subshare")
	if errors.Is(err, os.ErrNotExist) {
		if err = root.Mkdir(".subshare", 0700); err != nil {
			root.Close()
			return nil, nil, err
		}
		info, err = root.Lstat(".subshare")
	}
	if err != nil || !info.IsDir() {
		root.Close()
		return nil, nil, errors.New("native_runtime_directory: native runtime parent must be an ordinary directory")
	}
	d, err := privatefs.Open(filepath.Join(home, ".subshare", "native-runtime-"+id))
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, d, nil
}

func ensureSessionsDir(d *privatefs.Dir) (string, error) {
	st, err := d.Root.Lstat(sessionsDirName)
	if errors.Is(err, os.ErrNotExist) {
		if err = d.Root.Mkdir(sessionsDirName, 0700); err != nil {
			return "", err
		}
		st, err = d.Root.Lstat(sessionsDirName)
	}
	if err != nil || !st.IsDir() {
		return "", errors.New("native_runtime_sessions: native runtime sessions directory is invalid")
	}
	return filepath.Join(d.Path, sessionsDirName), nil
}

// countLiveSessions scans per-session lock files, removes stale unlocked lock
// files left by crashed processes, and returns the number of currently active
// sessions (excluding skipName if non-empty). Must be called while holding
// d.Lock().
func countLiveSessions(d *privatefs.Dir, skipName string) (int, error) {
	sessPath := filepath.Join(d.Path, sessionsDirName)
	entries, err := os.ReadDir(sessPath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	live := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".lock") || name == skipName {
			continue
		}
		p := filepath.Join(sessPath, name)
		lock, ok, err := privatefs.TryLockFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, err
		}
		if !ok {
			live++
			continue
		}
		privatefs.UnlockFile(lock)
		_ = os.Remove(p)
	}
	return live, nil
}

// Acquire joins the reference-counted native runtime session pool for id.
// Multiple concurrent CLI/TUI sessions may hold leases simultaneously; the
// underlying native credential file is restored only after the final active
// lease closes.
func Acquire(home, id string, allowed []string) (*Lease, error) {
	return acquireLease(home, id, allowed, false)
}

// AcquireExclusive acquires a lease only when no other native session is active.
// Used for explicit crash recovery so an active session is never disrupted.
func AcquireExclusive(home, id string, allowed []string) (*Lease, error) {
	return acquireLease(home, id, allowed, true)
}

func acquireLease(home, id string, allowed []string, exclusive bool) (*Lease, error) {
	root, d, err := openRuntimeDir(home, id)
	if err != nil {
		return nil, err
	}
	unlock, err := d.Lock()
	if err != nil {
		d.Close()
		root.Close()
		return nil, err
	}
	defer unlock()

	sessPath, err := ensureSessionsDir(d)
	if err != nil {
		d.Close()
		root.Close()
		return nil, err
	}
	live, err := countLiveSessions(d, "")
	if err != nil {
		d.Close()
		root.Close()
		return nil, err
	}
	if exclusive && live > 0 {
		d.Close()
		root.Close()
		return nil, errors.New("native_session_busy: another native session is active for this application")
	}

	l := &Lease{dir: d, root: root, allowed: allowed}
	if live == 0 {
		if err := l.restoreLocked(); err != nil {
			d.Close()
			root.Close()
			return nil, err
		}
	}

	name := "s-" + rand.Text() + ".lock"
	lockFile, ok, err := privatefs.TryLockFile(filepath.Join(sessPath, name))
	if err != nil || !ok {
		d.Close()
		root.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("native_session_lock: failed acquiring per-session runtime lock")
	}
	l.sessionLock = lockFile
	l.sessionName = name
	return l, nil
}

// ActiveJournal reports whether a managed credential swap is currently active
// (prepared by another concurrent session).
func (l *Lease) ActiveJournal() (bool, error) {
	unlock, err := l.dir.Lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	_, err = l.dir.Root.Lstat("session.json")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (l *Lease) tokenDir(path string, create bool) (*os.Root, error) {
	if !slices.Contains(l.allowed, path) || !filepath.IsLocal(path) || filepath.ToSlash(path) != strings.TrimPrefix(filepath.ToSlash(filepath.Clean(path)), "./") {
		return nil, errors.New("native_profile_path: credential path does not belong to the selected application")
	}
	parent := filepath.Dir(path)
	current := ""
	for _, part := range strings.Split(filepath.ToSlash(parent), "/") {
		current = filepath.Join(current, part)
		st, err := l.root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = l.root.Mkdir(current, 0700); err != nil {
				return nil, err
			}
			st, err = l.root.Lstat(current)
		}
		if err != nil || !st.IsDir() {
			return nil, errors.New("native_profile_directory: credential parent is missing or is a link")
		}
	}
	return l.root.OpenRoot(parent)
}

func read(dir *os.Root, name string) ([]byte, bool, error) {
	st, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, false, errors.New("native_profile_read: native credential file must be a bounded regular file")
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit {
		return nil, false, errors.New("native_profile_limit: native credential contents exceed the size limit")
	}
	return b, true, nil
}

func write(dir *os.Root, name string, b []byte) error {
	tmp := ".subshare-" + rand.Text() + ".tmp"
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	if err = privatefs.ChmodPrivate(f); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return dir.Rename(tmp, name)
}

func (l *Lease) Prepare(path string, profile []byte) error {
	if len(profile) == 0 || len(profile) > limit || jsonsafe.Validate(profile) != nil {
		return errors.New("native_profile_template: the application adapter supplied an invalid local profile")
	}
	unlock, err := l.dir.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	// If another concurrent session already swapped in the exact same managed
	// profile, share the existing journal without overwriting the original backup.
	if b, err := l.dir.Read("session.json", 8192); err == nil {
		var state journal
		if jsonsafe.Validate(b) != nil || json.Unmarshal(b, &state) != nil || state.Version != 1 || len(state.Managed) != 64 || len(state.Original) != 64 {
			return errors.New("native_journal_invalid: active session journal is invalid and has been preserved before joining")
		}
		if state.Path != path || state.Managed != sum(profile) {
			return errors.New("native_session_busy: another native session is active with a different credential profile")
		}
		dir, err := l.tokenDir(path, true)
		if err != nil {
			return err
		}
		defer dir.Close()
		current, exists, err := read(dir, filepath.Base(path))
		if err != nil {
			return err
		}
		defer clear(current)
		if exists && sum(current) == state.Managed {
			return nil
		}
		if exists && (!state.Existed || sum(current) != state.Original) {
			return errors.New("native_profile_conflict: native sign-in changed before joining active session, original backup preserved")
		}
		if err = write(dir, filepath.Base(path), profile); err != nil {
			return fmt.Errorf("native_profile_write: failed to reapply the managed native profile for concurrent session: %w", err)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	dir, err := l.tokenDir(path, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	original, exists, err := read(dir, filepath.Base(path))
	if err != nil {
		return err
	}
	defer clear(original)
	if exists {
		if err = l.dir.Write("credential.original", original); err != nil {
			return err
		}
	}
	state := journal{Version: 1, Path: path, Existed: exists, Original: sum(original), Managed: sum(profile)}
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err = l.dir.Write("session.json", b); err != nil {
		return err
	}
	if err = write(dir, filepath.Base(path), profile); err != nil {
		// Restore handles both the prepared and committed states.
		return fmt.Errorf("native_profile_write: failed to prepare the native profile: %w", err)
	}
	return nil
}

func (l *Lease) Restore() error {
	unlock, err := l.dir.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	live, err := countLiveSessions(l.dir, l.sessionName)
	if err != nil {
		return err
	}
	if live > 0 {
		return nil
	}
	return l.restoreLocked()
}

func (l *Lease) restoreLocked() error {
	b, err := l.dir.Read("session.json", 8192)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state journal
	if jsonsafe.Validate(b) != nil || json.Unmarshal(b, &state) != nil || state.Version != 1 || len(state.Managed) != 64 || len(state.Original) != 64 {
		return errors.New("native_journal_invalid: native session journal is invalid and has been preserved")
	}
	dir, err := l.tokenDir(state.Path, false)
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(state.Path)
	current, exists, err := read(dir, name)
	if err != nil {
		return err
	}
	defer clear(current)
	unchanged := exists == state.Existed && sum(current) == state.Original
	managed := exists && sum(current) == state.Managed
	if !unchanged && !managed {
		return errors.New("native_profile_conflict: native sign-in changed during the session, original backup preserved")
	}
	if managed {
		if state.Existed {
			original, err := l.dir.Read("credential.original", limit)
			if err != nil || sum(original) != state.Original {
				return errors.New("native_backup_invalid: original native profile backup is missing or does not match")
			}
			defer clear(original)
			if !bytes.Equal(original, current) {
				if err = write(dir, name, original); err != nil {
					return err
				}
			}
		} else if err = dir.Remove(name); err != nil {
			return err
		}
	}
	// Leave the original backup in the private runtime directory until the
	// next prepare so an interrupted journal cleanup still has its evidence.
	return l.dir.Root.Remove("session.json")
}

// Release drops this process's session lock without restoring session.json.
func (l *Lease) Release() error {
	if l.sessionLock != nil {
		privatefs.UnlockFile(l.sessionLock)
		l.sessionLock = nil
	}
	if l.sessionName != "" {
		_ = os.Remove(filepath.Join(l.dir.Path, sessionsDirName, l.sessionName))
		l.sessionName = ""
	}
	return errors.Join(l.root.Close(), l.dir.Close())
}

// Close drops this session's reference and restores the original native
// credential file if no other concurrent sessions remain active.
func (l *Lease) Close() error {
	unlock, lockErr := l.dir.Lock()
	if l.sessionLock != nil {
		privatefs.UnlockFile(l.sessionLock)
		l.sessionLock = nil
	}
	if l.sessionName != "" {
		_ = os.Remove(filepath.Join(l.dir.Path, sessionsDirName, l.sessionName))
		l.sessionName = ""
	}
	var restoreErr error
	if lockErr == nil {
		live, err := countLiveSessions(l.dir, "")
		if err != nil {
			restoreErr = err
		} else if live == 0 {
			restoreErr = l.restoreLocked()
		}
		unlock()
	}
	return errors.Join(lockErr, restoreErr, l.root.Close(), l.dir.Close())
}

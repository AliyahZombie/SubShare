// Package privatefs stores local secrets in a private 0700/0600 directory.
package privatefs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var ErrPrivate = errors.New("private_state_unavailable")

type Dir struct {
	Root *os.Root
	Path string
}

func OpenWithin(root *os.Root, name string) (*Dir, error) {
	parts := strings.Split(filepath.ToSlash(name), "/")
	var current string
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, fmt.Errorf("%w: invalid relative directory segment %q in path %q under %q", ErrPrivate, part, name, root.Name())
		}
		current = filepath.Join(current, part)
		full := filepath.Join(root.Name(), current)
		s, e := root.Lstat(current)
		if e != nil {
			return nil, fmt.Errorf("%w: lstat private subdirectory %q failed: %v", ErrPrivate, full, e)
		}
		if !s.IsDir() {
			return nil, fmt.Errorf("%w: private subdirectory %q is not a directory (mode=%s)", ErrPrivate, full, s.Mode())
		}
		if e = checkSubdirPerm(full, s); e != nil {
			return nil, e
		}
	}
	r, e := root.OpenRoot(name)
	if e != nil {
		return nil, fmt.Errorf("%w: open rooted private subdirectory %q failed: %v", ErrPrivate, filepath.Join(root.Name(), name), e)
	}
	return &Dir{Root: r, Path: filepath.Join(root.Name(), name)}, nil
}

func Open(path string) (*Dir, error) {
	path, e := filepath.Abs(path)
	if e != nil {
		return nil, fmt.Errorf("%w: resolve absolute path for private directory %q failed: %v", ErrPrivate, path, e)
	}
	if e = os.MkdirAll(path, 0700); e != nil {
		return nil, fmt.Errorf("%w: create private directory %q (mode 0700) failed: %v", ErrPrivate, path, e)
	}
	s, e := os.Lstat(path)
	if e != nil {
		return nil, fmt.Errorf("%w: lstat private directory %q failed: %v", ErrPrivate, path, e)
	}
	if !s.IsDir() {
		return nil, fmt.Errorf("%w: private state path %q is not a directory (mode=%s)", ErrPrivate, path, s.Mode())
	}
	if e = checkDirPerm(path, s); e != nil {
		return nil, e
	}
	if e = secureDir(path); e != nil {
		return nil, e
	}
	r, e := os.OpenRoot(path)
	if e != nil {
		return nil, fmt.Errorf("%w: open private directory root %q failed: %v", ErrPrivate, path, e)
	}
	return &Dir{Root: r, Path: path}, nil
}

func (d *Dir) Close() error { return d.Root.Close() }

func (d *Dir) Read(name string, limit int64) ([]byte, error) {
	full := filepath.Join(d.Path, name)
	st, e := d.Root.Lstat(name)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return nil, fmt.Errorf("private file %q does not exist: %w", full, os.ErrNotExist)
		}
		return nil, fmt.Errorf("%w: lstat private file %q failed: %v", ErrPrivate, full, e)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: private file %q must be a regular file (not symlink/dir, mode=%s)", ErrPrivate, full, st.Mode())
	}
	if e = checkFilePerm(full, st); e != nil {
		return nil, e
	}
	f, e := d.Root.Open(name)
	if e != nil {
		return nil, fmt.Errorf("%w: open private file %q failed: %v", ErrPrivate, full, e)
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil {
		return nil, fmt.Errorf("%w: read private file %q failed: %v", ErrPrivate, full, e)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: private file %q exceeds %d-byte size limit", ErrPrivate, full, limit)
	}
	return b, nil
}

// Write atomically replaces name with mode 0600 inside the directory.
func (d *Dir) Write(name string, b []byte) error {
	target := filepath.Join(d.Path, name)
	f, e := os.CreateTemp(d.Path, ".write-*")
	if e != nil {
		return fmt.Errorf("%w: create temporary file in %q for writing %q failed: %v", ErrPrivate, d.Path, target, e)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if e = ChmodPrivate(f); e != nil {
		_ = f.Close()
		return fmt.Errorf("%w: chmod 0600 on temp file %q for %q failed: %v", ErrPrivate, tmp, target, e)
	}
	if _, e = f.Write(b); e != nil {
		_ = f.Close()
		return fmt.Errorf("%w: write %d bytes to temp file %q for %q failed: %v", ErrPrivate, len(b), tmp, target, e)
	}
	if ce := f.Close(); ce != nil {
		return fmt.Errorf("%w: close temp file %q for %q failed: %v", ErrPrivate, tmp, target, ce)
	}
	if e = os.Rename(tmp, target); e != nil {
		return fmt.Errorf("%w: atomic rename %q -> %q failed: %v", ErrPrivate, tmp, target, e)
	}
	return nil
}

func (d *Dir) Lock() (func(), error) {
	lockPath := filepath.Join(d.Path, ".lock")
	f, e := LockFile(lockPath)
	if e != nil {
		return nil, e
	}
	return func() { UnlockFile(f) }, nil
}

func ReadFile(path string, limit int64) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return nil, fmt.Errorf("%w: lstat private file path %q failed: %v", ErrPrivate, path, e)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: private file path %q must be a regular file (mode=%s)", ErrPrivate, path, st.Mode())
	}
	if e = checkFilePerm(path, st); e != nil {
		return nil, e
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, fmt.Errorf("%w: open private file path %q failed: %v", ErrPrivate, path, e)
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil {
		return nil, fmt.Errorf("%w: read private file path %q failed: %v", ErrPrivate, path, e)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: private file path %q exceeds %d-byte read limit", ErrPrivate, path, limit)
	}
	return b, nil
}

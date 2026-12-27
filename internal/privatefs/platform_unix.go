//go:build unix

package privatefs

import (
	"fmt"
	"os"
	"syscall"
)

func checkDirPerm(path string, st os.FileInfo) error {
	if st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%w: private directory %q has insecure permissions %04o (expected 0700; run chmod 0700)", ErrPrivate, path, st.Mode().Perm())
	}
	return nil
}

func checkSubdirPerm(path string, st os.FileInfo) error {
	if st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%w: private subdirectory %q has insecure permissions %04o (expected 0700)", ErrPrivate, path, st.Mode().Perm())
	}
	return nil
}

func checkFilePerm(path string, st os.FileInfo) error {
	if st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%w: private file %q has insecure permissions %04o (expected 0600 or 0400)", ErrPrivate, path, st.Mode().Perm())
	}
	return nil
}

func secureDir(_ string) error {
	return nil
}

// ChmodPrivate sets mode 0600 on Unix; no-op on Windows where directory ACLs govern access.
func ChmodPrivate(f *os.File) error {
	return f.Chmod(0600)
}

// LockFile opens path and acquires a blocking exclusive advisory lock.
func LockFile(path string) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, fmt.Errorf("%w: open exclusive lock file %q failed: %v", ErrPrivate, path, e)
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); e != nil {
		f.Close()
		return nil, fmt.Errorf("%w: acquire exclusive flock on %q failed: %v", ErrPrivate, path, e)
	}
	return f, nil
}

// TryLockFile opens path and tries to acquire a non-blocking exclusive advisory lock.
func TryLockFile(path string) (*os.File, bool, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, false, fmt.Errorf("%w: open non-blocking lock file %q failed: %v", ErrPrivate, path, e)
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		if e == syscall.EWOULDBLOCK {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: acquire non-blocking flock on %q failed: %v", ErrPrivate, path, e)
	}
	return f, true, nil
}

// UnlockFile releases the lock acquired by LockFile or TryLockFile and closes f.
func UnlockFile(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

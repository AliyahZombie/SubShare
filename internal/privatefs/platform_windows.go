//go:build windows

package privatefs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

var (
	winSIDOnce sync.Once
	winSID     string
	winSIDErr  error
	winSIDRe   = regexp.MustCompile(`(?i)S-1-\d+(?:-\d+)+`)
)

func currentWindowsSID() (string, error) {
	winSIDOnce.Do(func() {
		cmd := exec.Command("whoami.exe", "/user", "/fo", "csv", "/nh")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, err := cmd.Output()
		if err != nil {
			winSIDErr = fmt.Errorf("whoami.exe failed: %w", err)
			return
		}
		sid := winSIDRe.FindString(string(out))
		if sid == "" {
			winSIDErr = errors.New("cannot determine current Windows user SID")
			return
		}
		winSID = sid
	})
	return winSID, winSIDErr
}

// secureDir restricts a Windows state directory ACL to the current user SID and SYSTEM,
// stripping inherited permissions (matching the confidentiality boundary on Unix 0700).
func secureDir(path string) error {
	sid, err := currentWindowsSID()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPrivate, err)
	}
	cmd := exec.Command(
		"icacls.exe",
		path,
		"/inheritance:r",
		"/grant:r", "*"+sid+":(OI)(CI)F",
		"/grant:r", "*S-1-5-18:(OI)(CI)F",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: restrict Windows state directory ACL on %q failed: %v (%s)", ErrPrivate, path, err, string(out))
	}
	return nil
}

// Windows uses NTFS ACLs rather than POSIX mode bits.
func checkDirPerm(_ string, _ os.FileInfo) error    { return nil }
func checkSubdirPerm(_ string, _ os.FileInfo) error { return nil }
func checkFilePerm(_ string, _ os.FileInfo) error   { return nil }

// ChmodPrivate is a no-op on Windows where directory ACLs govern file confidentiality.
func ChmodPrivate(_ *os.File) error { return nil }

// LockFile opens path and acquires a blocking exclusive Windows file lock.
func LockFile(path string) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, fmt.Errorf("%w: open exclusive Windows lock file %q failed: %v", ErrPrivate, path, e)
	}
	var ol windows.Overlapped
	if e = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); e != nil {
		f.Close()
		return nil, fmt.Errorf("%w: acquire exclusive file lock on %q failed: %v", ErrPrivate, path, e)
	}
	return f, nil
}

// TryLockFile opens path and tries to acquire a non-blocking exclusive Windows file lock.
func TryLockFile(path string) (*os.File, bool, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, false, fmt.Errorf("%w: open non-blocking Windows lock file %q failed: %v", ErrPrivate, path, e)
	}
	var ol windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if e = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol); e != nil {
		f.Close()
		if errors.Is(e, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: acquire non-blocking file lock on %q failed: %v", ErrPrivate, path, e)
	}
	return f, true, nil
}

// UnlockFile releases the Windows file lock and closes f.
func UnlockFile(f *os.File) {
	if f == nil {
		return
	}
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	_ = f.Close()
}

package privatefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestReadRejectsRelativeSymlinkInsideRoot(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "private"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err = d.Write("regular", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"regular", "missing"} {
		if err = d.Root.Symlink(target, "link"); err != nil {
			// Windows may require Developer Mode or explicit symlink privileges.
			const errorPrivilegeNotHeld = syscall.Errno(1314)
			if runtime.GOOS == "windows" && errors.Is(err, errorPrivilegeNotHeld) {
				t.Skipf("cannot create symlink fixture: %v", err)
			}
			t.Fatal(err)
		}
		if _, err = d.Read("link", 64); !errors.Is(err, ErrPrivate) {
			t.Fatalf("rooted read of link to %s: %v", target, err)
		}
		if _, err = ReadFile(filepath.Join(d.Path, "link"), 64); !errors.Is(err, ErrPrivate) {
			t.Fatalf("read of link to %s: %v", target, err)
		}
		if err = d.Root.Remove("link"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadRejectsNonRegularPathAndDistinguishesMissingFile(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "private"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err = d.Root.Mkdir("directory", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Read("directory", 64); !errors.Is(err, ErrPrivate) {
		t.Fatalf("rooted read of directory: %v", err)
	}
	if _, err = ReadFile(filepath.Join(d.Path, "directory"), 64); !errors.Is(err, ErrPrivate) {
		t.Fatalf("read of directory: %v", err)
	}
	if _, err = d.Read("missing", 64); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing file must remain distinguishable", err)
	}
}

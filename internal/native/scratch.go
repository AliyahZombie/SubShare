package native

import (
	"bytes"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

func scratchTempBase() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	return "/tmp"
}

// Electron creates filesystem Unix sockets under TMPDIR. A private short root
// keeps sockaddr_un paths bounded even when the control state path is long.
func shortScratch(h *Home) (string, error) {
	base := scratchTempBase()
	path, e := os.MkdirTemp(base, "ss-")
	if e != nil {
		return "", fmt.Errorf("%w: create short scratch temp dir under %q failed: %v", ErrNative, base, e)
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(path)
		}
	}()
	d, e := privatefs.Open(path)
	if e != nil {
		return "", e
	}
	defer d.Close()
	if e = d.Write("owner", []byte(h.Path)); e != nil {
		return "", e
	}
	for _, name := range []string{"tmp", "runtime"} {
		if e = os.Mkdir(filepath.Join(path, name), 0700); e != nil {
			return "", e
		}
	}
	home, e := privatefs.Open(h.Path)
	if e != nil {
		return "", e
	}
	defer home.Close()
	if e = home.Write("scratch", []byte(path)); e != nil {
		return "", e
	}
	ok = true
	return path, nil
}
var scratchBaseNameRe = regexp.MustCompile(`^ss-[0-9]+$`)

func CleanupScratch(home string) {
	parent, e := os.OpenRoot(filepath.Dir(home))
	if e != nil {
		return
	}
	defer parent.Close()
	d, e := privatefs.OpenWithin(parent, filepath.Base(home))
	if e != nil {
		return
	}
	defer d.Close()
	b, e := d.Read("scratch", 4096)
	if e != nil {
		return
	}
	path := strings.TrimSpace(string(b))
	base := scratchTempBase()
	if filepath.Clean(filepath.Dir(path)) != filepath.Clean(base) || !scratchBaseNameRe.MatchString(filepath.Base(path)) {
		return
	}
	tmp, e := os.OpenRoot(base)
	if e != nil {
		return
	}
	defer tmp.Close()
	scratch, e := privatefs.OpenWithin(tmp, filepath.Base(path))
	if e != nil {
		return
	}
	owner, e := scratch.Read("owner", 4096)
	scratch.Close()
	if e == nil && bytes.Equal(owner, []byte(home)) {
		os.RemoveAll(path)
	}
}

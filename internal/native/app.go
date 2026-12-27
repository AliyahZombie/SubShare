package native

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
)

const AppVersion = "2.39.0"
const AppTokenRelative = ".gemini/jetski-standalone-oauth-token"

var ErrApp = errors.New("native_app_unavailable: verify an official Antigravity installation and set SUBSHARE_AGY_APP")

// ResolveAppBundle expands a macOS .app bundle directory to its inner Electron binary.
func ResolveAppBundle(path string) string {
	if runtime.GOOS != "darwin" {
		return path
	}
	clean := filepath.Clean(path)
	if !strings.HasSuffix(strings.ToLower(clean), ".app") {
		return path
	}
	st, err := os.Stat(clean)
	if err != nil || !st.IsDir() {
		return path
	}
	for _, name := range []string{"Antigravity", "antigravity"} {
		cand := filepath.Join(clean, "Contents", "MacOS", name)
		if info, err := os.Stat(cand); err == nil && IsExecutable(info, cand) {
			return cand
		}
	}
	return path
}

func appASARCandidates(execPath string) []string {
	dir := filepath.Dir(execPath)
	cands := []string{
		filepath.Join(dir, "resources", "app.asar"),
	}
	// macOS Electron bundle layout: Foo.app/Contents/MacOS/<bin> -> Foo.app/Contents/Resources/app.asar
	cands = append(cands, filepath.Join(filepath.Dir(dir), "Resources", "app.asar"))
	return cands
}

// AppMetadata reads the bounded ASAR package entry without running Electron or
// loading a profile. Links, unpacked entries and offsets outside the archive fail.
func AppMetadata(executable string) (string, error) {
	executable = ResolveAppBundle(executable)
	path, e := filepath.EvalSymlinks(executable)
	if e != nil || !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: resolve symlinks for executable %q failed: %v", ErrApp, executable, e)
	}
	var f *os.File
	var asarPath string
	var openErr error
	for _, cand := range appASARCandidates(path) {
		file, err := os.Open(cand)
		if err == nil {
			f = file
			asarPath = cand
			break
		}
		if openErr == nil {
			openErr = err
			asarPath = cand
		}
	}
	if f == nil {
		return "", fmt.Errorf("%w: open ASAR archive %q failed: %v", ErrApp, asarPath, openErr)
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("%w: ASAR archive %q is not a regular file", ErrApp, asarPath)
	}
	var h [16]byte
	if _, e = io.ReadFull(f, h[:]); e != nil {
		return "", fmt.Errorf("%w: read 16-byte ASAR header from %q failed: %v", ErrApp, asarPath, e)
	}
	size := int64(binary.LittleEndian.Uint32(h[4:8]))
	n := int64(binary.LittleEndian.Uint32(h[12:16]))
	if binary.LittleEndian.Uint32(h[:4]) != 4 || size < 8 || size > 16<<20 || n < 2 || n > size-8 || 8+size > st.Size() {
		return "", fmt.Errorf("%w: ASAR archive %q has invalid header geometry (size=%d, json_len=%d, file_size=%d)", ErrApp, asarPath, size, n, st.Size())
	}
	header := make([]byte, n)
	if _, e = io.ReadFull(f, header); e != nil {
		return "", fmt.Errorf("%w: read ASAR index JSON from %q failed: %v", ErrApp, asarPath, e)
	}
	var index struct {
		Files map[string]struct {
			Offset   string `json:"offset"`
			Size     int64  `json:"size"`
			Link     string `json:"link"`
			Unpacked bool   `json:"unpacked"`
		} `json:"files"`
	}
	if jsonsafe.Validate(header) != nil || json.Unmarshal(header, &index) != nil {
		return "", fmt.Errorf("%w: ASAR index JSON in %q failed validation or decoding", ErrApp, asarPath)
	}
	entry, ok := index.Files["package.json"]
	offset, e := strconv.ParseInt(entry.Offset, 10, 64)
	if !ok || e != nil || offset < 0 || entry.Size < 1 || entry.Size > 65536 || entry.Link != "" || entry.Unpacked || offset > st.Size()-(8+size) || entry.Size > st.Size()-(8+size+offset) {
		return "", fmt.Errorf("%w: ASAR %q package.json entry is missing, linked, unpacked, or out of bounds", ErrApp, asarPath)
	}
	b := make([]byte, entry.Size)
	if _, e = f.ReadAt(b, 8+size+offset); e != nil {
		return "", fmt.Errorf("%w: read package.json bytes from ASAR %q failed: %v", ErrApp, asarPath, e)
	}
	var pkg struct{ Name, Version string }
	if jsonsafe.Validate(b) != nil || json.Unmarshal(b, &pkg) != nil || pkg.Name != "antigravity" || (pkg.Version == "" || len(pkg.Version) > 80) {
		return "", fmt.Errorf("%w: ASAR %q package.json is invalid or not package \"antigravity\" (got name=%q, version=%q)", ErrApp, asarPath, pkg.Name, pkg.Version)
	}
	return pkg.Version, nil
}

func ResolveApp(path string) (string, error) {
	if path == "" {
		switch runtime.GOOS {
		case "windows":
			for _, name := range []string{"Antigravity.exe", "antigravity.exe", "antigravity"} {
				if p, err := exec.LookPath(name); err == nil {
					path = p
					break
				}
			}
			if path == "" {
				var cands []string
				if local := os.Getenv("LOCALAPPDATA"); local != "" {
					cands = append(cands, filepath.Join(local, "Programs", "Antigravity", "Antigravity.exe"))
				}
				if pf := os.Getenv("ProgramFiles"); pf != "" {
					cands = append(cands, filepath.Join(pf, "Antigravity", "Antigravity.exe"))
				}
				for _, c := range cands {
					if info, err := os.Stat(c); err == nil && IsExecutable(info, c) {
						path = c
						break
					}
				}
			}
		case "darwin":
			if p, err := exec.LookPath("antigravity"); err == nil {
				path = p
			} else {
				home, _ := os.UserHomeDir()
				cands := []string{"/Applications/Antigravity.app/Contents/MacOS/Antigravity"}
				if home != "" {
					cands = append(cands, filepath.Join(home, "Applications", "Antigravity.app", "Contents", "MacOS", "Antigravity"))
				}
				for _, c := range cands {
					if info, err := os.Stat(c); err == nil && IsExecutable(info, c) {
						path = c
						break
					}
				}
			}
		default:
			if p, err := exec.LookPath("antigravity"); err == nil {
				path = p
			}
		}
		if path == "" {
			return "", fmt.Errorf("%w: \"antigravity\" executable not found in PATH or standard install locations and SUBSHARE_AGY_APP is unset", ErrApp)
		}
	}
	path = ResolveAppBundle(path)
	path, e := filepath.Abs(path)
	if e != nil {
		return "", fmt.Errorf("%w: resolve absolute app path %q failed: %v", ErrApp, path, e)
	}
	path, e = Resolve(path)
	if e != nil {
		return "", fmt.Errorf("%w: app binary check failed: %v", ErrApp, e)
	}
	if _, e = AppMetadata(path); e != nil {
		return "", e
	}
	return path, nil
}

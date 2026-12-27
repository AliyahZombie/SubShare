package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/native"
)

// This is the fingerprint of the single, fixed, nonfunctional placeholder
// shipped by SubShare v1. Never take a fingerprint or a path from state.json
// as permission to move an arbitrary file. Backups are never opened.
const oldMarkerDigest = "a6a1eeb4d54e4a7e408cb1bdfb961827381b82e8f21283ef8741cf53053a87ad"
const oldMarkerBytes = 253

var errLegacyMarker = errors.New("legacy_marker: unable to archive the v1 placeholder safely, check file permissions and retry")

func (c *Core) retireLegacyMarker() (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return false, errLegacyMarker
	}
	// An isolated --state-dir must have no side effects in the actual home.
	info, err := os.Lstat(filepath.Join(home, ".subshare"))
	if err != nil || !info.IsDir() {
		return false, nil
	}
	current, err := c.dir.Root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return false, nil
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return false, errLegacyMarker
	}
	defer root.Close()
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(native.TokenRelative)), "/") {
		info, err := root.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil || !info.IsDir() {
			return false, errLegacyMarker
		}
		root, err = root.OpenRoot(part)
		if err != nil {
			return false, errLegacyMarker
		}
		defer root.Close()
	}
	return archiveStaticMarker(root, filepath.Base(native.TokenRelative), oldMarkerDigest)
}

// Only an exact match can be renamed. Any other regular file, including a
// later native sign-in, is left alone. Keep even the retired marker on disk.
func archiveStaticMarker(dir *os.Root, name, fingerprint string) (bool, error) {
	st, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return false, errLegacyMarker
	}
	if st.Size() != oldMarkerBytes {
		return false, nil
	}
	f, err := dir.Open(name)
	if err != nil {
		return false, errLegacyMarker
	}
	opened, statErr := f.Stat()
	h := sha256.New()
	n, readErr := io.Copy(h, io.LimitReader(f, oldMarkerBytes+1))
	if closeErr := f.Close(); statErr != nil || !os.SameFile(opened, st) || readErr != nil || closeErr != nil {
		return false, errLegacyMarker
	}
	if n != oldMarkerBytes || hex.EncodeToString(h.Sum(nil)) != fingerprint {
		return false, nil
	}
	current, err := dir.Lstat(name)
	if err != nil || !os.SameFile(st, current) || current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime()) {
		return false, errLegacyMarker
	}
	if err := dir.Rename(name, ".subshare-retired-"+rand.Text()+".bak"); err != nil {
		return false, errLegacyMarker
	}
	return true, nil
}

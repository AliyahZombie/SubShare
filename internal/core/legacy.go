package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

// v1 and v2 have independent selections. Recovery retires only the v1
// selection under its original lock. No profile or backup contents belong
// in the desktop bridge, log, or a diagnostic report.
const legacyStateFile = "state.json"

type LegacyStatus struct {
	Pending     bool   `json:"pending"`
	Damaged     bool   `json:"damaged"`
	HasProfiles bool   `json:"has_profiles"`
	HasBackup   bool   `json:"has_backup"`
	Revision    string `json:"revision"`
}

type RecoveryResult struct {
	Status        LegacyStatus `json:"status"`
	Archive       string       `json:"archive"`
	MarkerRetired bool         `json:"marker_retired"`
}

type legacyState struct {
	Active       string `json:"active_profile"`
	Phase        string `json:"phase"`
	LocalExisted bool   `json:"local_existed"`
	Backup       string `json:"backup_sha256"`
	Expected     string `json:"expected_sha256"`
}

type legacySnapshot struct {
	status LegacyStatus
	state  legacyState
	raw    []byte
}

var (
	errLegacyRead    = errors.New("legacy_unreadable: could not safely inspect the old state file, original preserved")
	errLegacyChanged = errors.New("legacy_changed: previous client state changed, review the latest status before retrying")
	errLegacyArchive = errors.New("legacy_archive: cannot save a private backup, original state preserved")
	errLegacySave    = errors.New("legacy_save: unable to finish resetting the old selection, backup retained")
)

// Only check for the presence of v1 server files. Never load their plaintext
// keys, trust an old URL, or import a profile into the current account list.
func (c *Core) hasLegacyProfiles() bool {
	info, err := c.dir.Root.Lstat("profiles")
	if err != nil || !info.IsDir() {
		return false
	}
	profiles, err := c.dir.Root.OpenRoot("profiles")
	if err != nil {
		return false
	}
	defer profiles.Close()
	dir, err := profiles.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(64)
		for _, e := range entries {
			if !e.IsDir() || !ValidName(e.Name()) {
				continue
			}
			st, statErr := profiles.Lstat(filepath.Join(e.Name(), "server.json"))
			if statErr == nil && st.Mode().IsRegular() {
				return true
			}
		}
		if err != nil {
			return false
		}
	}
}

func (c *Core) readLegacyLocked() (legacySnapshot, error) {
	var v legacySnapshot
	v.status.HasProfiles = c.hasLegacyProfiles()
	if st, err := c.dir.Root.Lstat("local-token"); err == nil && st.Mode().IsRegular() {
		v.status.HasBackup = true
	}
	b, err := c.dir.Read(legacyStateFile, 16384)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, errLegacyRead
	}
	v.raw = b
	v.status.Damaged = jsonsafe.Validate(b) != nil || json.Unmarshal(b, &v.state) != nil ||
		(v.state.Active != Local && !ValidName(v.state.Active))
	v.status.Pending = v.status.Damaged || v.state.Active != Local || v.state.Phase != "" ||
		v.state.Expected != "" || v.state.Backup != "" || v.state.LocalExisted
	if v.status.Pending {
		sum := sha256.Sum256(b)
		v.status.Revision = hex.EncodeToString(sum[:])
	}
	return v, nil
}

func (c *Core) LegacyStatus() (LegacyStatus, error) {
	unlock, err := c.dir.Lock()
	if err != nil {
		return LegacyStatus{}, errLegacyRead
	}
	defer unlock()
	v, err := c.readLegacyLocked()
	return v.status, err
}

func (c *Core) archiveLegacyState(b []byte) (string, error) {
	name := "legacy-state-" + rand.Text() + ".json.bak"
	f, err := c.dir.Root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", errLegacyArchive
	}
	if err = privatefs.ChmodPrivate(f); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		_ = c.dir.Root.Remove(name)
		return "", errLegacyArchive
	}
	return name, nil
}

// RecoverLocal requires the revision that was previewed. A completed
// operation is idempotent, including when both clients confirm together.
func (c *Core) RecoverLocal(ctx context.Context, revision string) (RecoveryResult, error) {
	unlock, err := c.dir.Lock()
	if err != nil {
		return RecoveryResult{}, errLegacyRead
	}
	defer unlock()
	v, err := c.readLegacyLocked()
	if err != nil {
		return RecoveryResult{}, err
	}
	if !v.status.Pending {
		return RecoveryResult{Status: v.status}, nil
	}
	if v.status.Revision != revision {
		return RecoveryResult{}, errLegacyChanged
	}
	if err := ctx.Err(); err != nil {
		return RecoveryResult{}, err
	}
	archive, err := c.archiveLegacyState(v.raw)
	if err != nil {
		return RecoveryResult{}, err
	}
	var retired bool
	if !v.status.Damaged && v.state.Expected == oldMarkerDigest {
		retired, err = c.retireLegacyMarker()
		if err != nil {
			return RecoveryResult{}, err
		}
	}
	// Write the minimal v1 local state, which the old process also
	// understands. A partial failure can be retried from the old state.
	if err := c.dir.Write(legacyStateFile, []byte("{\"active_profile\":\"local\",\"local_existed\":false}\n")); err != nil {
		return RecoveryResult{}, errLegacySave
	}
	updated, err := c.readLegacyLocked()
	if err != nil || updated.status.Pending {
		return RecoveryResult{}, errLegacySave
	}
	return RecoveryResult{Status: updated.status, Archive: archive, MarkerRetired: retired}, nil
}

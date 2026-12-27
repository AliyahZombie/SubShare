package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

func putOldState(t *testing.T, c *Core, data string) {
	t.Helper()
	if err := c.dir.Write(legacyStateFile, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverLocalPreservesLegacyFilesAndBothClients(t *testing.T) {
	dir := clienttest.StateDir(t)
	vault := &clienttest.Vault{}
	desktop := testClient(t, dir, Desktop, vault)
	cli := testClient(t, dir, CLI, vault)
	p, err := desktop.Login(t.Context(), "saved", clienttest.Server(t), clienttest.Key, false)
	if err != nil {
		t.Fatal(err)
	}
	before, err := desktop.dir.Read(stateFile, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	oldProfile := filepath.Join(dir, "profiles", "old-account")
	if err := os.MkdirAll(oldProfile, 0700); err != nil {
		t.Fatal(err)
	}
	oldServer := filepath.Join(oldProfile, "server.json")
	if err := os.WriteFile(oldServer, []byte("untouched-legacy-profile"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := desktop.dir.Write("local-token", []byte("unread-backup")); err != nil {
		t.Fatal(err)
	}
	if st, err := desktop.LegacyStatus(); err != nil || st.Pending || !st.HasProfiles || !st.HasBackup {
		t.Fatal(st, err)
	}
	original := `{"active_profile":"old-account","local_existed":true,"phase":"pending","expected_sha256":"unknown","backup_sha256":"private-value"}`
	putOldState(t, desktop, original)
	preview, err := desktop.LegacyStatus()
	if err != nil || !preview.Pending || preview.Revision == "" || preview.Damaged || !preview.HasProfiles || !preview.HasBackup {
		t.Fatal(preview, err)
	}
	if b, err := cli.dir.Read(legacyStateFile, 16384); err != nil || string(b) != original {
		t.Fatal("preview modified state", err)
	}
	vault.Locked = true
	var results [2]RecoveryResult
	var wg sync.WaitGroup
	for i, c := range []*Core{cli, desktop} {
		wg.Go(func() {
			got, err := c.RecoverLocal(t.Context(), preview.Revision)
			if err != nil || got.Status.Pending || got.MarkerRetired || !got.Status.HasProfiles {
				t.Error(got, err)
			}
			results[i] = got
		})
	}
	wg.Wait()
	archive := results[0].Archive + results[1].Archive
	if (results[0].Archive == "") == (results[1].Archive == "") || !strings.HasPrefix(archive, "legacy-state-") {
		t.Fatal("expected exactly one archive")
	}
	if b, err := desktop.dir.Read(archive, 16384); err != nil || string(b) != original {
		t.Fatal("archive does not match original", err)
	}
	if b, err := desktop.dir.Read(legacyStateFile, 16384); err != nil || strings.TrimSpace(string(b)) != `{"active_profile":"local","local_existed":false}` {
		t.Fatal("incorrect reset", err)
	}
	if b, err := desktop.dir.Read(stateFile, 1<<20); err != nil || !bytes.Equal(b, before) {
		t.Fatal("v2 profiles changed", err)
	}
	if after, err := desktop.Profiles(); err != nil || after.Active != p.Active || after.Revision != p.Revision || vault.Count() != 1 {
		t.Fatal("saved selection changed", err)
	}
	if after, err := cli.Profiles(); err != nil || after.Active != Local {
		t.Fatal(after, err)
	}
	if b, err := os.ReadFile(oldServer); err != nil || string(b) != "untouched-legacy-profile" {
		t.Fatal("changed old server", err)
	}
	if b, err := desktop.dir.Read("local-token", 1024); err != nil || string(b) != "unread-backup" {
		t.Fatal("changed backup", err)
	}
	encoded, _ := json.Marshal([]any{preview, results})
	for _, s := range []string{"old-account", "private-value", "unread-backup", "untouched-legacy-profile", clienttest.Key, "saved"} {
		if bytes.Contains(encoded, []byte(s)) {
			t.Fatal("private data in public result")
		}
	}
}

func TestLegacyRecoveryChecksPreviewAndCancelledContext(t *testing.T) {
	c := testClient(t, clienttest.StateDir(t), Desktop, &clienttest.Vault{})
	if st, err := c.LegacyStatus(); err != nil || st != (LegacyStatus{}) {
		t.Fatal(st, err)
	}
	if got, err := c.RecoverLocal(t.Context(), ""); err != nil || got != (RecoveryResult{}) {
		t.Fatal(got, err)
	}
	if _, err := c.dir.Root.Lstat(legacyStateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created state on clean installation", err)
	}
	putOldState(t, c, `{"active_profile":"local","phase":"pending"}`)
	st, err := c.LegacyStatus()
	if err != nil || !st.Pending || st.Damaged {
		t.Fatal(st, err)
	}
	putOldState(t, c, `{"active_profile":"other"}`)
	for _, rev := range []string{"", st.Revision} {
		if _, err := c.RecoverLocal(t.Context(), rev); !errors.Is(err, errLegacyChanged) {
			t.Fatal(err)
		}
	}
	now, err := c.LegacyStatus()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.RecoverLocal(ctx, now.Revision); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if after, err := c.LegacyStatus(); err != nil || after != now {
		t.Fatal(after, err)
	}
	if matches, _ := filepath.Glob(filepath.Join(c.dir.Path, "*.bak")); len(matches) > 0 {
		t.Fatal("created backup before confirmation")
	}
}

func TestLegacyMalformedOrUnsafeState(t *testing.T) {
	c := testClient(t, clienttest.StateDir(t), Desktop, &clienttest.Vault{})
	if err := c.dir.Root.Mkdir(legacyStateFile, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.LegacyStatus(); !errors.Is(err, errLegacyRead) {
		t.Fatal(err)
	}
	if _, err := c.RecoverLocal(t.Context(), "bad"); !errors.Is(err, errLegacyRead) {
		t.Fatal(err)
	}
	if err := c.dir.Root.Remove(legacyStateFile); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"", "null", "{", `{"active_profile":"local","active_profile":"other"}`, `{"active_profile":"../bad"}`} {
		putOldState(t, c, data)
		st, err := c.LegacyStatus()
		if err != nil || !st.Pending || !st.Damaged {
			t.Fatal(st, err)
		}
		result, err := c.RecoverLocal(t.Context(), st.Revision)
		if err != nil || result.Status.Pending || result.Archive == "" || result.MarkerRetired {
			t.Fatal(result, err)
		}
		b, err := c.dir.Read(result.Archive, 16384)
		if err != nil || string(b) != data {
			t.Fatal("corrupt original not preserved", err)
		}
	}
	putOldState(t, c, strings.Repeat("x", 16385))
	if _, err := c.LegacyStatus(); !errors.Is(err, errLegacyRead) {
		t.Fatal(err)
	}
}

func TestStaticMarkerMatchesOnlyIdenticalInertBytes(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	marker := bytes.Repeat([]byte("x"), oldMarkerBytes)
	h := sha256.Sum256(marker)
	check := hex.EncodeToString(h[:])
	for _, payload := range [][]byte{nil, []byte("short"), bytes.Repeat([]byte("y"), oldMarkerBytes), marker} {
		if payload != nil {
			if err := os.WriteFile(filepath.Join(dir, "example"), payload, 0600); err != nil {
				t.Fatal(err)
			}
		}
		retired, err := archiveStaticMarker(root, "example", check)
		if err != nil || retired != bytes.Equal(payload, marker) {
			t.Fatal(retired, err)
		}
		if payload != nil && !retired {
			if b, err := os.ReadFile(filepath.Join(dir, "example")); err != nil || !bytes.Equal(b, payload) {
				t.Fatal("changed a different file", err)
			}
		}
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".subshare-retired-*.bak"))
	if err != nil || len(matches) != 1 {
		t.Fatal(matches, err)
	}
	if archived, err := os.ReadFile(matches[0]); err != nil || !bytes.Equal(archived, marker) {
		t.Fatal("marker missing", err)
	}
}

func TestLegacyHomeIsolationAndPreservation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	standard := testClient(t, filepath.Join(home, ".subshare"), Desktop, &clienttest.Vault{})
	isolated := testClient(t, clienttest.StateDir(t), CLI, &clienttest.Vault{})
	fixture := filepath.Join(home, native.TokenRelative)
	if err := os.MkdirAll(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	original := `{"active_profile":"old","expected_sha256":"` + oldMarkerDigest + `"}`
	for _, c := range []*Core{standard, isolated} {
		putOldState(t, c, original)
		st, err := c.LegacyStatus()
		if err != nil || !st.Pending {
			t.Fatal(st, err)
		}
		_, err = c.RecoverLocal(t.Context(), st.Revision)
		if c == standard {
			if !errors.Is(err, errLegacyMarker) {
				t.Fatal(err)
			}
			if now, err := c.LegacyStatus(); err != nil || now != st {
				t.Fatal("failure prematurely cleared pending state", err)
			}
		} else if err != nil {
			t.Fatal("custom directory affected native home", err)
		}
	}
	if err := os.Remove(fixture); err != nil {
		t.Fatal(err)
	}
	other := bytes.Repeat([]byte("z"), oldMarkerBytes)
	if err := os.WriteFile(fixture, other, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := standard.LegacyStatus()
	if err != nil {
		t.Fatal(err)
	}
	if res, err := standard.RecoverLocal(t.Context(), st.Revision); err != nil || res.Status.Pending || res.MarkerRetired {
		t.Fatal(res, err)
	}
	if b, err := os.ReadFile(fixture); err != nil || !bytes.Equal(b, other) {
		t.Fatal("changed unrelated native data", err)
	}
}

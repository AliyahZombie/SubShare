package nativeprofile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixturePath = ".gemini/fixture/token"
const fixtureMarker = `{"test":"no-authority"}`

func acquire(t *testing.T, home string) *Lease {
	t.Helper()
	l, err := Acquire(home, "fixture", []string{fixturePath})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestRoundTripBothFileStatesAndCrashRecovery(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "existing"}[exists], func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, filepath.FromSlash(fixturePath))
			original := []byte("fixture-native-profile\n")
			if exists {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, original, 0600); err != nil {
					t.Fatal(err)
				}
			}
			l := acquire(t, home)
			if err := l.Prepare(fixturePath, []byte(fixtureMarker)); err != nil {
				t.Fatal(err)
			}
			if status, err := Inspect(home, "fixture"); err != nil || !status.Pending || !status.Active {
				t.Fatal(status, err)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != fixtureMarker {
				t.Fatal("marker not prepared", err)
			}
			second := acquire(t, home)
			if err := second.Prepare(fixturePath, []byte(fixtureMarker)); err != nil {
				second.Close()
				t.Fatal("simultaneous credential session rejected:", err)
			}
			if err := second.Close(); err != nil {
				t.Fatal("second session close failed:", err)
			}
			// First session is still active, so the managed marker must stay in place.
			if b, err := os.ReadFile(path); err != nil || string(b) != fixtureMarker {
				t.Fatal("marker restored while first session still active", err)
			}
			if _, err := AcquireExclusive(home, "fixture", []string{fixturePath}); err == nil {
				t.Fatal("exclusive acquire accepted while session active")
			}
			// Simulate process death, leaving its journal for the next launch.
			if err := l.Release(); err != nil {
				t.Fatal(err)
			}
			if status, err := Inspect(home, "fixture"); err != nil || !status.Pending || status.Active {
				t.Fatal(status, err)
			}
			recovered := acquire(t, home)
			defer recovered.Close()
			b, err := os.ReadFile(path)
			if exists {
				if err != nil || string(b) != string(original) {
					t.Fatal("original was not restored", err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("created native credentials survived recovery", err)
			}
			if err := recovered.Restore(); err != nil {
				t.Fatal("not idempotent", err)
			}
			if _, err := os.Stat(filepath.Join(home, ".subshare/native-runtime-fixture/session.json")); !os.IsNotExist(err) {
				t.Fatal("journal still pending", err)
			}
		})
	}
}

func TestExternalSignInAndCorruptBackupArePreserved(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, filepath.FromSlash(fixturePath))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("first-native"), 0600); err != nil {
		t.Fatal(err)
	}
	l := acquire(t, home)
	if err := l.Prepare(fixturePath, []byte(fixtureMarker)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new-sign-in"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err == nil || !strings.Contains(err.Error(), "native_profile_conflict") {
		t.Fatal("overwrote changed native sign-in", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "new-sign-in" {
		t.Fatal("lost new sign-in", err)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".subshare/native-runtime-fixture/credential.original")); err != nil || string(b) != "first-native" {
		t.Fatal("lost original", err)
	}
	if err := os.WriteFile(path, []byte(fixtureMarker), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".subshare/native-runtime-fixture/credential.original"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if next, err := Acquire(home, "fixture", []string{fixturePath}); err == nil {
		next.Close()
		t.Fatal("restored corrupt backup")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != fixtureMarker {
		t.Fatal("corrupt recovery changed file", err)
	}
}

func TestPreparedJournalRollbackAndPathRestrictions(t *testing.T) {
	home := t.TempDir()
	l := acquire(t, home)
	if err := l.Prepare("../unrelated", []byte(fixtureMarker)); err == nil {
		t.Fatal("escaped adapter path")
	}
	if err := l.Prepare(fixturePath, []byte("bad")); err == nil {
		t.Fatal("accepted invalid profile")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, filepath.FromSlash(fixturePath))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	l = acquire(t, home)
	if err := l.Prepare(fixturePath, []byte(fixtureMarker)); err != nil {
		t.Fatal(err)
	}
	// The process stopped after writing the journal, before replacing the file.
	if err := os.WriteFile(path, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal("prepared journal rollback failed", err)
	}
}

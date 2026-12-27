package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

func TestDesktopPreferences(t *testing.T) {
	dir := clienttest.StateDir(t)
	c := testClient(t, dir, Desktop, &clienttest.Vault{})
	p, e := c.Preferences()
	if e != nil || p.Theme != "system" || p.Language != "zh-CN" || !p.CloseToTray {
		t.Fatal(p, e)
	}
	p = Preferences{Language: "en", Theme: "dark"}
	if e = c.SavePreferences(p); e != nil {
		t.Fatal(e)
	}
	expectError(t, c.SavePreferences(Preferences{Language: "en", Theme: "orange"}), "invalid_theme")
	expectError(t, c.SavePreferences(Preferences{Language: "zh", Theme: "dark"}), "invalid_language")
	if got, e := c.Preferences(); e != nil || got != p {
		t.Fatal(got, e)
	}
}

func testLaunchers(t *testing.T) (*Core, *Launcher, *clienttest.Executable) {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := &clienttest.Executable{Kind: "app", Path: path}
	c, err := Open(Options{Kind: Desktop, StateDir: clienttest.StateDir(t), Vault: &clienttest.Vault{Locked: true},
		Applications: []targets.Adapter{
			{ID: "first", Name: "First", Desktop: exe},
			{ID: "second", Name: "Second", Desktop: &clienttest.Executable{Kind: "app", Path: path}},
			{ID: "terminal", Name: "Terminal", CLI: &clienttest.Executable{Kind: "cli"}},
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	l, err := c.Launcher("first")
	if err != nil {
		t.Fatal(err)
	}
	return c, l, exe
}

func TestLauncherOnlyUsesTestProcess(t *testing.T) {
	c, l, exe := testLaunchers(t)
	exe.PIDs = []int{42}
	if s, e := l.Launch(t.Context(), nil); e == nil || s.Phase != "running" || s.PID != 42 {
		t.Fatal(s, e)
	}
	exe.PIDs = nil
	lock, ok, e := privatefs.TryLockFile(filepath.Join(c.dir.Path, "app-first-launch.lock"))
	if e != nil || !ok {
		t.Fatal(e)
	}
	_, e = l.Launch(t.Context(), nil)
	other, err := c.Launcher("second")
	if err != nil {
		t.Fatal(err)
	}
	ctx2, stop := context.WithCancel(t.Context())
	stop()
	_, secondErr := other.Launch(ctx2, nil)
	privatefs.UnlockFile(lock)
	if !errors.Is(secondErr, context.Canceled) {
		t.Fatal("first lock also blocked the second app", secondErr)
	}
	expectError(t, e, "launch_busy")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := l.Launch(ctx, nil); !errors.Is(e, context.Canceled) || l.State().Phase != "idle" {
		t.Fatal(e)
	}
	state, e := l.Launch(t.Context(), []string{"-test.run=^TestLauncherChild$"})
	if e != nil || state.AppID != "first" || state.Phase != "running" || state.PID < 1 {
		t.Fatal(state, e)
	}
	again, err := c.Launcher("first")
	if err != nil || again != l || other.State() != (AppState{AppID: "second", Phase: "idle"}) {
		t.Fatal("launcher state isolation", err)
	}
	if _, e := again.Launch(t.Context(), []string{"-test.run=^TestLauncherChild$"}); e == nil {
		t.Fatal("duplicate launch")
	}
	deadline := time.Now().Add(15 * time.Second)
	for l.State().Phase != "idle" {
		if time.Now().After(deadline) {
			t.Fatal("child was not reaped")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func TestLauncherChild(t *testing.T) {
	if len(os.Args) > 1 && os.Args[1] == "-test.run=^TestLauncherChild$" {
		time.Sleep(350 * time.Millisecond)
	}
}

func TestWatchReportsFastTransitions(t *testing.T) {
	_, l, _ := testLaunchers(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events := make(chan AppState, 3)
	done := make(chan struct{})
	go func() { defer close(done); l.Watch(ctx, func(s AppState) { events <- s }) }()
	for _, p := range []string{"running", "idle"} {
		if p == "running" {
			l.set(AppState{AppID: "first", Phase: "running", PID: 12})
		} else {
			l.set(AppState{})
		}
		select {
		case changed := <-events:
			if changed.AppID != "first" || changed.Phase != p {
				t.Fatalf("got %q, want %q", changed.Phase, p)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s not reported before the next poll", p)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not stop")
	}
}

func TestDesktopSelectionIsIndependentAndCapabilityChecked(t *testing.T) {
	c, _, _ := testLaunchers(t)
	if apps := c.DesktopApplications(); len(apps) != 2 || apps[0].ID != "first" || apps[1].ID != "second" {
		t.Fatal(apps)
	}
	p := Preferences{Theme: "light", Language: "en", AppID: "second"}
	if err := c.SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	for id, code := range map[string]string{"unknown": "unknown_app", "terminal": "unsupported_target"} {
		invalid := p
		invalid.AppID = id
		expectError(t, c.SavePreferences(invalid), code)
		_, err := c.Launcher(id)
		expectError(t, err, code)
	}
	if got, err := c.Preferences(); err != nil || got != p {
		t.Fatal(got, err)
	}
	// Another build may have a different catalog. It should still open.
	standard := testClient(t, c.dir.Path, Desktop, &clienttest.Vault{})
	p.AppID = ""
	if got, err := standard.Preferences(); err != nil || got != p {
		t.Fatal(got, err)
	}
	if v, err := c.Preferences(); err != nil || v.AppID != "second" {
		t.Fatal(v, err)
	}
}

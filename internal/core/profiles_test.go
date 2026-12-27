package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"errors"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
	"github.com/zalando/go-keyring"
)

func testClient(t *testing.T, dir string, kind ClientKind, v Vault) *Core {
	t.Helper()
	c, err := Open(Options{StateDir: dir, Kind: kind, Vault: v})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}
func expectError(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), code+":") || strings.Contains(err.Error(), clienttest.Key) {
		t.Fatalf("expected %s, got %v", code, err)
	}
}
func TestSeparateSelectionsAndSharedProfiles(t *testing.T) {
	dir := clienttest.StateDir(t)
	v := &clienttest.Vault{}
	cli := testClient(t, dir, CLI, v)
	desk := testClient(t, dir, Desktop, v)
	url := clienttest.Server(t)
	ctx := t.Context()
	a, e := cli.Login(ctx, "work", url+"/", clienttest.Key, false)
	if e != nil || a.Active != "work" || a.Profiles[0].Server != url || a.Revision == "" {
		t.Fatal(a, e)
	}
	p, e := desk.Profiles()
	if e != nil || p.Active != Local || len(p.Profiles) != 1 || p.Revision != "" {
		t.Fatal(p, e)
	}
	_, e = desk.Session("")
	expectError(t, e, "login_required")
	b, e := desk.Login(ctx, "home", url, clienttest.Key, false)
	if e != nil || b.Active != "home" || b.Profiles[0].Name != "home" || v.Count() != 2 {
		t.Fatal(b, e)
	}
	if _, e = cli.Session(a.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e = cli.Select(Local); e != nil {
		t.Fatal(e)
	}
	if _, e = desk.Session(b.Revision); e != nil {
		t.Fatal(e)
	}
	if _, e = cli.Select("home"); e != nil {
		t.Fatal(e)
	}
	c, e := cli.Login(ctx, "home", url, clienttest.Key, true)
	if e != nil || c.Revision == b.Revision || v.Count() != 2 {
		t.Fatal(c, e)
	}
	_, e = desk.Session(b.Revision)
	expectError(t, e, "stale_profile")
	s, e := desk.Session(c.Revision)
	if e != nil {
		t.Fatal(e)
	}
	if me, e := s.Me(ctx); e != nil || me.Username != "sample-user" {
		t.Fatal(me, e)
	}
	if d, e := cli.Remove(""); e != nil || d.Active != Local || v.Count() != 1 {
		t.Fatal(d, e)
	}
	if d, e := desk.Profiles(); e != nil || d.Active != Local || len(d.Profiles) != 1 {
		t.Fatal(d, e)
	}
	_, e = desk.Session(c.Revision)
	expectError(t, e, "stale_profile")
	if data, _ := json.Marshal(c); strings.Contains(string(data), clienttest.Key) || strings.Contains(string(data), "key_id") {
		t.Fatal("secret metadata exposed")
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		data, e := os.ReadFile(filepath.Join(dir, f.Name()))
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(string(data), clienttest.Key) {
			t.Fatalf("secret in %s", f.Name())
		}
	}
}
func TestFailuresPreserveSavedAccount(t *testing.T) {
	v := &clienttest.Vault{}
	c := testClient(t, clienttest.StateDir(t), Desktop, v)
	url := clienttest.Server(t)
	ctx := t.Context()
	initial, e := c.Login(ctx, "team", url, clienttest.Key, false)
	if e != nil {
		t.Fatal(e)
	}
	_, e = c.Login(ctx, "team", url, clienttest.Key, false)
	expectError(t, e, "profile_exists")
	_, e = c.Login(ctx, "new", url, clienttest.Key, true)
	expectError(t, e, "profile_missing")
	_, e = c.Login(ctx, "team", url, strings.Repeat("B", 42)+"A", true)
	expectError(t, e, "unauthorized")
	if strings.Contains(e.Error(), "private server") {
		t.Fatal("server error leaked")
	}
	v.Locked = true
	_, e = c.Login(ctx, "team", url, clienttest.Key, true)
	expectError(t, e, "keyring_unavailable")
	_, e = c.Session(initial.Revision)
	expectError(t, e, "keyring_locked")
	v.Locked = false
	if got, e := c.Profiles(); e != nil || got.Revision != initial.Revision || v.Count() != 1 {
		t.Fatal(got, e)
	}
	if _, e := c.Session(initial.Revision); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"", "..", ".", "local", "a/b", "a b", strings.Repeat("x", 81)} {
		_, e = c.Login(ctx, name, url, clienttest.Key, false)
		expectError(t, e, "invalid_profile_name")
	}
}
func TestUnreadableStateIsPreserved(t *testing.T) {
	c := testClient(t, clienttest.StateDir(t), CLI, &clienttest.Vault{})
	for _, data := range []string{"not-json", "{}", "null", `{"version":2,"profiles":{},"selected":{"cli":"x","desktop":"local"}}`, `{"version":2,"profiles":{"bad":{}},"selected":{"cli":"local","desktop":"local"}}`} {
		if e := c.dir.Write(stateFile, []byte(data)); e != nil {
			t.Fatal(e)
		}
		if _, e := c.Profiles(); e == nil {
			t.Fatalf("read %q", data)
		}
		if _, e := c.Select(Local); e == nil {
			t.Fatalf("accepted %q", data)
		}
		if got, e := c.dir.Read(stateFile, 8192); e != nil || string(got) != data {
			t.Fatalf("changed file: %q %v", got, e)
		}
	}
}
func TestConcurrentClientsKeepAllEntries(t *testing.T) {
	dir := clienttest.StateDir(t)
	v := &clienttest.Vault{}
	clients := []*Core{testClient(t, dir, CLI, v), testClient(t, dir, Desktop, v)}
	server := clienttest.Server(t)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			_, e := clients[i%2].Login(t.Context(), fmt.Sprintf("test_%02d", i), server, clienttest.Key, false)
			if e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	for _, c := range clients {
		if p, e := c.Profiles(); e != nil || len(p.Profiles) != 12 || p.Active == Local || v.Count() != 12 {
			t.Fatal(p, e)
		}
	}
}
func TestConcurrentReplacementCannotOverrideNewerLogin(t *testing.T) {
	v := &clienttest.Vault{}
	c := testClient(t, clienttest.StateDir(t), Desktop, v)
	url := clienttest.Server(t)
	if _, e := c.Login(t.Context(), "demo", url, clienttest.Key, false); e != nil {
		t.Fatal(e)
	}
	ready, finish := make(chan struct{}), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(ready)
		select {
		case <-finish:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, `{"id":"old","username":"slow"}`)
	}))
	defer slow.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := c.Login(ctx, "demo", slow.URL, clienttest.Key, true); done <- e }()
	select {
	case <-ready:
	case e := <-done:
		t.Fatal(e)
	}
	b, e := c.Login(ctx, "demo", url, clienttest.Key, true)
	close(finish)
	if e != nil {
		t.Fatal(e)
	}
	expectError(t, <-done, "profile_changed")
	if got, e := c.Profiles(); e != nil || got.Revision != b.Revision || v.Count() != 1 {
		t.Fatal(got, e)
	}
}

// This test is opt-in because the host may prompt to unlock its keyring.
// It only operates on a fresh temporary directory and the fixture's fake key.
func TestSystemKeyringRoundTrip(t *testing.T) {
	if os.Getenv("SUBSHARE_TEST_SYSTEM_KEYRING") != "1" {
		t.Skip("requires a local system keyring")
	}
	dir := clienttest.StateDir(t)
	c := testClient(t, dir, CLI, nil)
	desk := testClient(t, dir, Desktop, nil)
	origin := clienttest.Server(t)
	if _, e := c.Login(t.Context(), "fixture", origin, clienttest.Key, false); e != nil {
		t.Fatal(e)
	}
	removed := false
	defer func() {
		if !removed {
			_, _ = c.Remove("fixture")
		}
	}()
	d, err := c.load()
	if err != nil {
		t.Fatal(err)
	}
	account := d.Entries["fixture"].account()
	p, err := desk.Select("fixture")
	if err != nil {
		t.Fatal(err)
	}
	session, err := desk.Session(p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = session.Me(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = desk.Remove("fixture"); err != nil {
		t.Fatal(err)
	}
	removed = true
	if _, err = c.vault.Get(c.service, account); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("test item still present or keyring could not verify deletion")
	}
}

type failingStore struct {
	clienttest.Vault
	dir string
}

func (v *failingStore) Set(s, a, key string) error {
	if err := os.Mkdir(filepath.Join(v.dir, stateFile), 0700); err != nil {
		return err
	}
	return v.Vault.Set(s, a, key)
}
func TestSaveFailureRollsBackKey(t *testing.T) {
	dir := clienttest.StateDir(t)
	v := &failingStore{dir: dir}
	c := testClient(t, dir, CLI, v)
	if _, err := c.Login(t.Context(), "team", clienttest.Server(t), clienttest.Key, false); err == nil {
		t.Fatal("expected blocked state write")
	}
	if v.Count() != 0 {
		t.Fatal("uncommitted item left behind")
	}
}

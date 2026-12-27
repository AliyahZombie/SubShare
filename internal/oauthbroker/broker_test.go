package oauthbroker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const quotaFixture = `{"status":"SUCCESS","response":"never retain text or private@example.invalid","command":{"name":"usage","data":{"groups":[{"name":"Fixture","buckets":[{"id":"fixture-five-hours","name":"Five hours","remaining_fraction":0.75,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`

func pair(t *testing.T, d string) (*upstream.Repository, *upstream.Repository) {
	t.Helper()
	dsn := testutil.DSN(t, d)
	a, e := store.Open(context.Background(), d, dsn)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { a.Close() })
	if e = a.Migrate(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = a.Configure(context.Background(), "CNY"); e != nil {
		t.Fatal(e)
	}
	if _, e = a.DB.Exec(`INSERT INTO users(id,username,password_hash,role,created_at) VALUES('root','root','fixture','root',0),('user','user','fixture','user',0)`); e != nil {
		t.Fatal(e)
	}
	b, e := store.Open(context.Background(), d, dsn)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { b.Close() })
	keys := &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)}}
	return &upstream.Repository{Store: a, Keys: keys}, &upstream.Repository{Store: b, Keys: keys}
}
func seed(t *testing.T, r *upstream.Repository) upstream.Credential {
	t.Helper()
	c, e := r.Save(context.Background(), "root", "", upstream.CredentialInput{Credential: upstream.Credential{Provider: "agy", Status: "active", AliasName: "Shared", AliasEmail: "alias@example.invalid", EgressMode: "direct", MaxConcurrency: 10, Models: []string{}}, Secret: upstream.Secret{AccessToken: "fictional-access", RefreshToken: "fictional-refresh", NativeProfile: []byte(fixtureProfile)}})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func usageFixture(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agy-fixture")
	counter := filepath.Join(dir, "calls")
	script := `#!/bin/sh
if [ "$1" = --version ]; then printf '1.5.27\n'; exit; fi
test "$1" = usage && test "$2" = --json || exit 9
test ! -t 0 || exit 10
printf . >> '` + counter + `'
` + body + "\n"
	if e := os.WriteFile(path, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return path, counter
}
func rotateScript() string {
	return `umask 077; cat > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token" <<'PROFILE'
` + strings.Replace(strings.Replace(fixtureProfile, "fictional-access", "fictional-access-new", 1), "fictional-refresh", "fictional-refresh-new", 1) + "\nPROFILE\n"
}
func brokerFor(t *testing.T, r *upstream.Repository, path, state string) *Broker {
	return &Broker{Repo: r, NativePath: path, StateDir: state, TempBase: t.TempDir()}
}
func checkRefreshLease(t *testing.T, d string) {
	r, other := pair(t, d)
	c := seed(t, r)
	path, counter := usageFixture(t, rotateScript()+`sleep 0.2
printf '%s\n' '`+quotaFixture+`'`)
	state := filepath.Join(t.TempDir(), "state")
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for n := range 12 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			repo := r
			if n%2 != 0 {
				repo = other
			}
			b := brokerFor(t, repo, path, state)
			s, e := b.Read(context.Background(), c.ID, false)
			if e == nil && bytes.Contains(s.Data, []byte("private@")) {
				e = errors.New("native human output retained")
			}
			errs <- e
		}(n)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	calls, _ := os.ReadFile(counter)
	if len(calls) != 1 {
		t.Fatalf("single-flight executed %d times", len(calls))
	}
	next, e := r.Get(context.Background(), c.ID)
	if e != nil || next.Version != 2 {
		t.Fatal("CAS rotation", e)
	}
	secret, e := r.Secret(context.Background(), next)
	if e != nil || secret.RefreshToken != "fictional-refresh-new" || !bytes.Contains(secret.NativeProfile, []byte("fictional-refresh-new")) {
		t.Fatal("rotation lost")
	}
	var encrypted string
	r.Store.QueryRow(context.Background(), "SELECT secret_cipher FROM upstream_credentials WHERE id=?", c.ID).Scan(&encrypted)
	if strings.Contains(encrypted, "fictional-refresh") {
		t.Fatal("plaintext")
	}
	entries, _ := os.ReadDir(state)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			t.Fatal("completed receipt remains")
		}
	}
}
func TestNativeRefreshCASLease(t *testing.T) { checkRefreshLease(t, "sqlite") }
func TestPostgresBrokerLease(t *testing.T)   { checkRefreshLease(t, "postgres") }
func checkFence(t *testing.T, d string) {
	r, other := pair(t, d)
	c := seed(t, r)
	ctx := context.Background()
	old, e := r.AcquireBroker(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = other.AcquireBroker(ctx, c); !errors.Is(e, upstream.ErrBrokerBusy) {
		t.Fatal("parallel lease")
	}
	r.Store.DB.Exec(r.Store.SQL("UPDATE native_broker_leases SET expires_at=? WHERE credential_id=?"), time.Now().Add(-time.Second).Unix(), c.ID)
	next, e := other.AcquireBroker(ctx, c)
	if e != nil || next.Fence <= old.Fence {
		t.Fatal("fence reacquire", e)
	}
	secret, _ := r.Secret(ctx, c)
	if _, e = r.FinishBroker(ctx, old, c, &secret, nil, false); !errors.Is(e, upstream.ErrBrokerFence) {
		t.Fatal("stale owner overwrote CAS")
	}
	r.ReleaseBroker(ctx, old)
	if _, e = r.AcquireBroker(ctx, c); !errors.Is(e, upstream.ErrBrokerBusy) {
		t.Fatal("stale release unlocked successor")
	}
	other.ReleaseBroker(ctx, next)
	old, e = r.AcquireBroker(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	updated := upstream.CredentialInput{Credential: c, Secret: secret}
	updated.AliasName = "New admin revision"
	if _, e = other.Save(ctx, "root", c.ID, updated); e != nil {
		t.Fatal(e)
	}
	if _, e = r.FinishBroker(ctx, old, c, &secret, nil, false); !errors.Is(e, upstream.ErrBrokerFence) {
		t.Fatal("admin CAS lost")
	}
	r.ReleaseBroker(ctx, old)
}
func TestRefreshCASFence(t *testing.T)         { checkFence(t, "sqlite") }
func TestPostgresRefreshCASFence(t *testing.T) { checkFence(t, "postgres") }
func TestNativeRefreshPersistsOnQuotaFailureAndCancellation(t *testing.T) {
	for _, mode := range []string{"failure", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			r, _ := pair(t, "sqlite")
			c := seed(t, r)
			body := rotateScript() + `printf 'quota network failure' >&2; exit 3`
			if mode == "cancel" {
				body = rotateScript() + `while :; do sleep 1; done`
			}
			path, _ := usageFixture(t, body)
			b := brokerFor(t, r, path, filepath.Join(t.TempDir(), "state"))
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if _, e := b.Read(ctx, c.ID, true); e == nil {
				t.Fatal("failed quota accepted")
			}
			next, _ := r.Get(context.Background(), c.ID)
			s, e := r.Secret(context.Background(), next)
			if e != nil || s.RefreshToken != "fictional-refresh-new" || next.Version != 2 {
				t.Fatal("new refresh lost on failure/cancel")
			}
			entries, _ := os.ReadDir(b.TempBase)
			if len(entries) != 0 {
				t.Fatal("temporary profile remains")
			}
		})
	}
}
func TestReauthRequired(t *testing.T) {
	r, _ := pair(t, "sqlite")
	c := seed(t, r)
	path, _ := usageFixture(t, `printf 'invalid_grant' >&2; exit 1`)
	b := brokerFor(t, r, path, filepath.Join(t.TempDir(), "state"))
	if _, e := b.Read(context.Background(), c.ID, true); !errors.Is(e, ErrReauth) {
		t.Fatal("not reauth", e)
	}
	next, _ := r.Get(context.Background(), c.ID)
	if next.Status != "reauth" || next.Version != 2 {
		t.Fatal("reauth not persisted")
	}
}
func TestRefreshReceiptCrashRecovery(t *testing.T) {
	r, _ := pair(t, "sqlite")
	c := seed(t, r)
	path, counter := usageFixture(t, `exit 99`)
	b := brokerFor(t, r, path, filepath.Join(t.TempDir(), "state"))
	s, _ := r.Secret(context.Background(), c)
	s.AccessToken = "fictional-recovered-access"
	s.RefreshToken = "fictional-recovered-refresh"
	s.NativeProfile = bytes.ReplaceAll(s.NativeProfile, []byte("fictional-access"), []byte(s.AccessToken))
	s.NativeProfile = bytes.ReplaceAll(s.NativeProfile, []byte("fictional-refresh"), []byte(s.RefreshToken))
	key, encrypted, e := r.Keys.Seal(c.ID, c.Version+1, s)
	if e != nil {
		t.Fatal(e)
	}
	data, _ := quotaData([]byte(quotaFixture))
	snap := &upstream.NativeSnapshot{ObservedAt: time.Now().UnixMilli(), NativeVersion: "1.5.27", Data: data}
	state, e := b.state()
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(receipt{Version: c.Version, Key: key, Cipher: encrypted, Snapshot: snap})
	if bytes.Contains(raw, []byte("fictional-recovered")) {
		t.Fatal("unencrypted receipt")
	}
	state.Write(c.ID+".json", raw)
	state.Close()
	if _, e = b.Read(context.Background(), c.ID, true); e != nil {
		t.Fatal(e)
	}
	next, _ := r.Get(context.Background(), c.ID)
	secret, e := r.Secret(context.Background(), next)
	if e != nil || secret.RefreshToken != s.RefreshToken {
		t.Fatal("receipt not recovered")
	}
	if _, e = os.Stat(counter); !os.IsNotExist(e) {
		t.Fatal("recovery replayed native refresh")
	}
}
func TestBrokerProxyNoFallback(t *testing.T) {
	r, _ := pair(t, "sqlite")
	c := seed(t, r)
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "CONNECT" || req.Host != "oauth2.googleapis.com:443" || req.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("fixture:proxy-secret")) {
			t.Error("account factory destination/auth")
		}
		connects.Add(1)
		http.Error(w, "fixture no network", 502)
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	u.User = url.UserPassword("fixture", "proxy-secret")
	s, _ := r.Secret(context.Background(), c)
	s.ProxyURL = u.String()
	c.EgressMode = "http"
	c, e := r.Save(context.Background(), "root", c.ID, upstream.CredentialInput{Credential: c, Secret: s})
	if e != nil {
		t.Fatal(e)
	}
	path, _ := usageFixture(t, `case "$HTTPS_PROXY" in *proxy-secret*) exit 9;; esac
/usr/bin/curl -sS --max-time 3 -X POST -d grant_type=refresh_token https://oauth2.googleapis.com/token >/dev/null 2>/dev/null || true
printf '%s\n' '`+quotaFixture+`'`)
	b := brokerFor(t, r, path, filepath.Join(t.TempDir(), "state"))
	if _, e = b.Read(context.Background(), c.ID, true); e != nil {
		t.Fatal(e)
	}
	if connects.Load() != 1 {
		t.Fatal("proxy bypass/fallback", connects.Load())
	}
}
func TestNativeQuotaEnvelope(t *testing.T) {
	data, e := quotaData([]byte(quotaFixture))
	if e != nil || bytes.Contains(data, []byte("private@")) || bytes.Contains(data, []byte("response")) {
		t.Fatal("unsafe quota", e)
	}
	for _, raw := range []string{`{}`, strings.Replace(quotaFixture, `"remaining_fraction":0.75`, `"remaining_fraction":1.2`, 1), strings.Replace(quotaFixture, `"id":"fixture-five-hours"`, `"id":"private@example.invalid"`, 1)} {
		if _, e = quotaData([]byte(raw)); e == nil {
			t.Fatal("bad quota accepted")
		}
	}
	io.Discard.Write(data)
}

func TestBrokerKilledHelper(t *testing.T) {
	raw := os.Getenv("SUBSHARE_BROKER_KILLED_FIXTURE")
	if raw == "" {
		return
	}
	var config struct{ Driver, DSN, State, Native, Credential string }
	if json.Unmarshal([]byte(raw), &config) != nil {
		os.Exit(4)
	}
	s, e := store.Open(context.Background(), config.Driver, config.DSN)
	if e != nil {
		os.Exit(5)
	}
	defer s.Close()
	r := &upstream.Repository{Store: s, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)}}}
	b := &Broker{Repo: r, NativePath: config.Native, StateDir: config.State}
	if _, e = b.Read(context.Background(), config.Credential, true); e != nil {
		os.Exit(6)
	}
}
func TestNativeRefreshKilledBeforeReceipt(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			dsn := testutil.DSN(t, driver)
			s, e := store.Open(ctx, driver, dsn)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if e = s.Migrate(ctx); e != nil {
				t.Fatal(e)
			}
			if e = s.Configure(ctx, "CNY"); e != nil {
				t.Fatal(e)
			}
			if _, e = s.DB.Exec(`INSERT INTO users(id,username,password_hash,role,created_at) VALUES('root','root','fixture','root',0)`); e != nil {
				t.Fatal(e)
			}
			r := &upstream.Repository{Store: s, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)}}}
			c := seed(t, r)
			dir := t.TempDir()
			marker := filepath.Join(dir, "rotated")
			counter := filepath.Join(dir, "calls")
			path := filepath.Join(dir, "native-fixture")
			script := `#!/bin/sh
if [ "$1" = --version ]; then printf '1.5.27\n';exit;fi
printf . >> '` + counter + `'
if [ "$(wc -c < '` + counter + `')" -eq 1 ];then
` + rotateScript() + `printf rotated > '` + marker + `'
while :;do sleep 1;done
fi
printf '%s\n' '` + quotaFixture + `'
`
			if e = os.WriteFile(path, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			state := filepath.Join(dir, "state")
			config, _ := json.Marshal(map[string]string{"Driver": driver, "DSN": dsn, "State": state, "Native": path, "Credential": c.ID})
			helper := exec.Command(os.Args[0], "-test.run=^TestBrokerKilledHelper$")
			helper.Env = append(os.Environ(), "SUBSHARE_BROKER_KILLED_FIXTURE="+string(config))
			helper.Stdout = io.Discard
			helper.Stderr = io.Discard
			if e = helper.Start(); e != nil {
				t.Fatal(e)
			}
			defer func() {
				if helper.ProcessState == nil {
					helper.Process.Kill()
					helper.Wait()
				}
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, e = os.Stat(marker); e == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("native fixture did not write rotated profile")
				}
				time.Sleep(10 * time.Millisecond)
			}
			helper.Process.Kill()
			helper.Wait()
			before, _ := r.Get(ctx, c.ID)
			if before.Version != 1 {
				t.Fatal("crash occurred after CAS")
			}
			if _, e = s.DB.Exec(s.SQL("UPDATE native_broker_leases SET expires_at=0 WHERE credential_id=?"), c.ID); e != nil {
				t.Fatal(e)
			}
			broker := &Broker{Repo: r, NativePath: path, StateDir: state}
			if _, e = broker.Read(ctx, c.ID, true); e != nil {
				t.Fatal(e)
			}
			after, e := r.Get(ctx, c.ID)
			if e != nil || after.Version != 2 {
				t.Fatal("crash rotation CAS")
			}
			secret, e := r.Secret(ctx, after)
			if e != nil || secret.RefreshToken != "fictional-refresh-new" {
				t.Fatal("rotated refresh lost before encrypted receipt")
			}
			if _, e = os.Stat(filepath.Join(state, "job-"+c.ID)); !os.IsNotExist(e) {
				t.Fatal("recovered native work remains")
			}
			calls, _ := os.ReadFile(counter)
			if len(calls) != 2 {
				t.Fatal("unexpected native invocations")
			}
			t.Log("SIGKILL before encrypted receipt: durable native profile recovered, new refresh encrypted/CAS once, work cleaned; quota rerun did not refresh")
		})
	}
}

func TestBrokerObservedAtMidpoint(t *testing.T) {
	r, _ := pair(t, "sqlite")
	c := seed(t, r)
	path, _ := usageFixture(t, `sleep 0.3
printf '%s\n' '`+quotaFixture+`'`)
	b := brokerFor(t, r, path, filepath.Join(t.TempDir(), "state"))
	before := time.Now().UnixMilli()
	snap, err := b.Read(context.Background(), c.ID, true)
	after := time.Now().UnixMilli()
	if err != nil {
		t.Fatal(err)
	}
	if snap.ObservedAt < before || snap.ObservedAt > after {
		t.Fatalf("ObservedAt=%d outside [%d, %d]", snap.ObservedAt, before, after)
	}
	// Because agy usage slept 300ms, the midpoint must be strictly earlier than the exit time by at least ~80ms.
	if after-snap.ObservedAt < 80 {
		t.Fatalf("expected ObservedAt to be midpoint rather than post-exit (before=%d, observed=%d, after=%d)", before, snap.ObservedAt, after)
	}
}

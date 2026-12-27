package core

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/core/targets/antigravity"
	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

func TestMain(m *testing.M) {
	if os.Getenv("SUBSHARE_CORE_WORKER_FIXTURE") == "1" {
		if handled, code := runWorker(os.Args[1:], os.Stdin, os.Stdout, func(opts Options) (*Core, error) {
			opts.Vault = &fixtureWorkerVault{}
			opts.Applications = fixtureGatewayAdapters(opts.StateDir)
			return Open(opts)
		}); handled {
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}

type fixtureWorkerVault struct{ clienttest.Vault }

func (*fixtureWorkerVault) Get(string, string) (string, error) { return clienttest.Key, nil }

func TestNativeGatewayFixture(t *testing.T) {
	if os.Getenv("SUBSHARE_CORE_WORKER_FIXTURE") != "1" || len(os.Args) < 5 || os.Args[1] != "-test.run=^TestNativeGatewayFixture$" {
		return
	}
	ready, done := os.Args[3], os.Args[4]
	fail := func() { os.Exit(41) }
	token, err := os.ReadFile(filepath.Join(os.Getenv("USERPROFILE"), native.AppTokenRelative))
	if err != nil || !bytes.Contains(token, []byte("subshare-local-placeholder")) {
		fail()
	}
	ca, err := os.ReadFile(os.Getenv("AGY_CA_CERT"))
	if err != nil {
		fail()
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		fail()
	}
	proxy, err := url.Parse(os.Getenv("HTTPS_PROXY"))
	if err != nil || proxy.User == nil {
		fail()
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	for i := 0; i < 2; i++ {
		resp, err := client.Post("https://cloudcode-pa.googleapis.com/v1internal:fetchUserInfo", "application/json", strings.NewReader("{}"))
		if err != nil {
			fail()
		}
		body, e := io.ReadAll(resp.Body)
		resp.Body.Close()
		if e != nil || resp.StatusCode != 200 || string(body) != "fixture-gateway" {
			fail()
		}
		if i == 0 {
			if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
				fail()
			}
			deadline := time.Now().Add(15 * time.Second)
			for {
				if _, err := os.Stat(done); err == nil {
					break
				}
				if time.Now().After(deadline) {
					fail()
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
	}
	os.Exit(0)
}

func fakeAGYApp(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.exe")
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "resources"), 0700); err != nil {
		t.Fatal(err)
	}
	pkg := fmt.Sprintf(`{"name":"antigravity","version":%q}`, native.AppVersion)
	index := fmt.Sprintf(`{"files":{"package.json":{"size":%d,"offset":"0"}}}`, len(pkg))
	b := make([]byte, 16)
	binary.LittleEndian.PutUint32(b, 4)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(index)+8))
	binary.LittleEndian.PutUint32(b[12:], uint32(len(index)))
	b = append(b, index...)
	b = append(b, pkg...)
	if err := os.WriteFile(filepath.Join(dir, "resources/app.asar"), b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func awaitFixture(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("native fixture did not reach expected state")
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestDetachedGatewayPinsServerAndRestoresAfterParentCloses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SUBSHARE_CORE_WORKER_FIXTURE", "1")
	t.Setenv("SUBSHARE_AGY_APP", fakeAGYApp(t))
	var forwards atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+clienttest.Key {
			t.Error("wrong selected key")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/api/me" {
			io.WriteString(w, `{"id":"fixture","username":"fixture","disabled":false}`)
			return
		}
		if r.URL.Path != "/api/gateway/forward" || r.Header.Get("X-Subshare-Target") != "https://cloudcode-pa.googleapis.com/v1internal:fetchUserInfo" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("unexpected gateway route or leaked proxy credentials")
			w.WriteHeader(400)
			return
		}
		forwards.Add(1)
		io.WriteString(w, "fixture-gateway")
	}))
	defer gateway.Close()
	c, err := Open(Options{StateDir: filepath.Join(home, "state"), Kind: Desktop, Vault: &clienttest.Vault{}, Applications: fixtureGatewayAdapters(filepath.Join(home, "state"))})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			c.Close()
		}
	}()
	p, err := c.Login(t.Context(), "first", gateway.URL, clienttest.Key, false)
	if err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(home, native.AppTokenRelative)
	if err := os.MkdirAll(filepath.Dir(original), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("original-native-fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := c.Launcher("agy")
	if err != nil {
		t.Fatal(err)
	}
	ready, done := filepath.Join(home, "ready"), filepath.Join(home, "done")
	t.Cleanup(func() { _ = os.WriteFile(done, []byte("done"), 0600) })
	state, err := l.LaunchSelected(t.Context(), []string{"-test.run=^TestNativeGatewayFixture$", "--", ready, done}, p.Revision)
	if err != nil || state.Phase != "running" || state.Mode != "server" || state.Profile != "first" {
		t.Fatal(state, err)
	}
	awaitFixture(t, func() bool { _, err := os.Stat(ready); return err == nil })
	awaitFixture(t, func() bool { return l.State().Requests >= 1 })
	if _, err := c.Select(Local); err != nil {
		t.Fatal(err)
	}
	if state := l.State(); state.Profile != "first" || state.Mode != "server" {
		t.Fatal("selection changed the running native session", state)
	}
	if _, err := l.Launch(t.Context(), nil); err == nil {
		t.Fatal("launched over running server session")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if err := os.WriteFile(done, []byte("done"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitFixture(t, func() bool {
		b, err := os.ReadFile(original)
		return err == nil && string(b) == "original-native-fixture"
	})
	if forwards.Load() != 2 {
		t.Fatal("parent closure interrupted the gateway session", forwards.Load())
	}
	if _, err := os.Stat(filepath.Join(home, ".subshare/native-runtime-agy/session.json")); !os.IsNotExist(err) {
		t.Fatal("native journal not cleared", err)
	}
}

type fixtureDesktop struct{ targets.DesktopExecutable }

func (fixtureDesktop) RunningPIDs() []int { return nil }
func (f fixtureDesktop) Gateway() targets.GatewayPlan {
	return f.DesktopExecutable.(targets.GatewayExecutable).Gateway()
}
func fixtureGatewayAdapters(dir string) []targets.Adapter {
	app := antigravity.Application(dir)
	app.Desktop = fixtureDesktop{app.Desktop}
	return []targets.Adapter{app}
}

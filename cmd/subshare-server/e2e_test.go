package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestBinaryColdStart(t *testing.T)         { binarySequence(t, "sqlite") }
func TestPostgresBinaryColdStart(t *testing.T) { binarySequence(t, "postgres") }
func binarySequence(t *testing.T, dialect string) {
	t.Helper()
	dsn := testutil.DSN(t, dialect)
	binary := filepath.Join(t.TempDir(), "subshare-server")
	build := exec.Command("go", "build", "-o", binary, ".")
	if data, e := build.CombinedOutput(); e != nil {
		t.Fatalf("binary build failed: %v %s", e, data)
	}
	var random [24]byte
	if _, e := rand.Read(random[:]); e != nil {
		t.Fatal(e)
	}
	password := hex.EncodeToString(random[:])
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	address := listener.Addr().String()
	listener.Close()
	base := "http://" + address
	env := make([]string, 0)
	for _, s := range os.Environ() {
		if !strings.HasPrefix(s, "SUBSHARE_") {
			env = append(env, s)
		}
	}
	env = append(env, "SUBSHARE_DB_DRIVER="+dialect, "SUBSHARE_DB_DSN="+dsn, "SUBSHARE_LISTEN="+address, "SUBSHARE_ORIGIN="+base, "SUBSHARE_SECURE_COOKIES=false", "SUBSHARE_REGISTRATION=true", "SUBSHARE_CURRENCY=CNY")
	command := func(args ...string) *exec.Cmd { c := exec.Command(binary, args...); c.Env = env; return c }
	runCommand := func(wantSuccess bool, args ...string) {
		t.Helper()
		c := command(args...)
		c.Stdin = strings.NewReader(password + "\n")
		data, e := c.CombinedOutput()
		if (e == nil) != wantSuccess {
			t.Fatalf("command %s success=%v want=%v (output redacted)", args[0], e == nil, wantSuccess)
		}
		if bytes.Contains(data, []byte(password)) {
			t.Fatal("password in command output")
		}
	}
	runCommand(true, "migrate")
	runCommand(true, "migrate")
	runCommand(true, "bootstrap", "--username", "root")
	runCommand(false, "bootstrap", "--username", "second")
	client := &http.Client{Timeout: 10 * time.Second}
	do := func(c *http.Client, method, path string, body any, headers map[string]string) (int, map[string]any, error) {
		var data []byte
		if body != nil {
			var e error
			data, e = json.Marshal(body)
			if e != nil {
				return 0, nil, e
			}
		}
		req, e := http.NewRequest(method, base+path, bytes.NewReader(data))
		if e != nil {
			return 0, nil, e
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		r, e := c.Do(req)
		if e != nil {
			return 0, nil, e
		}
		defer r.Body.Close()
		var out map[string]any
		e = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&out)
		return r.StatusCode, out, e
	}
	call := func(c *http.Client, want int, method, path string, body any, headers map[string]string) map[string]any {
		t.Helper()
		code, out, e := do(c, method, path, body, headers)
		if e != nil {
			t.Fatalf("HTTP %s %s failed (%T)", method, path, e)
		}
		if code != want {
			t.Fatalf("HTTP %s %s status %d want %d (body redacted)", method, path, code, want)
		}
		return out
	}
	var process *exec.Cmd
	start := func() {
		t.Helper()
		process = command("serve")
		process.Stdout = io.Discard
		process.Stderr = io.Discard
		if e := process.Start(); e != nil {
			t.Fatal(e)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			code, _, e := do(client, "GET", "/readyz", nil, nil)
			if e == nil && code == 200 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		process.Process.Kill()
		process.Wait()
		process = nil
		t.Fatal("binary did not become ready")
	}
	stop := func(signal os.Signal) {
		t.Helper()
		if process == nil {
			return
		}
		p := process
		process = nil
		if e := p.Process.Signal(signal); e != nil {
			t.Fatal(e)
		}
		result := make(chan error, 1)
		go func() { result <- p.Wait() }()
		select {
		case e := <-result:
			if signal != os.Kill && e != nil {
				t.Fatal("unclean binary shutdown")
			}
		case <-time.After(12 * time.Second):
			p.Process.Kill()
			<-result
			t.Fatal("binary shutdown timed out")
		}
	}
	t.Cleanup(func() {
		if process != nil {
			process.Process.Kill()
			process.Wait()
		}
		client.CloseIdleConnections()
	})
	start()
	call(client, 200, "GET", "/healthz", nil, nil)
	call(client, 400, "POST", "/api/auth/register", map[string]any{"username": "mallory", "password": password, "role": "root"}, nil)
	u := call(client, 201, "POST", "/api/auth/register", map[string]any{"username": "alice", "password": password}, nil)
	userID := u["id"].(string)
	if u["role"] != "user" {
		t.Fatal("registration role")
	}
	login := func(name string) (map[string]any, map[string]string) {
		jar, _ := cookiejar.New(nil)
		browser := &http.Client{Jar: jar, Timeout: 10 * time.Second}
		defer browser.CloseIdleConnections()
		body := call(browser, 200, "POST", "/api/auth/login", map[string]any{"username": name, "password": password, "mode": "cookie"}, map[string]string{"Origin": base})
		u, _ := url.Parse(base + "/api/me")
		cookies := []string{}
		for _, c := range jar.Cookies(u) {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
		return body, map[string]string{"Cookie": strings.Join(cookies, "; "), "Origin": base, "X-CSRF-Token": body["csrf_token"].(string)}
	}
	root, rh := login("root")
	rootID := root["user"].(map[string]any)["id"].(string)
	_, uh := login("alice")
	call(client, 403, "GET", "/api/users/"+rootID+"/wallet", nil, uh)
	path := "/api/users/" + userID + "/adjustments"
	body := map[string]any{"delta": "10.000000001", "currency": "CNY", "reason": "binary acceptance", "idempotency_key": "binary-topup-0001"}
	call(client, 403, "POST", path, body, uh)
	call(client, 201, "POST", path, body, rh)
	call(client, 200, "POST", path, body, rh)
	changed := map[string]any{"delta": "11", "currency": "CNY", "reason": "binary acceptance", "idempotency_key": "binary-topup-0001"}
	call(client, 409, "POST", path, changed, rh)
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			in := map[string]any{"delta": "0.000000001", "currency": "CNY", "reason": "parallel HTTP", "idempotency_key": fmt.Sprintf("binary-parallel-%04d", i)}
			code, _, e := do(client, "POST", path, in, rh)
			if e == nil && code != 201 {
				e = fmt.Errorf("parallel status %d", code)
			}
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	checkBalance := func() {
		t.Helper()
		b := call(client, 200, "GET", "/api/me/wallet", nil, uh)
		if b["posted_nanos"] != "10000000031" || b["available_nanos"] != "10000000031" {
			t.Fatal("binary balance mismatch")
		}
		ledger := call(client, 200, "GET", "/api/me/ledger?limit=100", nil, uh)
		if len(ledger["entries"].([]any)) != 31 {
			t.Fatal("binary entry count mismatch")
		}
	}
	checkBalance()
	// Browser transport uses real cookie-jar path handling, not synthetic cookies.
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	defer browser.CloseIdleConnections()
	cookie := call(browser, 200, "POST", "/api/auth/login", map[string]any{"username": "alice", "password": password, "mode": "cookie"}, map[string]string{"Origin": base})
	if cookie["access_token"] != nil || cookie["refresh_token"] != nil {
		t.Fatal("bearer tokens in cookie JSON")
	}
	call(browser, 200, "GET", "/api/me", nil, nil)
	call(browser, 403, "POST", "/api/auth/refresh", map[string]any{"mode": "cookie"}, map[string]string{"Origin": base})
	cookie = call(browser, 200, "POST", "/api/auth/refresh", map[string]any{"mode": "cookie"}, map[string]string{"Origin": base, "X-CSRF-Token": cookie["csrf_token"].(string)})
	call(browser, 200, "POST", "/api/auth/logout", nil, map[string]string{"Origin": base, "X-CSRF-Token": cookie["csrf_token"].(string)})
	call(browser, 401, "GET", "/api/me", nil, nil)
	call(client, 409, "PUT", "/api/users/"+rootID, map[string]any{"role": "root", "disabled": true}, rh)
	stop(syscall.SIGTERM)
	start()
	checkBalance()
	call(client, 200, "POST", path, body, rh)
	// Abrupt process death still preserves committed data and session revocations.
	stop(os.Kill)
	start()
	checkBalance()
	call(client, 401, "POST", "/api/auth/refresh", map[string]any{"mode": "bearer", "refresh_token": "old"}, nil)
	call(client, 200, "POST", "/api/users/"+userID+"/revoke-sessions", nil, rh)
	call(client, 401, "GET", "/api/me", nil, uh)
	call(client, 200, "PUT", "/api/users/"+userID, map[string]any{"role": "user", "disabled": true}, rh)
	call(client, 401, "POST", "/api/auth/login", map[string]any{"username": "alice", "password": password, "mode": "cookie"}, map[string]string{"Origin": base})
	stop(syscall.SIGTERM)
	start()
	call(client, 401, "GET", "/api/me", nil, uh)
	call(client, 200, "PUT", "/api/users/"+userID, map[string]any{"role": "user", "disabled": false}, rh)
	_, uh = login("alice")
	checkBalance()
	stop(syscall.SIGTERM)
	t.Logf("%s real binary: migrate/bootstrap/register/auth; 30 concurrent HTTP nanos + idempotency; 10000000031 nanos / 31 entries; SIGTERM+SIGKILL restarts; cookie CSRF; refresh reuse; disable/revoke persistence PASS", dialect)
}

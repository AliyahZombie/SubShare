package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T, f Forward) *Proxy {
	t.Helper()
	ca, e := NewCA(filepath.Join(t.TempDir(), "ca"))
	if e != nil {
		t.Fatal(e)
	}
	p, e := Start(Options{CA: ca, Forward: f})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { p.Close() })
	return p
}
func clientFor(t *testing.T, p *Proxy) *http.Client {
	u, _ := url.Parse(p.URL())
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(p.ca.PEM)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}, Timeout: 4 * time.Second}
}
func connect(t *testing.T, p *Proxy, host, auth string) net.Conn {
	t.Helper()
	c, e := net.Dial("tcp", p.listener.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	c.SetDeadline(time.Now().Add(4 * time.Second))
	io.WriteString(c, "CONNECT "+host+" HTTP/1.1\r\nHost: "+host+"\r\nProxy-Authorization: "+auth+"\r\n\r\n")
	resp, e := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if e != nil {
		t.Fatal(e)
	}
	if resp.StatusCode != 200 {
		c.Close()
		t.Fatalf("connect status %d", resp.StatusCode)
	}
	return c
}
func TestPrivateCAAndManagedTunnel(t *testing.T) {
	var calls atomic.Int32
	p := fixture(t, func(w http.ResponseWriter, r *http.Request, target string) {
		calls.Add(1)
		if r.Header.Get("Proxy-Authorization") != "" || target != "https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels" {
			t.Error("auth/target")
		}
		io.WriteString(w, `{"models":[]}`)
	})
	u, _ := url.Parse(p.URL())
	if !strings.HasPrefix(u.Host, "127.0.0.1:") {
		t.Fatal("not loopback")
	}
	resp, e := clientFor(t, p).Post("https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != `{"models":[]}` || calls.Load() != 1 {
		t.Fatal("forward")
	}
	for _, n := range []string{"ca.pem", "ca-key.pem", "ca-bundle.pem"} {
		st, e := os.Stat(filepath.Join(filepath.Dir(p.ca.Path), n))
		if e != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
			t.Fatalf("CA permissions for %s: %v %v", n, st, e)
		}
	}
	bundleBytes, e := os.ReadFile(p.ca.BundlePath)
	if e != nil || !strings.Contains(string(bundleBytes), string(p.ca.PEM)) {
		t.Fatalf("ca-bundle.pem missing SubShare CA: err=%v", e)
	}
	leaf, e := p.ca.Leaf("cloudcode-pa.googleapis.com")
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(leaf.Certificate[0])
	if e != nil || len(cert.DNSNames) != 1 || cert.VerifyHostname("daily-cloudcode-pa.googleapis.com") == nil {
		t.Fatal("wildcard leaf")
	}
}
func TestProxyAuthenticationAndTunnelPolicy(t *testing.T) {
	var calls atomic.Int32
	p := fixture(t, func(w http.ResponseWriter, r *http.Request, s string) { calls.Add(1) })
	for _, host := range []string{"127.0.0.1:443", "[::1]:443", "169.254.169.254:443", "cloudcode-pa.googleapis.com:444", "cloudcode-pa.googleapis.com.:443", "accounts.google.com:443", "generativelanguage.googleapis.com:443", "aiplatform.googleapis.com:443"} {
		c, e := net.Dial("tcp", p.listener.Addr().String())
		if e != nil {
			t.Fatal(e)
		}
		io.WriteString(c, "CONNECT "+host+" HTTP/1.1\r\nHost: "+host+"\r\nProxy-Authorization: "+p.auth+"\r\n\r\n")
		r, e := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		c.Close()
		if e != nil || r.StatusCode != 403 {
			t.Fatalf("policy %s", host)
		}
	}
	for _, a := range []string{"", "Basic invalid"} {
		c, _ := net.Dial("tcp", p.listener.Addr().String())
		io.WriteString(c, "CONNECT cloudcode-pa.googleapis.com:443 HTTP/1.1\r\nHost: cloudcode-pa.googleapis.com:443\r\nProxy-Authorization: "+a+"\r\n\r\n")
		r, e := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		c.Close()
		if e != nil || r.StatusCode != 407 {
			t.Fatal("proxy auth")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized dispatch")
	}
}
func TestSNIHostAndRouteBinding(t *testing.T) {
	var calls atomic.Int32
	p := fixture(t, func(w http.ResponseWriter, r *http.Request, s string) { calls.Add(1) })
	for _, sni := range []string{"", "daily-cloudcode-pa.googleapis.com", "accounts.google.com"} {
		c := connect(t, p, "cloudcode-pa.googleapis.com:443", p.auth)
		tlsconn := tls.Client(c, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
		if tlsconn.Handshake() == nil {
			t.Fatal("SNI mismatch")
		}
		c.Close()
	}
	for _, h := range []string{"daily-cloudcode-pa.googleapis.com", "accounts.google.com"} {
		c := connect(t, p, "cloudcode-pa.googleapis.com:443", p.auth)
		tc := tls.Client(c, &tls.Config{ServerName: "cloudcode-pa.googleapis.com", InsecureSkipVerify: true})
		if e := tc.Handshake(); e != nil {
			t.Fatal(e)
		}
		io.WriteString(tc, "POST /v1internal:fetchAvailableModels HTTP/1.1\r\nHost: "+h+"\r\nContent-Length: 2\r\n\r\n{}")
		r, e := http.ReadResponse(bufio.NewReader(tc), nil)
		tc.Close()
		if e != nil || r.StatusCode != 403 {
			t.Fatal("host binding")
		}
	}
	r, e := clientFor(t, p).Post("https://cloudcode-pa.googleapis.com/v1internal:deleteAccount", "application/json", strings.NewReader(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	r.Body.Close()
	if r.StatusCode != 403 || calls.Load() != 0 {
		t.Fatal("dangerous dispatch")
	}
}
func TestManagedStreamBackpressure(t *testing.T) {
	release := make(chan struct{})
	p := fixture(t, func(w http.ResponseWriter, r *http.Request, s string) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-release
		io.WriteString(w, "data: last\n\n")
	})
	c := clientFor(t, p)
	resp, e := c.Post("https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", "application/json", strings.NewReader(`{}`))
	if e != nil {
		close(release)
		t.Fatal(e)
	}
	b := make([]byte, len("data: first\n\n"))
	_, e = io.ReadFull(resp.Body, b)
	close(release)
	if e != nil || string(b) != "data: first\n\n" {
		t.Fatal("buffered stream")
	}
	tail, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(tail) != "data: last\n\n" {
		t.Fatal("tail")
	}
}

func TestIndependentRequestsAreConcurrent(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	p := fixture(t, func(w http.ResponseWriter, r *http.Request, target string) {
		entered <- struct{}{}
		<-release
		io.WriteString(w, `{}`)
	})
	defer close(release)
	done := make(chan error, 2)
	for range 2 {
		go func() {
			resp, e := clientFor(t, p).Post("https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
			if e == nil {
				resp.Body.Close()
			}
			done <- e
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("independent request serialized")
		}
	}
	release <- struct{}{}
	release <- struct{}{}
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
}

func TestPersistentCAReuseAndExpiryRotation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	now := time.Now()
	first, e := newCA(dir, now)
	if e != nil {
		t.Fatal(e)
	}
	if first.Certificate.NotAfter.Before(now.AddDate(9, 0, 0)) {
		t.Fatal("short lived CA")
	}
	for _, after := range []time.Duration{0, 25 * time.Hour, 300 * 24 * time.Hour} {
		next, e := newCA(dir, now.Add(after))
		if e != nil {
			t.Fatal(e)
		}
		if !strings.EqualFold(string(first.PEM), string(next.PEM)) {
			t.Fatal("CA unexpectedly replaced")
		}
	}
	next, e := newCA(dir, first.Certificate.NotAfter.Add(-29*24*time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	if string(first.PEM) == string(next.PEM) {
		t.Fatal("expiring CA not rotated")
	}
	loaded, e := newCA(dir, first.Certificate.NotAfter.Add(-28*24*time.Hour))
	if e != nil || string(next.PEM) != string(loaded.PEM) {
		t.Fatal("rotated pair not reusable", e)
	}
	// A torn pair is detected rather than serving leaves with a mismatched key.
	os.WriteFile(filepath.Join(dir, "ca.pem"), first.PEM, 0600)
	repaired, e := newCA(dir, now)
	if e != nil {
		t.Fatal(e)
	}
	leaf, e := repaired.Leaf("www.googleapis.com")
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(leaf.Certificate[0])
	if e != nil || cert.CheckSignatureFrom(repaired.Certificate) != nil {
		t.Fatal("invalid recovered pair", e)
	}
}

func TestProxyRequestAndConnectionLimits(t *testing.T) {
	entered := make(chan struct{}, 32)
	release := make(chan struct{})
	done := make(chan error, 32)
	p := fixture(t, func(w http.ResponseWriter, r *http.Request, target string) {
		entered <- struct{}{}
		<-release
		io.WriteString(w, `{}`)
	})
	defer close(release)
	h := clientFor(t, p)
	for range 32 {
		go func() {
			resp, e := h.Post("https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
			if e == nil {
				resp.Body.Close()
			}
			done <- e
		}()
	}
	for range 32 {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("request concurrency cap too small")
		}
	}
	resp, e := h.Post("https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 {
		t.Fatal("request limit not enforced", resp.StatusCode)
	}
	for range 32 {
		release <- struct{}{}
	}
	for range 32 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	// track rejects excess connections without exceeding the bounded registry.
	bounded := fixture(t, func(http.ResponseWriter, *http.Request, string) {})
	var peers []net.Conn
	defer func() {
		for _, c := range peers {
			c.Close()
		}
	}()
	for range 128 {
		a, b := net.Pipe()
		peers = append(peers, a, b)
		if !bounded.track(a) {
			t.Fatal("connection capacity unexpectedly exhausted")
		}
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if bounded.track(a) {
		t.Fatal("connection limit not enforced")
	}
}

func TestDirectPassthroughNonGoogleTunnelAndLargeBody(t *testing.T) {
	// 1. HTTPS CONNECT passthrough to a non-Google host must NOT MITM (client validates upstream's own TLS cert).
	upstreamTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "direct-tls-ok:"+r.Host)
	}))
	defer upstreamTLS.Close()

	// 2. Plain HTTP forwarding to a non-Google host must work without MITM.
	upstreamHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("Proxy-Authorization leaked to direct HTTP upstream")
		}
		io.WriteString(w, "direct-http-ok:"+r.Host)
	}))
	defer upstreamHTTP.Close()

	var managedCalls atomic.Int32
	ca, err := NewCA(filepath.Join(t.TempDir(), "ca"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(Options{
		CA: ca,
		Forward: func(w http.ResponseWriter, r *http.Request, target string) {
			managedCalls.Add(1)
			b, readErr := io.ReadAll(r.Body)
			if readErr != nil {
				http.Error(w, readErr.Error(), 413)
				return
			}
			w.Header().Set("X-Received-Bytes", string(rune('0')))
			if len(b) < 2<<20 {
				http.Error(w, "too small", 400)
				return
			}
			io.WriteString(w, `{"ok":true}`)
		},
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			switch addr {
			case "example.org:443":
				return (&net.Dialer{}).DialContext(ctx, network, upstreamTLS.Listener.Addr().String())
			case "example.org:80":
				return (&net.Dialer{}).DialContext(ctx, network, upstreamHTTP.Listener.Addr().String())
			default:
				return nil, net.UnknownNetworkError("unexpected dial " + addr)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	u, _ := url.Parse(p.URL())
	// Client trusts ONLY upstreamTLS's cert (NOT SubShare's MITM CA), proving zero MITM!
	tlsPool := x509.NewCertPool()
	tlsPool.AddCert(upstreamTLS.Certificate())
	directClient := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(u),
			TLSClientConfig: &tls.Config{RootCAs: tlsPool, ServerName: "example.com"},
		},
		Timeout: 4 * time.Second,
	}
	resp, err := directClient.Get("https://example.org/hello")
	if err != nil {
		t.Fatalf("direct HTTPS passthrough failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "direct-tls-ok:example.org" {
		t.Fatalf("unexpected direct HTTPS response: %d %q", resp.StatusCode, string(body))
	}
	if managedCalls.Load() != 0 {
		t.Fatal("non-Google HTTPS request hit managed forwarder")
	}

	resp, err = directClient.Get("http://example.org/plain")
	if err != nil {
		t.Fatalf("direct HTTP passthrough failed: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "direct-http-ok:example.org" {
		t.Fatalf("unexpected direct HTTP response: %d %q", resp.StatusCode, string(body))
	}

	// Unauthenticated CONNECT to non-Google host must still return 407.
	rawConn, err := net.Dial("tcp", p.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(rawConn, "CONNECT example.org:443 HTTP/1.1\r\nHost: example.org:443\r\n\r\n")
	unauthResp, err := http.ReadResponse(bufio.NewReader(rawConn), &http.Request{Method: "CONNECT"})
	rawConn.Close()
	if err != nil || unauthResp.StatusCode != 407 {
		t.Fatalf("unauthenticated passthrough not rejected: err=%v resp=%v", err, unauthResp)
	}

	// Managed MITM proxy must accept >1 MiB (e.g. 2 MiB) inference payloads under 50 MiB limit.
	twoMiB := `{"model":"stub-model","request":{"contents":[{"parts":[{"text":"` + strings.Repeat("b", 2<<20) + `"}]}]}}`
	resp, err = clientFor(t, p).Post("https://cloudcode-pa.googleapis.com/v1internal:generateContent", "application/json", strings.NewReader(twoMiB))
	if err != nil {
		t.Fatalf("2 MiB managed POST failed: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != `{"ok":true}` || managedCalls.Load() != 1 {
		t.Fatalf("2 MiB managed POST unexpected result: %d %q calls=%d", resp.StatusCode, string(body), managedCalls.Load())
	}
}

func TestBlockedUnmanagedGoogleTelemetryAndAIHostsNeverTunnelDirect(t *testing.T) {
	var directDialCalls atomic.Int32
	var managedCalls atomic.Int32
	ca, err := NewCA(filepath.Join(t.TempDir(), "ca"))
	if err != nil {
		t.Fatal(err)
	}
	upstreamTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok:"+r.Host)
	}))
	defer upstreamTLS.Close()

	allowedHosts := []string{
		"storage.googleapis.com",
		"artifactregistry.googleapis.com",
		"compute.googleapis.com",
		"fonts.googleapis.com",
		"logging.googleapis.com",
		"monitoring.googleapis.com",
		"tools.google.com",
		"github.com",
		"registry.npmjs.org",
	}
	allowedSet := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		allowedSet[h+":443"] = true
	}

	p, err := Start(Options{
		CA: ca,
		Forward: func(w http.ResponseWriter, r *http.Request, target string) {
			managedCalls.Add(1)
			io.WriteString(w, `{}`)
		},
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			directDialCalls.Add(1)
			if allowedSet[addr] {
				return (&net.Dialer{}).DialContext(ctx, network, upstreamTLS.Listener.Addr().String())
			}
			return nil, net.UnknownNetworkError("unexpected direct dial to " + addr)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	blockedHosts := []string{
		"accounts.google.com",
		"generativelanguage.googleapis.com",
		"aiplatform.googleapis.com",
		"us-central1-aiplatform.googleapis.com",
		"autopush-cloudcode-pa.googleapis.com",
		"firebaselogging.googleapis.com",
		"firebaselogging-pa.googleapis.com",
		"clientmetrics-pa.googleapis.com",
		"crash2.googleapis.com",
		"crashlyticsreports-pa.googleapis.com",
	}

	for _, h := range blockedHosts {
		// HTTPS CONNECT must fail closed with 403 and never dial upstream directly.
		c, dialErr := net.Dial("tcp", p.listener.Addr().String())
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		target := h + ":443"
		io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\nProxy-Authorization: "+p.auth+"\r\n\r\n")
		resp, readErr := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		c.Close()
		if readErr != nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CONNECT %s: got err=%v status=%v, want 403", target, readErr, resp)
		}

		// Plain HTTP forwarding to blocked host must also fail closed with 403.
		c2, dialErr := net.Dial("tcp", p.listener.Addr().String())
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		io.WriteString(c2, "GET http://"+h+"/ping HTTP/1.1\r\nHost: "+h+"\r\nProxy-Authorization: "+p.auth+"\r\n\r\n")
		resp2, readErr := http.ReadResponse(bufio.NewReader(c2), &http.Request{Method: "GET"})
		c2.Close()
		if readErr != nil || resp2.StatusCode != http.StatusForbidden {
			t.Fatalf("HTTP %s: got err=%v status=%v, want 403", h, readErr, resp2)
		}
	}

	if directDialCalls.Load() != 0 {
		t.Fatalf("blocked Google hosts triggered %d direct dials", directDialCalls.Load())
	}
	if managedCalls.Load() != 0 {
		t.Fatalf("blocked Google hosts hit managed forwarder %d times", managedCalls.Load())
	}
	if got := p.Stats().DeniedCount; got != int64(len(blockedHosts)*2) {
		t.Fatalf("Stats().DeniedCount = %d, want %d", got, len(blockedHosts)*2)
	}

	// Developer/GCP and general internet hosts must still tunnel directly in client mode.
	u, _ := url.Parse(p.URL())
	tlsPool := x509.NewCertPool()
	tlsPool.AddCert(upstreamTLS.Certificate())
	directClient := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(u),
			TLSClientConfig: &tls.Config{RootCAs: tlsPool, ServerName: "example.com"},
		},
		Timeout: 4 * time.Second,
	}
	for _, host := range allowedHosts {
		resp, reqErr := directClient.Get("https://" + host + "/docs")
		if reqErr != nil {
			t.Fatalf("direct HTTPS passthrough to %s failed: %v", host, reqErr)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(b) != "ok:"+host {
			t.Fatalf("unexpected direct response from %s: %d %q", host, resp.StatusCode, string(b))
		}
	}
	if directDialCalls.Load() != int32(len(allowedHosts)) {
		t.Fatalf("expected %d direct dials for allowed passthrough hosts, got %d", len(allowedHosts), directDialCalls.Load())
	}
}

func TestDenyDirectPassthroughRejectsAllUnmanagedHosts(t *testing.T) {
	var directDialCalls atomic.Int32
	var managedCalls atomic.Int32
	ca, err := NewCA(filepath.Join(t.TempDir(), "ca"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(Options{
		CA:                    ca,
		DenyDirectPassthrough: true,
		Forward: func(w http.ResponseWriter, r *http.Request, target string) {
			managedCalls.Add(1)
			io.WriteString(w, `{"models":[]}`)
		},
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			directDialCalls.Add(1)
			return nil, net.UnknownNetworkError("must never direct dial " + addr)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	unmanagedHosts := []string{
		"storage.googleapis.com",
		"example.com",
		"github.com",
		"accounts.google.com",
		"firebaselogging-pa.googleapis.com",
	}
	for _, h := range unmanagedHosts {
		c, dialErr := net.Dial("tcp", p.listener.Addr().String())
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		target := h + ":443"
		io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\nProxy-Authorization: "+p.auth+"\r\n\r\n")
		resp, readErr := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		body, _ := io.ReadAll(resp.Body)
		c.Close()
		if readErr != nil || resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "proxy_policy_denied") {
			t.Fatalf("CONNECT %s: got err=%v status=%v body=%q, want 403 proxy_policy_denied", target, readErr, resp, string(body))
		}

		c2, dialErr := net.Dial("tcp", p.listener.Addr().String())
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		io.WriteString(c2, "GET http://"+h+"/ping HTTP/1.1\r\nHost: "+h+"\r\nProxy-Authorization: "+p.auth+"\r\n\r\n")
		resp2, readErr := http.ReadResponse(bufio.NewReader(c2), &http.Request{Method: "GET"})
		body2, _ := io.ReadAll(resp2.Body)
		c2.Close()
		if readErr != nil || resp2.StatusCode != http.StatusForbidden || !strings.Contains(string(body2), "proxy_policy_denied") {
			t.Fatalf("HTTP %s: got err=%v status=%v body=%q, want 403 proxy_policy_denied", h, readErr, resp2, string(body2))
		}
	}

	if directDialCalls.Load() != 0 {
		t.Fatalf("DenyDirectPassthrough triggered %d direct dials, want 0", directDialCalls.Load())
	}
	if managedCalls.Load() != 0 {
		t.Fatalf("unmanaged hosts hit managed forwarder %d times, want 0", managedCalls.Load())
	}
	if got := p.Stats().DeniedCount; got != int64(len(unmanagedHosts)*2) {
		t.Fatalf("Stats().DeniedCount = %d, want %d", got, len(unmanagedHosts)*2)
	}

	// Managed host must still succeed via Forward without any direct dial.
	resp, err := clientFor(t, p).Post("https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("managed request under DenyDirectPassthrough failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || managedCalls.Load() != 1 || directDialCalls.Load() != 0 {
		t.Fatalf("managed request unexpected state: status=%d managed=%d direct=%d", resp.StatusCode, managedCalls.Load(), directDialCalls.Load())
	}
}

func TestHostPolicySingleSourceOfTruth(t *testing.T) {
	managed := []string{
		"cloudcode-pa.googleapis.com",
		"daily-cloudcode-pa.googleapis.com",
		"oauth2.googleapis.com",
		"www.googleapis.com",
		"play.googleapis.com",
		"aicode.googleapis.com",
	}
	for _, h := range managed {
		if !IsManagedHost(h) {
			t.Fatalf("IsManagedHost(%q) = false, want true", h)
		}
		if IsBlockedHost(h) {
			t.Fatalf("IsBlockedHost(%q) = true, want false (managed host)", h)
		}
		if !IsInterceptedOrBlockedHost(h) {
			t.Fatalf("IsInterceptedOrBlockedHost(%q) = false, want true", h)
		}
		if !MatchesNoProxyBypass(h) {
			t.Fatalf("MatchesNoProxyBypass(%q) = false, want true", h)
		}
	}

	blocked := []string{
		"accounts.google.com",
		"generativelanguage.googleapis.com",
		"aiplatform.googleapis.com",
		"us-central1-aiplatform.googleapis.com",
		"autopush-cloudcode-pa.googleapis.com",
		"firebaselogging.googleapis.com",
		"firebaselogging-pa.googleapis.com",
		"clientmetrics-pa.googleapis.com",
		"crash2.googleapis.com",
		"crashlyticsreports-pa.googleapis.com",
	}
	for _, h := range blocked {
		if IsManagedHost(h) {
			t.Fatalf("IsManagedHost(%q) = true, want false", h)
		}
		if !IsBlockedHost(h) {
			t.Fatalf("IsBlockedHost(%q) = false, want true", h)
		}
		if !IsInterceptedOrBlockedHost(h) {
			t.Fatalf("IsInterceptedOrBlockedHost(%q) = false, want true", h)
		}
		if !MatchesNoProxyBypass(h) {
			t.Fatalf("MatchesNoProxyBypass(%q) = false, want true", h)
		}
	}

	bypassEntries := []string{
		"*",
		".googleapis.com",
		"*.googleapis.com",
		"googleapis.com",
		".google.com",
		"*.google.com",
		"google.com",
		".com",
		"com",
		"AIPLATFORM.GOOGLEAPIS.COM:443",
		"*-aiplatform.googleapis.com",
		"*-cloudcode-pa.googleapis.com",
		"cloudcode-pa.googleapis.com.",
	}
	for _, e := range bypassEntries {
		if !MatchesNoProxyBypass(e) {
			t.Fatalf("MatchesNoProxyBypass(%q) = false, want true", e)
		}
	}

	allowed := []string{
		"localhost",
		"127.0.0.1",
		"::1",
		"[::1]:8080",
		"10.0.0.0/8",
		"internal.corp",
		".internal.corp",
		"storage.googleapis.com",
		"artifactregistry.googleapis.com",
		"compute.googleapis.com",
		"fonts.googleapis.com",
		"logging.googleapis.com",
		"monitoring.googleapis.com",
		"tools.google.com",
		"github.com",
		"api.github.com",
		"registry.npmjs.org",
		"mygoogleapis.com",
		"developers.google.com",
		"fonts.gstatic.com",
	}
	for _, h := range allowed {
		if IsInterceptedOrBlockedHost(h) {
			t.Fatalf("IsInterceptedOrBlockedHost(%q) = true, want false", h)
		}
		if MatchesNoProxyBypass(h) {
			t.Fatalf("MatchesNoProxyBypass(%q) = true, want false", h)
		}
	}
}

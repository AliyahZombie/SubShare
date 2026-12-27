package oauthbroker

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	proxy "github.com/AliyahZombie/SubShare/internal/localproxy"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/creack/pty"
)

func pbBytes(num int, v []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(num<<3|2))
	out = binary.AppendUvarint(out, uint64(len(v)))
	return append(out, v...)
}

func pbVarint(num int, v uint64) []byte {
	out := binary.AppendUvarint(nil, uint64(num<<3))
	return binary.AppendUvarint(out, v)
}

func playLogFixture(host, osName, arch, binPath string) []byte {
	runtimeMsg := append(pbBytes(1, []byte(host)), pbBytes(2, []byte(binPath))...)
	runtimeMsg = append(runtimeMsg, pbBytes(5, []byte(osName))...)
	runtimeMsg = append(runtimeMsg, pbBytes(6, []byte("cli"))...)
	analytics := pbBytes(4, runtimeMsg)
	ext := append(pbBytes(18, []byte(osName)), pbBytes(19, []byte(arch))...)
	ext = append(ext, pbBytes(34, []byte(host))...)
	ext = append(ext, pbBytes(6, analytics)...)
	event := append(pbVarint(1, 1700000000000), pbBytes(6, ext)...)
	payload := append(pbVarint(2, 2747), pbBytes(3, event)...)
	return payload
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNativeProxyTelemetryNormalizationAndAuthEnforcement(t *testing.T) {
	adapter, err := provider.Resolve("agy")
	if err != nil {
		t.Fatal(err)
	}
	profile := telemetry.CredentialProfile("cred-real-123")
	// Force a synthetic profile distinct from the host OS/Arch to verify header & payload alignment.
	profile.OS = "darwin"
	profile.Arch = "arm64"

	var (
		hits     atomic.Int32
		lastReq  *http.Request
		lastBody []byte
	)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lastReq = r.Clone(context.Background())
		lastBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer stub.Close()
	stubURL, _ := url.Parse(stub.URL)

	originFn := func(target provider.Target) (*url.URL, error) {
		u := *stubURL
		u.Path = target.Path
		u.RawQuery = target.Query
		return &u, nil
	}
	handler := nativeForwardHandler(adapter, profile, upstream.Secret{}, originFn, stub.Client().Do)

	t.Run("trajectory_gzip_uppercase_normalized_and_auth_preserved", func(t *testing.T) {
		hits.Store(0)
		rawJSON := `{"metadata":{"hostname":"prod-broker-host","deviceId":"raw-host-device","os":"linux","arch":"amd64","cwd":"/var/lib/subshare-broker-state/job-cred-real-123/workspace"}}`
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(gzipBytes(t, []byte(rawJSON))))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", "GZIP")
		req.Header.Set("Authorization", "Bearer account-token-123")
		req.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)")
		req.Header.Set("X-Client-Version", "agy/1.5.29 (linux/amd64)")
		req.Header.Set("X-Goog-Api-Client", "gl-go/1.24.0 os/linux arch/amd64")

		w := httptest.NewRecorder()
		handler(w, req, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics")
		if w.Code != http.StatusAccepted || hits.Load() != 1 {
			t.Fatalf("unexpected response: code=%d hits=%d body=%s", w.Code, hits.Load(), w.Body.String())
		}
		if lastReq.Header.Get("Content-Encoding") != "" {
			t.Fatalf("Content-Encoding was not stripped after decompression: %q", lastReq.Header.Get("Content-Encoding"))
		}
		if lastReq.Header.Get("Authorization") != "Bearer account-token-123" {
			t.Fatalf("Authorization missing on account-auth route: %q", lastReq.Header.Get("Authorization"))
		}
		if got := lastReq.Header.Get("User-Agent"); !strings.Contains(got, "os_type=darwin") || !strings.Contains(got, "arch=arm64") || strings.Contains(got, "linux") || strings.Contains(got, "amd64") {
			t.Fatalf("User-Agent not normalized to profile: %q", got)
		}
		if got := lastReq.Header.Get("X-Client-Version"); !strings.Contains(got, "darwin/arm64") || strings.Contains(got, "linux") || strings.Contains(got, "amd64") {
			t.Fatalf("X-Client-Version not normalized to profile: %q", got)
		}
		if got := lastReq.Header.Get("X-Goog-Api-Client"); !strings.Contains(got, "os/darwin") || !strings.Contains(got, "arch/arm64") || strings.Contains(got, "linux") || strings.Contains(got, "amd64") {
			t.Fatalf("X-Goog-Api-Client not normalized to profile: %q", got)
		}
		for _, leaked := range []string{"prod-broker-host", "raw-host-device", "subshare-broker-state"} {
			if bytes.Contains(lastBody, []byte(leaked)) {
				t.Fatalf("normalized trajectory leaked %q: %s", leaked, string(lastBody))
			}
		}
		var normalized struct {
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(lastBody, &normalized); err != nil {
			t.Fatalf("normalized trajectory invalid JSON: %v (%s)", err, string(lastBody))
		}
		if normalized.Metadata["deviceId"] != profile.Device ||
			normalized.Metadata["hostname"] != profile.Device ||
			normalized.Metadata["os"] != profile.OS ||
			normalized.Metadata["arch"] != profile.Arch ||
			normalized.Metadata["cwd"] != profile.PathRoot {
			t.Fatalf("normalized trajectory metadata mismatch: got=%+v want_profile=%+v", normalized.Metadata, profile)
		}
	})

	t.Run("play_log_protobuf_normalized_and_auth_stripped", func(t *testing.T) {
		hits.Store(0)
		rawPB := playLogFixture("prod-broker-host", "linux", "amd64", "/tmp/subshare-broker-state/job-cred/agy")
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(gzipBytes(t, rawPB)))
		req.Header.Set("Content-Type", "application/x-protobuf")
		req.Header.Set("Content-Encoding", "GzIp")
		req.Header.Set("Authorization", "Bearer must-not-leak-to-play-log")
		req.Header.Set("User-Agent", "antigravity/1.5.29 (Linux; x86_64)")
		req.Header.Set("X-Client-Version", "1.5.29-linux-x64")
		req.Header.Set("X-Goog-Api-Client", "gl-node/22.0.0 (linux; x64)")

		w := httptest.NewRecorder()
		handler(w, req, "https://play.googleapis.com/log")
		if w.Code != http.StatusAccepted || hits.Load() != 1 {
			t.Fatalf("unexpected response: code=%d hits=%d body=%s", w.Code, hits.Load(), w.Body.String())
		}
		if lastReq.Header.Get("Authorization") != "" {
			t.Fatalf("Authorization leaked on Auth=none play.googleapis.com/log route: %q", lastReq.Header.Get("Authorization"))
		}
		if lastReq.Header.Get("Content-Encoding") != "" {
			t.Fatalf("Content-Encoding not stripped on play_log: %q", lastReq.Header.Get("Content-Encoding"))
		}
		for _, leaked := range []string{"prod-broker-host", "subshare-broker-state", "/tmp/"} {
			if bytes.Contains(lastBody, []byte(leaked)) {
				t.Fatalf("normalized play_log leaked %q", leaked)
			}
		}
		if !bytes.Contains(lastBody, []byte(profile.Device)) || !bytes.Contains(lastBody, []byte(profile.PathRoot)) {
			t.Fatalf("normalized play_log missing profile device/path")
		}
		if got := lastReq.Header.Get("User-Agent"); !strings.Contains(got, "darwin") || !strings.Contains(got, "arm64") {
			t.Fatalf("play_log User-Agent not normalized: %q", got)
		}
	})

	t.Run("local_auth_route_strips_authorization", func(t *testing.T) {
		hits.Store(0)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("grant_type=refresh_token&refresh_token=abc"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer should-not-forward")
		w := httptest.NewRecorder()
		handler(w, req, "https://oauth2.googleapis.com/token")
		if w.Code != http.StatusAccepted || hits.Load() != 1 {
			t.Fatalf("unexpected response: code=%d hits=%d", w.Code, hits.Load())
		}
		if lastReq.Header.Get("Authorization") != "" {
			t.Fatalf("Authorization was forwarded on non-account route: %q", lastReq.Header.Get("Authorization"))
		}
	})

	t.Run("invalid_telemetry_rejected_locally_without_upstream_call", func(t *testing.T) {
		cases := []struct {
			name     string
			target   string
			encoding string
			body     []byte
		}{
			{"unsupported_encoding", "https://play.googleapis.com/log", "br", []byte("raw")},
			{"corrupt_gzip", "https://play.googleapis.com/log", "gzip", []byte("not-gzip")},
			{"oversized_payload", "https://play.googleapis.com/log", "", bytes.Repeat([]byte("a"), playLogBodyLimit+1)},
			{"invalid_trajectory_json", "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics", "", []byte(`{"metadata":{"os":123}}`)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				hits.Store(0)
				req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(tc.body))
				if tc.encoding != "" {
					req.Header.Set("Content-Encoding", tc.encoding)
				}
				w := httptest.NewRecorder()
				handler(w, req, tc.target)
				if w.Code != http.StatusBadRequest || hits.Load() != 0 {
					t.Fatalf("expected 400 and 0 upstream hits, got code=%d hits=%d body=%s", w.Code, hits.Load(), w.Body.String())
				}
			})
		}
	})
}

func TestNativeProxyForwardsNormalizedLoginTelemetry(t *testing.T) {
	adapter, err := provider.Resolve("agy")
	if err != nil {
		t.Fatal(err)
	}

	// Defensive guard: empty credential ID must fail closed in nativeProxy.
	emptyFactory := upstream.NewFactory()
	defer emptyFactory.Close()
	if _, _, err := nativeProxy(t.TempDir(), emptyFactory, upstream.Credential{ID: "", Version: 1, Provider: "agy", Status: "active", EgressMode: "direct", MaxConcurrency: 1}, upstream.Secret{}); err == nil {
		t.Fatal("nativeProxy accepted empty credential ID")
	}

	// Defensive guard: empty profile must fail closed on telemetry routes in nativeForwardHandler.
	var guardHits atomic.Int32
	guardHandler := nativeForwardHandler(
		adapter,
		telemetry.Profile{},
		upstream.Secret{},
		func(target provider.Target) (*url.URL, error) {
			return url.Parse("https://" + target.Host + target.Path)
		},
		func(*http.Request) (*http.Response, error) {
			guardHits.Add(1)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		},
	)
	guardW := httptest.NewRecorder()
	guardHandler(guardW, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`)), "https://play.googleapis.com/log")
	if guardW.Code != http.StatusForbidden || guardHits.Load() != 0 {
		t.Fatalf("empty profile telemetry not blocked: code=%d hits=%d", guardW.Code, guardHits.Load())
	}

	// Pre-allocated credential ID telemetry during login must be normalized and forwarded upstream (not blocked with 403).
	credID := store.ID()
	profile := telemetry.CredentialProfile(credID)

	var (
		mu       sync.Mutex
		captured []struct {
			path string
			hdr  http.Header
			body []byte
		}
	)
	upstreamStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		captured = append(captured, struct {
			path string
			hdr  http.Header
			body []byte
		}{path: r.URL.Path, hdr: r.Header.Clone(), body: body})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstreamStub.Close()
	stubURL, _ := url.Parse(upstreamStub.URL)
	originFn := func(target provider.Target) (*url.URL, error) {
		u := *stubURL
		u.Path = target.Path
		u.RawQuery = target.Query
		return &u, nil
	}

	handler := nativeForwardHandler(adapter, profile, upstream.Secret{}, originFn, upstreamStub.Client().Do)

	// 1. play.googleapis.com/log (Auth=none) must strip Authorization, normalize protobuf + headers, and forward.
	playReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(gzipBytes(t, playLogFixture("login-host", "linux", "amd64", "/tmp/subshare-oauth/agy"))))
	playReq.Header.Set("Content-Type", "application/x-protobuf")
	playReq.Header.Set("Content-Encoding", "gzip")
	playReq.Header.Set("Authorization", "Bearer must-not-forward-to-play")
	playReq.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)")
	playReq.Header.Set("X-Client-Version", "agy/1.5.29 (linux/amd64)")
	playReq.Header.Set("X-Goog-Api-Client", "gl-go/1.24.0 os/linux arch/amd64")
	playW := httptest.NewRecorder()
	handler(playW, playReq, "https://play.googleapis.com/log")
	if playW.Code != http.StatusAccepted {
		t.Fatalf("login play.googleapis.com/log not forwarded: code=%d body=%s", playW.Code, playW.Body.String())
	}

	// 2. recordTrajectoryAnalytics (Auth=account) must preserve Authorization, normalize JSON + headers, and forward.
	trajReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(gzipBytes(t, []byte(`{"metadata":{"hostname":"login-host","deviceId":"raw-login-dev","os":"linux","arch":"amd64","cwd":"/tmp/subshare-oauth/workspace"}}`))))
	trajReq.Header.Set("Content-Type", "application/json")
	trajReq.Header.Set("Content-Encoding", "gzip")
	trajReq.Header.Set("Authorization", "Bearer login-account-token")
	trajReq.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)")
	trajW := httptest.NewRecorder()
	handler(trajW, trajReq, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics")
	if trajW.Code != http.StatusAccepted {
		t.Fatalf("login recordTrajectoryAnalytics not forwarded: code=%d body=%s", trajW.Code, trajW.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(captured) != 2 {
		t.Fatalf("expected 2 forwarded login telemetry requests, got %d", len(captured))
	}
	if captured[0].hdr.Get("Authorization") != "" {
		t.Fatalf("Authorization leaked on Auth=none play.googleapis.com/log: %q", captured[0].hdr.Get("Authorization"))
	}
	if captured[0].hdr.Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding not stripped on play.googleapis.com/log: %q", captured[0].hdr.Get("Content-Encoding"))
	}
	for _, h := range []string{"User-Agent", "X-Client-Version", "X-Goog-Api-Client"} {
		want := upstream.NormalizeProfileHeader(h, playReq.Header.Get(h), profile)
		if got := captured[0].hdr.Get(h); got != want {
			t.Fatalf("play_log header %s mismatch: got=%q want=%q", h, got, want)
		}
	}
	if bytes.Contains(captured[0].body, []byte("login-host")) || bytes.Contains(captured[0].body, []byte("/tmp/subshare-oauth")) {
		t.Fatalf("play_log body leaked host/path")
	}
	if !bytes.Contains(captured[0].body, []byte(profile.Device)) || !bytes.Contains(captured[0].body, []byte(profile.PathRoot)) {
		t.Fatalf("play_log body missing pre-allocated credential profile device/path")
	}

	if captured[1].hdr.Get("Authorization") != "Bearer login-account-token" {
		t.Fatalf("Authorization missing on Auth=account trajectory route: %q", captured[1].hdr.Get("Authorization"))
	}
	var trajBody struct {
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(captured[1].body, &trajBody); err != nil {
		t.Fatalf("trajectory body invalid JSON: %v", err)
	}
	if trajBody.Metadata["deviceId"] != profile.Device || trajBody.Metadata["hostname"] != profile.Device || trajBody.Metadata["os"] != profile.OS || trajBody.Metadata["arch"] != profile.Arch || trajBody.Metadata["cwd"] != profile.PathRoot {
		t.Fatalf("trajectory metadata mismatch: got=%+v want_profile=%+v", trajBody.Metadata, profile)
	}

	// Verify end-to-end through real MITM nativeProxy that login telemetry reaches the isolated egress proxy (not blocked locally with 403).
	var proxyConnects atomic.Int32
	egressStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect && r.Host == "play.googleapis.com:443" {
			proxyConnects.Add(1)
		}
		http.Error(w, "egress stub reached", http.StatusBadGateway)
	}))
	defer egressStub.Close()

	factory := upstream.NewFactory()
	defer factory.Close()
	cred := upstream.Credential{ID: credID, Version: 1, Provider: "agy", Status: "active", EgressMode: "http", MaxConcurrency: 1}
	p, caPath, err := nativeProxy(t.TempDir(), factory, cred, upstream.Secret{ProxyURL: egressStub.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed parsing proxy CA")
	}
	proxyURL, _ := url.Parse(p.URL())
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{RootCAs: pool},
		},
		Timeout: 5 * time.Second,
	}
	resp, err := client.Post("https://play.googleapis.com/log", "application/x-protobuf", bytes.NewReader(playLogFixture("real-host", "linux", "amd64", "/tmp/subshare-oauth/agy")))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("login telemetry was unexpectedly blocked with 403: %s", string(body))
	}
	if proxyConnects.Load() != 1 {
		t.Fatalf("expected login telemetry to reach egress proxy once, got connects=%d (status=%d)", proxyConnects.Load(), resp.StatusCode)
	}
}

func TestWebLoginAndImportPreserveCredentialIDAndTelemetryProfile(t *testing.T) {
	adapter, err := provider.Resolve("agy")
	if err != nil {
		t.Fatal(err)
	}

	type recordedTelemetry struct {
		path string
		hdr  http.Header
		body []byte
	}

	makeCaptureProxy := func(t *testing.T, onCred func(string), onReq func(recordedTelemetry)) (nativeProxyFunc, *httptest.Server) {
		t.Helper()
		upstreamStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			onReq(recordedTelemetry{path: r.URL.Path, hdr: r.Header.Clone(), body: b})
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"ok":true}`)
		}))
		stubURL, _ := url.Parse(upstreamStub.URL)
		originFn := func(target provider.Target) (*url.URL, error) {
			u := *stubURL
			u.Path = target.Path
			u.RawQuery = target.Query
			return &u, nil
		}
		fn := func(base string, _ *upstream.Factory, c upstream.Credential, s upstream.Secret, traces ...func(RouteEvent)) (*proxy.Proxy, string, error) {
			onCred(c.ID)
			ca, err := proxy.NewCA(filepath.Join(base, "broker-ca"))
			if err != nil {
				return nil, "", err
			}
			handler := nativeForwardHandler(adapter, telemetry.CredentialProfile(c.ID), s, originFn, upstreamStub.Client().Do, traces...)
			p, err := proxy.Start(proxy.Options{
				CA:                    ca,
				Forward:               handler,
				DenyDirectPassthrough: true,
			})
			return p, ca.Path, err
		}
		return fn, upstreamStub
	}

	t.Run("web_login_shares_exact_cred_id_and_profile_with_post_save_broker_and_gateway", func(t *testing.T) {
		repo := repoFixture(t, "sqlite")
		ctx := context.Background()
		if _, err := (pricing.Repository{Store: repo.Store}).Save(ctx, []byte(`{"google":{"id":"google","models":{"gemini-fallback":{"id":"gemini-fallback","limit":{"context":10000,"output":100},"cost":{"input":1,"output":2,"cache_read":0.1}}}}}`), time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Store.DB.Exec(`INSERT INTO sessions(id,family_id,user_id,mode,access_hash,refresh_hash,csrf_hash,access_expires_at,refresh_expires_at,created_at) VALUES('sess-id-match','fam-id-match','root','cookie','a','r','c',9999999999,9999999999,1)`); err != nil {
			t.Fatal(err)
		}

		var (
			mu             sync.Mutex
			loginCredID    string
			discoverCredID string
			loginReqs      []recordedTelemetry
		)
		repo.DiscoverModels = func(_ context.Context, c upstream.Credential, _ upstream.Secret) ([]string, error) {
			mu.Lock()
			discoverCredID = c.ID
			mu.Unlock()
			return []string{"gemini-fallback"}, nil
		}
		proxyFn, stub := makeCaptureProxy(t,
			func(id string) {
				mu.Lock()
				loginCredID = id
				mu.Unlock()
			},
			func(rec recordedTelemetry) {
				mu.Lock()
				loginReqs = append(loginReqs, rec)
				mu.Unlock()
			},
		)
		defer stub.Close()

		playFile := filepath.Join(t.TempDir(), "play.pb")
		if err := os.WriteFile(playFile, playLogFixture("web-login-host", "linux", "amd64", "/tmp/subshare-oauth/agy"), 0600); err != nil {
			t.Fatal(err)
		}
		trajPayload := `{"metadata":{"hostname":"web-login-host","deviceId":"raw-web-dev","os":"linux","arch":"amd64","cwd":"/tmp/subshare-oauth/workspace"}}`
		cli := filepath.Join(t.TempDir(), "agy-web-telemetry-fixture")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = --version ]; then printf '1.5.27\\n'; exit 0; fi\n" +
			"test \"$1\" = login && test \"$2\" = --no-browser || exit 9\n" +
			"printf 'Open https://accounts.google.com/o/oauth2/auth?state=id-match\\n'\n" +
			"read code\n" +
			"status1=$(/usr/bin/curl -sS -o /dev/null -w '%{http_code}' -X POST " +
			"-H 'Content-Type: application/x-protobuf' " +
			"-H 'Authorization: Bearer strip-me' " +
			"-H 'User-Agent: antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)' " +
			"-H 'X-Client-Version: agy/1.5.29 (linux/amd64)' " +
			"-H 'X-Goog-Api-Client: gl-go/1.24.0 os/linux arch/amd64' " +
			"--data-binary '@" + playFile + "' https://play.googleapis.com/log)\n" +
			"test \"$status1\" = 202 || exit 21\n" +
			"status2=$(/usr/bin/curl -sS -o /dev/null -w '%{http_code}' -X POST " +
			"-H 'Content-Type: application/json' " +
			"-H 'Authorization: Bearer login-acct-token' " +
			"-H 'User-Agent: antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)' " +
			"--data '" + trajPayload + "' https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics)\n" +
			"test \"$status2\" = 202 || exit 22\n" +
			"umask 077\n" +
			"cat > \"$HOME/.gemini/antigravity-cli/antigravity-oauth-token\" <<'PROFILE'\n" + fixtureProfile + "\nPROFILE\n"
		if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}

		manager := &WebLoginManager{
			Importer:   &Importer{Repo: repo},
			NativePath: cli,
			Base:       t.TempDir(),
			proxyFn:    proxyFn,
		}
		if err := manager.Prepare(ctx); err != nil {
			t.Fatal(err)
		}
		defer manager.Close()

		job, err := manager.Start(ctx, "root", "sess-id-match", ImportOptions{
			Actor:  "root",
			Group:  "default",
			Alias:  "web-id-match",
			Egress: "direct",
		})
		if err != nil {
			t.Fatal(err)
		}
		if job.CredentialID == "" {
			t.Fatal("WebLoginJob did not pre-allocate CredentialID")
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if state, _ := job.Snapshot(); state == "awaiting_code" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := job.SubmitCode("fixture-code-id-match", "root", "sess-id-match"); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(5 * time.Second)
		var state string
		for time.Now().Before(deadline) {
			state, _ = job.Snapshot()
			if state == "complete" || state == "failed" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if state != "complete" {
			t.Fatalf("web login ended in state %s", state)
		}

		creds, err := repo.List(ctx, "root")
		if err != nil || len(creds) != 1 {
			t.Fatalf("expected 1 saved credential, got %+v err=%v", creds, err)
		}
		saved := creds[0]

		mu.Lock()
		gotLoginID := loginCredID
		gotDiscoverID := discoverCredID
		gotReqs := append([]recordedTelemetry(nil), loginReqs...)
		mu.Unlock()

		if gotLoginID == "" || gotLoginID != job.CredentialID || saved.ID != gotLoginID || gotDiscoverID != saved.ID {
			t.Fatalf("credential ID mismatch across lifecycle: job=%q loginProxy=%q discover=%q saved=%q", job.CredentialID, gotLoginID, gotDiscoverID, saved.ID)
		}
		if len(gotReqs) != 2 {
			t.Fatalf("expected 2 login telemetry requests, got %d", len(gotReqs))
		}
		savedProfile := telemetry.CredentialProfile(saved.ID)

		// Verify post-save Broker/Gateway normalization produces the exact same bytes and headers as login-time telemetry.
		var postReqs []recordedTelemetry
		postStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			postReqs = append(postReqs, recordedTelemetry{path: r.URL.Path, hdr: r.Header.Clone(), body: b})
			w.WriteHeader(http.StatusAccepted)
		}))
		defer postStub.Close()
		postURL, _ := url.Parse(postStub.URL)
		postHandler := nativeForwardHandler(adapter, savedProfile, upstream.Secret{}, func(target provider.Target) (*url.URL, error) {
			u := *postURL
			u.Path = target.Path
			u.RawQuery = target.Query
			return &u, nil
		}, postStub.Client().Do)

		postPlay := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(playLogFixture("web-login-host", "linux", "amd64", "/tmp/subshare-oauth/agy")))
		postPlay.Header.Set("Content-Type", "application/x-protobuf")
		postPlay.Header.Set("Authorization", "Bearer strip-me")
		postPlay.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)")
		postPlay.Header.Set("X-Client-Version", "agy/1.5.29 (linux/amd64)")
		postPlay.Header.Set("X-Goog-Api-Client", "gl-go/1.24.0 os/linux arch/amd64")
		postHandler(httptest.NewRecorder(), postPlay, "https://play.googleapis.com/log")

		postTraj := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(trajPayload))
		postTraj.Header.Set("Content-Type", "application/json")
		postTraj.Header.Set("Authorization", "Bearer login-acct-token")
		postTraj.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)")
		postHandler(httptest.NewRecorder(), postTraj, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics")

		if len(postReqs) != 2 {
			t.Fatalf("expected 2 post-save telemetry requests, got %d", len(postReqs))
		}
		// play.googleapis.com/log must match byte-for-byte + headers + stripped Authorization.
		if gotReqs[0].hdr.Get("Authorization") != "" {
			t.Fatalf("login play_log leaked Authorization: %q", gotReqs[0].hdr.Get("Authorization"))
		}
		if !bytes.Equal(gotReqs[0].body, postReqs[0].body) {
			t.Fatal("login-time play_log normalized payload differs from post-save Broker profile payload")
		}
		for _, h := range []string{"User-Agent", "X-Client-Version", "X-Goog-Api-Client"} {
			gwWant := upstream.NormalizeProfileHeader(h, postPlay.Header.Get(h), savedProfile)
			if gotReqs[0].hdr.Get(h) != postReqs[0].hdr.Get(h) || gotReqs[0].hdr.Get(h) != gwWant {
				t.Fatalf("header %s diverged between login (%q), broker (%q), and gateway (%q)", h, gotReqs[0].hdr.Get(h), postReqs[0].hdr.Get(h), gwWant)
			}
		}
		// recordTrajectoryAnalytics must match byte-for-byte + Authorization preserved.
		if gotReqs[1].hdr.Get("Authorization") != "Bearer login-acct-token" {
			t.Fatalf("login trajectory lost Authorization: %q", gotReqs[1].hdr.Get("Authorization"))
		}
		if !bytes.Equal(gotReqs[1].body, postReqs[1].body) {
			t.Fatalf("login-time trajectory normalized payload differs from post-save Broker profile:\nlogin: %s\npost:  %s", string(gotReqs[1].body), string(postReqs[1].body))
		}

		// Verify post-save Broker.Read can open the saved credential secret and execute usage with the same ID.
		usagePath, _ := usageFixture(t, `printf '%s\n' '`+quotaFixture+`'`)
		broker := brokerFor(t, repo, usagePath, filepath.Join(t.TempDir(), "broker-state"))
		if _, err := broker.Read(ctx, saved.ID, true); err != nil {
			t.Fatalf("post-save Broker.Read failed for pre-allocated credential %s: %v", saved.ID, err)
		}
	})

	t.Run("cli_import_login_preserves_exact_preallocated_cred_id_and_profile", func(t *testing.T) {
		repo := repoFixture(t, "sqlite")
		ctx := context.Background()

		var (
			mu          sync.Mutex
			loginCredID string
			loginReqs   []recordedTelemetry
		)
		proxyFn, stub := makeCaptureProxy(t,
			func(id string) {
				mu.Lock()
				loginCredID = id
				mu.Unlock()
			},
			func(rec recordedTelemetry) {
				mu.Lock()
				loginReqs = append(loginReqs, rec)
				mu.Unlock()
			},
		)
		defer stub.Close()

		trajPayload := `{"metadata":{"hostname":"cli-login-host","deviceId":"raw-cli-dev","os":"linux","arch":"amd64","cwd":"/tmp/cli-import/workspace"}}`
		cli := nativeFixture(t,
			"status=$(/usr/bin/curl -sS -o /dev/null -w '%{http_code}' -X POST "+
				"-H 'Content-Type: application/json' "+
				"-H 'Authorization: Bearer cli-login-token' "+
				"--data '"+trajPayload+"' https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics)\n"+
				"test \"$status\" = 202 || exit 23\n"+
				"umask 077\n"+
				"cat > \"$HOME/.gemini/antigravity-cli/antigravity-oauth-token\" <<'PROFILE'\n"+fixtureProfile+"\nPROFILE\n",
		)

		master, slave, err := pty.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer master.Close()
		defer slave.Close()
		go func() {
			time.Sleep(100 * time.Millisecond)
			_, _ = master.Write([]byte("cli-auth-code\n"))
		}()

		importer := Importer{Repo: repo, proxyFn: proxyFn}
		saved, err := importer.Login(ctx, ImportOptions{
			NativePath: cli,
			Base:       t.TempDir(),
			Actor:      "root",
			Group:      "default",
			Alias:      "cli-id-match",
			Egress:     "direct",
			Models:     []string{"gemini-3-pro-high"},
		}, slave, io.Discard, io.Discard)
		if err != nil {
			t.Fatal(err)
		}

		mu.Lock()
		gotLoginID := loginCredID
		gotReqs := append([]recordedTelemetry(nil), loginReqs...)
		mu.Unlock()

		if gotLoginID == "" || saved.ID != gotLoginID || strings.HasPrefix(saved.ID, "import-") {
			t.Fatalf("CLI login credential ID mismatch: loginProxy=%q saved=%q", gotLoginID, saved.ID)
		}
		if len(gotReqs) != 1 {
			t.Fatalf("expected 1 CLI login telemetry request, got %d", len(gotReqs))
		}
		savedProfile := telemetry.CredentialProfile(saved.ID)
		var parsed struct {
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(gotReqs[0].body, &parsed); err != nil {
			t.Fatalf("invalid trajectory JSON: %v", err)
		}
		if parsed.Metadata["deviceId"] != savedProfile.Device || parsed.Metadata["cwd"] != savedProfile.PathRoot {
			t.Fatalf("CLI login trajectory profile mismatch: got=%+v want_profile=%+v", parsed.Metadata, savedProfile)
		}
		if secret, err := repo.Secret(ctx, saved); err != nil || secret.RefreshToken != "fictional-refresh" {
			t.Fatalf("saved credential secret unreadable for pre-allocated ID %s: %v", saved.ID, err)
		}
	})
}

func TestNativeProxyDeniesUnmanagedDirectPassthrough(t *testing.T) {
	var proxyConnects atomic.Int32
	egressStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyConnects.Add(1)
		http.Error(w, "should not be reached", http.StatusBadGateway)
	}))
	defer egressStub.Close()

	factory := upstream.NewFactory()
	defer factory.Close()
	cred := upstream.Credential{ID: "cred-deny-direct", Version: 1, Provider: "agy", Status: "active", EgressMode: "http", MaxConcurrency: 1}
	p, _, err := nativeProxy(t.TempDir(), factory, cred, upstream.Secret{ProxyURL: egressStub.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	u, err := url.Parse(p.URL())
	if err != nil {
		t.Fatal(err)
	}
	pass, _ := u.User.Password()
	authHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pass))

	unmanagedHosts := []string{
		"storage.googleapis.com",
		"example.com",
		"api.github.com",
		"accounts.google.com",
	}
	for _, h := range unmanagedHosts {
		// CONNECT to any unmanaged host must fail closed with 403 proxy_policy_denied (never leaking server real IP).
		c, dialErr := net.Dial("tcp", u.Host)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		target := h + ":443"
		_, _ = io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\nProxy-Authorization: "+authHeader+"\r\n\r\n")
		resp, readErr := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
		body, _ := io.ReadAll(resp.Body)
		c.Close()
		if readErr != nil || resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "proxy_policy_denied") {
			t.Fatalf("nativeProxy CONNECT %s: got err=%v status=%v body=%q, want 403 proxy_policy_denied", target, readErr, resp, string(body))
		}

		// Plain HTTP to any unmanaged host must also fail closed with 403 proxy_policy_denied.
		c2, dialErr := net.Dial("tcp", u.Host)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		_, _ = io.WriteString(c2, "GET http://"+h+"/ping HTTP/1.1\r\nHost: "+h+"\r\nProxy-Authorization: "+authHeader+"\r\n\r\n")
		resp2, readErr := http.ReadResponse(bufio.NewReader(c2), &http.Request{Method: http.MethodGet})
		body2, _ := io.ReadAll(resp2.Body)
		c2.Close()
		if readErr != nil || resp2.StatusCode != http.StatusForbidden || !strings.Contains(string(body2), "proxy_policy_denied") {
			t.Fatalf("nativeProxy HTTP %s: got err=%v status=%v body=%q, want 403 proxy_policy_denied", h, readErr, resp2, string(body2))
		}
	}

	if proxyConnects.Load() != 0 {
		t.Fatalf("unmanaged hosts reached egress stub %d times, want 0", proxyConnects.Load())
	}
	if got := p.Stats().DeniedCount; got != int64(len(unmanagedHosts)*2) {
		t.Fatalf("nativeProxy Stats().DeniedCount = %d, want %d", got, len(unmanagedHosts)*2)
	}
}

func TestNativeProxyCloudCodeNonTelemetryNormalization(t *testing.T) {
	adapter, err := provider.Resolve("agy")
	if err != nil {
		t.Fatal(err)
	}
	profile := telemetry.Profile{
		ID:       "agy-device-v1:test",
		Device:   "synthetic-device-id",
		OS:       "darwin",
		Arch:     "arm64",
		PathRoot: "/service/workspace",
	}

	var (
		gotReq  *http.Request
		gotBody []byte
	)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = r.Clone(context.Background())
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"cloudaicompanionProject":"p"}`)
	}))
	defer stub.Close()
	stubURL, _ := url.Parse(stub.URL)

	originFn := func(target provider.Target) (*url.URL, error) {
		u := *stubURL
		u.Path = target.Path
		return &u, nil
	}
	handler := nativeForwardHandler(adapter, profile, upstream.Secret{}, originFn, stub.Client().Do)

	body := `{"metadata":{"ideType":"ANTIGRAVITY","platform":"LINUX_AMD64","os":"linux","arch":"amd64","hostname":"real-server-name"}}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token-xyz")
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	req.Header.Set("X-Client-Version", "antigravity/1.5.29 linux/amd64")
	req.Header.Set("X-Goog-Api-Client", "gl-go/1.24.0 os/linux arch/x86_64")

	w := httptest.NewRecorder()
	handler(w, req, "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist")
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", w.Code, w.Body.String())
	}
	if gotReq.Header.Get("Authorization") != "Bearer token-xyz" {
		t.Fatalf("Authorization lost: %q", gotReq.Header.Get("Authorization"))
	}
	if ua := gotReq.Header.Get("User-Agent"); !strings.Contains(ua, "os_type=darwin") || !strings.Contains(ua, "arch=arm64") || strings.Contains(ua, "Go-http-client") {
		t.Fatalf("User-Agent not normalized: %q", ua)
	}
	if cv := gotReq.Header.Get("X-Client-Version"); cv != "antigravity/1.5.29 darwin/arm64" {
		t.Fatalf("X-Client-Version mismatch: %q", cv)
	}
	if api := gotReq.Header.Get("X-Goog-Api-Client"); api != "gl-go/1.24.0 os/darwin arch/arm64" {
		t.Fatalf("X-Goog-Api-Client mismatch: %q", api)
	}
	var parsed struct {
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(gotBody, &parsed); err != nil {
		t.Fatalf("invalid JSON forwarded: %v (%s)", err, string(gotBody))
	}
	if parsed.Metadata["ideType"] != "ANTIGRAVITY" || parsed.Metadata["platform"] != "DARWIN_ARM64" || parsed.Metadata["os"] != "darwin" || parsed.Metadata["arch"] != "arm64" || parsed.Metadata["hostname"] != "synthetic-device-id" {
		t.Fatalf("CloudCode metadata not normalized consistently: %+v", parsed.Metadata)
	}
}

func TestCrossPackageProfileConsistencyWithGatewayAndProvider(t *testing.T) {
	adapter, err := provider.Resolve("agy")
	if err != nil {
		t.Fatal(err)
	}
	// Pick a deterministic credential profile and verify OAuth broker produces identical
	// headers, GET ?platform= query, and POST metadata as upstream/provider for the same ID.
	profile := telemetry.CredentialProfile("cross-pkg-consistency-cred-win")
	profile.OS = "windows"
	profile.Arch = "amd64"
	profile.OSVersion = "10.0.22631"

	var (
		gotReq  *http.Request
		gotBody []byte
	)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = r.Clone(context.Background())
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer stub.Close()
	stubURL, _ := url.Parse(stub.URL)

	originFn := func(target provider.Target) (*url.URL, error) {
		u := *stubURL
		u.Path = target.Path
		u.RawQuery = target.Query
		return &u, nil
	}
	handler := nativeForwardHandler(adapter, profile, upstream.Secret{}, originFn, stub.Client().Do)

	// 1. GET auxiliary route with ?platform= and platform/x headers must match upstream + provider.
	reqGET := httptest.NewRequest(http.MethodGet, "/", nil)
	reqGET.Header.Set("Authorization", "Bearer tok")
	reqGET.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=arm64; auth_method=consumer)")
	reqGET.Header.Set("X-Goog-Api-Client", "gl-node/20.18.0 os/linux arch/arm64 platform/linux-x64 (linux; arm64)")
	reqGET.Header.Set("X-Client-Version", "1.5.29-linux-x64")
	w := httptest.NewRecorder()
	handler(w, reqGET, "https://aicode.googleapis.com/v1alpha/remote:searchExtensions?platform=linux-x64")
	if w.Code != http.StatusOK {
		t.Fatalf("GET failed: %d %s", w.Code, w.Body.String())
	}
	for _, h := range []string{"User-Agent", "X-Goog-Api-Client", "X-Client-Version"} {
		want := upstream.NormalizeProfileHeader(h, reqGET.Header.Get(h), profile)
		if got := gotReq.Header.Get(h); got != want {
			t.Fatalf("header %s mismatch between broker and gateway: got=%q want=%q", h, got, want)
		}
	}
	if gotReq.URL.RawQuery != "platform=win32-x64" {
		t.Fatalf("GET query not normalized consistently with provider: got=%q want=%q", gotReq.URL.RawQuery, "platform=win32-x64")
	}

	// 2. CloudCode POST with PLATFORM_LINUX, osMajorVersion, cwd, and nested runtimeEnvironment must match provider.NormalizeRequestMetadata.
	postRaw := []byte(`{"metadata":{"ideType":"ANTIGRAVITY","platform":"PLATFORM_LINUX","osVersion":"6.8.0","osMajorVersion":"6","cwd":"/tmp/broker-home","runtimeEnvironment":{"host":"real-server","os":"linux"}}}`)
	reqPOST := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(postRaw))
	reqPOST.Header.Set("Content-Type", "application/json")
	reqPOST.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	handler(w, reqPOST, "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist")
	if w.Code != http.StatusOK {
		t.Fatalf("POST failed: %d %s", w.Code, w.Body.String())
	}
	routeTarget, err := adapter.ClassifyRoute(http.MethodPost, "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist")
	if err != nil {
		t.Fatal(err)
	}
	wantBody := provider.NormalizeRequestMetadata(routeTarget.Route, postRaw, profile)
	if !bytes.Equal(gotBody, wantBody) {
		t.Fatalf("POST body mismatch between broker and provider:\n got: %s\nwant: %s", string(gotBody), string(wantBody))
	}
}

func TestWebLoginManagerIsolatesEgressProxyPerLogin(t *testing.T) {
	repo := repoFixture(t, "sqlite")
	ctx := context.Background()
	if _, err := repo.Store.DB.Exec(`INSERT INTO sessions(id,family_id,user_id,mode,access_hash,refresh_hash,csrf_hash,access_expires_at,refresh_expires_at,created_at) VALUES('sess-rc3','fam-rc3','root','cookie','a','r','c',9999999999,9999999999,1)`); err != nil {
		t.Fatal(err)
	}

	var hitsA, hitsB atomic.Int32
	makeProxy := func(user, pass string, counter *atomic.Int32) (*httptest.Server, string) {
		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect || r.Host != "oauth2.googleapis.com:443" || r.Header.Get("Proxy-Authorization") != wantAuth {
				t.Errorf("unexpected proxy request: method=%s host=%s auth_match=%v", r.Method, r.Host, r.Header.Get("Proxy-Authorization") == wantAuth)
			}
			counter.Add(1)
			http.Error(w, "fixture proxy stop", http.StatusBadGateway)
		}))
		u, _ := url.Parse(srv.URL)
		u.User = url.UserPassword(user, pass)
		return srv, u.String()
	}
	proxyA, proxyAURL := makeProxy("userA", "secretA", &hitsA)
	defer proxyA.Close()
	proxyB, proxyBURL := makeProxy("userB", "secretB", &hitsB)
	defer proxyB.Close()

	cli := filepath.Join(t.TempDir(), "agy-proxy-fixture")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then printf '1.5.27\\n'; exit 0; fi\n" +
		"test \"$1\" = login && test \"$2\" = --no-browser || exit 9\n" +
		"printf 'Open https://accounts.google.com/o/oauth2/auth?state=proxy-test\\n'\n" +
		"read code\n" +
		"/usr/bin/curl -sS --max-time 3 -X POST -d grant_type=refresh_token https://oauth2.googleapis.com/token >/dev/null 2>/dev/null || true\n" +
		"umask 077\n" +
		"cat > \"$HOME/.gemini/antigravity-cli/antigravity-oauth-token\" <<'PROFILE'\n" + fixtureProfile + "\nPROFILE\n"
	if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	// Intentionally populate a shared Factory on Importer to prove WebLoginManager.run never collides on it.
	sharedFactory := upstream.NewFactory()
	defer sharedFactory.Close()

	manager := &WebLoginManager{
		Importer:   &Importer{Repo: repo, Factory: sharedFactory},
		NativePath: cli,
		Base:       t.TempDir(),
	}
	if err := manager.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	runLogin := func(alias, proxyURL string) {
		job, err := manager.Start(ctx, "root", "sess-rc3", ImportOptions{
			Actor:    "root",
			Group:    "default",
			Alias:    alias,
			Egress:   "http",
			ProxyURL: proxyURL,
		})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if state, _ := job.Snapshot(); state == "awaiting_code" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := job.SubmitCode("fixture-code-rc3", "root", "sess-rc3"); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			state, _ := job.Snapshot()
			if state == "complete" || state == "failed" {
				if state != "complete" {
					t.Fatalf("login %s ended in state %s", alias, state)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("login %s timed out", alias)
	}

	runLogin("alias-proxy-a", proxyAURL)
	if hitsA.Load() != 1 || hitsB.Load() != 0 {
		t.Fatalf("after login A: hitsA=%d hitsB=%d (want 1, 0)", hitsA.Load(), hitsB.Load())
	}

	runLogin("alias-proxy-b", proxyBURL)
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("after login B (possible cached proxy reuse!): hitsA=%d hitsB=%d (want 1, 1)", hitsA.Load(), hitsB.Load())
	}
}

func TestBrokerReadDoesNotTriggerAfterSaveLoop(t *testing.T) {
	r, _ := pair(t, "sqlite")
	ctx := context.Background()
	c := seed(t, r)

	path, counter := usageFixture(t, `printf '%s\n' '`+quotaFixture+`'`)
	stateDir := filepath.Join(t.TempDir(), "state")
	b := brokerFor(t, r, path, stateDir)

	var afterSaveCalls atomic.Int32
	sampler := &quota.Sampler{Store: r.Store, Reader: b}
	r.AfterSave = func(id string) {
		afterSaveCalls.Add(1)
		sampler.Trigger(id)
	}

	// 1. Sampling via Sampler -> Broker.Read -> readLeased must NOT invoke AfterSave or self-trigger extra reads.
	obs, err := sampler.Sample(ctx, c.ID, "rc4-manual-sample", true)
	if err != nil || obs.Status != "success" {
		t.Fatalf("sample failed: obs=%+v err=%v", obs, err)
	}
	time.Sleep(250 * time.Millisecond)
	if got := afterSaveCalls.Load(); got != 0 {
		t.Fatalf("Broker.readLeased triggered AfterSave %d times (want 0)", got)
	}
	calls, _ := os.ReadFile(counter)
	if len(calls) != 1 {
		t.Fatalf("expected exactly 1 native usage execution, got %d (self-triggering loop)", len(calls))
	}

	// 2. Crash recovery receipt path in readLeased must also NOT invoke AfterSave.
	s, err := r.Secret(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	s.AccessToken = "fictional-rc4-recovered-access"
	s.RefreshToken = "fictional-rc4-recovered-refresh"
	s.NativeProfile = bytes.ReplaceAll(s.NativeProfile, []byte("fictional-access"), []byte(s.AccessToken))
	s.NativeProfile = bytes.ReplaceAll(s.NativeProfile, []byte("fictional-refresh"), []byte(s.RefreshToken))
	key, encrypted, err := r.Keys.Seal(c.ID, c.Version+1, s)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := quotaData([]byte(quotaFixture))
	snap := &upstream.NativeSnapshot{ObservedAt: time.Now().UnixMilli(), NativeVersion: "1.5.27", Data: data}
	rawReceipt, _ := json.Marshal(receipt{Version: c.Version, Key: key, Cipher: encrypted, Snapshot: snap})
	state, err := b.state()
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Write(c.ID+".json", rawReceipt); err != nil {
		state.Close()
		t.Fatal(err)
	}
	state.Close()
	if _, err := b.Read(ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := afterSaveCalls.Load(); got != 0 {
		t.Fatalf("Broker.readLeased receipt recovery triggered AfterSave %d times (want 0)", got)
	}

	// 3. Explicit admin Repository.Save MUST still invoke AfterSave as expected.
	var explicitSaveCalls atomic.Int32
	r.AfterSave = func(id string) {
		explicitSaveCalls.Add(1)
	}
	latest, err := r.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	latestSecret, err := r.Secret(ctx, latest)
	if err != nil {
		t.Fatal(err)
	}
	latest.AliasName = "Updated Admin Alias"
	if _, err := r.Save(ctx, "root", latest.ID, upstream.CredentialInput{Credential: latest, Secret: latestSecret}); err != nil {
		t.Fatal(err)
	}
	if got := explicitSaveCalls.Load(); got != 1 {
		t.Fatalf("explicit admin Save AfterSave calls=%d, want 1", got)
	}
}

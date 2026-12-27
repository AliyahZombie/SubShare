package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

func TestHeaderNormalizationHelpers(t *testing.T) {
	darwinProfile := telemetry.Profile{OS: "darwin", Arch: "arm64", OSVersion: "14.6.1"}
	winProfile := telemetry.Profile{OS: "windows", Arch: "amd64", OSVersion: "10.0.22631"}

	uaCLI := "antigravity/cli/1.5.29 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)"
	if got := normalizeUserAgent(uaCLI, darwinProfile); got != "antigravity/cli/1.5.29 (aidev_client; os_type=darwin; arch=arm64; auth_method=consumer)" {
		t.Fatalf("normalizeUserAgent CLI = %q", got)
	}
	if got := normalizeUserAgent("antigravity/1.16.5 darwin/arm64", winProfile); got != "antigravity/1.16.5 windows/amd64" {
		t.Fatalf("normalizeUserAgent slash = %q", got)
	}
	uaElectron := "Antigravity/1.5.29 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/128.0.0.0 Electron/32.0.0"
	if got := normalizeUserAgent(uaElectron, darwinProfile); !strings.Contains(got, "(Macintosh; Intel Mac OS X 10_15_7)") || !strings.Contains(got, "Antigravity/1.5.29") {
		t.Fatalf("normalizeUserAgent electron = %q", got)
	}

	apiClient := "gl-node/20.18.0 grpc/1.10.0 os/linux arch/amd64 platform/linux-x64"
	gotAPI := normalizeGoogAPIClient(apiClient, winProfile)
	if gotAPI != "gl-node/20.18.0 grpc/1.10.0 os/windows arch/amd64 platform/win32-x64" {
		t.Fatalf("normalizeGoogAPIClient = %q", gotAPI)
	}
	if got := normalizeGoogAPIClient("gl-node/22.0.0 (linux; x64)", darwinProfile); got != "gl-node/22.0.0 (darwin; arm64)" {
		t.Fatalf("normalizeGoogAPIClient paren = %q", got)
	}

	if got := normalizeClientVersion("1.5.29", darwinProfile); got != "1.5.29" {
		t.Fatalf("pure version mutated: %q", got)
	}
	if got := normalizeClientVersion("antigravity/1.5.29 (linux; amd64)", darwinProfile); got != "antigravity/1.5.29 (darwin; arm64)" {
		t.Fatalf("normalizeClientVersion = %q", got)
	}
}

func TestGatewayHeaderPlatformAndMetadataNormalization(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()
	cred, err := repo.Save(ctx, root, "", input())
	if err != nil {
		t.Fatal(err)
	}
	profile := telemetry.CredentialProfile(cred.ID)
	wantOS, wantArch := profileHeaderOSArch(profile)

	var (
		mu             sync.Mutex
		capturedUA     string
		capturedAPI    string
		capturedVer    string
		capturedQuery  string
		capturedBodies = map[string]string{}
	)
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		capturedUA = r.Header.Get("User-Agent")
		capturedAPI = r.Header.Get("X-Goog-Api-Client")
		capturedVer = r.Header.Get("X-Client-Version")
		capturedQuery = r.URL.RawQuery
		capturedBodies[r.URL.Path] = string(body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		// Also exercise L2: uppercase Content-Encoding from upstream.
		if r.URL.Path == "/v1internal:loadCodeAssist" {
			var gz bytes.Buffer
			zw := gzip.NewWriter(&gz)
			_, _ = zw.Write([]byte(`{"cloudaicompanionProject":"ok"}`))
			_ = zw.Close()
			w.Header().Set("Content-Encoding", "GZIP")
			_, _ = w.Write(gz.Bytes())
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer stub.Close()

	g := NewGateway(repo)
	g.Factory = testFactory(stub)
	g.Factory.testOrigins["aicode.googleapis.com"] = stub.URL
	g.Factory.testUnbilled = true
	defer g.Factory.Close()

	principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "key1", Mode: "bearer", ClientOnly: true}

	// 1. GET route with ?platform= and headers carrying mismatched client OS/arch.
	reqGET := httptest.NewRequest("GET", "/forward", nil)
	reqGET.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=solaris; arch=sparc64; auth_method=consumer)")
	reqGET.Header.Set("X-Goog-Api-Client", "gl-node/20.18.0 os/solaris arch/sparc64 platform/darwin-arm64")
	reqGET.Header.Set("X-Client-Version", "antigravity/1.5.29 (darwin; arm64)")
	rec := httptest.NewRecorder()
	g.Forward(rec, reqGET, principal, "https://aicode.googleapis.com/v1alpha/remote:searchExtensions?platform=darwin-arm64")
	if rec.Code != 200 {
		t.Fatalf("GET searchExtensions failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	wantUA := fmt.Sprintf("antigravity/cli/1.5.29 (aidev_client; os_type=%s; arch=%s; auth_method=consumer)", wantOS, wantArch)
	wantPlatformDash := provider.NormalizePlatformValue("darwin-arm64", profile)
	if capturedUA != wantUA {
		t.Fatalf("User-Agent = %q, want %q", capturedUA, wantUA)
	}
	if !strings.Contains(capturedAPI, "os/"+wantOS) || !strings.Contains(capturedAPI, "arch/"+wantArch) || !strings.Contains(capturedAPI, "platform/"+wantPlatformDash) {
		t.Fatalf("X-Goog-Api-Client not normalized: %q", capturedAPI)
	}
	if capturedVer != fmt.Sprintf("antigravity/1.5.29 (%s; %s)", wantOS, wantArch) {
		t.Fatalf("X-Client-Version = %q", capturedVer)
	}
	if capturedQuery != "platform="+wantPlatformDash {
		t.Fatalf("GET query = %q, want platform=%s", capturedQuery, wantPlatformDash)
	}

	// 2. Non-telemetry CloudCode POST (loadCodeAssist) with uppercase Content-Encoding: GZIP (L2) and client metadata (RC-6).
	var gzReq bytes.Buffer
	zw := gzip.NewWriter(&gzReq)
	_, _ = zw.Write([]byte(`{"metadata":{"ideType":"ANTIGRAVITY","platform":"WINDOWS_AMD64","os":"windows","arch":"amd64","device_fingerprint":"real-client-fp","cwd":"/Users/alice/secret"}}`))
	_ = zw.Close()
	reqPOST := httptest.NewRequest("POST", "/forward", bytes.NewReader(gzReq.Bytes()))
	reqPOST.Header.Set("Content-Encoding", "GZIP")
	rec = httptest.NewRecorder()
	g.Forward(rec, reqPOST, principal, "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist")
	if rec.Code != 200 {
		t.Fatalf("loadCodeAssist failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	gotBody := capturedBodies["/v1internal:loadCodeAssist"]
	if strings.Contains(gotBody, "real-client-fp") || strings.Contains(gotBody, "/Users/alice/secret") {
		t.Fatalf("client metadata leaked in loadCodeAssist: %s", gotBody)
	}
	if !strings.Contains(gotBody, `"ideType":"ANTIGRAVITY"`) || !strings.Contains(gotBody, profile.Device) || !strings.Contains(gotBody, provider.NormalizePlatformValue("WINDOWS_AMD64", profile)) {
		t.Fatalf("loadCodeAssist metadata not normalized to profile: %s", gotBody)
	}

	// 3. Discovery User-Agent in models.go aligns with telemetry.CredentialProfile(c.ID).
	var discoveryUA string
	discStub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discoveryUA = r.Header.Get("User-Agent")
		_, _ = io.WriteString(w, `{"models":{"gemini-4-neon-low":{}}}`)
	}))
	defer discStub.Close()
	discFactory := testFactory(discStub)
	discFactory.testOrigins["daily-cloudcode-pa.googleapis.com"] = discStub.URL
	defer discFactory.Close()
	if _, err := discoverAvailableModels(ctx, discFactory, cred, input().Secret); err != nil {
		t.Fatal(err)
	}
	if discoveryUA != agyDiscoveryUserAgent(profile) {
		t.Fatalf("discovery User-Agent = %q, want %q", discoveryUA, agyDiscoveryUserAgent(profile))
	}
}

func TestTelemetryCredentialAffinityAndPlayLogHygiene(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()

	// Cred A: higher priority, only model-a.
	inA := input()
	inA.AliasName = "High Priority A"
	inA.Priority = 100
	inA.MaxConcurrency = 1
	inA.Models = []string{"model-a"}
	inA.Secret.AccessToken = "token-cred-a"
	credA, err := repo.Save(ctx, root, "", inA)
	if err != nil {
		t.Fatal(err)
	}

	// Cred B: lower priority, only model-b.
	inB := input()
	inB.AliasName = "Lower Priority B"
	inB.Priority = 10
	inB.MaxConcurrency = 1
	inB.Models = []string{"model-b"}
	inB.Secret.AccessToken = "token-cred-b"
	credB, err := repo.Save(ctx, root, "", inB)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		seenRoutes []string
		playAuth   string
		trajAuth   string
	)
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenRoutes = append(seenRoutes, r.URL.Path)
		if r.URL.Path == "/log" {
			playAuth = r.Header.Get("Authorization")
		}
		if r.URL.Path == "/v1internal:recordTrajectoryAnalytics" {
			trajAuth = r.Header.Get("Authorization")
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer stub.Close()

	g := NewGateway(repo)
	g.Factory = testFactory(stub)
	g.Factory.testUnbilled = true
	defer g.Factory.Close()

	var ensureCalls atomic.Int32
	g.EnsureNative = func(_ context.Context, _ string) error {
		ensureCalls.Add(1)
		return nil
	}

	var obsMu sync.Mutex
	var observations []Observation
	g.Observe = func(o Observation) {
		obsMu.Lock()
		observations = append(observations, o)
		obsMu.Unlock()
	}

	principal := auth.Principal{User: auth.User{ID: "u1", Username: "u1"}, APIKeyID: "k1", Mode: "bearer", ClientOnly: true}

	// 1. Run inference on model-b -> selects Cred B and records affinity.
	inferReq := `{"model":"model-b","request":{"contents":[{"parts":[{"text":"hi"}]}]}}`
	rec := forwardRecorder(g, principal, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferReq)
	if rec.Code != 200 {
		t.Fatalf("inference failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := g.Pool.PreferredCredential(affinityKey(principal)); got != credB.ID {
		t.Fatalf("affinity = %q, want %q", got, credB.ID)
	}
	ensureAfterInfer := ensureCalls.Load()

	// 2. recordTrajectoryAnalytics should follow affinity to Cred B (not higher-priority Cred A) and call EnsureNative.
	rec = forwardRecorder(g, principal, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics", `{"metadata":{"os":"darwin"}}`)
	if rec.Code != 200 {
		t.Fatalf("trajectory failed: %d %s", rec.Code, rec.Body.String())
	}
	if trajAuth != "Bearer token-cred-b" {
		t.Fatalf("trajectory routed to wrong credential: auth=%q", trajAuth)
	}
	if ensureCalls.Load() != ensureAfterInfer+1 {
		t.Fatalf("expected EnsureNative on account-authenticated trajectory route")
	}
	ensureAfterTraj := ensureCalls.Load()

	// 3. Occupy Cred B's single concurrency slot (simulating active inference stream), then send play.googleapis.com/log.
	// It must STILL select Cred B (affinity), must NOT consume a slot, and must NOT call EnsureNative!
	held, releaseB, err := g.Pool.AcquirePreferred(ctx, "agy", "", credB.ID)
	if err != nil || held.ID != credB.ID {
		t.Fatalf("hold credB failed: %v", err)
	}
	if g.Pool.Inflight(credB.ID) != 1 {
		t.Fatalf("expected inflight=1 on credB, got %d", g.Pool.Inflight(credB.ID))
	}

	rec = forwardRecorder(g, principal, "https://play.googleapis.com/log", string([]byte{0x10, 0xbb, 0x15}))
	if rec.Code != 200 {
		t.Fatalf("play/log while credB busy failed: %d %s", rec.Code, rec.Body.String())
	}
	if playAuth != "" {
		t.Fatalf("play/log leaked Authorization header: %q", playAuth)
	}
	if ensureCalls.Load() != ensureAfterTraj {
		t.Fatalf("play/log should not invoke EnsureNative (before=%d after=%d)", ensureAfterTraj, ensureCalls.Load())
	}
	if g.Pool.Inflight(credB.ID) != 1 {
		t.Fatalf("play/log mutated inflight count: got %d want 1", g.Pool.Inflight(credB.ID))
	}
	// Verify play/log observation used Cred B (matching affinity + egress isolation).
	obsMu.Lock()
	var playCred string
	for _, o := range observations {
		if o.Route == "telemetry:/log" && o.Phase == "upstream_response" {
			playCred = o.Credential
		}
	}
	obsMu.Unlock()
	if playCred != credB.ID {
		t.Fatalf("play/log selected credential %q, want affinity credB %q", playCred, credB.ID)
	}
	releaseB()

	// 4. Put Cred B into backoff -> both trajectory and play/log must fall back to healthy Cred A.
	g.backoffCredential(ctx, credB)
	rec = forwardRecorder(g, principal, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics", `{"metadata":{"os":"darwin"}}`)
	if rec.Code != 200 || trajAuth != "Bearer token-cred-a" {
		t.Fatalf("trajectory did not fall back to credA: status=%d auth=%q", rec.Code, trajAuth)
	}
	obsMu.Lock()
	observations = nil
	obsMu.Unlock()
	rec = forwardRecorder(g, principal, "https://play.googleapis.com/log", string([]byte{0x10, 0xbb, 0x15}))
	if rec.Code != 200 {
		t.Fatalf("play/log fallback failed: %d", rec.Code)
	}
	obsMu.Lock()
	playCred = ""
	for _, o := range observations {
		if o.Route == "telemetry:/log" && o.Phase == "upstream_response" {
			playCred = o.Credential
		}
	}
	obsMu.Unlock()
	if playCred != credA.ID {
		t.Fatalf("play/log fallback selected %q, want credA %q", playCred, credA.ID)
	}

	// 5. Affinity expiry check.
	now := time.Now()
	g.Pool.Now = func() time.Time { return now }
	g.Pool.RecordAffinity("u2:k2", credB.ID)
	if got := g.Pool.PreferredCredential("u2:k2"); got != credB.ID {
		t.Fatalf("expected active affinity %q, got %q", credB.ID, got)
	}
	g.Pool.Now = func() time.Time { return now.Add(affinityTTL + time.Second) }
	if got := g.Pool.PreferredCredential("u2:k2"); got != "" {
		t.Fatalf("expected expired affinity to clear, got %q", got)
	}
}

func TestTelemetryAuthBackoffAndErrorPIISanitization(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprintf("trajectory_%d", status), func(t *testing.T) {
			repo, root := fixture(t, "sqlite")
			ctx := context.Background()
			cred, err := repo.Save(ctx, root, "", input())
			if err != nil {
				t.Fatal(err)
			}
			stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":{"code":403,"message":"denied for owner-secret@example.com on projects/prod-secret-99 with ya29.leaked_tok_12345 and fictional-upstream-secret","projectId":"prod-secret-99","email":"owner-secret@example.com"}}`)
			}))
			defer stub.Close()

			g := NewGateway(repo)
			g.Factory = testFactory(stub)
			defer g.Factory.Close()

			principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "key", Mode: "bearer", ClientOnly: true}
			rec := forwardRecorder(g, principal, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics", `{"metadata":{"os":"linux"}}`)
			if rec.Code != status {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, status, rec.Body.String())
			}
			body := rec.Body.String()
			var parsed map[string]any
			if err := json.Unmarshal([]byte(body), &parsed); err != nil {
				t.Fatalf("sanitized telemetry error is not valid JSON: %v (%s)", err, body)
			}
			for _, leak := range []string{"owner-secret@example.com", "prod-secret-99", "ya29.leaked_tok_12345", "fictional-upstream-secret"} {
				if strings.Contains(body, leak) {
					t.Fatalf("telemetry error leaked %q in body: %s", leak, body)
				}
			}
			reloaded, err := repo.Get(ctx, cred.ID)
			if err != nil {
				t.Fatal(err)
			}
			if reloaded.BackoffUntil <= time.Now().Unix() {
				t.Fatalf("expected credential backoff on trajectory HTTP %d, got backoff_until=%d", status, reloaded.BackoffUntil)
			}
		})
	}

	t.Run("play_log_403_no_backoff_sanitized_gzip", func(t *testing.T) {
		repo, root := fixture(t, "sqlite")
		ctx := context.Background()
		cred, err := repo.Save(ctx, root, "", input())
		if err != nil {
			t.Fatal(err)
		}
		stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var gz bytes.Buffer
			zw := gzip.NewWriter(&gz)
			_, _ = zw.Write([]byte(`rejected for secret-acct@example.com in projects/play-secret-42 Bearer ya29.play_leak_tok`))
			_ = zw.Close()
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", "GZIP")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write(gz.Bytes())
		}))
		defer stub.Close()

		g := NewGateway(repo)
		g.Factory = testFactory(stub)
		defer g.Factory.Close()

		principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "key", Mode: "bearer", ClientOnly: true}
		rec := forwardRecorder(g, principal, "https://play.googleapis.com/log", string([]byte{0x10, 0xbb, 0x15}))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d want=403 body=%s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, leak := range []string{"secret-acct@example.com", "play-secret-42", "ya29.play_leak_tok"} {
			if strings.Contains(body, leak) {
				t.Fatalf("play/log error leaked %q in body: %s", leak, body)
			}
		}
		reloaded, err := repo.Get(ctx, cred.ID)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.BackoffUntil != 0 {
			t.Fatalf("unauthenticated play/log 403 should not backoff credential: backoff_until=%d", reloaded.BackoffUntil)
		}
	})
}

func TestAggregatedCatalogNormalizesPerCredentialHeadersAndMetadata(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()

	inA := input()
	inA.AliasName = "CatA"
	inA.Secret.AccessToken = "token-cat-a"
	credA, err := repo.Save(ctx, root, "", inA)
	if err != nil {
		t.Fatal(err)
	}
	inB := input()
	inB.AliasName = "CatB"
	inB.Secret.AccessToken = "token-cat-b"
	credB, err := repo.Save(ctx, root, "", inB)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	seenByAuth := map[string]struct {
		ua   string
		body string
	}{}
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seenByAuth[r.Header.Get("Authorization")] = struct {
			ua   string
			body string
		}{ua: r.Header.Get("User-Agent"), body: string(b)}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"models":{"stub-model":{"maxOutputTokens":8192}}}`)
	}))
	defer stub.Close()

	g := NewGateway(repo)
	g.Factory = testFactory(stub)
	g.Factory.testOrigins["daily-cloudcode-pa.googleapis.com"] = stub.URL
	g.Factory.testUnbilled = true
	defer g.Factory.Close()

	principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "key", Mode: "bearer", ClientOnly: true}
	req := httptest.NewRequest("POST", "/forward", strings.NewReader(`{"metadata":{"platform":"DARWIN_ARM64","deviceId":"real-shared-client-id"}}`))
	req.Header.Set("User-Agent", "antigravity/cli/1.5.29 (aidev_client; os_type=solaris; arch=sparc64; auth_method=consumer)")
	rec := httptest.NewRecorder()
	g.Forward(rec, req, principal, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels")
	if rec.Code != 200 {
		t.Fatalf("aggregated catalog failed: %d %s", rec.Code, rec.Body.String())
	}

	for _, tc := range []struct {
		auth string
		cred Credential
	}{
		{"Bearer token-cat-a", credA},
		{"Bearer token-cat-b", credB},
	} {
		got := seenByAuth[tc.auth]
		prof := telemetry.CredentialProfile(tc.cred.ID)
		if got.ua != agyDiscoveryUserAgent(prof) {
			t.Fatalf("%s UA=%q want=%q", tc.auth, got.ua, agyDiscoveryUserAgent(prof))
		}
		if strings.Contains(got.body, "real-shared-client-id") || !strings.Contains(got.body, prof.Device) {
			t.Fatalf("%s body not normalized to credential profile %s: %s", tc.auth, prof.Device, got.body)
		}
	}
}

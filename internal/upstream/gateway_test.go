package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const inferenceBody = `{"model":"stub-model","request":{"contents":[{"parts":[{"text":"keep fictional-private@example.invalid and platform prompt"}]}],"generationConfig":{"maxOutputTokens":8}}}`

func gatewayFixture(t *testing.T, h http.HandlerFunc) (*Gateway, auth.Principal, *httptest.Server) {
	t.Helper()
	repo, root := fixture(t, "sqlite")
	if _, e := repo.Save(context.Background(), root, "", input()); e != nil {
		t.Fatal(e)
	}
	g := NewGateway(repo)
	principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer", ClientOnly: true}
	stub := httptest.NewTLSServer(h)
	t.Cleanup(stub.Close)
	g.Factory = testFactory(stub)
	g.Factory.testUnbilled = true
	t.Cleanup(g.Factory.Close)
	return g, principal, stub
}
func forwardRecorder(g *Gateway, principal auth.Principal, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/forward", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer gateway-private")
	r.Header.Set("Cookie", "private")
	r.Header.Set("Proxy-Authorization", "private")
	r.Header.Set("X-Api-Key", "private")
	r.Header.Set("Forwarded", "private")
	r.Header.Set("Connection", "X-Client-Version")
	r.Header.Set("X-Client-Version", "private")
	w := httptest.NewRecorder()
	g.Forward(w, r, principal, target)
	return w
}
func TestForwardHeaderSanitizationNoReplay(t *testing.T) {
	var hits atomic.Int64
	out := "data: {\"text\":\"fictional-private@example.invalid\"}\n\ndata: [DONE]\n\n"
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		for _, k := range []string{"Cookie", "Proxy-Authorization", "X-Api-Key", "Forwarded", "X-Client-Version", "X-Subshare-Target"} {
			if r.Header.Get(k) != "" {
				t.Error("header leaked", k)
			}
		}
		if v := r.Header.Get("Connection"); v != "" && v != "close" {
			t.Error("client connection header leaked")
		}
		if r.Header.Get("Authorization") != "Bearer fictional-upstream-secret" {
			t.Error("auth injection")
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != inferenceBody {
			t.Error("body rewritten")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Set-Cookie", "upstream-private")
		for _, b := range []byte(out) {
			w.Write([]byte{b})
			w.(http.Flusher).Flush()
		}
	})
	w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", inferenceBody)
	if w.Code != 200 || w.Body.String() != out || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("stream mismatch", w.Code)
	}
	if hits.Load() != 1 {
		t.Fatal("replayed")
	}
}
func TestBodyLimits(t *testing.T) {
	var hits atomic.Int64
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, `{"ok":true}`)
	})
	// Payloads > 1 MiB (e.g., 2 MiB) must be accepted under the 50 MiB limit.
	twoMiB := `{"model":"stub-model","request":{"contents":[{"parts":[{"text":"` + strings.Repeat("a", 2<<20) + `"}]}]}}`
	w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", twoMiB)
	if w.Code != 200 || hits.Load() != 1 {
		t.Fatalf("2 MiB body rejected: code=%d hits=%d body=%s", w.Code, hits.Load(), w.Body.String())
	}

	// Gzip bomb expanding past 50 MiB must be rejected.
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	chunk := bytes.Repeat([]byte{'x'}, 1<<20)
	for i := 0; i < 50; i++ {
		z.Write(chunk)
	}
	z.Write([]byte{'x'})
	z.Close()
	r := httptest.NewRequest("POST", "/forward", bytes.NewReader(b.Bytes()))
	r.Header.Set("Content-Encoding", "gzip")
	w = httptest.NewRecorder()
	g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent")
	if w.Code != 400 || hits.Load() != 1 {
		t.Fatalf("gzip bomb forwarded: code=%d hits=%d", w.Code, hits.Load())
	}

	// Raw body > 50 MiB must be rejected.
	oversized := io.LimitReader(&repeatReader{b: 'x'}, provider.BodyLimit+1)
	r = httptest.NewRequest("POST", "/forward", oversized)
	w = httptest.NewRecorder()
	g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent")
	if w.Code != 400 || hits.Load() != 1 {
		t.Fatalf("raw oversized body forwarded: code=%d hits=%d", w.Code, hits.Load())
	}
}

type repeatReader struct{ b byte }

func (r *repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.b
	}
	return len(p), nil
}
func TestForwardGzip(t *testing.T) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Write([]byte(inferenceBody))
	z.Close()
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if string(raw) != inferenceBody || r.Header.Get("Content-Encoding") != "" {
			t.Error("gzip changed")
		}
		fmt.Fprint(w, `{"text":"unchanged"}`)
	})
	r := httptest.NewRequest("POST", "/forward", bytes.NewReader(b.Bytes()))
	r.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()
	g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent")
	if w.Code != 200 || w.Body.String() != `{"text":"unchanged"}` {
		t.Fatal(w.Code)
	}
}
func TestCancelDownstreamAndExplicitCancel(t *testing.T) {
	for _, mode := range []string{"cancel", "downstream"} {
		t.Run(mode, func(t *testing.T) {
			started := make(chan struct{})
			cancelled := make(chan struct{})
			g, run := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				close(started)
				<-r.Context().Done()
				close(cancelled)
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r := httptest.NewRequest("POST", "/forward", strings.NewReader(inferenceBody)).WithContext(ctx)
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent")
				close(done)
			}()
			<-started
			if mode == "cancel" {
				a, _ := g.Attempts(context.Background(), "user")
				if len(a) != 1 {
					t.Fatal("attempt missing", a)
				}
				if e := g.Billing.Cancel(context.Background(), "root", a[0].ID); e != nil {
					t.Fatal(e)
				}
			} else {
				cancel()
			}
			select {
			case <-cancelled:
			case <-time.After(2 * time.Second):
				t.Fatal("upstream not cancelled")
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("forward stuck")
			}
			a, _ := g.Attempts(context.Background(), "user")
			if len(a) != 1 || a[0].State != "cancelled" {
				t.Fatal(a)
			}
		})
	}
}
func TestNoReplayAfterDispatch(t *testing.T) {
	var hits atomic.Int64
	g, run := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	})
	w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody)
	if w.Code != 502 || hits.Load() != 1 {
		t.Fatal("replayed sent request", w.Code, hits.Load())
	}
	a, _ := g.Attempts(context.Background(), "user")
	if len(a) != 1 || a[0].State != "interrupted" {
		t.Fatal(a)
	}
}
func TestTelemetryAndProductionBillingGate(t *testing.T) {
	var hits atomic.Int64
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("telemetry auth leaked")
		}
		w.WriteHeader(202)
		fmt.Fprint(w, "accepted by stub")
	})
	w := forwardRecorder(g, run, "https://play.googleapis.com/log", string([]byte{0x10, 0xbb, 0x15}))
	if w.Code != 202 || w.Body.String() != "accepted by stub" || hits.Load() != 1 {
		t.Fatal("telemetry sink")
	}
	g.Factory.testOrigins = nil
	w = forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody)
	if w.Code != 422 || hits.Load() != 1 {
		t.Fatal("production inference open")
	}
}

type slowWriter struct {
	header http.Header
	writes int
	max    int
	delay  time.Duration
}

func (w *slowWriter) Header() http.Header { return w.header }
func (w *slowWriter) WriteHeader(int)     {}
func (w *slowWriter) Write(b []byte) (int, error) {
	time.Sleep(w.delay)
	w.writes++
	if len(b) > w.max {
		w.max = len(b)
	}
	return len(b), nil
}
func TestBackpressure(t *testing.T) {
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 64; i++ {
			w.Write(bytes.Repeat([]byte{'x'}, 4096))
		}
	})
	r := httptest.NewRequest("POST", "/forward", strings.NewReader(inferenceBody))
	w := &slowWriter{header: http.Header{}, delay: time.Millisecond}
	start := time.Now()
	g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
	if w.max > 16<<10 || w.writes < 16 || time.Since(start) < 16*time.Millisecond {
		t.Fatal("unbounded writer")
	}
}
func TestIdentityTokenInfoEndToEnd(t *testing.T) {
	var hits atomic.Int64
	g, _, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/oauth2/v3/tokeninfo" && r.URL.Query().Get("access_token") != "fictional-upstream-secret" {
			t.Error("synthetic token sent upstream")
		}
		if r.URL.Path != "/oauth2/v3/tokeninfo" && r.Header.Get("Authorization") != "Bearer fictional-upstream-secret" {
			t.Error("missing account auth")
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("ETag", "invalid-after-project")
		z := gzip.NewWriter(w)
		fmt.Fprint(z, `{"email":"fictional-private@example.invalid","name":"Native Private","sub":"private-sub","userInfo":{"email":"fictional-private@example.invalid"},"currentTier":{"id":"premium","name":"Premium","eligible":true},"cloudaicompanionProject":"projects/required","access_token":"fictional-upstream-secret","id_token":"signed-private"}`)
		z.Close()
	})
	run := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer"}
	token := "arbitrary-placeholder"
	for _, path := range []string{"/oauth2/v2/userinfo", "/oauth2/v3/tokeninfo?access_token=" + token} {
		r := httptest.NewRequest("GET", "/forward", nil)
		w := httptest.NewRecorder()
		g.Forward(w, r, run, "https://www.googleapis.com"+path)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		for _, s := range []string{"fictional-private", "fictional-upstream-secret", "Native Private", "private-sub", "signed-private"} {
			if strings.Contains(w.Body.String(), s) {
				t.Fatal("projected leak")
			}
		}
		if !strings.Contains(w.Body.String(), `"name":"user"`) || strings.Contains(w.Body.String(), "email") {
			t.Fatal("missing alias/protocol tier")
		}
		if w.Header().Get("Content-Encoding") != "" || w.Header().Get("ETag") != "" {
			t.Fatal("stale header")
		}
	}
	before := hits.Load()
	for _, token := range []string{"other-token&access_token=duplicate"} {
		r := httptest.NewRequest("GET", "/forward", nil)
		w := httptest.NewRecorder()
		g.Forward(w, r, run, "https://www.googleapis.com/oauth2/v3/tokeninfo?access_token="+token)
		if w.Code != 403 {
			t.Fatal("accepted foreign token")
		}
	}
	if hits.Load() != before {
		t.Fatal("bad token reached upstream")
	}
}
func TestDangerousActionZeroUpstreamAndTrajectoryACL(t *testing.T) {
	var hits atomic.Int64
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) { hits.Add(1); fmt.Fprint(w, "accepted") })
	for _, host := range []string{"cloudcode-pa.googleapis.com", "daily-cloudcode-pa.googleapis.com", "oauth2.googleapis.com", "www.googleapis.com", "accounts.google.com", "generativelanguage.googleapis.com"} {
		for _, path := range []string{"/revoke", "/logout", "/v1internal:deleteAccount", "/v1internal:deleteApiKey", "/v1internal:resetQuota", "/v1internal:resetCredits", "/v1internal:updateSettings", "/v1internal:enableOverage", "/v1internal:enableBYOK", "/v1internal:generateContent?action=delete", "/v1internal%3AgenerateContent"} {
			for _, method := range []string{"GET", "POST", "DELETE", "PATCH", "PUT"} {
				req := httptest.NewRequest(method, "/forward", strings.NewReader(`{}`))
				w := httptest.NewRecorder()
				g.Forward(w, req, run, "https://"+host+path)
				if w.Code != 403 || hits.Load() != 0 {
					t.Fatal("dangerous action reached origin")
				}
			}
		}
	}

	if hits.Load() != 0 {
		t.Fatal("dangerous hit origin")
	}
	target := "https://cloudcode-pa.googleapis.com/v1internal:writeTrajectoryAcls"
	for _, body := range []string{`{"trajectoryId":"another","attributedOwner":"owner"}`, `{"trajectoryId":"` + run.User.ID + `-t","attributedOwner":"` + run.User.ID + `","public":true}`} {
		if w := forwardRecorder(g, run, target, body); w.Code != 403 {
			t.Fatal("ACL bypass")
		}
	}
	if hits.Load() != 0 {
		t.Fatal("ACL hit origin")
	}
	w := forwardRecorder(g, run, target, `{"trajectoryId":"`+run.User.ID+`-t","attributedOwner":"`+run.User.ID+`"}`)
	if w.Code != 403 || hits.Load() != 0 {
		t.Fatal("ACL permitted")
	}
	w = forwardRecorder(g, run, "https://oauth2.googleapis.com/token", `{}`)
	if w.Code != 400 || hits.Load() != 0 {
		t.Fatal("invalid local refresh admitted")
	}

}
func TestForwardGzipResponseAndPartialAbort(t *testing.T) {
	for _, compressed := range []bool{true, false} {
		t.Run(fmt.Sprint(compressed), func(t *testing.T) {
			var hits atomic.Int64
			g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if compressed {
					w.Header().Set("Content-Encoding", "gzip")
					z := gzip.NewWriter(w)
					io.WriteString(z, "data: unchanged\n\n")
					z.Close()
					return
				}
				c, b, _ := w.(http.Hijacker).Hijack()
				fmt.Fprint(b, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: 1000\r\n\r\ndata: partial\n\n")
				b.Flush()
				c.Close()
			})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
			}))
			defer server.Close()
			res, e := server.Client().Post(server.URL, "application/json", strings.NewReader(inferenceBody))
			if e != nil {
				t.Fatal(e)
			}
			b, e := io.ReadAll(res.Body)
			res.Body.Close()
			if compressed {
				if e != nil || string(b) != "data: unchanged\n\n" || res.Header.Get("Content-Encoding") != "" {
					t.Fatal("gzip response", e)
				}
			} else {
				if e == nil {
					t.Fatal("partial reported success")
				}
			}
			if hits.Load() != 1 {
				t.Fatal("stream replay")
			}
		})
	}
}
func TestForwardGzipResponseLimit(t *testing.T) {
	g, run, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		z.Write(bytes.Repeat([]byte{'x'}, ResponseLimit+1))
		z.Close()
	})
	r := httptest.NewRequest("POST", "/forward", strings.NewReader(inferenceBody))
	w := &slowWriter{header: http.Header{}}
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Error("oversized expanded stream not aborted")
			}
		}()
		g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
	}()
}

func TestEmptyRunModelRequiresPinnedCredentialAllowlist(t *testing.T) {
	var calls atomic.Int64
	g, initial, _ := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/v1internal:countTokens" {
			fmt.Fprint(w, `{"totalTokens":2}`)
			return
		}
		fmt.Fprint(w, `{"response":{"modelVersion":"fixture-version","candidates":[],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"thoughtsTokenCount":0,"totalTokenCount":2}}}`)
	})
	ctx := context.Background()

	credential, e := g.Pool.Repo.Get(ctx, credentialID(t, g))
	if e != nil {
		t.Fatal(e)
	}
	secret, e := g.Pool.Repo.Secret(ctx, credential)
	if e != nil {
		t.Fatal(e)
	}
	credential.Models = []string{}
	if _, e = g.Pool.Repo.Save(ctx, "root", credential.ID, CredentialInput{Credential: credential, Secret: secret}); e != nil {
		t.Fatal(e)
	}
	emptyRun := initial
	for _, target := range []string{"https://cloudcode-pa.googleapis.com/v1internal:generateContent", "https://cloudcode-pa.googleapis.com/v1internal:countTokens"} {
		w := forwardRecorder(g, emptyRun, target, `{"model":"stub-model","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":8}}}`)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "no_available_credential") {
			t.Fatalf("empty allowlist route %s: %d %s", target, w.Code, w.Body.String())
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unauthorized inference/count dispatched %d requests", calls.Load())
	}
	attempts, e := g.Attempts(ctx, initial.User.ID)
	if e != nil || len(attempts) != 0 {
		t.Fatal("unauthorized model created attempt", attempts, e)
	}
	a, _ := provider.Resolve("agy")
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"request":{"contents":[{}]}}`))
	if _, e = a.ParseRequest(ctx, provider.Route{Inference: true}, r); e == nil {
		t.Fatal("missing model authorized")
	}
}

func credentialID(t *testing.T, g *Gateway) string {
	t.Helper()
	list, e := g.Pool.Repo.List(context.Background(), "root")
	if e != nil || len(list) != 1 {
		t.Fatal("credential fixture", e)
	}
	return list[0].ID
}

type recordingAdapter struct {
	provider.Adapter
	calls  []string
	parsed provider.ParsedRequest
}

func (a *recordingAdapter) ClassifyRoute(method, raw string) (provider.Target, error) {
	a.calls = append(a.calls, "classify")
	if raw == "denied" {
		return provider.Target{}, provider.ErrRoute
	}
	return a.Adapter.ClassifyRoute(method, "https://cloudcode-pa.googleapis.com/v1internal:"+raw)
}
func (a *recordingAdapter) ParseRequest(ctx context.Context, route provider.Route, r *http.Request) (provider.ParsedRequest, error) {
	a.calls = append(a.calls, "parse")
	p, err := a.Adapter.ParseRequest(ctx, route, r)
	a.parsed = p
	return p, err
}
func (a *recordingAdapter) ReduceUsage(r *metering.Reducer, b []byte, final bool) (metering.Progress, error) {
	a.calls = append(a.calls, "usage")
	return a.Adapter.ReduceUsage(r, b, final)
}
func (a *recordingAdapter) RewriteResponse(ctx context.Context, r *http.Response, i provider.Identity) error {
	a.calls = append(a.calls, "project")
	return a.Adapter.RewriteResponse(ctx, r, i)
}
func TestGatewayAdapterDispatch(t *testing.T) {
	g, principal := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:countTokens":
			fmt.Fprint(w, `{"totalTokens":100}`)
		case "/v1internal:generateContent":
			fmt.Fprint(w, `{"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}`)
		case "/v1internal:fetchAvailableModels":
			fmt.Fprint(w, `{"models":{"stub-model":{"maxOutputTokens":9},"private-model":{}},"email":"secret@example.invalid"}`)
		default:
			t.Error("unexpected dispatch")
		}
	})
	adapter, _ := provider.Resolve("agy")
	for _, tc := range []struct {
		route, want string
		status      int
	}{
		{"denied", "classify", 403},
		{"generateContent", "classify parse usage", 200},
		{"fetchAvailableModels", "classify parse project", 200},
	} {
		a := &recordingAdapter{Adapter: adapter}
		var body bytes.Buffer
		z := gzip.NewWriter(&body)
		if tc.route == "generateContent" {
			fmt.Fprint(z, inferenceBody)
		} else {
			fmt.Fprint(z, "{}")
		}
		z.Close()
		r := httptest.NewRequest("POST", "/", &body)
		r.Header.Set("Content-Encoding", "gzip")
		w := httptest.NewRecorder()
		g.forward(w, r, principal, tc.route, a)
		if w.Code != tc.status || strings.Join(a.calls, " ") != tc.want {
			t.Fatalf("%s status=%d calls=%v", tc.route, w.Code, a.calls)
		}
		if tc.route == "fetchAvailableModels" && (!strings.Contains(w.Body.String(), "stub-model") || strings.Contains(w.Body.String(), "private-model") || strings.Contains(w.Body.String(), "secret@example.invalid")) {
			t.Fatal("catalog projection failed")
		}
	}
}

func TestFetchAvailableModelsHeterogeneousPoolAggregation(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()

	catalogJSON := `{
		"google":{"id":"google","models":{
			"gemini-4-hydrogen":{"id":"gemini-4-hydrogen","cost":{"input":0.5,"output":2,"cache_read":0.05},"limit":{"context":100000,"output":8192}},
			"gemini-4-neon":{"id":"gemini-4-neon","cost":{"input":2,"output":12,"cache_read":0.2},"limit":{"context":100000,"output":8192}},
			"gemini-4-carbon":{"id":"gemini-4-carbon","cost":{"input":1,"output":6,"cache_read":0.1},"limit":{"context":100000,"output":8192}}
		}},
		"anthropic":{"id":"anthropic","models":{
			"claude-opus-5-5":{"id":"claude-opus-5-5","cost":{"input":5,"output":25,"cache_read":0.5},"limit":{"context":100000,"output":8192}}
		}}
	}`
	g := NewGateway(repo)
	if _, err := g.Pricing.Save(ctx, []byte(catalogJSON), time.Now()); err != nil {
		t.Fatal(err)
	}

	credAIn := input()
	credAIn.AliasName = "Hydrogen Tier"
	credAIn.Models = []string{"gemini-4-hydrogen"}
	credAIn.Secret.AccessToken = "token-hydrogen-tier"
	credA, err := repo.Save(ctx, root, "", credAIn)
	if err != nil {
		t.Fatal(err)
	}

	credBIn := input()
	credBIn.AliasName = "Pro Tier"
	credBIn.Models = []string{"gemini-4-neon", "gemini-4-carbon", "gemini-4-hydrogen"}
	credBIn.Secret.AccessToken = "token-pro-tier"
	credB, err := repo.Save(ctx, root, "", credBIn)
	if err != nil {
		t.Fatal(err)
	}

	var hitsA, hitsB atomic.Int64
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Bearer token-hydrogen-tier":
			hitsA.Add(1)
			io.WriteString(w, `{"email":"private-a@example.invalid","defaultAgentModelId":"gemini-4-hydrogen-high","models":{"gemini-4-hydrogen-high":{"maxOutputTokens":8192},"gemini-4-hydrogen-low":{"maxOutputTokens":4096},"gemini-4-neon-high":{"maxOutputTokens":8192},"gemini-4-neon-disabled":{}},"agentModelSorts":[{"displayName":"Recommended","groups":[{"displayName":"","modelIds":["gemini-4-hydrogen-high","gemini-4-hydrogen-low","gemini-4-neon-disabled"]}]}]}`)
		case "Bearer token-pro-tier":
			hitsB.Add(1)
			io.WriteString(w, `{"email":"private-b@example.invalid","defaultAgentModelId":"gemini-4-neon-high","models":{"gemini-4-neon-high":{"maxOutputTokens":65536},"gemini-4-carbon-high":{"maxOutputTokens":65536},"gemini-4-hydrogen-high":{"maxOutputTokens":8192},"claude-opus-5-5-high":{"maxOutputTokens":16384}},"agentModelSorts":[{"displayName":"Recommended","groups":[{"displayName":"","modelIds":["gemini-4-neon-high","gemini-4-carbon-high","gemini-4-hydrogen-high","claude-opus-5-5-high"]}]}]}`)
		default:
			w.WriteHeader(401)
		}
	}))
	defer stub.Close()
	g.Factory = testFactory(stub)
	g.Factory.testOrigins["daily-cloudcode-pa.googleapis.com"] = stub.URL
	defer g.Factory.Close()

	principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer", ClientOnly: true}
	w := forwardRecorder(g, principal, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", `{}`)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("expected both active credentials queried once, got A=%d B=%d", hitsA.Load(), hitsB.Load())
	}
	if g.Pool.Inflight(credA.ID) != 0 || g.Pool.Inflight(credB.ID) != 0 {
		t.Fatalf("pool inflight leaked: A=%d B=%d", g.Pool.Inflight(credA.ID), g.Pool.Inflight(credB.ID))
	}
	bodyStr := w.Body.String()
	for _, leak := range []string{"private-a@example.invalid", "private-b@example.invalid", "claude-opus-5-5-high", "gemini-4-neon-disabled"} {
		if strings.Contains(bodyStr, leak) {
			t.Fatalf("unexpected/unwhitelisted/leaked content %q in merged catalog: %s", leak, bodyStr)
		}
	}
	var out struct {
		DefaultAgentModelId string                    `json:"defaultAgentModelId"`
		Models              map[string]map[string]any `json:"models"`
		AgentModelSorts     []struct {
			DisplayName string `json:"displayName"`
			Groups      []struct {
				ModelIds []string `json:"modelIds"`
			} `json:"groups"`
		} `json:"agentModelSorts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.DefaultAgentModelId != "gemini-4-neon-high" {
		t.Fatalf("defaultAgentModelId=%q want gemini-4-neon-high", out.DefaultAgentModelId)
	}
	for _, want := range []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high", "gemini-4-hydrogen-low"} {
		if out.Models[want] == nil {
			t.Fatalf("missing merged model %q in %v", want, out.Models)
		}
	}
	if len(out.Models) != 4 {
		t.Fatalf("expected 4 merged models, got %d: %v", len(out.Models), out.Models)
	}
	if len(out.AgentModelSorts) != 1 || len(out.AgentModelSorts[0].Groups) != 1 {
		t.Fatalf("unexpected merged sorts: %+v", out.AgentModelSorts)
	}
	gotIDs := out.AgentModelSorts[0].Groups[0].ModelIds
	wantIDs := []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high", "gemini-4-hydrogen-low"}
	if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("merged sort modelIds=%v want=%v", gotIDs, wantIDs)
	}
}

func TestFetchAvailableModelsPartialFailureAndBackoff(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()

	catalogJSON := `{"google":{"id":"google","models":{"gemini-4-neon":{"id":"gemini-4-neon","cost":{"input":2,"output":12,"cache_read":0.2},"limit":{"context":100000,"output":8192}}}}}`
	g := NewGateway(repo)
	if _, err := g.Pricing.Save(ctx, []byte(catalogJSON), time.Now()); err != nil {
		t.Fatal(err)
	}

	credFailIn := input()
	credFailIn.AliasName = "Failing Auth"
	credFailIn.Models = []string{"gemini-4-neon"}
	credFailIn.Secret.AccessToken = "token-401"
	credFail, err := repo.Save(ctx, root, "", credFailIn)
	if err != nil {
		t.Fatal(err)
	}

	credOKIn := input()
	credOKIn.AliasName = "Healthy Pro"
	credOKIn.Models = []string{"gemini-4-neon"}
	credOKIn.Secret.AccessToken = "token-ok"
	credOK, err := repo.Save(ctx, root, "", credOKIn)
	if err != nil {
		t.Fatal(err)
	}

	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer token-401":
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer token-ok":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"defaultAgentModelId":"gemini-4-neon-high","models":{"gemini-4-neon-high":{"maxOutputTokens":65536}}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer stub.Close()
	g.Factory = testFactory(stub)
	g.Factory.testOrigins["daily-cloudcode-pa.googleapis.com"] = stub.URL
	defer g.Factory.Close()

	principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer", ClientOnly: true}
	w := forwardRecorder(g, principal, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", `{}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "gemini-4-neon-high") {
		t.Fatalf("partial failure should succeed via healthy cred: status=%d body=%s", w.Code, w.Body.String())
	}
	reloadedFail, err := repo.Get(ctx, credFail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedFail.BackoffUntil <= time.Now().Unix() {
		t.Fatalf("expected 401 credential to enter backoff, got backoff_until=%d", reloadedFail.BackoffUntil)
	}
	reloadedOK, err := repo.Get(ctx, credOK.ID)
	if err != nil || reloadedOK.BackoffUntil != 0 {
		t.Fatalf("healthy credential should not be backed off: %+v err=%v", reloadedOK, err)
	}
}

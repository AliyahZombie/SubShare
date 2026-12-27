package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/billing"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/store"
)

const catalogFixture = `{"google":{"id":"google","models":{"gemini-fixture":{"id":"gemini-fixture","cost":{"input":1,"output":4,"cache_read":0.1},"limit":{"context":10000,"output":1000}}}}}`

func billedGateway(t *testing.T, d string, h http.HandlerFunc) (*Gateway, auth.Principal) {
	t.Helper()
	return billedGatewayWithInput(t, d, input(), h)
}

func billedGatewayWithInput(t *testing.T, d string, in CredentialInput, h http.HandlerFunc) (*Gateway, auth.Principal) {
	t.Helper()
	repo, root := fixture(t, d)
	if _, e := repo.Save(context.Background(), root, "", in); e != nil {
		t.Fatal(e)
	}
	g := NewGateway(repo)
	principal := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer", ClientOnly: true}
	stub := httptest.NewTLSServer(h)
	t.Cleanup(stub.Close)
	g.Factory = testFactory(stub)
	t.Cleanup(g.Factory.Close)
	ctx := context.Background()
	if _, e := g.Pricing.Save(ctx, []byte(catalogFixture), time.Now()); e != nil {
		t.Fatal(e)
	}
	m := pricing.Mapping{Native: "stub-model", Version: 1, Canonical: "google/gemini-fixture", Evidence: "stub only", Fixture: true, ResponseModels: []string{"fixture-version"}, ThoughtsInOutput: true, MaxOutput: 100}
	if e := g.Pricing.AddMapping(ctx, m); e != nil {
		t.Fatal(e)
	}
	return g, principal
}

func gatewayBill(t *testing.T, g *Gateway) (billing.Reservation, billing.Settlement) {
	t.Helper()
	a, e := g.Attempts(context.Background(), "user")
	if e != nil || len(a) != 1 {
		t.Fatal("attempt count", len(a), e)
	}
	r, events, e := g.Billing.Bill(context.Background(), "user", a[0].ID)
	if e != nil || len(events) != 1 {
		t.Fatal("bill count", e, len(events))
	}
	return r, events[0]
}

func TestGatewayWildcardWhitelistAndPricingAlias(t *testing.T) {
	in := input()
	in.Models = []string{"neon-*"}
	var counts atomic.Int64
	g, run := billedGatewayWithInput(t, "sqlite", in, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1internal:countTokens" {
			counts.Add(1)
			t.Error("unexpected blocking countTokens preflight")
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"model":"neon-blue"`)) {
			t.Error("native model changed")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"response":{"modelVersion":"neon-blue","candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}}`)
	})
	if err := g.Pricing.SaveNameMapping(context.Background(), "root", pricing.NameMapping{Source: "neon-*", Target: "gemini-fixture"}); err != nil {
		t.Fatal(err)
	}
	w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", strings.ReplaceAll(inferenceBody, "stub-model", "neon-blue"))
	if w.Code != http.StatusOK || counts.Load() != 0 {
		t.Fatal(w.Code, counts.Load(), w.Body.String())
	}
	r, event := gatewayBill(t, g)
	if r.Snapshot.Price.Mapping.Native != "neon-blue" || r.Snapshot.Price.Model.Canonical != "google/gemini-fixture" || event.Source != "observed" || event.Charge != 122000 {
		t.Fatal(r.Snapshot.Price, event)
	}
}

func checkGatewayBilling(t *testing.T, d string) {
	for _, mode := range []string{"final-json", "final-gzip-sse", "omitted-cache-proto3", "partial", "estimated", "mismatch", "multimodal-passthrough"} {
		t.Run(mode, func(t *testing.T) {
			var calls, counts atomic.Int64
			var receivedBody []byte
			g, run := billedGateway(t, d, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if r.URL.Path == "/v1internal:countTokens" {
					counts.Add(1)
					return
				}
				receivedBody = b
				calls.Add(1)
				u := `"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}`
				switch mode {
				case "omitted-cache-proto3":
					u = `"usageMetadata":{"promptTokenCount":4835,"candidatesTokenCount":6,"totalTokenCount":4841}`
				case "partial":
					u = `"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20}`
				}
				model := "fixture-version"
				if mode == "mismatch" {
					model = "unexpected-version"
				}
				v := `{"response":{"modelVersion":"` + model + `","candidates":[{"content":{"parts":[{"text":"abcdefgh"}]},"finishReason":"STOP"}],` + u + `}}`
				if mode == "estimated" {
					v = `{"response":{"candidates":[{"content":{"parts":[{"text":"abcdefgh"}]}}]}}`
				}
				if mode == "final-gzip-sse" {
					w.Header().Set("Content-Type", "text/event-stream")
					w.Header().Set("Content-Encoding", "gzip")
					z := gzip.NewWriter(w)
					fmt.Fprint(z, "data: "+v+"\n\ndata: [DONE]\n\n")
					z.Close()
				} else if mode == "partial" || mode == "estimated" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: "+v+"\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, v)
				}
			})
			reqBody := inferenceBody
			if mode == "multimodal-passthrough" {
				reqBody = `{"model":"stub-model","request":{"contents":[{"role":"user","parts":[{"text":"describe"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}],"tools":[{"googleSearch":{}}]}}`
			}
			w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", reqBody)
			if w.Code != 200 || calls.Load() != 1 || counts.Load() != 0 {
				t.Fatalf("mode=%s code=%d calls=%d counts=%d body=%s", mode, w.Code, calls.Load(), counts.Load(), w.Body.String())
			}
			if mode == "multimodal-passthrough" && string(receivedBody) != reqBody {
				t.Fatalf("inference body was modified: got %s", receivedBody)
			}
			// Zero per-chunk DB writes to usage_checkpoints (H2).
			var checkpoints int
			if err := g.Pool.Repo.Store.QueryRow(context.Background(), "SELECT count(*) FROM usage_checkpoints").Scan(&checkpoints); err != nil || checkpoints != 0 {
				t.Fatalf("unexpected usage_checkpoints rows: %d err=%v", checkpoints, err)
			}
			r, o := gatewayBill(t, g)
			switch mode {
			case "omitted-cache-proto3":
				// 4835 * 1 + 6 * 4 = 4859 -> 4,859,000 nanos; BOTH input and output billed!
				if o.Source != "observed" || o.Completeness != "final" || o.Basis != "upstream_final" || o.Charge != 4859000 || o.Usage.Input == nil || *o.Usage.Input != 4835 || o.Usage.Cache == nil || *o.Usage.Cache != 0 {
					t.Fatalf("proto3 omitted cache/thoughts billed wrong: %+v", o)
				}
			case "partial":
				if o.Basis != "last_known" || o.Usage.Candidates != nil || o.Charge != 82000 {
					t.Fatal(o)
				}
			case "estimated":
				wantCharge := int64(r.Input.Tokens)*1000 + 2*4000
				if o.Basis != "estimate_no_cache" || int64(o.Charge) != wantCharge || r.Input.Method != "local-bytes-v1" {
					t.Fatalf("estimated got=%+v want=%d r=%+v", o, wantCharge, r)
				}
			default:
				if o.Charge != 122000 || o.Source != "observed" {
					t.Fatal(o)
				}
			}
			a, _ := g.Attempts(context.Background(), "user")
			if mode == "mismatch" && a[0].ErrorCode != "model_mismatch" {
				t.Fatal(a)
			}
			if a[0].Source != o.Source || a[0].Basis != o.Basis {
				t.Fatal("log source missing")
			}
			var holds int64
			_ = g.Pool.Repo.Store.QueryRow(context.Background(), "SELECT open_holds_nanos FROM wallets WHERE user_id='user'").Scan(&holds)
			if holds != 0 {
				t.Fatal("frozen hold")
			}
		})
	}
}
func TestGatewayBillingMatrix(t *testing.T)         { checkGatewayBilling(t, "sqlite") }
func TestPostgresGatewayBillingMatrix(t *testing.T) { checkGatewayBilling(t, "postgres") }

func TestUpstreamErrorForwardingAndAuthBackoff(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	// 429 structured error forwarded safely with emails/tokens stripped and zero charge.
	g, run := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "12")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded for user private@example.com with Bearer ya29.secret_token_value"}}`)
	})
	w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "12" {
		t.Fatalf("expected 429 with Retry-After, got %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "RESOURCE_EXHAUSTED") || !strings.Contains(body, "Quota exceeded") || strings.Contains(body, "private@example.com") || strings.Contains(body, "ya29.secret_token_value") {
		t.Fatalf("unsafe or missing structured error: %s", body)
	}
	_, o := gatewayBill(t, g)
	if o.Charge != 0 || o.Basis != "upstream_error" {
		t.Fatalf("expected zero charge on upstream 429: %+v", o)
	}

	// 401 upstream auth error puts credential in backoff and returns clean upstream_auth_error.
	g2, run2 := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid token fictional-upstream-secret"}}`)
	})
	w2 := forwardRecorder(g2, run2, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody)
	if w2.Code != http.StatusBadGateway || !strings.Contains(w2.Body.String(), "upstream_auth_error") || strings.Contains(w2.Body.String(), "fictional-upstream-secret") {
		t.Fatalf("expected clean upstream_auth_error, got %d %s", w2.Code, w2.Body.String())
	}
	var backoff int64
	_ = g2.Pool.Repo.Store.QueryRow(context.Background(), "SELECT backoff_until FROM upstream_credentials").Scan(&backoff)
	if backoff <= time.Now().Unix() {
		t.Fatalf("credential not placed in backoff: %d", backoff)
	}
}

func checkBilledCancelAndAbort(t *testing.T, d string) {
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			started := make(chan struct{})
			closed := make(chan struct{})
			g, run := billedGateway(t, d, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				event := `{"candidates":[{"content":{"parts":[{"text":"abcdefgh"}]}}]}`
				if known {
					event = `{"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":0}}`
				}
				fmt.Fprint(w, "data: "+event+"\n\n")
				w.(http.Flusher).Flush()
				close(started)
				<-r.Context().Done()
				close(closed)
			})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
			}))
			defer srv.Close()
			res, e := srv.Client().Post(srv.URL, "application/json", strings.NewReader(inferenceBody))
			if e != nil {
				t.Fatal(e)
			}
			<-started
			buf := make([]byte, 2)
			_, _ = res.Body.Read(buf)
			a, _ := g.Attempts(context.Background(), "user")
			if e = g.Billing.Cancel(context.Background(), "root", a[0].ID); e != nil {
				t.Fatal(e)
			}
			_, e = io.ReadAll(res.Body)
			res.Body.Close()
			if e == nil {
				t.Fatal("cancel clean EOF")
			}
			select {
			case <-closed:
			case <-time.After(2 * time.Second):
				t.Fatal("upstream not cancelled")
			}
			deadline := time.Now().Add(time.Second)
			for {
				r, _ := g.Billing.Get(context.Background(), a[0].ID)
				if r.Phase == "settled" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("not settled")
				}
				time.Sleep(time.Millisecond)
			}
			r, o := gatewayBill(t, g)
			if known {
				if o.Basis != "last_known" || o.Charge != 100000 || o.Usage.Candidates != nil {
					t.Fatal(o)
				}
			} else {
				want := int64(r.Input.Tokens)*1000 + 2*4000
				if o.Source != "estimated" || int64(o.Charge) != want {
					t.Fatalf("got=%+v want=%d", o, want)
				}
			}
		})
	}
}

func TestProductionMappingGate(t *testing.T) {
	g, run := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) { t.Error("unverified mapping dispatched") })
	g.Factory.testOrigins = nil
	w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody)
	if w.Code != 422 || !bytes.Contains(w.Body.Bytes(), []byte("model_unpriced")) {
		t.Fatal(w.Code)
	}
}

var _ = store.ID

func TestBilledCancelAndAbort(t *testing.T)         { checkBilledCancelAndAbort(t, "sqlite") }
func TestPostgresBilledCancelAndAbort(t *testing.T) { checkBilledCancelAndAbort(t, "postgres") }

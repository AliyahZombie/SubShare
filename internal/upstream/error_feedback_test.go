package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

func decodeGatewayError(t *testing.T, rec *httptest.ResponseRecorder) apierr.Error {
	t.Helper()
	var env apierr.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("expected JSON error envelope (status=%d), got %q: %v", rec.Code, rec.Body.String(), err)
	}
	if env.Error.Code == "" || env.Error.Message == "" || env.Error.Source == "" {
		t.Fatalf("incomplete gateway error envelope (status=%d): %+v", rec.Code, env.Error)
	}
	return env.Error
}

func TestGatewayAndUpstreamErrorFeedbackUniquenessAndHygiene(t *testing.T) {
	seen := map[string]string{}
	record := func(name string, rec *httptest.ResponseRecorder, wantStatus int, wantCode string, wantSubstrings ...string) apierr.Error {
		t.Helper()
		if rec.Code != wantStatus {
			t.Fatalf("%s: status=%d want=%d body=%s", name, rec.Code, wantStatus, rec.Body.String())
		}
		ae := decodeGatewayError(t, rec)
		if wantCode != "" && fmt.Sprint(ae.Code) != wantCode {
			t.Fatalf("%s: code=%v want=%q body=%s", name, ae.Code, wantCode, rec.Body.String())
		}
		if prev, dup := seen[ae.Message]; dup {
			t.Fatalf("%s: duplicate message %q (already emitted by %s)", name, ae.Message, prev)
		}
		seen[ae.Message] = name
		for _, sub := range wantSubstrings {
			if !strings.Contains(ae.Message, sub) {
				t.Fatalf("%s: message %q missing %q (full=%+v)", name, ae.Message, sub, ae)
			}
		}
		// Never leak upstream emails or OAuth tokens.
		body := rec.Body.String()
		for _, forbidden := range []string{"secret-owner@example.com", "ya29.leaked_access_token", "fictional-auth-secret"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("%s: leaked sensitive value %q in body %s", name, forbidden, body)
			}
		}
		return ae
	}

	// 1. Blocked ACL route & invalid inference JSON & unpriced model
	inWithUnpriced := input()
	inWithUnpriced.Models = []string{"stub-model", "unpriced-model-xyz"}
	g, run := billedGatewayWithInput(t, "sqlite", inWithUnpriced, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	record("blocked_acl_route",
		forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:writeTrajectoryAcls", `{}`),
		http.StatusForbidden, "unsupported_endpoint", "writeTrajectoryAcls")

	record("invalid_inference_json",
		forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", `{not json`),
		http.StatusBadRequest, "invalid_body", "JSON")

	record("unpriced_model",
		forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent",
			strings.ReplaceAll(inferenceBody, "stub-model", "unpriced-model-xyz")),
		http.StatusUnprocessableEntity, "model_unpriced", "unpriced-model-xyz")

	// 2. Pool selection failure differentiation: empty pool vs model not whitelisted
	emptyRepo, _ := fixture(t, "sqlite")
	emptyGW := NewGateway(emptyRepo)
	emptyRun := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer", ClientOnly: true}
	record("empty_pool",
		forwardRecorder(emptyGW, emptyRun, "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist", `{}`),
		http.StatusConflict, "no_available_credential", "no active")

	inRestricted := input()
	inRestricted.Models = []string{"other-model-only"}
	restrictedGW, restrictedRun := billedGatewayWithInput(t, "sqlite", inRestricted, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	record("model_not_in_pool",
		forwardRecorder(restrictedGW, restrictedRun, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody),
		http.StatusConflict, "no_available_credential", "stub-model", "whitelist")

	// 3. Upstream HTTP 400, 404, 429, 503 with sensitive email/token redaction and attempt_id/upstream_status propagation
	for _, tc := range []struct {
		name           string
		upstreamStatus int
		upstreamBody   string
		wantHTTP       int
		wantCode       string
		wantSubstr     []string
	}{
		{
			name:           "upstream_400",
			upstreamStatus: http.StatusBadRequest,
			upstreamBody:   `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"field generationConfig.temperature out of range for secret-owner@example.com"}}`,
			wantHTTP:       http.StatusBadRequest,
			wantCode:       "400",
			wantSubstr:     []string{"400", "INVALID_ARGUMENT", "generationConfig.temperature"},
		},
		{
			name:           "upstream_404",
			upstreamStatus: http.StatusNotFound,
			upstreamBody:   `{"error":{"code":404,"status":"NOT_FOUND","message":"model stub-model not found for token ya29.leaked_access_token"}}`,
			wantHTTP:       http.StatusNotFound,
			wantCode:       "404",
			wantSubstr:     []string{"404", "NOT_FOUND", "stub-model"},
		},
		{
			name:           "upstream_429",
			upstreamStatus: http.StatusTooManyRequests,
			upstreamBody:   `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota exceeded for secret-owner@example.com"}}`,
			wantHTTP:       http.StatusTooManyRequests,
			wantCode:       "429",
			wantSubstr:     []string{"429", "RESOURCE_EXHAUSTED", "quota exceeded"},
		},
		{
			name:           "upstream_503",
			upstreamStatus: http.StatusServiceUnavailable,
			upstreamBody:   `{"error":{"code":503,"status":"UNAVAILABLE","message":"backend overloaded"}}`,
			wantHTTP:       http.StatusServiceUnavailable,
			wantCode:       "503",
			wantSubstr:     []string{"503", "UNAVAILABLE", "backend overloaded"},
		},
	} {
		gw, p := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.upstreamStatus)
			fmt.Fprint(w, tc.upstreamBody)
		})
		ae := record(tc.name,
			forwardRecorder(gw, p, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody),
			tc.wantHTTP, tc.wantCode, tc.wantSubstr...)
		if ae.AttemptID == "" {
			t.Fatalf("%s: expected non-empty attempt_id in error envelope", tc.name)
		}
		if ae.UpstreamStatus != tc.upstreamStatus {
			t.Fatalf("%s: upstream_status=%d want=%d", tc.name, ae.UpstreamStatus, tc.upstreamStatus)
		}
	}

	// 4. Upstream HTTP 401 vs 403 auth rejection (distinct messages, zero raw auth body leak)
	for _, tc := range []struct {
		name   string
		status int
		substr string
	}{
		{"upstream_401_auth", http.StatusUnauthorized, "401"},
		{"upstream_403_auth", http.StatusForbidden, "403"},
	} {
		gw, p := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprint(w, `{"error":{"message":"fictional-auth-secret for secret-owner@example.com"}}`)
		})
		ae := record(tc.name,
			forwardRecorder(gw, p, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody),
			http.StatusBadGateway, "upstream_auth_error", tc.substr)
		if ae.AttemptID == "" || ae.UpstreamStatus != tc.status {
			t.Fatalf("%s: expected attempt_id and upstream_status=%d, got %+v", tc.name, tc.status, ae)
		}
	}

	// 5. Insufficient wallet balance
	gwLowBal, pLowBal := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	if _, _, err := (&wallet.Service{Store: gwLowBal.Pool.Repo.Store}).Adjust(context.Background(), wallet.Adjustment{
		ActorID:  "root",
		UserID:   "user",
		Delta:    -1_000_000_000_000,
		Currency: "CNY",
		Reason:   "drain for test",
		Key:      "drain-test-key",
	}); err != nil {
		t.Fatal(err)
	}
	record("insufficient_balance",
		forwardRecorder(gwLowBal, pLowBal, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", inferenceBody),
		http.StatusPaymentRequired, "insufficient_balance", "balance")
}

package apierr_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/apierr"
)

func TestSanitizeRedactsSecretsWithoutManglingDiagnostics(t *testing.T) {
	msg := `Bearer API key (prefix abcd1234) rejected for GET /api/me with Bearer secret_token_1234567890 and ya29.a0AfH6SM_secret and http://user:pass@proxy.example:8080`
	got := apierr.Sanitize(msg, "raw-api-key-secret")
	if !strings.Contains(got, "Bearer API key (prefix abcd1234)") {
		t.Fatalf("safe English Bearer phrase was mangled: %q", got)
	}
	if strings.Contains(got, "secret_token_1234567890") || strings.Contains(got, "ya29.a0AfH6SM_secret") || strings.Contains(got, "user:pass@") {
		t.Fatalf("secret leaked after Sanitize: %q", got)
	}
	if !strings.Contains(got, "http://[redacted]@proxy.example:8080") {
		t.Fatalf("proxy host diagnostic lost: %q", got)
	}

	upstream := apierr.SanitizeUpstream("Quota exceeded for account private-user@example.com with Bearer ya29.token1234567890")
	if strings.Contains(upstream, "private-user@example.com") || strings.Contains(upstream, "ya29.token") {
		t.Fatalf("upstream email or token leaked: %q", upstream)
	}
	if !strings.Contains(upstream, "Quota exceeded for account [redacted]") {
		t.Fatalf("expected sanitized upstream message, got %q", upstream)
	}
}

func TestClassifyTransport(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"timeout", context.DeadlineExceeded, "timeout"},
		{"cancelled", context.Canceled, "cancelled"},
		{"dns", &net.DNSError{Err: "no such host", Name: "example.invalid"}, "dns_error"},
		{"tls", errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), "tls_error"},
		{"network", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, "network_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, detail := apierr.ClassifyTransport(tc.err)
			if kind != tc.want || detail == "" {
				t.Fatalf("got (%q, %q), want kind=%q", kind, detail, tc.want)
			}
		})
	}
}

func TestWriteEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/gateway/forward", nil)
	apierr.Write(rec, req, http.StatusBadGateway, apierr.Error{
		Code:           "upstream_auth_error",
		Message:        "upstream rejected credential authentication with HTTP 401",
		Source:         "upstream.gateway.auth_401",
		AttemptID:      "attempt-123",
		UpstreamStatus: 401,
	})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d", rec.Code)
	}
	var env apierr.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != "upstream_auth_error" || env.Error.Route != "POST /api/gateway/forward" || env.Error.AttemptID != "attempt-123" || env.Error.UpstreamStatus != 401 || env.Error.Source != "upstream.gateway.auth_401" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
}

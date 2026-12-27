package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/apierr"
)

func decodeAPIError(t *testing.T, rec *httptest.ResponseRecorder) apierr.Error {
	t.Helper()
	var env apierr.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("expected structured JSON error envelope (status=%d), got %q: %v", rec.Code, rec.Body.String(), err)
	}
	if env.Error.Code == "" || env.Error.Message == "" || env.Error.Source == "" {
		t.Fatalf("incomplete error envelope (status=%d): %+v", rec.Code, env.Error)
	}
	return env.Error
}

func TestAuthAndAPIErrorFeedbackUniquenessAndDetail(t *testing.T) {
	f := setup(t, "sqlite")
	root := browserHeaders(t, f, "root")
	user := browserHeaders(t, f, "alice")

	// Create and revoke an API key for alice to exercise revoked-key feedback.
	created := request(t, f.api, "POST", "/api/me/api-keys", map[string]string{"label": "diag-key"}, user)
	expect(t, created, 201)
	createdFields := fields(t, created)
	revokedKey := createdFields["api_key"].(string)
	revokedID := createdFields["key"].(map[string]any)["id"].(string)
	revokedPrefix := createdFields["key"].(map[string]any)["prefix"].(string)
	expect(t, request(t, f.api, "DELETE", "/api/me/api-keys/"+revokedID, nil, user), 200)

	// Create a second active API key for alice, then disable alice later.
	created2 := request(t, f.api, "POST", "/api/me/api-keys", map[string]string{"label": "active-key"}, user)
	expect(t, created2, 201)
	activeKey := fields(t, created2)["api_key"].(string)

	seenMessages := map[string]string{}
	recordUnique := func(name string, rec *httptest.ResponseRecorder, wantStatus int, wantCode string, wantSubstrings ...string) apierr.Error {
		t.Helper()
		if rec.Code != wantStatus {
			t.Fatalf("%s: status=%d want=%d body=%s", name, rec.Code, wantStatus, rec.Body.String())
		}
		ae := decodeAPIError(t, rec)
		if wantCode != "" && ae.Code != wantCode {
			t.Fatalf("%s: code=%q want=%q body=%s", name, ae.Code, wantCode, rec.Body.String())
		}
		if prev, dup := seenMessages[ae.Message]; dup {
			t.Fatalf("%s: duplicate error message %q (already emitted by %s)", name, ae.Message, prev)
		}
		seenMessages[ae.Message] = name
		for _, sub := range wantSubstrings {
			if !strings.Contains(ae.Message, sub) {
				t.Fatalf("%s: message %q missing expected substring %q", name, ae.Message, sub)
			}
		}
		// Never leak plaintext API keys.
		for _, secret := range []string{revokedKey, activeKey} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("%s: plaintext API key leaked in body %s", name, rec.Body.String())
			}
		}
		return ae
	}

	// 1. Missing auth credentials
	recordUnique("missing_auth",
		request(t, f.api, "GET", "/api/me", nil, nil),
		401, "invalid_session", "Authorization", "ss_access")

	// 2. Non-Bearer Authorization scheme
	recordUnique("non_bearer_scheme",
		request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Basic dXNlcjpwYXNz"}),
		401, "invalid_session", "Bearer")

	// 3. Empty Bearer token
	recordUnique("empty_bearer",
		request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer   "}),
		401, "invalid_session", "empty")

	// 4. Malformed API key format
	recordUnique("malformed_key",
		request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer not-a-valid-key"}),
		401, "invalid_session", "format")

	// 5. Unknown API key (valid 43-char base64url token, not in DB)
	unknownKey := strings.Repeat("A", 43)
	recordUnique("unknown_key",
		request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + unknownKey}),
		401, "invalid_session", "not found")

	// 6. Revoked API key (includes safe prefix, no plaintext key)
	recordUnique("revoked_key",
		request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + revokedKey}),
		401, "invalid_session", "revoked", revokedPrefix)

	// 7. client_only API key calling admin endpoint
	recordUnique("client_only_admin",
		request(t, f.api, "GET", "/api/credentials", nil, map[string]string{"Authorization": "Bearer " + activeKey}),
		403, "forbidden", "client_only")

	// 8. Non-root cookie user calling admin endpoint
	recordUnique("non_root_admin",
		request(t, f.api, "GET", "/api/credentials", nil, user),
		403, "forbidden", "root role")

	// 8b. Unregistered API route
	recordUnique("unregistered_route",
		request(t, f.api, "GET", "/api/does-not-exist", nil, user),
		404, "not_found", "/api/does-not-exist")

	// 9. Bad Content-Type on JSON mutation
	reqBadCT := httptest.NewRequest("POST", "/api/me/api-keys", bytes.NewBufferString(`{"label":"x"}`))
	for k, v := range user {
		reqBadCT.Header.Set(k, v)
	}
	reqBadCT.Header.Set("Content-Type", "text/plain")
	recBadCT := httptest.NewRecorder()
	f.api.ServeHTTP(recBadCT, reqBadCT)
	recordUnique("bad_content_type", recBadCT, 415, "json_required", "Content-Type", "application/json")

	// 10. Unknown JSON field
	recordUnique("unknown_json_field",
		request(t, f.api, "POST", "/api/me/api-keys", map[string]string{"label": "ok", "bogus_field": "1"}, user),
		400, "invalid_json", "bogus_field")

	// 11. Gateway forwarding when credential keyring is not configured
	recordUnique("gateway_unconfigured",
		request(t, f.api, "POST", "/api/gateway/forward", nil, map[string]string{"Authorization": "Bearer " + activeKey}),
		503, "credential_key_not_configured", "SUBSHARE_CREDENTIAL_KEY_FILE")

	// 12. Disabled user account using previously valid API key
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.user.ID, map[string]any{"role": "user", "disabled": true}, root), 200)
	recordUnique("disabled_user_key",
		request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + activeKey}),
		401, "invalid_session", "disabled")
}

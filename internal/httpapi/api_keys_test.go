package httpapi_test

import (
	"strings"
	"testing"
)

func TestAPIKeyManagement(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			f := setup(t, d)
			root := browserHeaders(t, f, "root")
			user := browserHeaders(t, f, "alice")
			own := "/api/me/api-keys"
			target := "/api/users/" + f.user.ID + "/api-keys"
			expect(t, request(t, f.api, "POST", own, map[string]string{"label": "CLI"}, map[string]string{"Origin": origin}), 401)
			created := request(t, f.api, "POST", own, map[string]string{"label": "CLI"}, user)
			expect(t, created, 201)
			m := fields(t, created)
			key := m["api_key"].(string)
			id := m["key"].(map[string]any)["id"].(string)
			list := request(t, f.api, "GET", target, nil, root)
			expect(t, list, 200)
			if strings.Contains(list.Body.String(), key) || !strings.Contains(list.Body.String(), "client_only") {
				t.Fatal("unsafe metadata")
			}
			rootKey := login(t, f, "root")
			bearer := map[string]string{"Authorization": "Bearer " + rootKey}
			for _, p := range []string{own, target, "/api/users"} {
				expect(t, request(t, f.api, "POST", p, map[string]string{"label": "bad"}, bearer), 403)
			}
			expect(t, request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + key}), 200)
			expect(t, request(t, f.api, "DELETE", target+"/"+id, nil, root), 200)
			revoked := request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + key})
			expect(t, revoked, 401)
			invalid := request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer invalid"})
			expect(t, invalid, 401)
			if strings.Contains(revoked.Body.String(), key) {
				t.Fatal("plaintext API key leaked in error response")
			}
			if !strings.Contains(revoked.Body.String(), "revoked") || !strings.Contains(invalid.Body.String(), "invalid token format") {
				t.Fatalf("expected distinct actionable error messages: revoked=%s invalid=%s", revoked.Body.String(), invalid.Body.String())
			}
			if revoked.Body.String() == invalid.Body.String() {
				t.Fatalf("expected unique error messages for distinct auth failure paths: %s", revoked.Body.String())
			}
		})
	}
}

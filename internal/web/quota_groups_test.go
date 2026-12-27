package web

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

type groupReader struct{}

func (groupReader) Read(context.Context, string, bool) (upstream.NativeSnapshot, error) {
	return upstream.NativeSnapshot{ObservedAt: time.Now().UnixMilli(), Data: json.RawMessage(`{"groups":[{"name":"Gemini Models","buckets":[{"id":"five","window":"5h","remaining_fraction":1}]}]}`)}, nil
}
func TestQuotaGroupUIRoutes(t *testing.T) {
	a, _, root, _, admin, user := setup(t)
	c, e := a.Credentials.Save(context.Background(), root.ID, "", upstream.CredentialInput{Credential: upstream.Credential{Provider: "agy", Status: "active", AliasEmail: "alias@example.invalid", AliasName: "Alias", EgressMode: "direct", Models: []string{"google/gemini-4-neon"}, MaxConcurrency: 1}, Secret: upstream.Secret{AccessToken: "fictional"}})
	if e != nil {
		t.Fatal(e)
	}
	a.Sampler = &quota.Sampler{Store: a.Store, Reader: groupReader{}}
	body := map[string]any{"credential_id": c.ID, "native": "google/gemini-4-neon", "quota_group": "Gemini Models"}
	for _, route := range []struct{ method, path string }{{"GET", "/ui/api/quota-groups?id=" + c.ID}, {"POST", "/ui/api/quota-group"}, {"DELETE", "/ui/api/quota-group"}, {"POST", "/ui/api/quota-groups/sync"}, {"POST", "/ui/api/quota-groups/reprobe"}} {
		expectStatus(t, callJSON(t, a, user, route.method, route.path, body, true), 403)
		if route.method != "GET" {
			expectStatus(t, callJSON(t, a, admin, route.method, route.path, body, false), 403)
		}
	}
	expectStatus(t, callJSON(t, a, admin, "POST", "/ui/api/quota-group", body, true), 422)
	w := callJSON(t, a, admin, "POST", "/ui/api/quota-groups/reprobe", map[string]string{"credential_id": c.ID}, true)
	expectStatus(t, w, 200)
	var result struct {
		Summary quota.SyncResult `json:"summary"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil || result.Summary.Bound != 1 {
		t.Fatal(w.Body.String(), e)
	}
	expectStatus(t, callJSON(t, a, admin, "GET", "/ui/api/quota-groups?id="+c.ID, nil, false), 200)
	expectStatus(t, callJSON(t, a, admin, "POST", "/ui/api/quota-group", body, true), 200)
	body["unknown"] = true
	expectStatus(t, callJSON(t, a, admin, "POST", "/ui/api/quota-group", body, true), 400)
	delete(body, "unknown")
	expectStatus(t, callJSON(t, a, admin, "DELETE", "/ui/api/quota-group", map[string]string{"credential_id": c.ID, "native": "google/gemini-4-neon"}, true), 200)
	w = callJSON(t, a, admin, "POST", "/ui/api/quota-groups/sync", map[string]string{"credential_id": c.ID}, true)
	expectStatus(t, w, 200)
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil || result.Summary.Skipped != 1 {
		t.Fatal(w.Body.String(), e)
	}
	expectStatus(t, callJSON(t, a, admin, "GET", "/ui/api/quota-groups?id=bad%2Fid", nil, false), 400)
}

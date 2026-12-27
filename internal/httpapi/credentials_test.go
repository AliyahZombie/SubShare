package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"reflect"
	"strings"
	"testing"
)

func TestCredentialRBACRedaction(t *testing.T) {
	f := setup(t, "sqlite")
	f.api.Credentials = &upstream.Repository{Store: f.store, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32)}}}
	root := browserHeaders(t, f, "root")
	user := browserHeaders(t, f, "alice")
	body := map[string]any{"id": "client-supplied-id-ignored", "provider": "agy", "status": "active", "alias_email": "alias@example.invalid", "alias_name": "Alias", "egress_mode": "direct", "max_concurrency": 2, "secret": map[string]any{"access_token": "fictional-private-access", "refresh_token": "fictional-private-refresh"}}
	expect(t, request(t, f.api, "POST", "/api/credentials", body, user), 403)
	w := request(t, f.api, "POST", "/api/credentials", body, root)
	expect(t, w, 201)
	var created upstream.Credential
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.ID == "client-supplied-id-ignored" {
		t.Fatalf("POST /api/credentials must allocate a server ID, got %q", created.ID)
	}
	w = request(t, f.api, "GET", "/api/credentials", nil, root)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), "fictional-private") || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "key_id") {
		t.Fatal("secret leaked")
	}
	expect(t, request(t, f.api, "GET", "/api/credentials", nil, user), 403)
}

func TestAPICredentialAutoModels(t *testing.T) {
	f := setup(t, "sqlite")
	probes := 0
	prices := pricing.Repository{Store: f.store}
	if err := prices.SaveCustomPrice(context.Background(), f.root.ID, pricing.CustomPrice{
		ModelName: "gemini-4-neon-low", Context: 10000, Output: 100,
		Prices: pricing.Prices{"input": "1", "output": "3", "cache_read": "1", "reasoning": "1"},
	}); err != nil {
		t.Fatal(err)
	}
	f.api.Credentials = &upstream.Repository{Store: f.store, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32)}}, DiscoverModels: func(context.Context, upstream.Credential, upstream.Secret) ([]string, error) {
		probes++
		return []string{"gemini-4-neon-low"}, nil
	}}
	root := browserHeaders(t, f, "root")
	body := map[string]any{"provider": "agy", "status": "active", "alias_email": "alias@example.invalid", "alias_name": "Alias", "egress_mode": "direct", "max_concurrency": 2, "secret": map[string]any{"access_token": "fictional-access"}}
	for _, models := range []any{nil, []string{}, []string{"explicit"}} {
		if models == nil {
			delete(body, "models")
		} else {
			body["models"] = models
		}
		w := request(t, f.api, "POST", "/api/credentials", body, root)
		expect(t, w, 201)
		var c upstream.Credential
		if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		want := []string{"gemini-4-neon-low"}
		if explicit, ok := models.([]string); ok && len(explicit) > 0 {
			want = explicit
		}
		if !reflect.DeepEqual(c.Models, want) {
			t.Fatal(c.Models, want)
		}
	}
	if probes != 2 {
		t.Fatal("unexpected probes", probes)
	}
}

func TestDeleteCredentialHardeningAndFactoryEvict(t *testing.T) {
	f := setup(t, "sqlite")
	f.api = httpapi.New(f.store, httpapi.Options{
		Registration:  true,
		SecureCookies: true,
		Origin:        origin,
		Keys:          &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{2}, 32)}},
	})
	defer f.api.Gateway.Factory.Close()

	// Root browser headers include Cookie (ss_access/ss_refresh/ss_csrf), Origin, and X-CSRF-Token.
	root := browserHeaders(t, f, "root")
	if root["Cookie"] == "" || root["Origin"] != origin || root["X-CSRF-Token"] == "" {
		t.Fatalf("expected browser Cookie, Origin, and X-CSRF-Token headers, got %+v", root)
	}

	createBody := map[string]any{
		"provider":        "agy",
		"status":          "active",
		"alias_email":     "delete-test@example.invalid",
		"alias_name":      "Delete Test",
		"egress_mode":     "direct",
		"max_concurrency": 2,
		"models":          []string{"stub-model"},
		"secret":          map[string]any{"access_token": "fictional-delete-access"},
	}
	w := request(t, f.api, "POST", "/api/credentials", createBody, root)
	expect(t, w, 201)
	var created upstream.Credential
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// Prime the Gateway transport Factory pool for this credential.
	secret := upstream.Secret{AccessToken: "fictional-delete-access"}
	clBefore, err := f.api.Gateway.Factory.Client(created, secret)
	if err != nil {
		t.Fatal(err)
	}
	clCached, err := f.api.Gateway.Factory.Client(created, secret)
	if err != nil {
		t.Fatal(err)
	}
	if clCached != clBefore {
		t.Fatal("expected Factory.Client to reuse cached client before delete")
	}

	// Version conflict returns 409 and does not evict the pool entry.
	w = request(t, f.api, "DELETE", "/api/credentials/"+created.ID, map[string]any{"version": created.Version + 1}, root)
	expect(t, w, 409)
	clAfterConflict, err := f.api.Gateway.Factory.Client(created, secret)
	if err != nil {
		t.Fatal(err)
	}
	if clAfterConflict != clBefore {
		t.Fatal("Factory.Evict must not trigger on version conflict")
	}

	// Valid DELETE returns 200 {"revoked": true} and triggers Factory.Evict via AfterDelete.
	w = request(t, f.api, "DELETE", "/api/credentials/"+created.ID, map[string]any{"version": created.Version}, root)
	expect(t, w, 200)
	var resp struct {
		Revoked bool `json:"revoked"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || !resp.Revoked {
		t.Fatalf("expected {\"revoked\": true}, got %s (err=%v)", w.Body.String(), err)
	}
	clAfterDelete, err := f.api.Gateway.Factory.Client(created, secret)
	if err != nil {
		t.Fatal(err)
	}
	if clAfterDelete == clBefore {
		t.Fatal("expected Factory.Evict to clear cached client on credential deletion")
	}

	// Double-delete returns 409 with both stale version and current revoked version.
	expect(t, request(t, f.api, "DELETE", "/api/credentials/"+created.ID, map[string]any{"version": created.Version}, root), 409)
	expect(t, request(t, f.api, "DELETE", "/api/credentials/"+created.ID, map[string]any{"version": created.Version + 1}, root), 409)
}

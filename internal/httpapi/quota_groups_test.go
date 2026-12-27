package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

type quotaReader func(context.Context, string, bool) (upstream.NativeSnapshot, error)

func (f quotaReader) Read(ctx context.Context, id string, refresh bool) (upstream.NativeSnapshot, error) {
	return f(ctx, id, refresh)
}
func TestQuotaGroupManagementAPI(t *testing.T) {
	f := setup(t, "sqlite")
	root := browserHeaders(t, f, "root")
	user := browserHeaders(t, f, "alice")
	f.api.Credentials = &upstream.Repository{Store: f.store, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32)}}}
	in := upstream.CredentialInput{Credential: upstream.Credential{Provider: "agy", Status: "active", AliasEmail: "alias@example.invalid", AliasName: "Alias", EgressMode: "direct", Models: []string{"google/gemini-4-neon"}, MaxConcurrency: 1}, Secret: upstream.Secret{AccessToken: "fictional"}}
	c, e := f.api.Credentials.Save(context.Background(), f.root.ID, "", in)
	if e != nil {
		t.Fatal(e)
	}
	keys := f.api.Credentials.Keys
	f.api.Credentials.Keys = nil
	c.AliasName = "updated"
	expect(t, request(t, f.api, "PUT", "/api/credentials/"+c.ID, c, root), 200)
	f.api.Credentials.Keys = keys
	if got, err := f.api.Credentials.Get(context.Background(), c.ID); err != nil || got.Version != c.Version || got.AliasName != c.AliasName {
		t.Fatal(got, err)
	}
	base := "/api/credentials/" + c.ID + "/quota/groups"
	f.api.Sampler = &quota.Sampler{Store: f.store, Reader: quotaReader(func(context.Context, string, bool) (upstream.NativeSnapshot, error) {
		return upstream.NativeSnapshot{ObservedAt: time.Now().UnixMilli(), Data: json.RawMessage(`{"groups":[{"name":"Gemini Models","buckets":[{"id":"five","window":"5h","remaining_fraction":1}]}]}`)}, nil
	})}
	for _, route := range []struct{ method, path string }{{"GET", "/api/quota/groups"}, {"GET", base}, {"GET", base + "/unbound"}, {"POST", base}, {"PUT", base + "/google%2Fgemini-4-neon"}, {"DELETE", base + "/google%2Fgemini-4-neon"}, {"POST", base + "/sync"}, {"POST", "/api/credentials/" + c.ID + "/quota/reprobe"}} {
		expect(t, request(t, f.api, route.method, route.path, map[string]any{}, user), 403)
	}
	expect(t, request(t, f.api, "POST", base, map[string]string{"native": "google/gemini-4-neon", "quota_group": "Unknown"}, root), 422)
	probe := request(t, f.api, "POST", "/api/credentials/"+c.ID+"/quota/reprobe", map[string]any{}, root)
	expect(t, probe, 200)
	if !containsAll(probe.Body.String(), `"bound":1`, `"sampling_status":"success"`) {
		t.Fatal(probe.Body.String())
	}
	if _, err := f.store.DB.Exec("CREATE TRIGGER reject_writes BEFORE UPDATE ON installation_lock BEGIN SELECT RAISE(ABORT,'read must not write'); END"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/credentials/" + c.ID + "/quota/history", "/api/credentials/" + c.ID + "/quota/estimates", base, base + "/unbound", "/api/quota/groups?credential_id=" + c.ID} {
		w := request(t, f.api, "GET", path, nil, root)
		expect(t, w, 200)
		if path == base && !containsAll(w.Body.String(), `"estimate_buckets":[]`, `"buckets":[]`) {
			t.Fatalf("quota groups view missing estimate_buckets / summary buckets: %s", w.Body.String())
		}
	}
	if _, err := f.store.DB.Exec("DROP TRIGGER reject_writes"); err != nil {
		t.Fatal(err)
	}
	// The derived view can fail without undoing the binding commit.
	f.api.Estimator.Store = testutil.Open(t, "sqlite")
	for _, bad := range []map[string]any{{"native": "bad\nmodel", "quota_group": "Gemini Models"}, {"native": "ok", "quota_group": "Gemini\tModels"}, {"native": "ok", "quota_group": "Gemini Models", "unknown": true}} {
		expect(t, request(t, f.api, "POST", base, bad, root), 400)
	}
	expect(t, request(t, f.api, "PUT", base+"/google%2Fgemini-4-neon", map[string]string{"quota_group": "Gemini Models"}, root), 201)
	expect(t, request(t, f.api, "DELETE", base+"/google%2Fgemini-4-neon", map[string]any{}, root), 200)
	b, e := (quota.Bindings{Store: f.store}).ResolveBinding(context.Background(), c.ID, "google/gemini-4-neon")
	if !errors.Is(e, quota.ErrUnproven) || b.Source != "manual" || b.Active {
		t.Fatal(b, e)
	}
	f.api.Estimator.Store = f.store
	sync := request(t, f.api, "POST", base+"/sync", map[string]any{}, root)
	expect(t, sync, 200)
	if !containsAll(sync.Body.String(), `"skipped":1`, `manual_protected`) {
		t.Fatal(sync.Body.String())
	}
	expect(t, request(t, f.api, "POST", base+"/sync", map[string]bool{"force": true}, root), 200)
	b, e = (quota.Bindings{Store: f.store}).ResolveBinding(context.Background(), c.ID, "google/gemini-4-neon")
	if e != nil || !b.Active || b.Source != "manual" {
		t.Fatal(b, e)
	}
}

func TestCredentialQuotaProbeDoesNotBlockSave(t *testing.T) {
	f := setup(t, "sqlite")
	a := httpapi.New(f.store, httpapi.Options{Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32)}}})
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	persisted := make(chan struct{})
	a.Sampler = &quota.Sampler{Store: f.store, AfterSample: func(context.Context, string) error { close(persisted); return nil }, Reader: quotaReader(func(ctx context.Context, _ string, _ bool) (upstream.NativeSnapshot, error) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		defer close(finished)
		return upstream.NativeSnapshot{}, errors.New("secret-upstream-diagnostic")
	})}
	root := browserHeaders(t, f, "root")
	a.Options.Origin = origin
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := request(t, a, "POST", "/api/credentials", map[string]any{"provider": "agy", "status": "active", "alias_email": "alias@example.invalid", "alias_name": "Alias", "egress_mode": "direct", "max_concurrency": 1, "models": []string{"gemini-4-neon"}, "secret": map[string]string{"access_token": "fictional"}}, root)
		if w.Code != 201 {
			t.Errorf("save failed %d %s", w.Code, w.Body.String())
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("save blocked on quota probe")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("background sample did not start")
	}
	close(release)
	<-finished
	select {
	case <-persisted:
	case <-time.After(time.Second):
		t.Fatal("observation not persisted")
	}
	var n int
	if e := f.store.QueryRow(context.Background(), "SELECT count(*) FROM quota_observations WHERE status='failed' AND error_code='native_quota_unavailable'").Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
}

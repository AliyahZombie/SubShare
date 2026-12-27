package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

const pass = "Batch 6 fixture secure password!"
const origin = "https://subshare.test"

type client struct {
	cookies []*http.Cookie
	csrf    string
}

func remember(c *client, w *httptest.ResponseRecorder) {
	for _, v := range w.Result().Cookies() {
		found := false
		for i, x := range c.cookies {
			if x.Name == v.Name {
				c.cookies[i] = v
				found = true
			}
		}
		if !found {
			c.cookies = append(c.cookies, v)
		}
		if v.Name == "ss_csrf" {
			c.csrf = v.Value
		}
	}
}
func call(t *testing.T, h http.Handler, c *client, method, path string, form url.Values, withOrigin bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if withOrigin {
		r.Header.Set("Origin", origin)
	}
	for _, v := range c.cookies {
		r.AddCookie(v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	remember(c, w)
	return w
}
func callJSON(t *testing.T, h http.Handler, c *client, method, path string, body any, withCSRF bool) *httptest.ResponseRecorder {
	t.Helper()
	b, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	if withCSRF {
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", c.csrf)
	}
	for _, v := range c.cookies {
		r.AddCookie(v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	remember(c, w)
	return w
}
func expectStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d: %s", w.Code, want, w.Body.String())
	}
}
func setup(t *testing.T) (*httpapi.API, *UI, auth.User, auth.User, *client, *client) {
	t.Helper()
	s := testutil.Open(t, "sqlite")
	ctx := context.Background()
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "USD"); e != nil {
		t.Fatal(e)
	}
	a := httpapi.New(s, httpapi.Options{Registration: true, SecureCookies: true, Origin: origin})
	a.Credentials = &upstream.Repository{Store: s, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{8}, 32), "v2": bytes.Repeat([]byte{9}, 32)}}}
	h := New(a)
	a.Web = h
	t.Cleanup(h.Close)
	root, e := a.Auth.Bootstrap(ctx, "root", pass)
	if e != nil {
		t.Fatal(e)
	}
	guest := &client{}
	expectStatus(t, callJSON(t, a, guest, "POST", "/api/auth/register", map[string]string{"username": "alice", "password": pass}, true), 201)
	var user auth.User
	if e := s.QueryRow(ctx, "SELECT id,username,role FROM users WHERE username='alice'").Scan(&user.ID, &user.Username, &user.Role); e != nil {
		t.Fatal(e)
	}
	login := func(username string) *client {
		c := &client{}
		w := callJSON(t, a, c, "POST", "/api/auth/login", map[string]string{"username": username, "password": pass, "mode": "cookie"}, true)
		expectStatus(t, w, 200)
		if c.csrf == "" {
			t.Fatal("missing CSRF cookie")
		}
		for _, cookie := range c.cookies {
			if !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || (cookie.Name != "ss_csrf" && !cookie.HttpOnly) {
				t.Fatal("insecure cookie", cookie.Name)
			}
		}
		return c
	}
	return a, h, root, user, login("root"), login("alice")
}

func TestReactOnlyRoutes(t *testing.T) {
	a, _, _, _, _, _ := setup(t)
	w := call(t, a, &client{}, "GET", "/", nil, false)
	expectStatus(t, w, 302)
	if w.Header().Get("Location") != "/ui/" {
		t.Fatal(w.Header())
	}
	for _, path := range []string{"/ui", "/ui/", "/ui/?debug=1", "/ui/index.html"} {
		// No Accept header and the retired debug flag must both serve React.
		w = call(t, a, &client{}, "GET", path, nil, false)
		expectStatus(t, w, 200)
		if !strings.Contains(w.Body.String(), `<div id="root">`) || strings.Contains(w.Body.String(), "debug console") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path, w.Body.String(), w.Header())
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatal("missing SPA CSP")
		}
	}
	for _, path := range []string{"/ui/login", "/ui/register", "/ui/logout", "/ui/charge", "/ui/cancel", "/ui/group", "/ui/credential", "/ui/sample", "/ui/oauth/start", "/ui/oauth/code", "/ui/oauth/cancel"} {
		expectStatus(t, call(t, a, &client{}, "POST", path, nil, true), 404)
	}
	for _, path := range []string{"/ui/oauth?id=old", "/ui/quota", "/ui/estimates", "/ui/assets/missing.js", "/ui/no-such-file", "/uifake"} {
		expectStatus(t, call(t, a, &client{}, "GET", path, nil, false), 404)
	}
	entries, e := spaFS.ReadDir("dist/assets")
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range entries {
		w = call(t, a, &client{}, "GET", "/ui/assets/"+entry.Name(), nil, false)
		expectStatus(t, w, 200)
		if !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Fatal(entry.Name(), w.Header())
		}
	}
}

func TestConsoleBusinessFlows(t *testing.T) {
	a, _, root, user, rc, uc := setup(t)
	ctx := context.Background()
	expectStatus(t, callJSON(t, a, &client{}, "GET", "/ui/api/state", nil, false), 200)
	for _, tc := range []struct {
		c     *client
		admin bool
	}{{rc, true}, {uc, false}} {
		w := callJSON(t, a, tc.c, "GET", "/ui/api/state", nil, false)
		expectStatus(t, w, 200)
		if strings.Contains(w.Body.String(), `"groups"`) != tc.admin || strings.Contains(w.Body.String(), `"audit"`) != tc.admin {
			t.Fatal("admin collection visibility", w.Body.String())
		}
	}
	group := map[string]string{"id": "fixture-group", "name": "Fixture", "multiplier": "1.25"}
	expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/group", group, false), 403)
	wrong := *rc
	wrong.csrf = "wrong"
	expectStatus(t, callJSON(t, a, &wrong, "POST", "/ui/api/group", group, true), 403)
	expectStatus(t, callJSON(t, a, uc, "POST", "/ui/api/group", group, true), 403)
	expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/group", group, true), 200)
	group["multiplier"] = "1.5"
	expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/group", group, true), 200)
	var version int
	if e := a.Store.QueryRow(ctx, "SELECT version FROM billing_groups WHERE id='fixture-group'").Scan(&version); e != nil || version != 2 {
		t.Fatal("group not versioned", version, e)
	}
	adjustment := map[string]string{"delta": "-2.5", "currency": "USD", "reason": "fixture adjustment", "idempotency_key": "react-credit-1"}
	endpoint := "/api/users/" + user.ID + "/adjustments"
	expectStatus(t, callJSON(t, a, rc, "POST", endpoint, adjustment, true), 201)
	expectStatus(t, callJSON(t, a, rc, "POST", endpoint, adjustment, true), 200)
	expectStatus(t, callJSON(t, a, uc, "POST", endpoint, adjustment, true), 403)
	balance, e := (&wallet.Service{Store: a.Store}).Get(ctx, root.ID, user.ID)
	if e != nil || balance.Posted != -2500000000 {
		t.Fatal(balance, e)
	}
	state := callJSON(t, a, rc, "GET", "/ui/api/state", nil, false)
	var resp struct {
		Users []struct {
			ID, Currency string
			Posted       string `json:"posted_nanos"`
		} `json:"users"`
	}
	if err := json.Unmarshal(state.Body.Bytes(), &resp); err != nil || len(resp.Users) != 2 || resp.Users[0].ID != user.ID || resp.Users[0].Posted != "-2500000000" || resp.Users[0].Currency != "USD" {
		t.Fatal(resp, err)
	}
	expectStatus(t, callJSON(t, a, uc, "GET", "/ui/api/quota?id=none", nil, false), 403)
	expectStatus(t, callJSON(t, a, uc, "GET", "/ui/api/estimates?id=none", nil, false), 403)
	w := callJSON(t, a, rc, "GET", "/ui/api/estimates?id=none", nil, false)
	expectStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"n":0`) || !strings.Contains(w.Body.String(), `"mean":null`) {
		t.Fatal(w.Body.String())
	}
	w = callJSON(t, a, rc, "GET", "/ui/api/quota?id=none", nil, false)
	expectStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"observations":[]`) {
		t.Fatal(w.Body.String())
	}
	expectStatus(t, callJSON(t, a, uc, "POST", "/ui/api/oauth/start", map[string]string{}, true), 403)
	expectStatus(t, callJSON(t, a, uc, "POST", "/api/auth/logout", nil, false), 403)
	expectStatus(t, callJSON(t, a, uc, "POST", "/api/auth/logout", nil, true), 200)
	w = callJSON(t, a, uc, "GET", "/ui/api/state", nil, false)
	if !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatal("logout retained session", w.Body.String())
	}
}

func TestCredentialModelWhitelist(t *testing.T) {
	a, _, root, _, rc, uc := setup(t)
	ctx := context.Background()
	c, e := a.Credentials.Save(ctx, root.ID, "", upstream.CredentialInput{Credential: upstream.Credential{Provider: "agy", Status: "active", AliasEmail: "<script>@example.invalid", AliasName: "<script>alert(1)</script>", EgressMode: "http", MaxConcurrency: 2, Priority: 7, BackoffUntil: 42, Models: []string{"fixture-model"}}, Secret: upstream.Secret{AccessToken: "fixture-secret-never-rendered", RefreshToken: "fixture-refresh", NativeProfile: json.RawMessage(`{"fixture":"profile"}`), ProxyURL: "http://user:secret@127.0.0.1:1234"}})
	if e != nil {
		t.Fatal(e)
	}
	body := map[string]any{"id": c.ID, "alias_name": "edited", "alias_email": "alias@example.invalid", "group_id": "default", "status": "active", "egress_mode": "http", "proxy_url": ""}
	expectStatus(t, callJSON(t, a, uc, "POST", "/ui/api/credential", body, true), 403)
	expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/credential", body, false), 403)
	keys := a.Credentials.Keys
	a.Credentials.Keys = nil
	for range 2 {
		expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/credential", body, true), 200)
	}
	a.Credentials.Keys = keys
	if got, err := a.Credentials.Get(ctx, c.ID); err != nil || got.Version != c.Version || got.AliasName != "edited" {
		t.Fatal(got, err)
	}
	var calls int
	a.Sampler = &quota.Sampler{Store: a.Store, AfterSample: func(context.Context, string) error { calls++; return nil }}
	for range 2 {
		expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/sample", map[string]string{"id": c.ID, "key": "manual-sample"}, true), 200)
	}
	if calls != 1 {
		t.Fatal("manual sample refreshes", calls)
	}
	// Omitting models preserves them; explicit [] clears them.
	for _, models := range [][]string{nil, {"gemini-3-pro-high", "google/model@v1:test"}, {}, {"fixture-model"}} {
		if models != nil {
			body["models"] = models
		}
		a.Credentials.Keys.Active = "v2"
		expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/credential", body, true), 200)
		got, e := a.Credentials.Get(ctx, c.ID)
		if e != nil {
			t.Fatal(e)
		}
		want := models
		if models == nil {
			want = c.Models
		}
		if !reflect.DeepEqual(got.Models, want) || got.MaxConcurrency != 2 || got.Priority != 7 || got.BackoffUntil != 42 || got.Subject != c.Subject {
			t.Fatal("metadata not preserved", got)
		}
		secret, e := a.Credentials.Secret(ctx, got)
		if e != nil || secret.AccessToken != "fixture-secret-never-rendered" || secret.RefreshToken != "fixture-refresh" || string(secret.NativeProfile) != `{"fixture":"profile"}` || secret.ProxyURL != "http://user:secret@127.0.0.1:1234" {
			t.Fatal("secret changed", e)
		}
		w := callJSON(t, a, rc, "GET", "/ui/api/state", nil, false)
		var state struct {
			Credentials []apiCredRow `json:"credentials"`
		}
		if e := json.Unmarshal(w.Body.Bytes(), &state); e != nil || len(state.Credentials) != 1 || !reflect.DeepEqual(state.Credentials[0].Models, want) {
			t.Fatal("state models", w.Body.String(), e)
		}
		if strings.Contains(w.Body.String(), "fixture-secret-never-rendered") || strings.Contains(w.Body.String(), "refresh_token") || strings.Contains(w.Body.String(), "<script>") {
			t.Fatal("unsafe state", w.Body.String())
		}
	}
	before, _ := a.Credentials.Get(ctx, c.ID)
	tooMany := make([]string, 101)
	for i := range tooMany {
		tooMany[i] = "model"
	}
	for _, models := range []any{[]string{""}, []string{"bad model"}, []string{"*"}, []string{strings.Repeat("x", 257)}, tooMany, "model", []int{1}} {
		body["models"] = models
		expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/credential", body, true), 400)
		got, _ := a.Credentials.Get(ctx, c.ID)
		if got.Version != before.Version || !reflect.DeepEqual(got.Models, before.Models) {
			t.Fatal("invalid edit changed credential", got)
		}
	}
	a.Credentials.Keys.Keys = map[string][]byte{"v2": bytes.Repeat([]byte{9}, 32)}
	if _, e = a.Credentials.Secret(ctx, before); e != nil {
		t.Fatal("key rotation failed", e)
	}
}

func TestAPIKeysConsole(t *testing.T) {
	a, _, _, user, rc, uc := setup(t)
	expectStatus(t, call(t, a, rc, "POST", "/ui/login.zip", nil, true), 404)
	own := "/api/me/api-keys"
	target := "/api/users/" + user.ID + "/api-keys"
	expectStatus(t, callJSON(t, a, uc, "POST", own, map[string]string{"label": "CLI"}, false), 403)
	w := callJSON(t, a, uc, "POST", own, map[string]string{"label": "CLI"}, true)
	expectStatus(t, w, 201)
	var created struct {
		APIKey string      `json:"api_key"`
		Key    auth.APIKey `json:"key"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &created); e != nil || !auth.ValidToken(created.APIKey) {
		t.Fatal("key response", e)
	}
	w = callJSON(t, a, rc, "GET", target, nil, false)
	expectStatus(t, w, 200)
	if strings.Contains(w.Body.String(), created.APIKey) {
		t.Fatal("plaintext in list")
	}
	expectStatus(t, callJSON(t, a, rc, "DELETE", target+"/"+created.Key.ID, nil, true), 200)
}

func TestAdminCreateUserSPA(t *testing.T) {
	a, _, root, _, rc, uc := setup(t)
	a.Options.Registration = false
	body := map[string]any{"username": " New.UI ", "password": pass}
	expectStatus(t, callJSON(t, a, &client{}, "POST", "/api/auth/register", body, true), 403)
	expectStatus(t, callJSON(t, a, &client{}, "POST", "/ui/api/users", body, true), 401)
	expectStatus(t, callJSON(t, a, uc, "POST", "/ui/api/users", body, true), 403)
	expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/users", body, false), 403)
	bad := &client{cookies: rc.cookies, csrf: "bad"}
	expectStatus(t, callJSON(t, a, bad, "POST", "/ui/api/users", body, true), 403)
	// A valid CSRF token with a foreign Origin is still rejected.
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/ui/api/users", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.test")
	req.Header.Set("X-CSRF-Token", rc.csrf)
	for _, c := range rc.cookies {
		req.AddCookie(c)
	}
	rejected := httptest.NewRecorder()
	a.ServeHTTP(rejected, req)
	expectStatus(t, rejected, 403)
	w := callJSON(t, a, rc, "POST", "/ui/api/users", body, true)
	expectStatus(t, w, 201)
	var user auth.User
	if err := json.Unmarshal(w.Body.Bytes(), &user); err != nil || user.Username != "new.ui" || user.Role != "user" || user.Disabled || strings.Contains(w.Body.String(), "hash") {
		t.Fatal("unsafe created user", w.Body.String(), err)
	}
	expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/users", body, true), 409)
	for _, input := range []map[string]any{
		{"username": "invalid", "password": "short"},
		{"username": "bad name", "password": pass},
		{"username": "invalid", "password": pass, "role": "root"},
		{"username": "invalid", "password": pass, "balance": "10"},
		{"username": "invalid"},
	} {
		expectStatus(t, callJSON(t, a, rc, "POST", "/ui/api/users", input, true), 400)
	}
	state := callJSON(t, a, rc, "GET", "/ui/api/state", nil, false)
	expectStatus(t, state, 200)
	if !strings.Contains(state.Body.String(), user.ID) {
		t.Fatal("created user missing from global state")
	}
	var audits int
	if err := a.Store.QueryRow(context.Background(), "SELECT count(*) FROM audit_events WHERE actor_id=? AND action='user_created' AND target_id=?", root.ID, user.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatal("audit", audits, err)
	}
}

func TestEmbeddedConsoleFormattingAndCompactModels(t *testing.T) {
	a, _, root, _, rc, _ := setup(t)
	ctx := context.Background()

	// Verify embedded SPA JS bundle omits raw nanosUnit display and includes compact <details> model expansion.
	entries, err := spaFS.ReadDir("dist/assets")
	if err != nil {
		t.Fatal(err)
	}
	var jsBundle string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".js") {
			raw, readErr := spaFS.ReadFile("dist/assets/" + entry.Name())
			if readErr != nil {
				t.Fatal(readErr)
			}
			jsBundle += string(raw)
		}
	}
	if jsBundle == "" {
		t.Fatal("embedded JS bundle missing")
	}
	if strings.Contains(jsBundle, "nanosUnit") {
		t.Fatal("embedded bundle still references raw nanosUnit display")
	}
	for _, marker := range []string{
		"modelsExpandPrefix",
		"modelsExpandMiddle",
		"modelsExpandSuffix",
		"max-h-48",
		"overflow-y-auto",
		`"details"`,
		`"summary"`,
	} {
		if !strings.Contains(jsBundle, marker) {
			t.Fatalf("embedded bundle missing compact model list marker %q", marker)
		}
	}

	// Verify credentials with many models round-trip cleanly through /ui/api/state without truncation or mutation.
	manyModels := make([]string, 20)
	for i := range manyModels {
		manyModels[i] = "gemini-model-" + strings.Repeat("x", i%3+1) + "-" + string(rune('a'+i))
	}
	c, err := a.Credentials.Save(ctx, root.ID, "", upstream.CredentialInput{
		Credential: upstream.Credential{
			Provider:       "agy",
			Status:         "active",
			AliasEmail:     "many@example.invalid",
			AliasName:      "many-models",
			EgressMode:     "direct",
			MaxConcurrency: 1,
			Models:         manyModels,
		},
		Secret: upstream.Secret{AccessToken: "secret-token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := callJSON(t, a, rc, "GET", "/ui/api/state", nil, false)
	expectStatus(t, w, 200)
	var state struct {
		Credentials []apiCredRow `json:"credentials"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Credentials) != 1 || state.Credentials[0].ID != c.ID || !reflect.DeepEqual(state.Credentials[0].Models, manyModels) {
		t.Fatalf("unexpected credentials state: %+v", state.Credentials)
	}
}

func TestQuotaAndEstimatesPaginationAndSlimPayload(t *testing.T) {
	a, _, root, _, rc, _ := setup(t)
	ctx := context.Background()
	c, err := a.Credentials.Save(ctx, root.ID, "", upstream.CredentialInput{
		Credential: upstream.Credential{
			Provider:       "agy",
			Status:         "active",
			AliasEmail:     "page@example.invalid",
			AliasName:      "paged-cred",
			EgressMode:     "direct",
			MaxConcurrency: 1,
			Models:         []string{"gemini-4-neon"},
		},
		Secret: upstream.Secret{AccessToken: "secret-token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if _, err := a.Store.DB.Exec(a.Store.SQL(`INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,?,1,?,?,?,'success','','v1','{"Objects":3,"Arrays":2,"Strings":5,"Numbers":1}','[]')`),
			"obs-"+string(rune('0'+i)), c.ID, "slot-"+string(rune('0'+i)), int64(1000*i), int64(1000*i)); err != nil {
			t.Fatal(err)
		}
	}
	w1 := callJSON(t, a, rc, "GET", "/ui/api/quota?id="+c.ID+"&limit=2", nil, false)
	expectStatus(t, w1, 200)
	var q1 struct {
		Observations []quota.Observation `json:"observations"`
		NextBefore   int64               `json:"next_before"`
		HasMore      bool                `json:"has_more"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &q1); err != nil || len(q1.Observations) != 2 || !q1.HasMore || q1.NextBefore == 0 {
		t.Fatalf("page 1 quota unexpected: %+v err=%v", q1, err)
	}
	w2 := callJSON(t, a, rc, "GET", "/ui/api/quota?id="+c.ID+"&limit=2&before="+string(rune('0'+q1.NextBefore)), nil, false)
	expectStatus(t, w2, 200)
	var q2 struct {
		Observations []quota.Observation `json:"observations"`
		HasMore      bool                `json:"has_more"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &q2); err != nil || len(q2.Observations) != 2 || !q2.HasMore {
		t.Fatalf("page 2 quota unexpected: %+v err=%v", q2, err)
	}
	expectStatus(t, callJSON(t, a, rc, "GET", "/ui/api/quota?id="+c.ID+"&limit=999", nil, false), 400)

	// Insert estimator samples (2 valid + 2 excluded) with heavy sources payload and verify UI strips sources.
	validSample := `{"credential_id":"` + c.ID + `","quota_group":"Gemini Models","limit_id":"weekly","window_id":"w1","From":"a1","To":"b1","observed_at_ms":1000,"delta_u":"1/10","usd_base":"10","window_value_usd":"100","unit_value_usd":"100","exclusion_reason":"","model_mix":"gemini-4-neon@1","price_version":"abc","sources":[{"attempt_id":"att-1","frozen_snapshot":{"huge":"secret-bloated-payload"}}]}`
	validSample2 := `{"credential_id":"` + c.ID + `","quota_group":"Gemini Models","limit_id":"weekly","window_id":"w1","From":"a2","To":"b2","observed_at_ms":2000,"delta_u":"1/10","usd_base":"20","window_value_usd":"200","unit_value_usd":"200","exclusion_reason":"","model_mix":"gemini-4-neon@1","price_version":"abc","sources":[{"attempt_id":"att-2"},{"attempt_id":"att-3"}]}`
	idleSample := `{"credential_id":"` + c.ID + `","quota_group":"Gemini Models","limit_id":"weekly","window_id":"w1","From":"a3","To":"b3","observed_at_ms":3000,"delta_u":"0","usd_base":"0","window_value_usd":null,"unit_value_usd":null,"exclusion_reason":"nonpositive_delta_or_replenishment","model_mix":"","price_version":"","sources":null}`
	for idx, raw := range []string{validSample, validSample2, idleSample} {
		if _, err := a.Store.DB.Exec(a.Store.SQL(`INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES(?,?,'Gemini Models','weekly','w1',?,?)`),
			"pk-"+string(rune('1'+idx)), c.ID, int64(1000*(idx+1)), raw); err != nil {
			t.Fatal(err)
		}
	}
	we := callJSON(t, a, rc, "GET", "/ui/api/estimates?id="+c.ID+"&limit=1&valid_only=1", nil, false)
	expectStatus(t, we, 200)
	if strings.Contains(we.Body.String(), "secret-bloated-payload") || strings.Contains(we.Body.String(), `"sources"`) {
		t.Fatalf("UI estimates response leaked raw sources payload: %s", we.Body.String())
	}
	var est struct {
		Samples         []map[string]any `json:"samples"`
		HasMore         bool             `json:"has_more"`
		N               int              `json:"n"`
		Total           int              `json:"total"`
		Mean            *string          `json:"mean"`
		PooledValueUSD  *string          `json:"pooled_value_usd"`
		Buckets         []struct {
			Group          string `json:"quota_group"`
			Limit          string `json:"limit_id"`
			WindowKind     string `json:"window_kind"`
			N              int    `json:"n"`
			ExcludedCount  int    `json:"excluded_count"`
			PooledValueUSD string `json:"pooled_value_usd"`
		} `json:"buckets"`
		ExclusionCounts map[string]int   `json:"exclusion_counts"`
		ValidPoints     []map[string]any `json:"valid_points"`
	}
	if err := json.Unmarshal(we.Body.Bytes(), &est); err != nil {
		t.Fatal(err)
	}
	if est.N != 2 || est.Total != 3 || len(est.Samples) != 1 || !est.HasMore || len(est.ValidPoints) != 2 || est.ExclusionCounts["nonpositive_delta_or_replenishment"] != 1 {
		t.Fatalf("unexpected UI estimates report: %+v", est)
	}
	if len(est.Buckets) != 1 || est.Buckets[0].WindowKind != "weekly" || est.Buckets[0].PooledValueUSD != "150" || est.PooledValueUSD == nil || *est.PooledValueUSD != "150" {
		t.Fatalf("unexpected UI estimates buckets: %+v", est)
	}

	// Add a 5h sample and verify unfiltered vs filtered by group/limit_id/window_kind.
	fiveH := `{"credential_id":"` + c.ID + `","quota_group":"Gemini Models","limit_id":"gemini-5h","window_kind":"5h","window_id":"h1","From":"a4","To":"b4","from_at_ms":3500,"observed_at_ms":4000,"delta_u":"1/2","usd_base":"12","window_value_usd":"24","unit_value_usd":"24","exclusion_reason":"","model_mix":"gemini-4-neon@1","price_version":"abc","sources":[]}`
	if _, err := a.Store.DB.Exec(a.Store.SQL(`INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES('pk-5h',?,'Gemini Models','gemini-5h','h1',4000,?)`), c.ID, fiveH); err != nil {
		t.Fatal(err)
	}
	wMix := callJSON(t, a, rc, "GET", "/ui/api/estimates?id="+c.ID, nil, false)
	expectStatus(t, wMix, 200)
	var mixEst struct {
		N              int     `json:"n"`
		Mean           *string `json:"mean"`
		PooledValueUSD *string `json:"pooled_value_usd"`
		Buckets        []struct {
			WindowKind     string `json:"window_kind"`
			PooledValueUSD string `json:"pooled_value_usd"`
		} `json:"buckets"`
	}
	if err := json.Unmarshal(wMix.Body.Bytes(), &mixEst); err != nil {
		t.Fatal(err)
	}
	if mixEst.N != 3 || mixEst.Mean != nil || mixEst.PooledValueUSD != nil || len(mixEst.Buckets) != 2 || mixEst.Buckets[0].WindowKind != "weekly" || mixEst.Buckets[0].PooledValueUSD != "150" || mixEst.Buckets[1].WindowKind != "5h" || mixEst.Buckets[1].PooledValueUSD != "24" {
		t.Fatalf("unexpected multi-bucket UI estimates: %+v", mixEst)
	}

	w5h := callJSON(t, a, rc, "GET", "/ui/api/estimates?id="+c.ID+"&group=Gemini+Models&limit_id=gemini-5h&window_kind=5h", nil, false)
	expectStatus(t, w5h, 200)
	var h5Est struct {
		N              int     `json:"n"`
		PooledValueUSD *string `json:"pooled_value_usd"`
		Buckets        []struct {
			WindowKind     string `json:"window_kind"`
			PooledValueUSD string `json:"pooled_value_usd"`
		} `json:"buckets"`
	}
	if err := json.Unmarshal(w5h.Body.Bytes(), &h5Est); err != nil {
		t.Fatal(err)
	}
	if h5Est.N != 1 || h5Est.PooledValueUSD == nil || *h5Est.PooledValueUSD != "24" || len(h5Est.Buckets) != 1 || h5Est.Buckets[0].WindowKind != "5h" {
		t.Fatalf("unexpected filtered 5h UI estimates: %+v", h5Est)
	}

	// Verify /ui/api/quota-groups returns per-bucket estimates.
	wqg := callJSON(t, a, rc, "GET", "/ui/api/quota-groups?id="+c.ID, nil, false)
	expectStatus(t, wqg, 200)
	var qgResp struct {
		EstimateBuckets []struct {
			WindowKind     string `json:"window_kind"`
			PooledValueUSD string `json:"pooled_value_usd"`
		} `json:"estimate_buckets"`
	}
	if err := json.Unmarshal(wqg.Body.Bytes(), &qgResp); err != nil {
		t.Fatal(err)
	}
	if len(qgResp.EstimateBuckets) != 2 || qgResp.EstimateBuckets[0].WindowKind != "weekly" || qgResp.EstimateBuckets[1].WindowKind != "5h" {
		t.Fatalf("unexpected /ui/api/quota-groups estimate_buckets: %+v", qgResp)
	}
}

func TestWebNewDoesNotShareGatewayFactoryForOAuth(t *testing.T) {
	s := testutil.Open(t, "sqlite")
	ctx := context.Background()
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "USD"); e != nil {
		t.Fatal(e)
	}
	keys := &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{8}, 32)}}
	a := httpapi.New(s, httpapi.Options{Keys: keys, Origin: origin})
	if a.Gateway == nil || a.Gateway.Factory == nil {
		t.Fatal("expected initialized Gateway.Factory")
	}
	defer a.Gateway.Factory.Close()
	h := New(a)
	defer h.Close()
	if h.oauth == nil || h.oauth.Importer == nil {
		t.Fatal("expected initialized WebLoginManager")
	}
	if h.oauth.Importer.Factory != nil {
		t.Fatal("WebLoginManager Importer must not share Gateway.Factory")
	}
}

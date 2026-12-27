package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

const password = "Test-only long password 83!"
const origin = "http://127.0.0.1:8080"

type fixture struct {
	api        *httpapi.API
	store      *store.Store
	root, user auth.User
}

func setup(t *testing.T, dialect string) fixture {
	t.Helper()
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	a := httpapi.New(s, httpapi.Options{Registration: true, SecureCookies: true, Origin: origin})
	root, e := a.Auth.Bootstrap(ctx, "root", password)
	if e != nil {
		t.Fatal(e)
	}
	user, e := a.Auth.Register(ctx, "alice", password)
	if e != nil {
		t.Fatal(e)
	}
	return fixture{a, s, root, user}
}
func request(t *testing.T, a http.Handler, method, path string, body any, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var b []byte
	if body != nil {
		var e error
		b, e = json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}
func expect(t *testing.T, r *httptest.ResponseRecorder, code int) {
	t.Helper()
	if r.Code != code {
		t.Fatalf("expected %d got %d: %s", code, r.Code, r.Body.String())
	}
}
func fields(t *testing.T, r *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if e := json.Unmarshal(r.Body.Bytes(), &m); e != nil {
		t.Fatal(e)
	}
	return m
}
func login(t *testing.T, f fixture, name string) string {
	t.Helper()
	user := f.user
	if name == "root" {
		user = f.root
	}
	_, secret, e := f.api.Auth.CreateAPIKey(context.Background(), user.ID, user.ID, "test")
	if e != nil {
		t.Fatal(e)
	}
	return secret
}
func httpAuth(t *testing.T, dialect string) {
	f := setup(t, dialect)
	expect(t, request(t, f.api, "POST", "/api/auth/bootstrap", map[string]any{}, nil), 404)
	for _, extra := range []string{"role", "balance", "balance_nanos"} {
		expect(t, request(t, f.api, "POST", "/api/auth/register", map[string]any{"username": "mallory", "password": password, extra: "root"}, nil), 400)
	}
	r := request(t, f.api, "POST", "/api/auth/register", map[string]any{"username": "bob", "password": password}, nil)
	expect(t, r, 201)
	if fields(t, r)["role"] != "user" || strings.Contains(r.Body.String(), "hash") {
		t.Fatal("registration leaked privilege/hash")
	}
	off := httpapi.New(f.store, httpapi.Options{Origin: origin})
	expect(t, request(t, off, "POST", "/api/auth/register", map[string]any{"username": "other", "password": password}, nil), 403)
	access := login(t, f, "alice")
	bearer := map[string]string{"Authorization": "Bearer " + access}
	expect(t, request(t, f.api, "GET", "/api/me", nil, bearer), 200)
	expect(t, request(t, f.api, "GET", "/api/me", nil, nil, &http.Cookie{Name: "ss_access", Value: access}), 401)
	expect(t, request(t, f.api, "GET", "/api/me", nil, bearer, &http.Cookie{Name: "ss_csrf", Value: "x"}), 400)
	expect(t, request(t, f.api, "POST", "/api/auth/logout", nil, bearer), 403)
	expect(t, request(t, f.api, "GET", "/api/me", nil, bearer), 200)
	body := map[string]any{"username": "alice", "password": password, "mode": "cookie"}
	expect(t, request(t, f.api, "POST", "/api/auth/login", body, nil), 403)
	r = request(t, f.api, "POST", "/api/auth/login", body, map[string]string{"Origin": origin})
	expect(t, r, 200)
	m := fields(t, r)
	if m["access_token"] != nil || m["refresh_token"] != nil {
		t.Fatal("cookie mode leaked bearer")
	}
	cookies := r.Result().Cookies()
	var csrf, cookieAccess string
	for _, c := range cookies {
		if !c.Secure || c.SameSite != http.SameSiteStrictMode {
			t.Fatal("unsafe cookie flags")
		}
		if c.Name == "ss_access" {
			if !c.HttpOnly {
				t.Fatal("access not httponly")
			}
			cookieAccess = c.Value
		}
		if c.Name == "ss_csrf" {
			csrf = c.Value
		}
	}
	expect(t, request(t, f.api, "GET", "/api/me", nil, nil, cookies...), 200)
	expect(t, request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + cookieAccess}), 401)
	expect(t, request(t, f.api, "POST", "/api/auth/logout", nil, map[string]string{"Origin": origin}, cookies...), 403)
	expect(t, request(t, f.api, "POST", "/api/auth/logout", nil, map[string]string{"Origin": "https://evil.invalid", "X-CSRF-Token": csrf}, cookies...), 403)
	expect(t, request(t, f.api, "POST", "/api/auth/logout", nil, map[string]string{"Origin": origin, "X-CSRF-Token": csrf}, cookies...), 200)
	expect(t, request(t, f.api, "GET", "/api/me", nil, nil, cookies...), 401)
}
func TestBootstrapRegisterLoginSessionRBAC(t *testing.T)         { httpAuth(t, "sqlite") }
func TestPostgresBootstrapRegisterLoginSessionRBAC(t *testing.T) { httpAuth(t, "postgres") }
func TestSessionRefreshTransportAndReplay(t *testing.T) {
	f := setup(t, "sqlite")
	body := map[string]any{"username": "alice", "password": password, "mode": "cookie"}
	r := request(t, f.api, "POST", "/api/auth/login", body, map[string]string{"Origin": origin})
	expect(t, r, 200)
	old := r.Result().Cookies()
	csrf := fields(t, r)["csrf_token"].(string)
	refreshBody := map[string]any{"mode": "cookie"}
	expect(t, request(t, f.api, "POST", "/api/auth/refresh", refreshBody, map[string]string{"Origin": origin}, old...), 403)
	h := map[string]string{"Origin": origin, "X-CSRF-Token": csrf}
	r = request(t, f.api, "POST", "/api/auth/refresh", refreshBody, h, old...)
	expect(t, r, 200)
	next := r.Result().Cookies()
	expect(t, request(t, f.api, "GET", "/api/me", nil, nil, old...), 401)
	expect(t, request(t, f.api, "GET", "/api/me", nil, nil, next...), 200)
	expect(t, request(t, f.api, "POST", "/api/auth/refresh", refreshBody, h, old...), 401)
	expect(t, request(t, f.api, "GET", "/api/me", nil, nil, next...), 401)
	expect(t, request(t, f.api, "POST", "/api/auth/login", map[string]any{"username": "root", "password": password, "mode": "bearer"}, nil), 400)
	expect(t, request(t, f.api, "POST", "/api/auth/client-bootstrap", map[string]any{"token": "old"}, nil), 404)
	expect(t, request(t, f.api, "POST", "/api/auth/refresh", map[string]any{"mode": "bearer", "refresh_token": "old"}, nil), 401)
	token := login(t, f, "root")
	if _, e := f.store.DB.Exec("UPDATE users SET disabled=1 WHERE id='" + f.root.ID + "'"); e != nil {
		t.Fatal(e)
	}
	expect(t, request(t, f.api, "GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + token}), 401)
}

func browserHeaders(t *testing.T, f fixture, name string) map[string]string {
	t.Helper()
	r := request(t, f.api, "POST", "/api/auth/login", map[string]string{"username": name, "password": password, "mode": "cookie"}, map[string]string{"Origin": origin})
	expect(t, r, 200)
	h := map[string]string{"Origin": origin, "X-CSRF-Token": fields(t, r)["csrf_token"].(string)}
	cookies := []string{}
	for _, c := range r.Result().Cookies() {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	h["Cookie"] = strings.Join(cookies, "; ")
	return h
}

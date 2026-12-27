package upstream_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func checkGatewayAPI(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	k := &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{5}, 32)}}
	api := httpapi.New(s, httpapi.Options{Keys: k})
	password := "Fictional integration password!"
	if _, e := api.Auth.Bootstrap(ctx, "root", password); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"alice", "bob"} {
		if _, e := api.Auth.Register(ctx, name, password); e != nil {
			t.Fatal(e)
		}
	}
	var originHits atomic.Int64
	cancelStarted := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/v1internal:streamGenerateContent" {
			cancelStarted <- struct{}{}
			<-r.Context().Done()
			cancelled <- struct{}{}
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer fictional-account-") {
			t.Error("missing account credential")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"email":"fictional-private@example.invalid","sub":"private-sub","eligible":true}`)
	}))
	defer stub.Close()
	p1 := upstream.NewProxyForTest(t, false, "one:pass")
	p2 := upstream.NewProxyForTest(t, true, "two:pass")
	g := upstream.NewLoopbackGatewayForTest(api.Credentials, stub, p2)
	defer g.Factory.Close()
	api.Gateway = g
	srv := httptest.NewServer(api)
	defer srv.Close()
	client := srv.Client()
	call := func(token, method, path string, body any, target string) (int, map[string]any) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		r, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(token, "cookie:") {
			parts := strings.SplitN(strings.TrimPrefix(token, "cookie:"), ":", 2)
			r.AddCookie(&http.Cookie{Name: "ss_access", Value: parts[0]})
			r.AddCookie(&http.Cookie{Name: "ss_csrf", Value: parts[1]})
			r.Header.Set("Origin", srv.URL)
			r.Header.Set("X-CSRF-Token", parts[1])
		} else if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if target != "" {
			r.Header.Set("X-Subshare-Target", target)
		}
		res, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var m map[string]any
		if e = json.NewDecoder(res.Body).Decode(&m); e != nil {
			t.Fatal("bad API response", res.StatusCode)
		}
		b, _ := json.Marshal(m)
		for _, v := range []string{"fictional-private@example.invalid", "private-sub", "fictional-account-", "pass@"} {
			if strings.Contains(string(b), v) {
				t.Fatal("API leaked private material")
			}
		}
		return res.StatusCode, m
	}
	login := func(name string) (string, string) {
		var u auth.User
		var e error
		if e = s.QueryRow(ctx, "SELECT id,username FROM users WHERE username=?", name).Scan(&u.ID, &u.Username); e != nil {
			t.Fatal(e)
		}
		return testutil.APIKey(t, s, u.ID), u.ID
	}
	_, rootID := login("root")
	_, tokens, e := api.Auth.Login(ctx, "root", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	api.Options.Origin = srv.URL
	root := "cookie:" + tokens.Access + ":" + tokens.CSRF
	_ = rootID
	alice, aid := login("alice")
	bob, bid := login("bob")
	for _, id := range []string{aid, bid} {
		code, _ := call(root, "POST", "/api/users/"+id+"/adjustments", map[string]string{"delta": "1", "currency": "CNY", "reason": "stub integration", "idempotency_key": "fund-" + id}, "")
		if code != 201 {
			t.Fatal("fund", code)
		}
	}
	for i, p := range []*httptest.Server{p1, p2} {
		proxy, _ := url.Parse(p.URL)
		user := "one"
		mode := "http"
		if i == 1 {
			user = "two"
			mode = "https"
		}
		proxy.User = url.UserPassword(user, "pass")
		code, _ := call(root, "POST", "/api/credentials", map[string]any{"provider": "agy", "status": "active", "alias_email": user + "@example.invalid", "alias_name": user, "egress_mode": mode, "max_concurrency": 1, "models": []string{"stub-model"}, "secret": map[string]any{"access_token": "fictional-account-" + user, "refresh_token": "fictional-refresh-" + user, "proxy_url": proxy.String()}}, "")
		if code != 201 {
			t.Fatal("import", code)
		}
	}
	for _, v := range []struct{ token, user string }{{alice, aid}, {bob, bid}} {
		code, m := call(v.token, "GET", "/api/gateway/forward", nil, "https://www.googleapis.com/oauth2/v2/userinfo")
		if code != 200 || m["id"] != v.user || m["email"] != nil {
			t.Fatal("local identity", code)
		}
		code, _ = call(v.token, "POST", "/api/gateway/forward", map[string]any{}, "https://cloudcode-pa.googleapis.com/v1internal:fetchUserInfo")
		if code != 200 {
			t.Fatal("managed identity", code)
		}
	}
	before := originHits.Load()
	if code, _ := call(alice, "POST", "/api/gateway/forward", map[string]any{}, "https://cloudcode-pa.googleapis.com/v1internal:deleteAccount"); code != 403 || originHits.Load() != before {
		t.Fatal("danger reached origin")
	}
	// Unbilled auxiliary routes (userinfo, fetchUserInfo) do not create leased DB attempt rows (M4).
	if code, m := call(alice, "GET", "/api/attempts", nil, ""); code != 200 || len(m["attempts"].([]any)) != 0 {
		t.Fatal("attempt owner scope", code, m)
	}
	reqCtx, cancelReq := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		r, _ := http.NewRequestWithContext(reqCtx, "POST", srv.URL+"/api/gateway/forward", strings.NewReader(`{"model":"stub-model","request":{"contents":[]}}`))
		r.Header.Set("Authorization", "Bearer "+alice)
		r.Header.Set("X-Subshare-Target", "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
		res, e := client.Do(r)
		if e == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}()
	select {
	case <-cancelStarted:
	case <-time.After(7 * time.Second):
		t.Fatal("stream not dispatched")
	}
	cancelReq()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect not cancelled")
	}
	<-finished
	principal, e := api.Auth.Authenticate(ctx, alice, "bearer")
	if e != nil {
		t.Fatal(e)
	}
	if e = api.Auth.RevokeAPIKey(ctx, aid, aid, principal.APIKeyID); e != nil {
		t.Fatal(e)
	}
	if code, _ := call(alice, "GET", "/api/attempts", nil, ""); code != 401 {
		t.Fatal("revoked key still accepted", code)
	}
	alice = testutil.APIKey(t, s, aid)
	if code, _ := call(alice, "GET", "/api/attempts", nil, ""); code != 200 {
		t.Fatal(code)
	}
	if code, _ := call(root, "GET", "/api/credentials", nil, ""); code != 200 {
		t.Fatal(code)
	}
	if code, _ := call(bob, "GET", "/api/credentials", nil, ""); code != 403 {
		t.Fatal("credential RBAC")
	}
	var n int
	if e := s.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE action LIKE 'credential_saved%'").Scan(&n); e != nil || n != 2 {
		t.Fatal("audit", n, e)
	}
}
func TestGatewayAPIStubEndToEnd(t *testing.T)         { checkGatewayAPI(t, "sqlite") }
func TestPostgresGatewayAPIStubEndToEnd(t *testing.T) { checkGatewayAPI(t, "postgres") }

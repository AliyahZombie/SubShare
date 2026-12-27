// Package httpapi exposes the batch-1 authentication and wallet API.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/estimator"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

type Options struct {
	Registration, SecureCookies bool
	Keys                        *upstream.Keyring
	Origin                      string
}
type API struct {
	NativeBroker NativeBroker
	Gateway      *upstream.Gateway
	Credentials  *upstream.Repository
	routes       []string
	draining     atomic.Bool
	Store        *store.Store
	Auth         *auth.Service
	Options      Options
	Sampler      *quota.Sampler
	Estimator    *estimator.Repository
	Web          http.Handler
	mux          *http.ServeMux
}

type NativeBroker interface {
	Ensure(context.Context, string) error
	Read(context.Context, string, bool) (upstream.NativeSnapshot, error)
}

func New(s *store.Store, o Options) *API {
	a := &API{Store: s, Auth: auth.New(s), Options: o, mux: http.NewServeMux()}
	a.handle("POST /api/auth/register", a.register)
	a.handle("POST /api/users", a.protected(a.createUser))
	a.handle("POST /api/auth/login", a.login)
	a.handle("POST /api/auth/refresh", a.refresh)
	a.handle("POST /api/auth/logout", a.protected(a.logout))
	a.handle("GET /api/me", a.protected(a.me))
	if o.Keys != nil {
		a.Credentials = &upstream.Repository{Store: s, Keys: o.Keys, DiscoverModels: upstream.DiscoverAvailableModels}
		a.Gateway = upstream.NewGateway(a.Credentials)
		a.Gateway.Billing.AfterSettlement = a.refreshEstimates
		a.Gateway.EnsureNative = func(ctx context.Context, id string) error {
			if a.NativeBroker != nil {
				return a.NativeBroker.Ensure(ctx, id)
			}
			return nil
		}
		a.Credentials.AfterSave = func(id string) {
			if a.Sampler != nil {
				a.Sampler.Trigger(id)
			}
		}
		a.Credentials.AfterDelete = a.Gateway.Factory.Evict
	}
	a.apiKeyRoutes()
	a.credentialRoutes()
	a.gatewayRoutes()
	a.billingRoutes()
	a.walletRoutes()
	a.quotaRoutes()
	a.Estimator = &estimator.Repository{Store: s}
	a.healthRoutes()
	a.handle("/", func(w http.ResponseWriter, r *http.Request) {
		failMsg(w, r, 404, "not_found", "httpapi.router", fmt.Sprintf("API route %s %s is not registered", r.Method, r.URL.Path))
	})
	return a
}
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if a.draining.Load() && r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
		failMsg(w, r, 503, "draining", "httpapi.serve", fmt.Sprintf("server is shutting down and draining requests; rejected %s %s", r.Method, r.URL.Path))
		return
	}
	if a.Web != nil && (r.URL.Path == "/" || r.URL.Path == "/ui" || strings.HasPrefix(r.URL.Path, "/ui/")) {
		a.Web.ServeHTTP(w, r)
		return
	}
	a.mux.ServeHTTP(w, r)
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func failMsg(w http.ResponseWriter, r *http.Request, status int, code, source, message string) {
	apierr.Write(w, r, status, apierr.Error{
		Code:    code,
		Message: message,
		Source:  source,
	})
}
func failure(w http.ResponseWriter, r *http.Request, source string, e error) {
	switch {
	case errors.Is(e, upstream.ErrModelLimit):
		failMsg(w, r, 400, upstream.ErrModelLimit.Error(), source, apierr.DetailFromSentinel(e, upstream.ErrModelLimit))
	case errors.Is(e, auth.ErrInput):
		failMsg(w, r, 400, "invalid_input", source, apierr.DetailFromSentinel(e, auth.ErrInput))
	case errors.Is(e, auth.ErrCredentials):
		failMsg(w, r, 401, "invalid_credentials", source, apierr.DetailFromSentinel(e, auth.ErrCredentials))
	case errors.Is(e, auth.ErrSession):
		failMsg(w, r, 401, "invalid_session", source, apierr.DetailFromSentinel(e, auth.ErrSession))
	case errors.Is(e, auth.ErrForbidden):
		failMsg(w, r, 403, "forbidden", source, apierr.DetailFromSentinel(e, auth.ErrForbidden))
	case errors.Is(e, auth.ErrNotFound):
		failMsg(w, r, 404, "not_found", source, apierr.DetailFromSentinel(e, auth.ErrNotFound))
	case errors.Is(e, auth.ErrLastRoot):
		failMsg(w, r, 409, "last_root", source, apierr.DetailFromSentinel(e, auth.ErrLastRoot))
	case errors.Is(e, wallet.ErrIdempotency):
		failMsg(w, r, 409, "idempotency_conflict", source, apierr.DetailFromSentinel(e, wallet.ErrIdempotency))
	case errors.Is(e, money.ErrOverflow):
		failMsg(w, r, 422, "money_overflow", source, apierr.DetailFromSentinel(e, money.ErrOverflow))
	case errors.Is(e, auth.ErrConflict):
		failMsg(w, r, 409, "conflict", source, apierr.DetailFromSentinel(e, auth.ErrConflict))
	case errors.Is(e, auth.ErrRateLimited):
		w.Header().Set("Retry-After", "300")
		failMsg(w, r, 429, "rate_limited", source, apierr.DetailFromSentinel(e, auth.ErrRateLimited))
	default:
		failMsg(w, r, 500, "internal_error", source, fmt.Sprintf("internal error in %s: %v", source, e))
	}
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]
	if ct != "application/json" {
		failMsg(w, r, 415, "json_required", "httpapi.decode", fmt.Sprintf("%s %s requires Content-Type \"application/json\" (got %q)", r.Method, r.URL.Path, ct))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		failMsg(w, r, 400, "invalid_json", "httpapi.decode", fmt.Sprintf("%s %s request body JSON decode failed: %v", r.Method, r.URL.Path, e))
		return false
	}
	if e := d.Decode(new(any)); e != io.EOF {
		failMsg(w, r, 400, "invalid_json", "httpapi.decode", fmt.Sprintf("%s %s request body contains unexpected trailing tokens after JSON object", r.Method, r.URL.Path))
		return false
	}
	return true
}
func managedCookies(r *http.Request) bool {
	for _, name := range []string{"ss_access", "ss_refresh", "ss_csrf"} {
		if _, e := r.Cookie(name); e == nil {
			return true
		}
	}
	return false
}
func cookieValue(r *http.Request, name string) string {
	c, e := r.Cookie(name)
	if e != nil {
		return ""
	}
	return c.Value
}
func (a *API) transport(w http.ResponseWriter, r *http.Request, mode string) bool {
	if mode == "bearer" {
		if managedCookies(r) {
			failMsg(w, r, 400, "mixed_auth_transport", "httpapi.transport", fmt.Sprintf("Bearer request to %s %s must not include managed ss_* cookies", r.Method, r.URL.Path))
			return false
		}
		if r.Header.Get("Origin") != "" {
			failMsg(w, r, 400, "mixed_auth_transport", "httpapi.transport", fmt.Sprintf("Bearer request to %s %s must not include browser Origin header %q", r.Method, r.URL.Path, r.Header.Get("Origin")))
			return false
		}
		return true
	}
	if mode != "cookie" {
		failMsg(w, r, 400, "invalid_auth_mode", "httpapi.transport", fmt.Sprintf("authentication mode %q on %s %s is invalid (expected \"cookie\" or \"bearer\")", mode, r.Method, r.URL.Path))
		return false
	}
	if r.Header.Get("Authorization") != "" {
		failMsg(w, r, 400, "mixed_auth_transport", "httpapi.transport", fmt.Sprintf("cookie-authenticated request to %s %s must not also send an Authorization header", r.Method, r.URL.Path))
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != a.Options.Origin {
		failMsg(w, r, 403, "origin_rejected", "httpapi.transport", fmt.Sprintf("mutation %s %s rejected Origin %q (expected configured origin %q)", r.Method, r.URL.Path, r.Header.Get("Origin"), a.Options.Origin))
		return false
	}
	return true
}

type handler func(http.ResponseWriter, *http.Request, auth.Principal)

func (a *API) protected(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mode := "cookie"
		access := cookieValue(r, "ss_access")
		if header := r.Header.Get("Authorization"); header != "" {
			mode = "bearer"
			if !strings.HasPrefix(header, "Bearer ") {
				failMsg(w, r, 401, "invalid_session", "httpapi.protected", fmt.Sprintf("Authorization header on %s %s must use the \"Bearer <api-key>\" scheme", r.Method, r.URL.Path))
				return
			}
			access = strings.TrimPrefix(header, "Bearer ")
		}
		if !a.transport(w, r, mode) {
			return
		}
		if mode == "cookie" && access == "" && !managedCookies(r) {
			failMsg(w, r, 401, "invalid_session", "httpapi.protected", fmt.Sprintf("authentication required for %s %s: provide Authorization: Bearer <api-key> header or ss_access session cookie", r.Method, r.URL.Path))
			return
		}
		p, e := a.Auth.Authenticate(r.Context(), access, mode)
		if e != nil {
			failure(w, r, "httpapi.protected.authenticate", e)
			return
		}
		if mode == "cookie" && r.Method != "GET" && r.Method != "HEAD" {
			csrf := r.Header.Get("X-CSRF-Token")
			if csrf == "" {
				failMsg(w, r, 403, "csrf_rejected", "httpapi.protected", fmt.Sprintf("cookie mutation %s %s is missing X-CSRF-Token header", r.Method, r.URL.Path))
				return
			}
			if csrf != cookieValue(r, "ss_csrf") || !auth.CSRFMatches(csrf, p.CSRFHash) {
				failMsg(w, r, 403, "csrf_rejected", "httpapi.protected", fmt.Sprintf("cookie mutation %s %s failed X-CSRF-Token verification against ss_csrf cookie/session", r.Method, r.URL.Path))
				return
			}
		}
		// API Keys are client_only even when their owner is root. New routes fail closed.
		if p.ClientOnly && !clientRoute(r.Pattern) {
			failMsg(w, r, 403, "forbidden", "httpapi.protected", fmt.Sprintf("Bearer API key (client_only scope) is not permitted to access management route %s %s; use a browser cookie session", r.Method, r.URL.Path))
			return
		}
		next(w, r, p)
	}
}
func clientRoute(pattern string) bool {
	switch pattern {
	case "GET /api/me", "GET /api/me/wallet", "GET /api/me/ledger",
		"GET /api/models", "GET /api/pricing",
		"GET /api/model-prices", "GET /api/model-name-mappings",
		"GET /api/pool/status", "GET /api/attempts", "GET /api/attempts/{id}/bill",
		"POST /api/attempts/{id}/cancel",
		"GET /api/gateway/forward", "POST /api/gateway/forward":
		return true
	}
	return false
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "POST /api/users") {
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	u, err := a.Auth.CreateUser(r.Context(), p.User.ID, body.Username, body.Password)
	if err != nil {
		failure(w, r, "httpapi.create_user", err)
		return
	}
	respond(w, http.StatusCreated, u)
}

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	if !a.Options.Registration {
		failMsg(w, r, 403, "registration_disabled", "httpapi.register", "public user registration is disabled on this server (SUBSHARE_REGISTRATION=false)")
		return
	}
	// Any Origin present is treated as browser traffic; reject other sites.
	if origin := r.Header.Get("Origin"); origin != "" && origin != a.Options.Origin {
		failMsg(w, r, 403, "origin_rejected", "httpapi.register", fmt.Sprintf("registration request rejected Origin %q (expected %q)", origin, a.Options.Origin))
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	u, e := a.Auth.Register(r.Context(), body.Username, body.Password)
	if e != nil {
		failure(w, r, "httpapi.register", e)
		return
	}
	respond(w, 201, u)
}
func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Mode     string `json:"mode"`
	}
	if !decode(w, r, &body) || !a.transport(w, r, body.Mode) {
		return
	}
	if body.Mode != "cookie" {
		failMsg(w, r, 400, "invalid_input", "httpapi.login", fmt.Sprintf("POST /api/auth/login requires mode=\"cookie\" (got %q)", body.Mode))
		return
	}
	ip, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		ip = "unknown"
	}
	u, t, e := a.Auth.Login(r.Context(), body.Username, body.Password, body.Mode, ip)
	if e != nil {
		failure(w, r, "httpapi.login", e)
		return
	}
	a.tokens(w, t, u)
}
func (a *API) tokens(w http.ResponseWriter, t auth.Tokens, u auth.User) {
	body := map[string]any{"user": u, "access_expires_at": t.AccessExpiresAt, "refresh_expires_at": t.RefreshExpiresAt}
	a.setCookie(w, "ss_access", t.Access, "/", true, int(auth.AccessTTL.Seconds()))
	a.setCookie(w, "ss_refresh", t.Refresh, "/api/auth/refresh", true, int(auth.RefreshTTL.Seconds()))
	a.setCookie(w, "ss_csrf", t.CSRF, "/", false, int(auth.RefreshTTL.Seconds()))
	body["csrf_token"] = t.CSRF
	respond(w, 200, body)
}
func (a *API) setCookie(w http.ResponseWriter, name, value, path string, httpOnly bool, maxAge int) {
	c := &http.Cookie{Name: name, Value: value, Path: path, HttpOnly: httpOnly, Secure: a.Options.SecureCookies, SameSite: http.SameSiteStrictMode, MaxAge: maxAge}
	if maxAge < 0 {
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}
func (a *API) refresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode         string `json:"mode"`
		RefreshToken string `json:"refresh_token,omitempty"`
	}
	if !decode(w, r, &body) || !a.transport(w, r, body.Mode) {
		return
	}
	if body.Mode != "cookie" {
		failMsg(w, r, 401, "invalid_session", "httpapi.refresh", fmt.Sprintf("POST /api/auth/refresh only supports mode=\"cookie\" (got %q)", body.Mode))
		return
	}
	if body.RefreshToken != "" {
		failMsg(w, r, 400, "mixed_auth_transport", "httpapi.refresh", "POST /api/auth/refresh forbids refresh_token in JSON body when using cookie transport")
		return
	}
	refresh := cookieValue(r, "ss_refresh")
	csrf := r.Header.Get("X-CSRF-Token")
	if csrf == "" || csrf != cookieValue(r, "ss_csrf") {
		failMsg(w, r, 403, "csrf_rejected", "httpapi.refresh", "POST /api/auth/refresh requires X-CSRF-Token header matching ss_csrf cookie")
		return
	}
	t, e := a.Auth.Refresh(r.Context(), refresh, body.Mode, csrf)
	if e != nil {
		failure(w, r, "httpapi.refresh", e)
		return
	}
	// Returning a user from the new access token also exercises current status.
	p, e := a.Auth.Authenticate(r.Context(), t.Access, body.Mode)
	if e != nil {
		failure(w, r, "httpapi.refresh.verify", e)
		return
	}
	a.tokens(w, t, p.User)
}
func (a *API) logout(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if e := a.Auth.Logout(r.Context(), p); e != nil {
		failure(w, r, "httpapi.logout", e)
		return
	}
	if p.Mode == "cookie" {
		a.setCookie(w, "ss_access", "", "/", true, -1)
		a.setCookie(w, "ss_refresh", "", "/api/auth/refresh", true, -1)
		a.setCookie(w, "ss_csrf", "", "/", false, -1)
	}
	respond(w, 200, map[string]bool{"revoked": true})
}
func (a *API) me(w http.ResponseWriter, r *http.Request, p auth.Principal) { respond(w, 200, p.User) }

// Routes returns the registered method/path contract for documentation checks.
func (a *API) Routes() []string { r := append([]string(nil), a.routes...); sort.Strings(r); return r }
func (a *API) handle(pattern string, fn http.HandlerFunc) {
	a.mux.HandleFunc(pattern, fn)
	if pattern != "/" {
		a.routes = append(a.routes, strings.ReplaceAll(pattern, "{native...}", "{native}"))
	}
}

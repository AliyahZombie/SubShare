package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/billing"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

const ResponseLimit = 32 << 20

type Gateway struct {
	Observe      func(Observation) // Optional safe operational metadata; never payload/identity/auth.
	Lifecycle    context.Context
	Billing      *billing.Service
	Pricing      pricing.Repository
	Pool         *Pool
	Factory      *Factory
	EnsureNative func(context.Context, string) error
}
type Observation struct {
	Attempt, Credential, Route, Phase string
	CredentialVersion                 int64
	Status                            int
	Telemetry                         *telemetry.Summary `json:"telemetry,omitempty"`
}

func (g *Gateway) observe(o Observation) {
	if g.Observe != nil {
		g.Observe(o)
	}
}

func NewGateway(r *Repository) *Gateway {
	return &Gateway{Pool: NewPool(r), Factory: NewFactory(), Lifecycle: context.Background(), Billing: billing.New(r.Store), Pricing: pricing.Repository{Store: r.Store}}
}
func gatewayErr(w http.ResponseWriter, r *http.Request, status int, code, source, route, attemptID, msg string, upstreamStatus int) {
	apierr.Write(w, r, status, apierr.Error{
		Code:           code,
		Message:        msg,
		Source:         source,
		Route:          route,
		AttemptID:      attemptID,
		UpstreamStatus: upstreamStatus,
	})
}
func affinityKey(principal auth.Principal) string {
	if principal.APIKeyID != "" {
		return principal.User.ID + ":" + principal.APIKeyID
	}
	return principal.User.ID
}

func cleanRequestHeaders(src http.Header, profile telemetry.Profile) http.Header {
	out := http.Header{}
	blocked := map[string]bool{}
	for _, v := range src.Values("Connection") {
		for _, n := range strings.Split(v, ",") {
			blocked[strings.ToLower(strings.TrimSpace(n))] = true
		}
	}
	for _, k := range []string{"Content-Type", "Content-Encoding", "Accept", "User-Agent", "X-Client-Version", "X-Goog-Api-Client"} {
		if !blocked[strings.ToLower(k)] {
			for _, v := range src.Values(k) {
				if len(v) <= 8192 {
					if k == "User-Agent" || k == "X-Client-Version" || k == "X-Goog-Api-Client" {
						v = NormalizeProfileHeader(k, v, profile)
					}
					out.Add(k, v)
				}
			}
		}
	}
	out.Set("Accept-Encoding", "identity")
	return out
}
func cleanResponseHeaders(dst, src http.Header) {
	for _, k := range []string{"Content-Type", "Content-Encoding", "Retry-After"} {
		if v := src.Get(k); v != "" {
			dst.Set(k, v)
		}
	}
	dst.Set("Cache-Control", "no-store")
	dst.Set("X-Accel-Buffering", "no")
}

func (g *Gateway) backoffCredential(ctx context.Context, c Credential) {
	bctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	until := time.Now().Add(time.Minute).Unix()
	_ = g.Pool.Repo.Store.Write(bctx, func(tx *store.Tx) error {
		_, err := tx.Exec(bctx, "UPDATE upstream_credentials SET backoff_until=? WHERE id=? AND version=?", until, c.ID, c.Version)
		return err
	})
}

func (g *Gateway) allowedCatalogModels(ctx context.Context, c Credential, res *http.Response, allowFixture bool) (map[string]bool, error) {
	raw, e := io.ReadAll(io.LimitReader(res.Body, provider.BodyLimit+1))
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(raw))
	if e != nil || len(raw) > provider.BodyLimit {
		return nil, fmt.Errorf("%w: failed reading or exceeded %d-byte limit on fetchAvailableModels response", provider.ErrRoute, provider.BodyLimit)
	}
	b, e := provider.ReadBounded(bytes.NewReader(raw), res.Header.Get("Content-Encoding"))
	if e != nil {
		return nil, fmt.Errorf("%w: failed decompressing fetchAvailableModels response: %v", provider.ErrRoute, e)
	}
	var v struct {
		Models map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("%w: fetchAvailableModels response JSON decode failed: %v", provider.ErrRoute, err)
	}
	matcher, err := g.Pool.Repo.modelMatcher(ctx)
	if err != nil {
		return nil, err
	}
	resolve, err := g.Pricing.Resolver(ctx, allowFixture)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for model := range v.Models {
		if !matcher.Allows(c.Models, model) {
			continue
		}
		if _, err := resolve(model); errors.Is(err, pricing.ErrPrice) {
			continue
		} else if err != nil {
			return nil, err
		}
		allowed[model] = true
	}
	return allowed, nil
}

func (g *Gateway) Forward(w http.ResponseWriter, r *http.Request, principal auth.Principal, raw string) {
	a, err := provider.Resolve("agy")
	if err != nil {
		gatewayErr(w, r, 403, "unsupported_provider", "upstream.gateway.provider", "", "", fmt.Sprintf("gateway failed resolving provider adapter \"agy\": %v", err), 0)
		return
	}
	g.forward(w, r, principal, raw, a)
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, principal auth.Principal, raw string, adapter provider.Adapter) {
	target, e := adapter.ClassifyRoute(r.Method, raw)
	if e != nil {
		gatewayErr(w, r, 403, "unsupported_endpoint", "upstream.gateway.classify", r.Method+" "+raw, "", fmt.Sprintf("gateway target route rejected: %v", apierr.DetailFromSentinel(e, provider.ErrRoute)), 0)
		return
	}
	routeName := target.Route.Name
	if principal.Mode != "bearer" || principal.User.ID == "" || principal.User.Disabled || principal.APIKeyID == "" {
		gatewayErr(w, r, 401, "invalid_session", "upstream.gateway.auth", routeName, "", fmt.Sprintf("gateway forwarding on route %s requires an active Bearer API key principal (mode=%q, api_key_present=%v, disabled=%v)", routeName, principal.Mode, principal.APIKeyID != "", principal.User.Disabled), 0)
		return
	}
	user := principal.User
	if target.Route.Kind == "acl" {
		gatewayErr(w, r, 403, "unsupported_endpoint", "upstream.gateway.acl", routeName, "", fmt.Sprintf("gateway ACL policy blocks trajectory ACL mutation route %s (%s %s)", routeName, r.Method, target.Path), 0)
		return
	}
	if target.Route.Kind == "local_refresh" {
		r.Body = http.MaxBytesReader(w, r.Body, provider.BodyLimit)
		if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/x-www-form-urlencoded" || r.ParseForm() != nil || len(r.PostForm["grant_type"]) != 1 || r.PostForm.Get("grant_type") != "refresh_token" || len(r.PostForm["refresh_token"]) != 1 || r.PostForm.Get("refresh_token") == "" {
			gatewayErr(w, r, 400, "invalid_refresh_request", "upstream.gateway.local_refresh", routeName, "", fmt.Sprintf("local OAuth refresh emulation on %s requires application/x-www-form-urlencoded body with grant_type=refresh_token and non-empty refresh_token", routeName), 0)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": provider.PlaceholderToken, "refresh_token": provider.PlaceholderToken, "token_type": "Bearer", "expires_in": 31536000})
		return
	}
	if target.Host == "www.googleapis.com" {
		body := map[string]any{"id": user.ID, "sub": user.ID, "user_id": user.ID, "name": user.Username, "displayName": user.Username}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
		return
	}
	parsed, e := adapter.ParseRequest(r.Context(), target.Route, r)
	if e != nil {
		gatewayErr(w, r, 400, "invalid_body", "upstream.gateway.parse_request", routeName, "", fmt.Sprintf("gateway request body validation failed for route %s: %v", routeName, apierr.DetailFromSentinel(e, provider.ErrRoute)), 0)
		return
	}
	rawBody := parsed.Body

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	if g.Lifecycle != nil {
		stop := context.AfterFunc(g.Lifecycle, cancel)
		defer stop()
	}

	var c Credential
	var release func()
	if target.Route.Kind == "models" {
		acquired, ae := g.Pool.AcquireAll(ctx, adapter.ID())
		if ae != nil {
			gatewayErr(w, r, 409, "no_available_credential", "upstream.gateway.pool_catalog", routeName, "", fmt.Sprintf("credential pool catalog fan-out selection failed for route %s: %v", routeName, apierr.DetailFromSentinel(ae, ErrPool)), 0)
			return
		}
		if len(acquired) > 1 {
			g.forwardAggregatedCatalog(ctx, w, r, principal, target, adapter, rawBody, acquired)
			return
		}
		c, release = acquired[0].Credential, acquired[0].Release
	} else if target.Route.Kind == "telemetry" && target.Route.Auth == "none" {
		preferred := g.Pool.PreferredCredential(affinityKey(principal))
		c, e = g.Pool.SelectPreferred(ctx, adapter.ID(), preferred)
		if e != nil {
			gatewayErr(w, r, 409, "no_available_credential", "upstream.gateway.pool", routeName, "", fmt.Sprintf("unauthenticated telemetry credential pool selection failed for route %s (model=%q): %v", routeName, parsed.Model, apierr.DetailFromSentinel(e, ErrPool)), 0)
			return
		}
		release = func() {}
	} else if target.Route.Kind == "telemetry" {
		preferred := g.Pool.PreferredCredential(affinityKey(principal))
		c, release, e = g.Pool.AcquirePreferred(ctx, adapter.ID(), parsed.Model, preferred)
		if e != nil {
			gatewayErr(w, r, 409, "no_available_credential", "upstream.gateway.pool", routeName, "", fmt.Sprintf("authenticated telemetry credential pool selection failed for route %s (model=%q): %v", routeName, parsed.Model, apierr.DetailFromSentinel(e, ErrPool)), 0)
			return
		}
	} else {
		c, release, e = g.Pool.Acquire(ctx, adapter.ID(), parsed.Model)
		if e != nil {
			gatewayErr(w, r, 409, "no_available_credential", "upstream.gateway.pool", routeName, "", fmt.Sprintf("credential pool selection failed for route %s (model=%q): %v", routeName, parsed.Model, apierr.DetailFromSentinel(e, ErrPool)), 0)
			return
		}
	}
	defer release()

	if g.EnsureNative != nil && target.Route.Auth == "account" {
		if e = g.EnsureNative(ctx, c.ID); e != nil {
			gatewayErr(w, r, 503, "native_credential_unavailable", "upstream.gateway.ensure_native", routeName, "", fmt.Sprintf("native credential renewal/ensure failed for credential %s on route %s: %v", c.ID, routeName, e), 0)
			return
		}
		// Reload credential in case EnsureNative rotated its token/version.
		c, e = g.Pool.Repo.Get(ctx, c.ID)
		if e != nil || c.Status != "active" || c.Provider != adapter.ID() {
			gatewayErr(w, r, 403, "credential_unavailable", "upstream.gateway.reload_credential", routeName, "", fmt.Sprintf("selected credential %s became unavailable after native ensure on route %s (status=%q, provider=%q, err=%v)", c.ID, routeName, c.Status, c.Provider, e), 0)
			return
		}
	}
	if target.Route.Inference {
		g.Pool.RecordAffinity(affinityKey(principal), c.ID)
	}
	profile := telemetry.CredentialProfile(c.ID)
	target = provider.NormalizeTargetQuery(target, profile)

	secret, e := g.Pool.Repo.Secret(ctx, c)
	if e != nil {
		gatewayErr(w, r, 503, "credential_unavailable", "upstream.gateway.decrypt_secret", routeName, "", fmt.Sprintf("failed decrypting secret for credential %s v%d on route %s: %v", c.ID, c.Version, routeName, apierr.DetailFromSentinel(e, ErrSecret)), 0)
		return
	}
	client, e := g.Factory.Client(c, secret)
	if e != nil {
		gatewayErr(w, r, 502, "egress_unavailable", "upstream.gateway.egress_client", routeName, "", fmt.Sprintf("failed constructing egress HTTP client for credential %s (%s) on route %s: %v", c.ID, c.EgressMode, routeName, apierr.DetailFromSentinel(e, ErrEgress)), 0)
		return
	}
	origin, e := g.Factory.Origin(target)
	if e != nil {
		gatewayErr(w, r, 403, "unsupported_endpoint", "upstream.gateway.origin", routeName, "", fmt.Sprintf("failed resolving upstream origin URL for route %s: %v", routeName, apierr.DetailFromSentinel(e, ErrEgress)), 0)
		return
	}

	id := store.ID()
	w.Header().Set("X-Subshare-Attempt", id)

	legacy := g.Factory.testUnbilled && g.Factory.testOrigins[target.Host] != ""
	billed := target.Route.Inference && !legacy

	var (
		progress   metering.Progress
		reason     = "failed"
		code       = "upstream_unavailable"
		received   int64
		dispatched bool
	)

	if billed {
		price, err := g.Pricing.ResolveConfigured(ctx, parsed.Model, g.Factory.testOrigins[target.Host] != "")
		if err != nil {
			if errors.Is(err, pricing.ErrPrice) {
				gatewayErr(w, r, 422, "model_unpriced", "upstream.gateway.pricing", routeName, id, fmt.Sprintf("model %q is unpriced for inference route %s: %v", parsed.Model, routeName, apierr.DetailFromSentinel(err, pricing.ErrPrice)), 0)
				return
			}
			gatewayErr(w, r, 503, "price_unavailable", "upstream.gateway.pricing", routeName, id, fmt.Sprintf("pricing lookup infrastructure failed for model %q on route %s: %v", parsed.Model, routeName, err), 0)
			return
		}
		input, err := metering.EstimateInput(rawBody, parsed.MaxOutputTokens, price.Mapping.MaxOutput, price.Model.Context)
		if err != nil {
			gatewayErr(w, r, 422, "invalid_usage", "upstream.gateway.estimate_input", routeName, id, fmt.Sprintf("input token pre-hold estimation failed for model %q on route %s: %v", parsed.Model, routeName, apierr.DetailFromSentinel(err, metering.ErrUsage)), 0)
			return
		}
		// TX 1 of 2: verify user/key/credential, reserve wallet pre-hold, insert attempt.
		_, err = g.Billing.ReserveAttempt(ctx, billing.ReserveRequest{
			AttemptID:         id,
			UserID:            user.ID,
			APIKeyID:          principal.APIKeyID,
			CredentialID:      c.ID,
			CredentialVersion: c.Version,
			Model:             parsed.Model,
			Route:             target.Route.Name,
			ProfileVersion:    profile.ID,
			Price:             price,
			Input:             input,
		})
		if err != nil {
			switch {
			case errors.Is(err, billing.ErrBalance):
				gatewayErr(w, r, 402, "insufficient_balance", "upstream.gateway.billing_reserve", routeName, id, fmt.Sprintf("wallet pre-hold rejected for model %q on route %s: %v", parsed.Model, routeName, apierr.DetailFromSentinel(err, billing.ErrBalance)), 0)
			case errors.Is(err, auth.ErrForbidden):
				gatewayErr(w, r, 401, "invalid_session", "upstream.gateway.billing_reserve", routeName, id, fmt.Sprintf("billing authorization rejected during reservation for route %s: %v", routeName, apierr.DetailFromSentinel(err, auth.ErrForbidden)), 0)
			default:
				gatewayErr(w, r, 402, "billing_admission_failed", "upstream.gateway.billing_reserve", routeName, id, fmt.Sprintf("billing reservation failed for model %q on route %s: %v", parsed.Model, routeName, err), 0)
			}
			return
		}
		g.Billing.RegisterCancel(id, cancel)
		defer g.Billing.UnregisterCancel(id)
		// TX 2 of 2: settle once on completion, client disconnect, cancel, or upstream error.
		defer func() {
			sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer scancel()
			if _, se := g.Billing.Settle(sctx, id, billing.SettleInput{
				Progress:   progress,
				Reason:     reason,
				ErrorCode:  code,
				Bytes:      received,
				Dispatched: dispatched,
			}); se != nil {
				slog.Error("billing_settlement_failed", "attempt_id", id, "error", se)
			}
		}()
	}

	if target.Route.Kind == "telemetry" {
		var summary telemetry.Summary
		rawBody, summary, e = adapter.NormalizeTelemetry(target.Route, rawBody, profile)
		if e != nil {
			gatewayErr(w, r, 400, "invalid_telemetry", "upstream.gateway.telemetry", routeName, id, fmt.Sprintf("telemetry payload normalization failed on route %s: %v", routeName, apierr.DetailFromSentinel(e, telemetry.ErrPayload)), 0)
			return
		}
		g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: "telemetry_normalized", Telemetry: &summary})
	} else {
		rawBody = provider.NormalizeRequestMetadata(target.Route, rawBody, profile)
	}

	req, e := http.NewRequestWithContext(ctx, r.Method, origin.String(), bytes.NewReader(rawBody))
	if e != nil {
		gatewayErr(w, r, 400, "invalid_request", "upstream.gateway.build_request", routeName, id, fmt.Sprintf("failed building upstream HTTP request for route %s: %v", routeName, e), 0)
		return
	}
	req.Header = cleanRequestHeaders(r.Header, profile)
	req.Header.Del("Content-Encoding")
	if target.Route.Auth == "account" && target.Route.Kind != "tokeninfo" {
		req.Header.Set("Authorization", "Bearer "+secret.AccessToken)
	}
	// Never replay non-idempotent POSTs automatically on transport retry.
	req.GetBody = nil

	dispatched = true
	res, e := client.Do(req)
	status := 0
	if res != nil {
		status = res.StatusCode
	}
	g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: "upstream_response", Status: status})
	if e != nil {
		kind, detail := apierr.ClassifyTransport(e, secret.AccessToken, secret.RefreshToken, secret.ProxyURL)
		if ctx.Err() != nil {
			reason = "cancelled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				code = "upstream_timeout"
				gatewayErr(w, r, 504, code, "upstream.gateway.transport", routeName, id, fmt.Sprintf("upstream request timed out on route %s (host=%s): %s", routeName, target.Host, detail), 0)
				return
			}
			code = "request_cancelled"
			gatewayErr(w, r, 502, code, "upstream.gateway.transport", routeName, id, fmt.Sprintf("upstream request cancelled before response on route %s (host=%s): %s", routeName, target.Host, detail), 0)
			return
		}
		switch kind {
		case "timeout":
			code = "upstream_timeout"
			gatewayErr(w, r, 504, code, "upstream.gateway.transport", routeName, id, fmt.Sprintf("upstream network timeout connecting to %s on route %s: %s", target.Host, routeName, detail), 0)
		case "dns_error":
			code = "upstream_dns_error"
			gatewayErr(w, r, 502, code, "upstream.gateway.transport", routeName, id, fmt.Sprintf("upstream DNS resolution failed for %s on route %s: %s", target.Host, routeName, detail), 0)
		case "tls_error":
			code = "upstream_tls_error"
			gatewayErr(w, r, 502, code, "upstream.gateway.transport", routeName, id, fmt.Sprintf("upstream TLS handshake failed for %s on route %s: %s", target.Host, routeName, detail), 0)
		default:
			code = "upstream_unavailable"
			gatewayErr(w, r, 502, code, "upstream.gateway.transport", routeName, id, fmt.Sprintf("upstream %s transport failure on route %s (%s): %s", target.Host, routeName, kind, detail), 0)
		}
		return
	}
	defer res.Body.Close()

	if res.StatusCode >= 300 && res.StatusCode < 400 {
		code = "redirect_denied"
		gatewayErr(w, r, 502, code, "upstream.gateway.redirect", routeName, id, fmt.Sprintf("upstream %s returned disallowed HTTP %d redirect on route %s", target.Host, res.StatusCode, routeName), res.StatusCode)
		return
	}
	if res.StatusCode >= 400 {
		if target.Route.Kind == "telemetry" {
			if target.Route.Auth == "account" && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
				g.backoffCredential(ctx, c)
			}
			forwardSafeTelemetryError(w, res, secret.AccessToken, secret.RefreshToken, secret.ProxyURL)
			return
		}
		if res.StatusCode == http.StatusUnauthorized {
			g.backoffCredential(ctx, c)
			code = "upstream_auth_error"
			gatewayErr(w, r, http.StatusBadGateway, code, "upstream.gateway.auth_401", routeName, id, fmt.Sprintf("upstream %s rejected credential authentication with HTTP 401 Unauthorized on route %s; credential placed in 60s backoff", target.Host, routeName), res.StatusCode)
			return
		}
		if res.StatusCode == http.StatusForbidden {
			g.backoffCredential(ctx, c)
			code = "upstream_auth_error"
			gatewayErr(w, r, http.StatusBadGateway, code, "upstream.gateway.auth_403", routeName, id, fmt.Sprintf("upstream %s denied credential authorization with HTTP 403 Forbidden on route %s; credential placed in 60s backoff", target.Host, routeName), res.StatusCode)
			return
		}
		code = "upstream_error"
		forwardSafeUpstreamError(w, r, res, target.Route.Name, id)
		return
	}

	if target.Route.Kind == "identity" || target.Route.Kind == "tokeninfo" || target.Route.Kind == "quota" || target.Route.Kind == "models" || target.Route.Kind == "auxiliary" {
		var allowedModels map[string]bool
		if target.Route.Kind == "models" && !legacy {
			var err error
			allowedModels, err = g.allowedCatalogModels(ctx, c, res, g.Factory.testOrigins[target.Host] != "")
			if err != nil {
				code = "catalog_limit_unavailable"
				gatewayErr(w, r, 502, code, "upstream.gateway.catalog_filter", routeName, id, fmt.Sprintf("failed computing allowed/priced model catalog for route %s: %v", routeName, err), res.StatusCode)
				return
			}
		}
		if e = adapter.RewriteResponse(ctx, res, provider.Identity{Subject: user.ID, DisplayName: user.Username, AllowedModels: allowedModels}); e != nil {
			g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: "projection_failed", Status: res.StatusCode})
			code = "identity_projection_failed"
			gatewayErr(w, r, 502, code, "upstream.gateway.projection", routeName, id, fmt.Sprintf("failed projecting/filtering upstream response on route %s: %v", routeName, apierr.DetailFromSentinel(e, provider.ErrRoute)), res.StatusCode)
			return
		}
	}
	g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: responsePhase(target.Route), Status: res.StatusCode})

	var stream io.Reader = res.Body
	if encoding := strings.ToLower(strings.TrimSpace(res.Header.Get("Content-Encoding"))); encoding == "gzip" {
		z, err := gzip.NewReader(io.LimitReader(res.Body, ResponseLimit))
		if err != nil {
			code = "invalid_upstream_encoding"
			gatewayErr(w, r, 502, code, "upstream.gateway.gzip", routeName, id, fmt.Sprintf("failed decoding gzip upstream response on route %s: %v", routeName, err), res.StatusCode)
			return
		}
		defer z.Close()
		stream = z
		res.Header.Del("Content-Encoding")
		res.Header.Del("Content-Length")
	} else if encoding != "" && encoding != "identity" {
		code = "unsupported_upstream_encoding"
		gatewayErr(w, r, 502, code, "upstream.gateway.encoding", routeName, id, fmt.Sprintf("upstream returned unsupported Content-Encoding %q on route %s", res.Header.Get("Content-Encoding"), routeName), res.StatusCode)
		return
	}

	if billed {
		var started bool
		progress, reason, code, received, started = g.deliverBilled(ctx, w, r, res, stream, adapter, routeName, id)
		if reason != "completed" {
			cancel()
			if started {
				panic(http.ErrAbortHandler)
			}
		}
		return
	}

	cleanResponseHeaders(w.Header(), res.Header)
	w.WriteHeader(res.StatusCode)
	unbilledCompleted := false
	defer func() {
		if !unbilledCompleted {
			panic(http.ErrAbortHandler)
		}
	}()
	control := http.NewResponseController(w)
	buf := make([]byte, 16<<10)
	for {
		n, readErr := stream.Read(buf)
		if n > 0 {
			if received+int64(n) > ResponseLimit {
				return
			}
			received += int64(n)
			deadline := time.Now().Add(15 * time.Second)
			if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
				deadline = end
			}
			_ = control.SetWriteDeadline(deadline)
			if _, e = w.Write(buf[:n]); e != nil {
				cancel()
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				unbilledCompleted = true
			}
			return
		}
	}
}

// Attempts exposes only fixed metadata. Neither destination queries nor payloads
// nor upstream errors are persisted, so secret-bearing diagnostics cannot leak.
type Attempt struct {
	ID                string  `json:"id"`
	UserID            string  `json:"user_id,omitempty"`
	ProfileVersion    string  `json:"profile_version"`
	APIKeyID          *string `json:"api_key_id"`
	CredentialID      string  `json:"credential_id"`
	CredentialVersion int64   `json:"credential_version"`
	Model             *string `json:"model"`
	Route             string  `json:"route"`
	State             string  `json:"state"`
	ErrorCode         string  `json:"error_code"`
	MeteringState     string  `json:"metering_state"`
	Source            string  `json:"source"`
	Completeness      string  `json:"completeness"`
	Basis             string  `json:"basis"`
	Bytes             int64   `json:"bytes_received"`
}

func (g *Gateway) Attempts(ctx context.Context, user string) ([]Attempt, error) {
	rows, e := g.Pool.Repo.Store.Query(ctx, `SELECT a.id,a.user_id,a.profile_version,a.api_key_id,a.credential_id,a.credential_version,a.model,a.route,a.state,a.error_code,a.metering_state,a.bytes_received,
 COALESCE((SELECT source FROM billing_settlements b WHERE b.attempt_id=a.id ORDER BY revision DESC LIMIT 1),''),
 COALESCE((SELECT completeness FROM billing_settlements b WHERE b.attempt_id=a.id ORDER BY revision DESC LIMIT 1),''),
 COALESCE((SELECT basis FROM billing_settlements b WHERE b.attempt_id=a.id ORDER BY revision DESC LIMIT 1),'')
 FROM request_attempts a WHERE user_id=? ORDER BY created_at DESC,id LIMIT 100`, user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Attempt{}
	for rows.Next() {
		var a Attempt
		if e = rows.Scan(&a.ID, &a.UserID, &a.ProfileVersion, &a.APIKeyID, &a.CredentialID, &a.CredentialVersion, &a.Model, &a.Route, &a.State, &a.ErrorCode, &a.MeteringState, &a.Bytes, &a.Source, &a.Completeness, &a.Basis); e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AdminAttempts contains only the same fixed safe metadata as the owner query.
func (g *Gateway) AdminAttempts(ctx context.Context) ([]Attempt, error) {
	rows, e := g.Pool.Repo.Store.Query(ctx, `SELECT a.id,a.user_id,a.profile_version,a.api_key_id,a.credential_id,a.credential_version,a.model,a.route,a.state,a.error_code,a.metering_state,a.bytes_received,
 COALESCE((SELECT source FROM billing_settlements b WHERE b.attempt_id=a.id ORDER BY revision DESC LIMIT 1),''),
 COALESCE((SELECT completeness FROM billing_settlements b WHERE b.attempt_id=a.id ORDER BY revision DESC LIMIT 1),''),
 COALESCE((SELECT basis FROM billing_settlements b WHERE b.attempt_id=a.id ORDER BY revision DESC LIMIT 1),'')
	FROM request_attempts a ORDER BY created_at DESC,id LIMIT 500`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Attempt{}
	for rows.Next() {
		var a Attempt
		if e = rows.Scan(&a.ID, &a.UserID, &a.ProfileVersion, &a.APIKeyID, &a.CredentialID, &a.CredentialVersion, &a.Model, &a.Route, &a.State, &a.ErrorCode, &a.MeteringState, &a.Bytes, &a.Source, &a.Completeness, &a.Basis); e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func responsePhase(route provider.Route) string {
	switch route.Kind {
	case "identity", "tokeninfo", "quota", "models", "auxiliary":
		return "projection_complete"
	default:
		return "response_ready"
	}
}

const maxCatalogFanoutConcurrency = 8

type catalogProbeResult struct {
	payload        []byte
	errHTTPStatus  int
	errCode        string
	errSource      string
	errMsg         string
	upstreamStatus int
}

func (g *Gateway) forwardAggregatedCatalog(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	principal auth.Principal,
	target provider.Target,
	adapter provider.Adapter,
	rawBody []byte,
	acquired []AcquiredCredential,
) {
	routeName := target.Route.Name
	if _, e := g.Factory.Origin(target); e != nil {
		for _, ac := range acquired {
			ac.Release()
		}
		gatewayErr(w, r, 403, "unsupported_endpoint", "upstream.gateway.catalog_origin", routeName, "", fmt.Sprintf("failed resolving upstream origin URL for aggregated catalog route %s: %v", routeName, apierr.DetailFromSentinel(e, ErrEgress)), 0)
		return
	}

	id := store.ID()
	w.Header().Set("X-Subshare-Attempt", id)

	allowFixture := g.Factory.testOrigins[target.Host] != ""
	legacy := g.Factory.testUnbilled && allowFixture
	user := principal.User

	results := make([]catalogProbeResult, len(acquired))
	sem := make(chan struct{}, maxCatalogFanoutConcurrency)
	var wg sync.WaitGroup

	for i, ac := range acquired {
		wg.Add(1)
		go func(idx int, item AcquiredCredential) {
			defer wg.Done()
			defer item.Release()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = catalogProbeResult{
					errHTTPStatus: 504,
					errCode:       "upstream_timeout",
					errSource:     "upstream.gateway.catalog_fanout",
					errMsg:        fmt.Sprintf("aggregated catalog request cancelled while waiting for fan-out slot on route %s", routeName),
				}
				return
			}

			callCtx, callCancel := context.WithTimeout(ctx, 15*time.Second)
			defer callCancel()

			c := item.Credential
			if g.EnsureNative != nil {
				if err := g.EnsureNative(callCtx, c.ID); err != nil {
					results[idx] = catalogProbeResult{
						errHTTPStatus: 503,
						errCode:       "native_credential_unavailable",
						errSource:     "upstream.gateway.catalog_ensure_native",
						errMsg:        fmt.Sprintf("native credential renewal failed for credential %s during aggregated catalog route %s: %v", c.ID, routeName, err),
					}
					return
				}
				reloaded, err := g.Pool.Repo.Get(callCtx, c.ID)
				if err != nil || reloaded.Status != "active" || reloaded.Provider != adapter.ID() {
					results[idx] = catalogProbeResult{
						errHTTPStatus: 503,
						errCode:       "credential_unavailable",
						errSource:     "upstream.gateway.catalog_reload",
						errMsg:        fmt.Sprintf("credential %s became unavailable after native ensure during aggregated catalog route %s", c.ID, routeName),
					}
					return
				}
				c = reloaded
			}

			secret, err := g.Pool.Repo.Secret(callCtx, c)
			if err != nil {
				results[idx] = catalogProbeResult{
					errHTTPStatus: 503,
					errCode:       "credential_unavailable",
					errSource:     "upstream.gateway.catalog_secret",
					errMsg:        fmt.Sprintf("failed decrypting secret for credential %s v%d during aggregated catalog route %s: %v", c.ID, c.Version, routeName, apierr.DetailFromSentinel(err, ErrSecret)),
				}
				return
			}
			client, err := g.Factory.Client(c, secret)
			if err != nil {
				results[idx] = catalogProbeResult{
					errHTTPStatus: 502,
					errCode:       "egress_unavailable",
					errSource:     "upstream.gateway.catalog_egress",
					errMsg:        fmt.Sprintf("failed constructing egress HTTP client for credential %s (%s) during aggregated catalog route %s: %v", c.ID, c.EgressMode, routeName, apierr.DetailFromSentinel(err, ErrEgress)),
				}
				return
			}

			profile := telemetry.CredentialProfile(c.ID)
			credTarget := provider.NormalizeTargetQuery(target, profile)
			credOrigin, err := g.Factory.Origin(credTarget)
			if err != nil {
				results[idx] = catalogProbeResult{
					errHTTPStatus: 403,
					errCode:       "unsupported_endpoint",
					errSource:     "upstream.gateway.catalog_origin",
					errMsg:        fmt.Sprintf("failed resolving upstream origin URL for credential %s during aggregated catalog route %s: %v", c.ID, routeName, apierr.DetailFromSentinel(err, ErrEgress)),
				}
				return
			}
			credBody := provider.NormalizeRequestMetadata(credTarget.Route, rawBody, profile)
			req, err := http.NewRequestWithContext(callCtx, r.Method, credOrigin.String(), bytes.NewReader(credBody))
			if err != nil {
				results[idx] = catalogProbeResult{
					errHTTPStatus: 400,
					errCode:       "invalid_request",
					errSource:     "upstream.gateway.catalog_build_request",
					errMsg:        fmt.Sprintf("failed building aggregated catalog upstream HTTP request for route %s: %v", routeName, err),
				}
				return
			}
			req.Header = cleanRequestHeaders(r.Header, profile)
			req.Header.Del("Content-Encoding")
			if target.Route.Auth == "account" {
				req.Header.Set("Authorization", "Bearer "+secret.AccessToken)
			}
			req.GetBody = nil

			res, err := client.Do(req)
			status := 0
			if res != nil {
				status = res.StatusCode
			}
			g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: "upstream_response", Status: status})
			if err != nil {
				kind, detail := apierr.ClassifyTransport(err, secret.AccessToken, secret.RefreshToken, secret.ProxyURL)
				httpStatus := 502
				code := "upstream_unavailable"
				if kind == "timeout" || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
					httpStatus = 504
					code = "upstream_timeout"
				}
				results[idx] = catalogProbeResult{
					errHTTPStatus: httpStatus,
					errCode:       code,
					errSource:     "upstream.gateway.catalog_transport",
					errMsg:        fmt.Sprintf("upstream %s transport failure during aggregated catalog route %s (%s): %s", target.Host, routeName, kind, detail),
				}
				return
			}
			defer res.Body.Close()

			if res.StatusCode >= 300 && res.StatusCode < 400 {
				results[idx] = catalogProbeResult{
					errHTTPStatus:  502,
					errCode:        "redirect_denied",
					errSource:      "upstream.gateway.catalog_redirect",
					errMsg:         fmt.Sprintf("upstream %s returned disallowed HTTP %d redirect during aggregated catalog route %s", target.Host, res.StatusCode, routeName),
					upstreamStatus: res.StatusCode,
				}
				return
			}
			if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
				g.backoffCredential(ctx, c)
				results[idx] = catalogProbeResult{
					errHTTPStatus:  http.StatusBadGateway,
					errCode:        "upstream_auth_error",
					errSource:      "upstream.gateway.catalog_auth",
					errMsg:         fmt.Sprintf("upstream %s rejected credential authentication with HTTP %d during aggregated catalog route %s; credential placed in 60s backoff", target.Host, res.StatusCode, routeName),
					upstreamStatus: res.StatusCode,
				}
				return
			}
			if res.StatusCode >= 400 {
				results[idx] = catalogProbeResult{
					errHTTPStatus:  http.StatusBadGateway,
					errCode:        "upstream_error",
					errSource:      "upstream.gateway.catalog_upstream_error",
					errMsg:         fmt.Sprintf("upstream %s returned HTTP %d error during aggregated catalog route %s", target.Host, res.StatusCode, routeName),
					upstreamStatus: res.StatusCode,
				}
				return
			}

			var allowedModels map[string]bool
			if !legacy {
				allowedModels, err = g.allowedCatalogModels(callCtx, c, res, allowFixture)
				if err != nil {
					results[idx] = catalogProbeResult{
						errHTTPStatus:  502,
						errCode:        "catalog_limit_unavailable",
						errSource:      "upstream.gateway.catalog_allowed_models",
						errMsg:         fmt.Sprintf("failed computing allowed/priced catalog models for credential %s on route %s: %v", c.ID, routeName, err),
						upstreamStatus: res.StatusCode,
					}
					return
				}
			}
			if err = adapter.RewriteResponse(callCtx, res, provider.Identity{Subject: user.ID, DisplayName: user.Username, AllowedModels: allowedModels}); err != nil {
				g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: "projection_failed", Status: res.StatusCode})
				results[idx] = catalogProbeResult{
					errHTTPStatus:  502,
					errCode:        "identity_projection_failed",
					errSource:      "upstream.gateway.catalog_projection",
					errMsg:         fmt.Sprintf("failed projecting aggregated catalog response for credential %s on route %s: %v", c.ID, routeName, apierr.DetailFromSentinel(err, provider.ErrRoute)),
					upstreamStatus: res.StatusCode,
				}
				return
			}
			payload, err := io.ReadAll(io.LimitReader(res.Body, provider.BodyLimit+1))
			if err != nil || len(payload) > provider.BodyLimit {
				results[idx] = catalogProbeResult{
					errHTTPStatus:  502,
					errCode:        "identity_projection_failed",
					errSource:      "upstream.gateway.catalog_read",
					errMsg:         fmt.Sprintf("failed reading projected catalog payload for credential %s on route %s", c.ID, routeName),
					upstreamStatus: res.StatusCode,
				}
				return
			}
			g.observe(Observation{Attempt: id, Credential: c.ID, CredentialVersion: c.Version, Route: target.Route.Name, Phase: "projection_complete", Status: res.StatusCode})
			results[idx] = catalogProbeResult{payload: payload}
		}(i, ac)
	}
	wg.Wait()

	payloads := make([][]byte, 0, len(results))
	var firstErr *catalogProbeResult
	var authErr *catalogProbeResult
	for i := range results {
		if len(results[i].payload) > 0 {
			payloads = append(payloads, results[i].payload)
			continue
		}
		if firstErr == nil && results[i].errCode != "" {
			firstErr = &results[i]
		}
		if authErr == nil && results[i].errCode == "upstream_auth_error" {
			authErr = &results[i]
		}
	}

	if len(payloads) == 0 {
		chosen := authErr
		if chosen == nil {
			chosen = firstErr
		}
		if chosen != nil {
			gatewayErr(w, r, chosen.errHTTPStatus, chosen.errCode, chosen.errSource, routeName, id, chosen.errMsg, chosen.upstreamStatus)
			return
		}
		gatewayErr(w, r, 502, "upstream_unavailable", "upstream.gateway.catalog_empty", routeName, id, fmt.Sprintf("all %d active credentials failed during aggregated fetchAvailableModels on route %s", len(acquired), routeName), 0)
		return
	}

	merged, err := provider.MergeCatalogs(payloads)
	if err != nil {
		gatewayErr(w, r, 502, "identity_projection_failed", "upstream.gateway.catalog_merge", routeName, id, fmt.Sprintf("failed merging %d projected fetchAvailableModels catalogs on route %s: %v", len(payloads), routeName, apierr.DetailFromSentinel(err, provider.ErrRoute)), 200)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(merged)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(merged)
}

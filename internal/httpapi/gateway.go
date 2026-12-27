package httpapi

import (
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"net/http"
)

func (a *API) gatewayRoutes() {
	a.handle("GET /api/attempts", a.protected(a.attempts))
	a.handle("GET /api/gateway/forward", a.protected(a.forward))
	a.handle("POST /api/gateway/forward", a.protected(a.forward))
}
func (a *API) forward(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if p.Mode != "bearer" || p.APIKeyID == "" {
		failMsg(w, r, 403, "forbidden", "httpapi.gateway.forward", fmt.Sprintf("%s /api/gateway/forward requires Bearer API key authentication (got mode=%q)", r.Method, p.Mode))
		return
	}
	if a.Gateway == nil {
		failMsg(w, r, 503, "credential_key_not_configured", "httpapi.gateway.forward", "gateway forwarding is disabled because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
		return
	}
	targets := r.Header.Values("X-Subshare-Target")
	if len(targets) != 1 {
		failMsg(w, r, 403, "unsupported_endpoint", "httpapi.gateway.forward", fmt.Sprintf("%s /api/gateway/forward requires exactly one X-Subshare-Target header (got %d)", r.Method, len(targets)))
		return
	}
	a.Gateway.Forward(w, r, p, targets[0])
}
func (a *API) attempts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if a.Gateway == nil {
		failMsg(w, r, 503, "credential_key_not_configured", "httpapi.gateway.attempts", "GET /api/attempts is disabled because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
		return
	}
	v, e := a.Gateway.Attempts(r.Context(), p.User.ID)
	if e != nil {
		failure(w, r, "httpapi.gateway.attempts", e)
		return
	}
	respond(w, 200, map[string]any{"attempts": v})
}

package httpapi

import (
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"net/http"
)

func (a *API) apiKeyRoutes() {
	for _, prefix := range []string{"/api/me/api-keys", "/api/users/{id}/api-keys"} {
		a.handle("GET "+prefix, a.protected(a.apiKeys))
		a.handle("POST "+prefix, a.protected(a.apiKeys))
		a.handle("DELETE "+prefix+"/{key}", a.protected(a.apiKeys))
	}
}
func (a *API) apiKeys(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if p.Mode != "cookie" || p.ClientOnly {
		failMsg(w, r, 403, "forbidden", "httpapi.api_keys", fmt.Sprintf("API key management on %s %s requires a browser cookie session (mode=%q, client_only=%v)", r.Method, r.URL.Path, p.Mode, p.ClientOnly))
		return
	}
	user := r.PathValue("id")
	if user == "" {
		user = p.User.ID
	} else if !rootOnly(w, r, p, "manage another user's API keys") {
		return
	}
	switch r.Method {
	case "GET":
		keys, e := a.Auth.APIKeys(r.Context(), p.User.ID, user)
		if e != nil {
			failure(w, r, "httpapi.api_keys.list", e)
			return
		}
		respond(w, 200, map[string]any{"keys": keys})
	case "POST":
		var body struct {
			Label string `json:"label"`
		}
		if !decode(w, r, &body) {
			return
		}
		k, secret, e := a.Auth.CreateAPIKey(r.Context(), p.User.ID, user, body.Label)
		if e != nil {
			failure(w, r, "httpapi.api_keys.create", e)
			return
		}
		respond(w, 201, map[string]any{"key": k, "api_key": secret})
	case "DELETE":
		if e := a.Auth.RevokeAPIKey(r.Context(), p.User.ID, user, r.PathValue("key")); e != nil {
			failure(w, r, "httpapi.api_keys.revoke", e)
			return
		}
		respond(w, 200, map[string]bool{"revoked": true})
	}
}

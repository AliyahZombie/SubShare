package httpapi

import (
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"net/http"
)

func (a *API) credentialRoutes() {
	a.handle("GET /api/credentials/{id}/quota", a.protected(a.nativeQuota))
	a.handle("GET /api/credentials", a.protected(a.credentials))
	a.handle("POST /api/credentials", a.protected(a.credentials))
	a.handle("PUT /api/credentials/{id}", a.protected(a.credentials))
	a.handle("DELETE /api/credentials/{id}", a.protected(a.credentials))
}
func (a *API) credentials(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "manage upstream credentials") {
		return
	}
	if a.Credentials == nil {
		failMsg(w, r, 503, "credential_key_not_configured", "httpapi.credentials", "credential endpoints are disabled because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
		return
	}
	if r.Method == "GET" {
		v, e := a.Credentials.List(r.Context(), p.User.ID)
		if e != nil {
			failure(w, r, "httpapi.credentials.list", e)
			return
		}
		respond(w, 200, map[string]any{"credentials": v})
		return
	}
	if r.Method == "DELETE" {
		var in struct {
			Version int64 `json:"version"`
		}
		if !decode(w, r, &in) {
			return
		}
		if e := a.Credentials.Delete(r.Context(), p.User.ID, r.PathValue("id"), in.Version); e != nil {
			failure(w, r, "httpapi.credentials.delete", e)
			return
		}
		respond(w, 200, map[string]bool{"revoked": true})
		return
	}
	var in upstream.CredentialInput
	if !decode(w, r, &in) {
		return
	}
	if r.Method == "POST" {
		in.ID = ""
	}
	c, e := a.Credentials.Save(r.Context(), p.User.ID, r.PathValue("id"), in)
	if e != nil {
		failure(w, r, "httpapi.credentials.save", e)
		return
	}
	status := 200
	if r.Method == "POST" {
		status = 201
	}
	respond(w, status, c)
}

func (a *API) nativeQuota(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "read credential native quota") {
		return
	}
	if a.NativeBroker == nil {
		failMsg(w, r, 503, "native_broker_not_configured", "httpapi.native_quota", "GET /api/credentials/{id}/quota unavailable because native quota broker is not configured")
		return
	}
	id := r.PathValue("id")
	snapshot, e := a.NativeBroker.Read(r.Context(), id, false)
	if e != nil {
		failMsg(w, r, 503, "native_quota_unavailable", "httpapi.native_quota", fmt.Sprintf("failed reading native quota for credential %q: %v", id, e))
		return
	}
	respond(w, 200, snapshot)
}

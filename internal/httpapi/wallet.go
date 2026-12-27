package httpapi

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

func (a *API) walletRoutes() {
	a.handle("GET /api/me/wallet", a.protected(a.balance))
	a.handle("GET /api/me/ledger", a.protected(a.ledger))
	a.handle("GET /api/users/{id}/wallet", a.protected(a.balance))
	a.handle("GET /api/users/{id}/ledger", a.protected(a.ledger))
	a.handle("POST /api/users/{id}/adjustments", a.protected(a.adjust))
	a.handle("PUT /api/users/{id}", a.protected(a.setUser))
	a.handle("POST /api/users/{id}/revoke-sessions", a.protected(a.revokeSessions))
}
func target(r *http.Request, p auth.Principal) string {
	if id := r.PathValue("id"); id != "" {
		return id
	}
	return p.User.ID
}
func (a *API) balance(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	b, e := (&wallet.Service{Store: a.Store}).Get(r.Context(), p.User.ID, target(r, p))
	if e != nil {
		failure(w, r, "httpapi.wallet.balance", e)
		return
	}
	respond(w, 200, b)
}
func (a *API) ledger(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	limit := 50
	before := int64(0)
	var e error
	if v := r.URL.Query().Get("limit"); v != "" {
		limit, e = strconv.Atoi(v)
		if e != nil {
			failMsg(w, r, 400, "invalid_input", "httpapi.wallet.ledger", fmt.Sprintf("wallet ledger query parameter limit=%q is not a valid integer", v))
			return
		}
	}
	if v := r.URL.Query().Get("before_version"); v != "" {
		before, e = strconv.ParseInt(v, 10, 64)
		if e != nil {
			failMsg(w, r, 400, "invalid_input", "httpapi.wallet.ledger", fmt.Sprintf("wallet ledger query parameter before_version=%q is not a valid int64", v))
			return
		}
	}
	entries, e := (&wallet.Service{Store: a.Store}).Ledger(r.Context(), p.User.ID, target(r, p), before, limit)
	if e != nil {
		failure(w, r, "httpapi.wallet.ledger", e)
		return
	}
	next := ""
	if len(entries) == limit {
		next = strconv.FormatInt(entries[len(entries)-1].Version, 10)
	}
	respond(w, 200, map[string]any{"entries": entries, "next_before_version": next})
}
func (a *API) adjust(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "post manual wallet adjustment") {
		return
	}
	var body struct {
		Delta    string `json:"delta"`
		Currency string `json:"currency"`
		Reason   string `json:"reason"`
		Key      string `json:"idempotency_key"`
	}
	if !decode(w, r, &body) {
		return
	}
	delta, e := money.Parse(body.Delta)
	if e != nil {
		failMsg(w, r, 400, "invalid_input", "httpapi.wallet.adjust", fmt.Sprintf("wallet adjustment field delta=%q is invalid: %v", body.Delta, e))
		return
	}
	entry, replayed, e := (&wallet.Service{Store: a.Store}).Adjust(r.Context(), wallet.Adjustment{ActorID: p.User.ID, UserID: r.PathValue("id"), Delta: delta, Currency: body.Currency, Reason: body.Reason, Key: body.Key})
	if e != nil {
		failure(w, r, "httpapi.wallet.adjust", e)
		return
	}
	status := 201
	if replayed {
		status = 200
	}
	respond(w, status, map[string]any{"entry": entry, "replayed": replayed})
}
func (a *API) setUser(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "update user role or status") {
		return
	}
	var body struct {
		Role     string `json:"role"`
		Disabled *bool  `json:"disabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Disabled == nil {
		failMsg(w, r, 400, "invalid_input", "httpapi.wallet.set_user", "PUT /api/users/{id} requires explicit boolean field \"disabled\"")
		return
	}
	u, e := a.Auth.SetUser(r.Context(), p.User.ID, r.PathValue("id"), body.Role, *body.Disabled)
	if e != nil {
		failure(w, r, "httpapi.wallet.set_user", e)
		return
	}
	respond(w, 200, u)
}
func (a *API) revokeSessions(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if e := a.Auth.RevokeUserSessions(r.Context(), p.User.ID, r.PathValue("id")); e != nil {
		failure(w, r, "httpapi.wallet.revoke_sessions", e)
		return
	}
	respond(w, 200, map[string]bool{"revoked": true})
}

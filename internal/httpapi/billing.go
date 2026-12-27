package httpapi

import (
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"net/http"
	"time"
)

func (a *API) billingRoutes() {
	a.handle("GET /api/models", a.protected(a.models))
	a.handle("GET /api/pricing", a.protected(a.priceStatus))
	a.handle("POST /api/pricing/sync", a.protected(a.syncPrices))
	a.handle("POST /api/model-mappings", a.protected(a.addMapping))
	a.handle("GET /api/model-prices", a.protected(a.modelPrice))
	a.handle("PUT /api/model-prices", a.protected(a.saveModelPrice))
	a.handle("DELETE /api/model-prices/{model}", a.protected(a.deleteModelPrice))
	a.handle("GET /api/model-name-mappings", a.protected(a.nameMappings))
	a.handle("PUT /api/model-name-mappings", a.protected(a.saveNameMapping))
	a.handle("DELETE /api/model-name-mappings/{source}", a.protected(a.deleteNameMapping))
	a.handle("GET /api/attempts/{id}/bill", a.protected(a.bill))
	a.handle("POST /api/attempts/{id}/cancel", a.protected(a.cancelAttempt))
}
func (a *API) modelPrice(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	model := r.URL.Query().Get("model")
	v, e := (pricing.Repository{Store: a.Store}).PriceDetails(r.Context(), model)
	if e != nil {
		failMsg(w, r, 400, "invalid_model_name", "httpapi.model_price", fmt.Sprintf("GET /api/model-prices rejected model query %q: %v", model, apierr.DetailFromSentinel(e, pricing.ErrPrice)))
		return
	}
	respond(w, 200, v)
}
func rootOnly(w http.ResponseWriter, r *http.Request, p auth.Principal, action string) bool {
	if p.User.Role != "root" {
		failMsg(w, r, 403, "forbidden", "httpapi.root_only", fmt.Sprintf("root role required to %s (user %q has role %q)", action, p.User.Username, p.User.Role))
		return false
	}
	return true
}
func (a *API) saveModelPrice(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "save custom model prices") {
		return
	}
	var c pricing.CustomPrice
	if !decode(w, r, &c) {
		return
	}
	if e := (pricing.Repository{Store: a.Store}).SaveCustomPrice(r.Context(), p.User.ID, c); e != nil {
		failMsg(w, r, 422, "invalid_custom_model_price", "httpapi.save_model_price", fmt.Sprintf("PUT /api/model-prices rejected custom price for %q: %v", c.ModelName, apierr.DetailFromSentinel(e, pricing.ErrPrice)))
		return
	}
	respond(w, 200, map[string]any{"saved": true})
}
func (a *API) deleteModelPrice(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "delete custom model prices") {
		return
	}
	model := r.PathValue("model")
	if e := (pricing.Repository{Store: a.Store}).DeleteCustomPrice(r.Context(), p.User.ID, model); e != nil {
		failMsg(w, r, 404, "custom_model_price_not_found", "httpapi.delete_model_price", fmt.Sprintf("DELETE /api/model-prices/%s failed: %v", model, e))
		return
	}
	respond(w, 200, map[string]any{"deleted": true})
}
func (a *API) nameMappings(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	v, e := (pricing.Repository{Store: a.Store}).NameMappings(r.Context())
	if e != nil {
		failure(w, r, "httpapi.name_mappings", e)
		return
	}
	respond(w, 200, map[string]any{"mappings": v})
}
func (a *API) saveNameMapping(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "save model name mappings") {
		return
	}
	var m pricing.NameMapping
	if !decode(w, r, &m) {
		return
	}
	if e := (pricing.Repository{Store: a.Store}).SaveNameMapping(r.Context(), p.User.ID, m); e != nil {
		failMsg(w, r, 422, "invalid_model_name_mapping", "httpapi.save_name_mapping", fmt.Sprintf("PUT /api/model-name-mappings rejected %q -> %q: %v", m.Source, m.Target, apierr.DetailFromSentinel(e, pricing.ErrPrice)))
		return
	}
	respond(w, 200, m)
}
func (a *API) deleteNameMapping(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "delete model name mappings") {
		return
	}
	src := r.PathValue("source")
	if e := (pricing.Repository{Store: a.Store}).DeleteNameMapping(r.Context(), p.User.ID, src); e != nil {
		failMsg(w, r, 404, "model_name_mapping_not_found", "httpapi.delete_name_mapping", fmt.Sprintf("DELETE /api/model-name-mappings/%s failed: %v", src, e))
		return
	}
	respond(w, 200, map[string]any{"deleted": true})
}
func (a *API) models(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	v, e := (pricing.Repository{Store: a.Store}).Directory(r.Context(), false)
	if e != nil {
		failure(w, r, "httpapi.models", e)
		return
	}
	respond(w, 200, map[string]any{"models": v})
}
func (a *API) priceStatus(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	c, e := (pricing.Repository{Store: a.Store}).Latest(r.Context())
	if e != nil {
		failMsg(w, r, 503, "price_unavailable", "httpapi.price_status", fmt.Sprintf("GET /api/pricing failed loading latest pricing catalog: %v", apierr.DetailFromSentinel(e, pricing.ErrPrice)))
		return
	}
	respond(w, 200, map[string]any{"hash": c.Hash, "source": c.Source, "fetched_at": c.FetchedAt, "age_seconds": c.Age(time.Now()), "stale": c.Age(time.Now()) > 86400})
}
func (a *API) syncPrices(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "sync official pricing catalog") {
		return
	}
	c, e := (pricing.Repository{Store: a.Store}).Sync(r.Context())
	if e != nil {
		failMsg(w, r, 503, "price_sync_failed_last_good_retained", "httpapi.sync_prices", fmt.Sprintf("POST /api/pricing/sync failed (last-good catalog retained): %v", apierr.DetailFromSentinel(e, pricing.ErrPrice)))
		return
	}
	respond(w, 200, map[string]any{"hash": c.Hash, "source": c.Source, "fetched_at": c.FetchedAt})
}
func (a *API) addMapping(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "add verified model mapping") {
		return
	}
	var m pricing.Mapping
	if !decode(w, r, &m) {
		return
	}
	e := (pricing.Repository{Store: a.Store}).AddMappingAs(r.Context(), p.User.ID, m)
	if e != nil {
		failMsg(w, r, 422, "invalid_model_mapping", "httpapi.add_mapping", fmt.Sprintf("POST /api/model-mappings rejected mapping for %q: %v", m.Native, apierr.DetailFromSentinel(e, pricing.ErrPrice)))
		return
	}

	respond(w, 201, m)
}

// Client sessions must retain ordinary-user ownership checks even if the
// underlying account has root privileges in the billing service.
func (a *API) clientOwnsAttempt(w http.ResponseWriter, r *http.Request, p auth.Principal) bool {
	if !p.ClientOnly {
		return true
	}
	attemptID := r.PathValue("id")
	var count int
	if err := a.Store.QueryRow(r.Context(), "SELECT count(*) FROM billing_reservations WHERE attempt_id=? AND user_id=?", attemptID, p.User.ID).Scan(&count); err != nil {
		failure(w, r, "httpapi.client_owns_attempt", err)
		return false
	}
	if count != 1 {
		failMsg(w, r, 403, "forbidden", "httpapi.client_owns_attempt", fmt.Sprintf("Bearer API key user %q does not own attempt %q (or reservation not found)", p.User.Username, attemptID))
		return false
	}
	return true
}
func (a *API) bill(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !a.clientOwnsAttempt(w, r, p) {
		return
	}
	if a.Gateway == nil {
		failMsg(w, r, 503, "credential_key_not_configured", "httpapi.bill", "GET /api/attempts/{id}/bill unavailable because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
		return
	}
	reservation, events, e := a.Gateway.Billing.Bill(r.Context(), p.User.ID, r.PathValue("id"))
	if e != nil {
		failure(w, r, "httpapi.bill", e)
		return
	}
	respond(w, 200, map[string]any{"reservation": reservation, "settlements": events, "output_estimator_version": "text-v1"})
}
func (a *API) cancelAttempt(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !a.clientOwnsAttempt(w, r, p) {
		return
	}
	if a.Gateway == nil {
		failMsg(w, r, 503, "credential_key_not_configured", "httpapi.cancel_attempt", "POST /api/attempts/{id}/cancel unavailable because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
		return
	}
	if e := a.Gateway.Billing.Cancel(r.Context(), p.User.ID, r.PathValue("id")); e != nil {
		failure(w, r, "httpapi.cancel_attempt", e)
		return
	}
	respond(w, 202, map[string]any{"cancel_requested": true})
}

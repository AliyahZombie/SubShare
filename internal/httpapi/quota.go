package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/estimator"
	"github.com/AliyahZombie/SubShare/internal/quota"
)

func (a *API) quotaRoutes() {
	a.handle("GET /api/quota/groups", a.protected(a.quotaGroupHandler("list")))
	a.handle("GET /api/credentials/{id}/quota/groups", a.protected(a.quotaGroupHandler("view")))
	a.handle("GET /api/credentials/{id}/quota/groups/unbound", a.protected(a.quotaGroupHandler("unbound")))
	a.handle("PUT /api/credentials/{id}/quota/groups/{native...}", a.protected(a.quotaGroupHandler("bind")))
	a.handle("DELETE /api/credentials/{id}/quota/groups/{native...}", a.protected(a.quotaGroupHandler("delete")))
	a.handle("POST /api/credentials/{id}/quota/groups/sync", a.protected(a.quotaGroupHandler("sync")))
	a.handle("POST /api/credentials/{id}/quota/reprobe", a.protected(a.quotaGroupHandler("reprobe")))
	a.handle("GET /api/credentials/{id}/quota/history", a.protected(a.quotaHistory))
	a.handle("POST /api/credentials/{id}/quota/sample", a.protected(a.quotaSample))
	a.handle("GET /api/credentials/{id}/quota/estimates", a.protected(a.estimates))
	a.handle("POST /api/credentials/{id}/quota/groups", a.protected(a.quotaGroupHandler("bind")))
	a.handle("GET /api/pool/status", a.protected(a.poolStatus))
	a.handle("GET /api/admin/attempts", a.protected(a.adminAttempts))
	a.handle("GET /api/admin/audit", a.protected(a.adminAudit))
}
func (a *API) adminAudit(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "read admin audit log") {
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil {
			failMsg(w, r, 400, "invalid_page_size", "httpapi.admin_audit", fmt.Sprintf("GET /api/admin/audit query parameter limit=%q is not a valid integer", v))
			return
		}
		limit = n
	}
	if limit < 1 || limit > 200 {
		failMsg(w, r, 400, "invalid_page_size", "httpapi.admin_audit", fmt.Sprintf("GET /api/admin/audit limit=%d must be between 1 and 200", limit))
		return
	}
	before := r.URL.Query().Get("before")
	created, id := int64(0), ""
	if before != "" {
		parts := strings.SplitN(before, ":", 2)
		if len(parts) != 2 || len(parts[1]) < 1 || len(parts[1]) > 128 {
			failMsg(w, r, 400, "invalid_cursor", "httpapi.admin_audit", fmt.Sprintf("GET /api/admin/audit cursor before=%q must be formatted as <unix_seconds>:<event_id>", before))
			return
		}
		var e error
		created, e = strconv.ParseInt(parts[0], 10, 64)
		if e != nil || created < 1 {
			failMsg(w, r, 400, "invalid_cursor", "httpapi.admin_audit", fmt.Sprintf("GET /api/admin/audit cursor timestamp %q must be a positive unix integer", parts[0]))
			return
		}
		id = parts[1]
	}
	q := "SELECT id,actor_id,action,target_id,created_at FROM audit_events WHERE (?='' OR created_at<? OR (created_at=? AND id<?)) ORDER BY created_at DESC,id DESC LIMIT ?"
	rows, e := a.Store.Query(r.Context(), q, before, created, created, id, limit)
	if e != nil {
		failMsg(w, r, 500, "internal_error", "httpapi.admin_audit.query", fmt.Sprintf("GET /api/admin/audit failed querying audit_events: %v", e))
		return
	}
	defer rows.Close()
	events := []map[string]any{}
	for rows.Next() {
		var id, action, target string
		var actor *string
		var at int64
		if e = rows.Scan(&id, &actor, &action, &target, &at); e != nil {
			failMsg(w, r, 500, "internal_error", "httpapi.admin_audit.scan", fmt.Sprintf("GET /api/admin/audit failed scanning audit_events row: %v", e))
			return
		}
		events = append(events, map[string]any{"id": id, "actor_id": actor, "action": action, "target_id": target, "created_at": at})
	}
	if e = rows.Err(); e != nil {
		failMsg(w, r, 500, "internal_error", "httpapi.admin_audit.iter", fmt.Sprintf("GET /api/admin/audit row iteration error: %v", e))
		return
	}
	next := ""
	if len(events) == limit {
		v := events[len(events)-1]
		next = strconv.FormatInt(v["created_at"].(int64), 10) + ":" + v["id"].(string)
	}
	respond(w, 200, map[string]any{"events": events, "next_before": next})
}

func (a *API) adminAttempts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "read all admin gateway attempts") {
		return
	}
	if a.Gateway == nil {
		failMsg(w, r, 503, "credential_key_not_configured", "httpapi.admin_attempts", "GET /api/admin/attempts unavailable because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
		return
	}
	v, e := a.Gateway.AdminAttempts(r.Context())
	if e != nil {
		failMsg(w, r, 500, "internal_error", "httpapi.admin_attempts", fmt.Sprintf("GET /api/admin/attempts query failed: %v", e))
		return
	}
	respond(w, 200, map[string]any{"attempts": v})
}

func (a *API) quotaHistory(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "read credential quota history") {
		return
	}
	if a.Sampler == nil {
		failMsg(w, r, 503, "sampler_unavailable", "httpapi.quota_history", "GET /api/credentials/{id}/quota/history unavailable because quota sampler is not configured")
		return
	}
	before, er := queryInt(r, "before")
	if er != nil {
		failMsg(w, r, 400, "invalid_quota_cursor", "httpapi.quota_history", fmt.Sprintf("GET /api/credentials/{id}/quota/history query parameter before=%q is not a valid int64", r.URL.Query().Get("before")))
		return
	}
	limit := 100
	if x := r.URL.Query().Get("limit"); x != "" {
		limit, er = strconv.Atoi(x)
		if er != nil {
			failMsg(w, r, 400, "invalid_page_size", "httpapi.quota_history", fmt.Sprintf("GET /api/credentials/{id}/quota/history query parameter limit=%q is not a valid integer", x))
			return
		}
	}
	v, e := quota.History(r.Context(), a.Store, r.PathValue("id"), before, limit)
	if e != nil {
		failure(w, r, "httpapi.quota_history", e)
		return
	}
	next := int64(0)
	if len(v) == limit {
		next = v[len(v)-1].Sequence
	}
	respond(w, 200, map[string]any{"observations": v, "next_before": next})
}
func (a *API) quotaSample(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "trigger manual quota sample") {
		return
	}
	if a.Sampler == nil {
		failMsg(w, r, 503, "sampler_unavailable", "httpapi.quota_sample", "POST /api/credentials/{id}/quota/sample unavailable because quota sampler is not configured")
		return
	}
	var in struct {
		Key string `json:"idempotency_key"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	o, e := a.Sampler.Sample(r.Context(), id, in.Key, true)
	if e != nil {
		failMsg(w, r, 409, "sample_rejected_or_in_progress", "httpapi.quota_sample", fmt.Sprintf("POST /api/credentials/%s/quota/sample rejected: %v", id, e))
		return
	}
	respond(w, 200, o)
}
func (a *API) estimates(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !rootOnly(w, r, p, "read credential quota estimates") {
		return
	}
	if a.Estimator == nil {
		failMsg(w, r, 503, "estimator_unavailable", "httpapi.estimates", "GET /api/credentials/{id}/quota/estimates unavailable because estimator repository is not configured")
		return
	}
	f := estimator.Filter{
		Group:      r.URL.Query().Get("group"),
		Limit:      r.URL.Query().Get("limit_id"),
		Window:     r.URL.Query().Get("window"),
		WindowKind: r.URL.Query().Get("window_kind"),
		Mix:        r.URL.Query().Get("mix"),
		Price:      r.URL.Query().Get("price"),
	}
	var err error
	f.From, err = queryInt(r, "from_ms")
	if err != nil {
		failMsg(w, r, 400, "invalid_estimate_filter", "httpapi.estimates", fmt.Sprintf("estimates query parameter from_ms=%q must be an integer millisecond timestamp", r.URL.Query().Get("from_ms")))
		return
	}
	f.To, err = queryInt(r, "to_ms")
	if err != nil {
		failMsg(w, r, 400, "invalid_estimate_filter", "httpapi.estimates", fmt.Sprintf("estimates query parameter to_ms=%q must be an integer millisecond timestamp", r.URL.Query().Get("to_ms")))
		return
	}
	f.Before, err = queryInt(r, "before")
	if err != nil {
		failMsg(w, r, 400, "invalid_estimate_filter", "httpapi.estimates", fmt.Sprintf("estimates query parameter before=%q must be an integer sequence cursor", r.URL.Query().Get("before")))
		return
	}
	if f.From < 0 || f.To < 0 || f.Before < 0 || f.To > 0 && f.From > f.To {
		failMsg(w, r, 400, "invalid_estimate_filter", "httpapi.estimates", fmt.Sprintf("estimates range filter invalid (from_ms=%d, to_ms=%d, before=%d)", f.From, f.To, f.Before))
		return
	}
	f.LimitRows = 100
	if x := r.URL.Query().Get("page_size"); x != "" {
		f.LimitRows, err = strconv.Atoi(x)
		if err != nil {
			failMsg(w, r, 400, "invalid_page_size", "httpapi.estimates", fmt.Sprintf("estimates query parameter page_size=%q is not a valid integer", x))
			return
		}
	}
	id := r.PathValue("id")
	v, e := a.Estimator.List(r.Context(), id, f)
	if e != nil {
		failMsg(w, r, 400, "invalid_estimate_filter", "httpapi.estimates", fmt.Sprintf("estimates list query failed for credential %q: %v", id, e))
		return
	}
	sum, e := a.Estimator.Summary(r.Context(), id, f)
	if e != nil {
		failMsg(w, r, 500, "estimate_summary_failed", "httpapi.estimates", fmt.Sprintf("estimates summary aggregation failed for credential %q: %v", id, e))
		return
	}
	settings, _ := a.Store.Settings(r.Context())
	respond(w, 200, map[string]any{"samples": v, "average": sum, "buckets": sum.Buckets, "base_currency": settings.Currency, "usd_fx_display_only": settings.USDToBase, "meaning": estimator.Meaning, "valuation": "conditional_gateway_observed_usd_base"})
}
func queryInt(r *http.Request, key string) (int64, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return 0, nil
	}
	return strconv.ParseInt(v, 10, 64)
}
func (a *API) poolStatus(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var n int
	if e := a.Store.QueryRow(r.Context(), "SELECT count(*) FROM upstream_credentials WHERE status='active' AND backoff_until<=? AND quota_state<>'exhausted'", time.Now().Unix()).Scan(&n); e != nil {
		failMsg(w, r, 500, "internal_error", "httpapi.pool_status", fmt.Sprintf("GET /api/pool/status credential count query failed: %v", e))
		return
	}
	respond(w, 200, map[string]any{"available_credentials": n, "identity": "anonymous_global_pool", "quota": "not_exposed", "wallet_is_separate": true})
}

package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// Drain rejects new work and reports unready while http.Server drains active
// requests; already committed database mutations are durable before response.
func (a *API) Drain() { a.draining.Store(true) }
func (a *API) healthRoutes() {
	a.handle("GET /healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]string{"status": "ok"}) })
	a.handle("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if a.draining.Load() {
			failMsg(w, r, 503, "draining", "httpapi.readyz", "GET /readyz reported not ready because server is draining for shutdown")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if e := a.Store.Ready(ctx); e != nil {
			failMsg(w, r, 503, "database_not_ready", "httpapi.readyz.store", fmt.Sprintf("GET /readyz database schema/connectivity check failed: %v", e))
			return
		}
		if _, e := a.Store.Settings(ctx); e != nil {
			failMsg(w, r, 503, "database_not_ready", "httpapi.readyz.settings", fmt.Sprintf("GET /readyz installation_config settings query failed: %v", e))
			return
		}
		g, e := a.Store.BillingGroup(ctx, "default")
		if e != nil || g.Multiplier != "1.0" {
			failMsg(w, r, 503, "database_not_ready", "httpapi.readyz.default_group", fmt.Sprintf("GET /readyz default billing group validation failed (multiplier=%q, err=%v)", g.Multiplier, e))
			return
		}
		respond(w, 200, map[string]string{"status": "ready"})
	})
}

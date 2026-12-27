package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/estimator"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/oauthbroker"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

//go:embed all:dist
var spaFS embed.FS

func (u *UI) serveSPA(w http.ResponseWriter, r *http.Request) {
	sub, err := fs.Sub(spaFS, "dist")
	if err != nil {
		http.Error(w, fmt.Sprintf("web console embedded dist filesystem unavailable: %v", err), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	rel := strings.TrimPrefix(r.URL.Path, "/ui")
	rel = strings.TrimPrefix(rel, "/")
	if rel != "" && rel != "index.html" {
		clean := path.Clean("/" + rel)
		clean = strings.TrimPrefix(clean, "/")
		if f, err := sub.Open(clean); err == nil {
			info, statErr := f.Stat()
			f.Close()
			if statErr == nil && !info.IsDir() {
				if strings.HasPrefix(clean, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/" + clean
				http.FileServer(http.FS(sub)).ServeHTTP(w, r2)
				return
			}
		}
	}
	if rel != "" && rel != "index.html" {
		http.NotFound(w, r)
		return
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.Error(w, fmt.Sprintf("web console embedded dist/index.html missing: %v", err), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(index)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func failJSON(w http.ResponseWriter, r *http.Request, status int, code, source, message string) {
	apierr.Write(w, r, status, apierr.Error{
		Code:    code,
		Message: message,
		Source:  source,
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	ct := strings.Split(r.Header.Get("Content-Type"), ";")[0]
	if ct != "application/json" {
		failJSON(w, r, http.StatusUnsupportedMediaType, "json_required", "web.decode", fmt.Sprintf("console endpoint %s %s requires Content-Type \"application/json\" (got %q)", r.Method, r.URL.Path, ct))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		failJSON(w, r, http.StatusBadRequest, "invalid_json", "web.decode", fmt.Sprintf("console endpoint %s %s JSON body decode failed: %v", r.Method, r.URL.Path, err))
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		failJSON(w, r, http.StatusBadRequest, "invalid_json", "web.decode", fmt.Sprintf("console endpoint %s %s JSON body contains trailing tokens", r.Method, r.URL.Path))
		return false
	}
	return true
}

func (u *UI) checkJSONCSRF(w http.ResponseWriter, r *http.Request, p auth.Principal, csrf string) bool {
	if r.Header.Get("Origin") != u.api.Options.Origin {
		failJSON(w, r, http.StatusForbidden, "origin_rejected", "web.csrf", fmt.Sprintf("console mutation %s %s rejected Origin %q (expected %q)", r.Method, r.URL.Path, r.Header.Get("Origin"), u.api.Options.Origin))
		return false
	}
	hdr := r.Header.Get("X-CSRF-Token")
	if hdr == "" || hdr != csrf || !auth.CSRFMatches(hdr, p.CSRFHash) {
		failJSON(w, r, http.StatusForbidden, "csrf_rejected", "web.csrf", fmt.Sprintf("console mutation %s %s failed X-CSRF-Token verification", r.Method, r.URL.Path))
		return false
	}
	return true
}

type apiUserRow struct {
	ID       string       `json:"id"`
	Username string       `json:"username"`
	Role     string       `json:"role"`
	Disabled bool         `json:"disabled"`
	Posted   money.Amount `json:"posted_nanos"`
	Currency string       `json:"currency"`
}

type apiGroupRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Multiplier string `json:"multiplier"`
	Version    int64  `json:"version"`
}

type apiCredRow struct {
	ID             string             `json:"id"`
	Provider       string             `json:"provider"`
	AliasName      string             `json:"alias_name"`
	AliasEmail     string             `json:"alias_email"`
	Subject        string             `json:"subject"`
	GroupID        string             `json:"group_id"`
	Status         string             `json:"status"`
	EgressMode     string             `json:"egress_mode"`
	Version        int64              `json:"version"`
	MaxConcurrency int                `json:"max_concurrency"`
	Priority       int                `json:"priority"`
	BackoffUntil   int64              `json:"backoff_until"`
	QuotaState     string             `json:"quota_state"`
	Models         []string           `json:"models"`
	LatestQuota    *quota.Observation `json:"latest_quota,omitempty"`
}

type apiAuditRow struct {
	Actor  string `json:"actor_id"`
	Action string `json:"action"`
	Target string `json:"target_id"`
	At     int64  `json:"created_at"`
}

func (u *UI) serveJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, csrf, ok := u.principal(w, r)
	if r.URL.Path == "/ui/api/state" && r.Method == http.MethodGet {
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{
				"authenticated": false,
				"registration":  u.api.Options.Registration,
			})
			return
		}
		bal, _ := (&wallet.Service{Store: u.api.Store}).Get(ctx, p.User.ID, p.User.ID)
		var pool int
		_ = u.api.Store.QueryRow(ctx, "SELECT count(*) FROM upstream_credentials WHERE status='active' AND backoff_until<=? AND quota_state<>'exhausted'", time.Now().Unix()).Scan(&pool)
		ledger, _ := (&wallet.Service{Store: u.api.Store}).Ledger(ctx, p.User.ID, p.User.ID, 0, 100)
		if ledger == nil {
			ledger = []wallet.Entry{}
		}
		attempts := []upstream.Attempt{}
		if u.api.Gateway != nil {
			if p.User.Role == "root" {
				if v, err := u.api.Gateway.AdminAttempts(ctx); err == nil && v != nil {
					attempts = v
				}
			} else {
				if v, err := u.api.Gateway.Attempts(ctx, p.User.ID); err == nil && v != nil {
					attempts = v
				}
			}
		}
		resp := map[string]any{
			"authenticated": true,
			"registration":  u.api.Options.Registration,
			"user":          p.User,
			"csrf":          csrf,
			"balance":       bal,
			"pool":          pool,
			"ledger":        ledger,
			"attempts":      attempts,
		}
		if p.User.Role == "root" {
			users := []apiUserRow{}
			rows, e := u.api.Store.Query(ctx, `SELECT u.id,u.username,u.role,u.disabled,COALESCE(w.balance_nanos,0),c.currency
 FROM users u LEFT JOIN wallets w ON w.user_id=u.id
 LEFT JOIN installation_config c ON c.id=1 ORDER BY u.username`)
			if e != nil {
				failJSON(w, r, http.StatusInternalServerError, "users_unavailable", "web.state.users_query", fmt.Sprintf("GET /ui/api/state failed querying users table: %v", e))
				return
			}
			for rows.Next() {
				var x apiUserRow
				var dis int
				if e = rows.Scan(&x.ID, &x.Username, &x.Role, &dis, &x.Posted, &x.Currency); e != nil {
					rows.Close()
					failJSON(w, r, http.StatusInternalServerError, "users_unavailable", "web.state.users_scan", fmt.Sprintf("GET /ui/api/state failed scanning user row: %v", e))
					return
				}
				x.Disabled = dis != 0
				users = append(users, x)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				failJSON(w, r, http.StatusInternalServerError, "users_unavailable", "web.state.users_iter", fmt.Sprintf("GET /ui/api/state users row iteration failed: %v", err))
				return
			}
			groups := []apiGroupRow{}
			rows, e = u.api.Store.Query(ctx, "SELECT id,name,multiplier,version FROM billing_groups ORDER BY id")
			if e == nil {
				for rows.Next() {
					var x apiGroupRow
					if rows.Scan(&x.ID, &x.Name, &x.Multiplier, &x.Version) == nil {
						groups = append(groups, x)
					}
				}
				rows.Close()
			}
			audit := []apiAuditRow{}
			rows, e = u.api.Store.Query(ctx, "SELECT COALESCE(actor_id,''),action,target_id,created_at FROM audit_events ORDER BY created_at DESC,id DESC LIMIT 100")
			if e == nil {
				for rows.Next() {
					var x apiAuditRow
					if rows.Scan(&x.Actor, &x.Action, &x.Target, &x.At) == nil {
						audit = append(audit, x)
					}
				}
				rows.Close()
			}
			creds := []apiCredRow{}
			if u.api.Credentials != nil {
				if cs, err := u.api.Credentials.List(ctx, p.User.ID); err == nil {
					for _, c := range cs {
						models := c.Models
						if models == nil {
							models = []string{}
						}
						var latestQuota *quota.Observation
						if obs, qErr := quota.History(ctx, u.api.Store, c.ID, 0, 1); qErr == nil && len(obs) > 0 {
							o := obs[0]
							latestQuota = &o
						}
						creds = append(creds, apiCredRow{
							ID:             c.ID,
							Provider:       c.Provider,
							AliasName:      c.AliasName,
							AliasEmail:     c.AliasEmail,
							Subject:        c.Subject,
							GroupID:        c.GroupID,
							Status:         c.Status,
							EgressMode:     c.EgressMode,
							Version:        c.Version,
							MaxConcurrency: c.MaxConcurrency,
							Priority:       c.Priority,
							BackoffUntil:   c.BackoffUntil,
							QuotaState:     c.QuotaState,
							Models:         models,
							LatestQuota:    latestQuota,
						})
					}
				}
			}
			resp["users"] = users
			resp["groups"] = groups
			resp["audit"] = audit
			resp["credentials"] = creds
			resp["oauth_available"] = u.oauth != nil
			resp["sampler_available"] = u.api.Sampler != nil
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if !ok {
		failJSON(w, r, http.StatusUnauthorized, "unauthorized", "web.auth", fmt.Sprintf("console endpoint %s %s requires an authenticated browser cookie session", r.Method, r.URL.Path))
		return
	}
	if (r.Method == http.MethodPost || r.Method == http.MethodDelete || r.Method == http.MethodPut) && !u.checkJSONCSRF(w, r, p, csrf) {
		return
	}

	if action := map[string]string{"GET /ui/api/quota-groups": "view", "POST /ui/api/quota-group": "bind", "DELETE /ui/api/quota-group": "delete", "POST /ui/api/quota-groups/sync": "sync", "POST /ui/api/quota-groups/reprobe": "reprobe"}[r.Method+" "+r.URL.Path]; action != "" {
		if p.User.Role != "root" {
			failJSON(w, r, 403, "forbidden", "web.quota_groups", fmt.Sprintf("root role required for console quota-groups action %q (user %q has role %q)", action, p.User.Username, p.User.Role))
			return
		}
		var in httpapi.QuotaGroupInput
		if r.Method == "GET" {
			in.Credential = r.URL.Query().Get("id")
		} else if !decodeJSON(w, r, &in) {
			return
		}
		v, e := u.api.QuotaGroupAction(ctx, p, action, in)
		if e != nil {
			status, code, msg := httpapi.QuotaGroupError(e)
			failJSON(w, r, status, code, "web.quota_groups."+action, msg)
			return
		}
		writeJSON(w, 200, v)
		return
	}
	switch {
	case r.URL.Path == "/ui/api/users" && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.create_user", fmt.Sprintf("root role required for POST /ui/api/users (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		user, err := u.api.Auth.CreateUser(ctx, p.User.ID, body.Username, body.Password)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrConflict):
				failJSON(w, r, 409, "conflict", "web.create_user", apierr.DetailFromSentinel(err, auth.ErrConflict))
			case errors.Is(err, auth.ErrInput):
				failJSON(w, r, 400, "invalid_input", "web.create_user", apierr.DetailFromSentinel(err, auth.ErrInput))
			case errors.Is(err, auth.ErrForbidden):
				failJSON(w, r, 403, "forbidden", "web.create_user", apierr.DetailFromSentinel(err, auth.ErrForbidden))
			default:
				failJSON(w, r, 500, "internal_error", "web.create_user", fmt.Sprintf("POST /ui/api/users failed creating user %q: %v", body.Username, err))
			}
			return
		}
		writeJSON(w, http.StatusCreated, user)

	case r.URL.Path == "/ui/api/quota" && r.Method == http.MethodGet:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.quota", fmt.Sprintf("root role required for GET /ui/api/quota (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		id := r.URL.Query().Get("id")
		before, err := parseOptionalInt64(r.URL.Query().Get("before"))
		if err != nil || before < 0 {
			failJSON(w, r, http.StatusBadRequest, "invalid_quota_cursor", "web.quota", fmt.Sprintf("GET /ui/api/quota query parameter before=%q must be a non-negative integer", r.URL.Query().Get("before")))
			return
		}
		limit := 30
		if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
			v, parseErr := strconv.Atoi(rawLimit)
			if parseErr != nil || v < 1 || v > 200 {
				failJSON(w, r, http.StatusBadRequest, "invalid_page_size", "web.quota", fmt.Sprintf("GET /ui/api/quota query parameter limit=%q must be between 1 and 200", rawLimit))
				return
			}
			limit = v
		}
		fetchLimit := limit
		if limit < 200 {
			fetchLimit = limit + 1
		}
		obs, err := quota.History(ctx, u.api.Store, id, before, fetchLimit)
		if err != nil {
			failJSON(w, r, http.StatusBadRequest, "quota_history_failed", "web.quota", fmt.Sprintf("GET /ui/api/quota failed reading quota history for credential %q: %v", id, err))
			return
		}
		if obs == nil {
			obs = []quota.Observation{}
		}
		hasMore := false
		if limit < 200 && len(obs) > limit {
			hasMore = true
			obs = obs[:limit]
		} else if limit == 200 && len(obs) == 200 {
			hasMore = true
		}
		nextBefore := int64(0)
		if hasMore && len(obs) > 0 {
			nextBefore = obs[len(obs)-1].Sequence
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"observations": obs,
			"next_before":  nextBefore,
			"has_more":     hasMore,
		})

	case r.URL.Path == "/ui/api/estimates" && r.Method == http.MethodGet:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.estimates", fmt.Sprintf("root role required for GET /ui/api/estimates (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		id := r.URL.Query().Get("id")
		before, err := parseOptionalInt64(r.URL.Query().Get("before"))
		if err != nil || before < 0 {
			failJSON(w, r, http.StatusBadRequest, "invalid_estimate_filter", "web.estimates", fmt.Sprintf("GET /ui/api/estimates query parameter before=%q must be a non-negative integer", r.URL.Query().Get("before")))
			return
		}
		limit := 20
		if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
			v, parseErr := strconv.Atoi(rawLimit)
			if parseErr != nil || v < 1 || v > 200 {
				failJSON(w, r, http.StatusBadRequest, "invalid_page_size", "web.estimates", fmt.Sprintf("GET /ui/api/estimates query parameter limit=%q must be between 1 and 200", rawLimit))
				return
			}
			limit = v
		}
		validOnlyParam := r.URL.Query().Get("valid_only")
		validOnly := validOnlyParam == "1" || strings.EqualFold(validOnlyParam, "true")
		filter := estimator.Filter{
			Group:      r.URL.Query().Get("group"),
			Limit:      r.URL.Query().Get("limit_id"),
			WindowKind: r.URL.Query().Get("window_kind"),
			Before:     before,
			LimitRows:  limit,
		}
		report := estimator.UIReport{
			Samples:         []estimator.UISample{},
			Summary:         estimator.Summary{Buckets: []estimator.BucketSummary{}, Meaning: estimator.Meaning},
			Buckets:         []estimator.BucketSummary{},
			ExclusionCounts: map[string]int{},
			ValidPoints:     []estimator.UISample{},
		}
		if u.api.Estimator != nil {
			if rpt, rptErr := u.api.Estimator.UIReportFiltered(ctx, id, filter, validOnly); rptErr == nil {
				report = rpt
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"samples":          report.Samples,
			"next_before":      report.NextBefore,
			"has_more":         report.HasMore,
			"n":                report.Summary.N,
			"total":            report.Total,
			"mean":             report.Summary.Mean,
			"pooled_value_usd": report.Summary.PooledValueUSD,
			"variance":         report.Summary.Variance,
			"buckets":          report.Buckets,
			"summary":          report.Summary,
			"exclusion_counts": report.ExclusionCounts,
			"valid_points":     report.ValidPoints,
		})

	case r.URL.Path == "/ui/api/group" && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.group", fmt.Sprintf("root role required for POST /ui/api/group (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		var body struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			Multiplier string `json:"multiplier"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if _, err := money.Positive(body.Multiplier); err != nil {
			failJSON(w, r, http.StatusBadRequest, "invalid_multiplier", "web.group", fmt.Sprintf("POST /ui/api/group rejected multiplier %q: %v", body.Multiplier, err))
			return
		}
		id, name, m := strings.TrimSpace(body.ID), strings.TrimSpace(body.Name), body.Multiplier
		if id == "" || name == "" || id == "default" || len(id) > 128 || len(name) > 128 || strings.ContainsAny(id+name, "\r\n\x00") {
			failJSON(w, r, http.StatusBadRequest, "invalid_group", "web.group", fmt.Sprintf("POST /ui/api/group rejected group id=%q name=%q (non-empty, non-default, <=128 safe chars required)", id, name))
			return
		}
		err := u.api.Store.Write(ctx, func(tx *store.Tx) error {
			var v int64
			err := tx.Row(ctx, "SELECT version FROM billing_groups WHERE id=?", id).Scan(&v)
			if err == nil {
				_, err = tx.Exec(ctx, "UPDATE billing_groups SET name=?,multiplier=?,version=version+1 WHERE id=?", name, m, id)
			} else {
				_, err = tx.Exec(ctx, "INSERT INTO billing_groups(id,name,multiplier,version) VALUES(?,?,?,1)", id, name, m)
			}
			if err != nil {
				return err
			}
			return auth.Audit(ctx, tx, p.User.ID, "billing_group_saved", id, time.Now().Unix())
		})
		if err != nil {
			failJSON(w, r, http.StatusBadRequest, "group_save_failed", "web.group", fmt.Sprintf("POST /ui/api/group failed saving billing group %q: %v", id, err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	case r.URL.Path == "/ui/api/credential" && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.credential", fmt.Sprintf("root role required for POST /ui/api/credential (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		if u.api.Credentials == nil {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.credential", "POST /ui/api/credential unavailable because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
			return
		}
		var body struct {
			ID             string    `json:"id"`
			Version        int64     `json:"version"`
			AliasName      string    `json:"alias_name"`
			AliasEmail     string    `json:"alias_email"`
			GroupID        string    `json:"group_id"`
			Status         string    `json:"status"`
			EgressMode     string    `json:"egress_mode"`
			ProxyURL       string    `json:"proxy_url"`
			MaxConcurrency *int      `json:"max_concurrency"`
			Priority       *int      `json:"priority"`
			Models         *[]string `json:"models"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		c, err := u.api.Credentials.Get(ctx, body.ID)
		if err != nil {
			failJSON(w, r, http.StatusNotFound, "credential_unavailable", "web.credential", fmt.Sprintf("POST /ui/api/credential could not load credential %q: %v", body.ID, err))
			return
		}
		if body.Version != 0 && c.Version != body.Version {
			failJSON(w, r, http.StatusConflict, "metadata_save_failed", "web.credential", fmt.Sprintf("POST /ui/api/credential version conflict on %q (submitted v%d, current v%d)", body.ID, body.Version, c.Version))
			return
		}
		c.AliasName = strings.TrimSpace(body.AliasName)
		c.AliasEmail = strings.TrimSpace(body.AliasEmail)
		c.GroupID = body.GroupID
		c.Status = body.Status
		if body.MaxConcurrency != nil {
			c.MaxConcurrency = *body.MaxConcurrency
		}
		if body.Priority != nil {
			c.Priority = *body.Priority
		}
		if body.Models != nil {
			c.Models = *body.Models
		}
		if body.EgressMode != "" {
			c.EgressMode = body.EgressMode
		}
		saved, err := u.api.Credentials.Save(ctx, p.User.ID, body.ID, upstream.CredentialInput{Credential: c, Secret: upstream.Secret{ProxyURL: body.ProxyURL}})
		if err != nil {
			failJSON(w, r, http.StatusBadRequest, "metadata_save_failed", "web.credential", fmt.Sprintf("POST /ui/api/credential save failed for %q: %v", body.ID, err))
			return
		}
		writeJSON(w, http.StatusOK, saved)

	case r.URL.Path == "/ui/api/credentials/batch" && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.credentials_batch", fmt.Sprintf("root role required for POST /ui/api/credentials/batch (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		if u.api.Credentials == nil {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.credentials_batch", "POST /ui/api/credentials/batch unavailable because SUBSHARE_CREDENTIAL_KEY_FILE is not configured")
			return
		}
		var body struct {
			Action  string   `json:"action"`
			IDs     []string `json:"ids"`
			GroupID string   `json:"group_id"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if len(body.IDs) == 0 || len(body.IDs) > 100 {
			failJSON(w, r, http.StatusBadRequest, "invalid_input", "web.credentials_batch", "batch operation requires 1 to 100 credential IDs")
			return
		}
		if body.Action != "enable" && body.Action != "disable" && body.Action != "set_group" {
			failJSON(w, r, http.StatusBadRequest, "invalid_input", "web.credentials_batch", fmt.Sprintf("unsupported batch action %q", body.Action))
			return
		}
		if body.Action == "set_group" && strings.TrimSpace(body.GroupID) == "" {
			failJSON(w, r, http.StatusBadRequest, "invalid_input", "web.credentials_batch", "group_id is required for set_group action")
			return
		}
		updated := 0
		failed := []string{}
		for _, id := range body.IDs {
			c, err := u.api.Credentials.Get(ctx, id)
			if err != nil || c.Status == "revoked" {
				failed = append(failed, id)
				continue
			}
			switch body.Action {
			case "enable":
				c.Status = "active"
			case "disable":
				c.Status = "disabled"
			case "set_group":
				c.GroupID = strings.TrimSpace(body.GroupID)
			}
			if _, err := u.api.Credentials.Save(ctx, p.User.ID, id, upstream.CredentialInput{Credential: c}); err != nil {
				failed = append(failed, id)
				continue
			}
			updated++
		}
		writeJSON(w, http.StatusOK, map[string]any{"updated": updated, "failed": failed})

	case r.URL.Path == "/ui/api/sample" && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.sample", fmt.Sprintf("root role required for POST /ui/api/sample (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		if u.api.Sampler == nil {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.sample", "POST /ui/api/sample unavailable because quota sampler is not configured")
			return
		}
		var body struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		o, err := u.api.Sampler.Sample(ctx, body.ID, body.Key, true)
		if err != nil {
			failJSON(w, r, http.StatusConflict, "quota_sample_failed", "web.sample", fmt.Sprintf("POST /ui/api/sample failed for credential %q: %v", body.ID, err))
			return
		}
		writeJSON(w, http.StatusOK, o)

	case r.URL.Path == "/ui/api/oauth/start" && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.oauth_start", fmt.Sprintf("root role required for POST /ui/api/oauth/start (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		if u.oauth == nil {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.oauth_start", "POST /ui/api/oauth/start unavailable because web OAuth manager failed initialization or keyring is missing")
			return
		}
		var body struct {
			Alias      string   `json:"alias"`
			AliasEmail string   `json:"alias_email"`
			Group      string   `json:"group"`
			Egress     string   `json:"egress"`
			ProxyURL   string   `json:"proxy_url"`
			Models     []string `json:"models"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		o := oauthbroker.ImportOptions{
			Actor:      p.User.ID,
			Group:      body.Group,
			Alias:      strings.TrimSpace(body.Alias),
			AliasEmail: strings.TrimSpace(body.AliasEmail),
			Egress:     body.Egress,
			ProxyURL:   body.ProxyURL,
			Models:     body.Models,
		}
		if o.Egress == "direct" {
			o.ProxyURL = ""
		}
		job, err := u.oauth.Start(ctx, p.User.ID, p.SessionID, o)
		if err != nil {
			failJSON(w, r, http.StatusBadRequest, "oauth_start_failed", "web.oauth_start", fmt.Sprintf("POST /ui/api/oauth/start rejected import for alias %q: %v", o.Alias, err))
			return
		}
		if err = u.api.Store.Write(ctx, func(tx *store.Tx) error {
			return auth.Audit(ctx, tx, p.User.ID, "native_oauth_started", job.ID, time.Now().Unix())
		}); err != nil {
			_ = job.Cancel(p.User.ID, p.SessionID)
			failJSON(w, r, http.StatusServiceUnavailable, "oauth_start_failed", "web.oauth_start.audit", fmt.Sprintf("POST /ui/api/oauth/start failed writing audit event for job %s: %v", job.ID, err))
			return
		}
		state, authURL := job.Snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"id": job.ID, "state": state, "url": authURL})

	case r.URL.Path == "/ui/api/oauth" && r.Method == http.MethodGet:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.oauth_status", fmt.Sprintf("root role required for GET /ui/api/oauth (user %q has role %q)", p.User.Username, p.User.Role))
			return
		}
		if u.oauth == nil {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.oauth_status", "GET /ui/api/oauth unavailable because web OAuth manager is not initialized")
			return
		}
		jobID := r.URL.Query().Get("id")
		job, found := u.oauth.Get(jobID, p.User.ID, p.SessionID)
		if !found {
			failJSON(w, r, http.StatusNotFound, "oauth_job_unavailable", "web.oauth_status", fmt.Sprintf("GET /ui/api/oauth job %q not found, expired, or owned by another session", jobID))
			return
		}
		state, authURL := job.Snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"id": job.ID, "state": state, "url": authURL})

	case (r.URL.Path == "/ui/api/oauth/code" || r.URL.Path == "/ui/api/oauth/cancel") && r.Method == http.MethodPost:
		if p.User.Role != "root" {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.oauth_action", fmt.Sprintf("root role required for POST %s (user %q has role %q)", r.URL.Path, p.User.Username, p.User.Role))
			return
		}
		if u.oauth == nil {
			failJSON(w, r, http.StatusForbidden, "forbidden", "web.oauth_action", fmt.Sprintf("POST %s unavailable because web OAuth manager is not initialized", r.URL.Path))
			return
		}
		var body struct {
			ID   string `json:"id"`
			Code string `json:"code"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		job, found := u.oauth.Get(body.ID, p.User.ID, p.SessionID)
		if !found {
			failJSON(w, r, http.StatusNotFound, "oauth_job_unavailable", "web.oauth_action", fmt.Sprintf("POST %s job %q not found, expired, or owned by another session", r.URL.Path, body.ID))
			return
		}
		var err error
		if r.URL.Path == "/ui/api/oauth/code" {
			err = job.SubmitCode(body.Code, p.User.ID, p.SessionID)
		} else {
			err = job.Cancel(p.User.ID, p.SessionID)
		}
		if err != nil {
			failJSON(w, r, http.StatusConflict, "oauth_action_rejected", "web.oauth_action", fmt.Sprintf("POST %s rejected for job %q: %v", r.URL.Path, body.ID, err))
			return
		}
		state, authURL := job.Snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"id": job.ID, "state": state, "url": authURL})

	default:
		failJSON(w, r, http.StatusNotFound, "not_found", "web.router", fmt.Sprintf("console JSON route %s %s is not registered", r.Method, r.URL.Path))
	}
}

func parseOptionalInt64(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	return strconv.ParseInt(raw, 10, 64)
}

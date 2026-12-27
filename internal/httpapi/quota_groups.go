package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/estimator"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
)

type QuotaGroupInput struct {
	Credential string `json:"credential_id"`
	Native     string `json:"native"`
	Group      string `json:"quota_group"`
	Evidence   string `json:"evidence,omitempty"`
	Force      bool   `json:"force,omitempty"`
}

var ErrSamplerUnavailable = errors.New("sampler_unavailable")

func (a *API) QuotaGroupAction(ctx context.Context, p auth.Principal, action string, in QuotaGroupInput) (any, error) {
	if p.User.Role != "root" {
		return nil, fmt.Errorf("%w: root role required for quota group action %q (current role: %q)", auth.ErrForbidden, action, p.User.Role)
	}
	if !quota.ValidID(in.Credential) && !(action == "list" && in.Credential == "") {
		return nil, fmt.Errorf("%w: invalid credential_id %q for quota group action %q", auth.ErrInput, in.Credential, action)
	}
	if len(in.Evidence) > 1000 || (in.Native != "" && !quota.ValidNative(in.Native)) || (in.Group != "" && !quota.ValidGroup(in.Group)) {
		return nil, fmt.Errorf("%w: invalid native model (%q), quota_group (%q), or evidence length (%d) for action %q", auth.ErrInput, in.Native, in.Group, len(in.Evidence), action)
	}
	if action != "list" {
		var n int
		if e := a.Store.QueryRow(ctx, "SELECT count(*) FROM upstream_credentials WHERE id=?", in.Credential).Scan(&n); e != nil {
			return nil, e
		}
		if n == 0 {
			return nil, fmt.Errorf("%w: credential %q not found for quota group action %q", auth.ErrNotFound, in.Credential, action)
		}
	}
	repo := quota.Bindings{Store: a.Store}
	switch action {
	case "list":
		return repo.List(ctx, in.Credential)
	case "view", "unbound":
		v, e := repo.View(ctx, in.Credential)
		if e != nil {
			return nil, e
		}
		var summary any
		var samples any
		buckets := []estimator.BucketSummary{}
		if a.Estimator != nil {
			report, e := a.Estimator.UIReport(ctx, in.Credential, 0, 20, false)
			if e != nil {
				return nil, e
			}
			summary = report.Summary
			samples = report.Samples
			if report.Buckets != nil {
				buckets = report.Buckets
			}
		}
		return map[string]any{
			"credential_id":    v.Credential,
			"bindings":         v.Bindings,
			"pending":          v.Pending,
			"unbound":          v.Unbound,
			"available_groups": v.Available,
			"observation":      v.Observation,
			"estimate_summary": summary,
			"estimate_buckets": buckets,
			"estimates":        samples,
		}, nil
	case "bind", "delete":
		b, e := repo.Manual(ctx, p.User.ID, in.Credential, in.Native, in.Group, action == "bind")
		if e != nil {
			return nil, e
		}
		a.refreshEstimates(ctx, in.Credential)
		return b, nil
	case "sync", "reprobe":
		// Recheck authority before performing an upstream probe or force-rebinding tombstones.
		e := a.Store.Write(ctx, func(tx *store.Tx) error {
			if e := auth.AssertRoot(ctx, tx, p.User.ID); e != nil {
				return e
			}
			return auth.Audit(ctx, tx, p.User.ID, "quota_groups_"+action, in.Credential, time.Now().Unix())
		})
		if e != nil {
			return nil, e
		}
		var observation *quota.Observation
		if action == "reprobe" {
			if a.Sampler == nil {
				return nil, fmt.Errorf("%w: quota group reprobe for credential %q requires configured sampler", ErrSamplerUnavailable, in.Credential)
			}
			o, e := a.Sampler.Sample(ctx, in.Credential, "reprobe:"+store.ID(), true)
			if e != nil {
				return nil, e
			}
			observation = &o
			if o.Status != "success" {
				return map[string]any{"observation": o, "sampling_status": o.Status, "summary": quota.SyncResult{Items: []quota.SyncItem{}}}, nil
			}
		}
		var result quota.SyncResult
		if observation != nil && observation.AutoGroups != nil && !in.Force {
			result = *observation.AutoGroups
		} else {
			result, e = repo.Sync(ctx, in.Credential, in.Force)
			if e != nil {
				return nil, e
			}
			if result.Bound+result.Pending > 0 {
				a.refreshEstimates(ctx, in.Credential)
			}
		}
		return map[string]any{"observation": observation, "sampling_status": "success", "summary": result}, nil
	}
	return nil, fmt.Errorf("%w: unrecognized quota group action %q", auth.ErrInput, action)
}
func (a *API) refreshEstimates(ctx context.Context, id string) {
	if a.Estimator != nil {
		if err := a.Estimator.Refresh(ctx, id); err != nil {
			slog.Warn("quota estimator refresh failed", "error_code", "estimate_refresh_failed", "credential_id", id, "error", err)
		}
	}
}
func QuotaGroupError(e error) (int, string, string) {
	switch {
	case errors.Is(e, quota.ErrNotObserved):
		return 422, "quota_group_not_observed", apierr.DetailFromSentinel(e, quota.ErrNotObserved)
	case errors.Is(e, quota.ErrUnproven):
		return 409, "quota_group_unproven", apierr.DetailFromSentinel(e, quota.ErrUnproven)
	case errors.Is(e, quota.ErrBusy):
		return 409, "sample_rejected_or_in_progress", apierr.DetailFromSentinel(e, quota.ErrBusy)
	case errors.Is(e, quota.ErrFence):
		return 409, "sample_rejected_or_in_progress", apierr.DetailFromSentinel(e, quota.ErrFence)
	case errors.Is(e, auth.ErrForbidden):
		return 403, "forbidden", apierr.DetailFromSentinel(e, auth.ErrForbidden)
	case errors.Is(e, auth.ErrInput):
		return 400, "invalid_input", apierr.DetailFromSentinel(e, auth.ErrInput)
	case errors.Is(e, auth.ErrNotFound):
		return 404, "not_found", apierr.DetailFromSentinel(e, auth.ErrNotFound)
	case errors.Is(e, ErrSamplerUnavailable):
		return 503, "sampler_unavailable", apierr.DetailFromSentinel(e, ErrSamplerUnavailable)
	}
	return 500, "internal_error", fmt.Sprintf("quota group operation failed: %v", e)
}
func (a *API) quotaGroupHandler(action string) func(http.ResponseWriter, *http.Request, auth.Principal) {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		if !rootOnly(w, r, p, "execute quota group action "+action) {
			return
		}
		in := QuotaGroupInput{Credential: r.PathValue("id")}
		if r.Method != "GET" {
			if !(r.Method == "DELETE" && r.ContentLength == 0) && !decode(w, r, &in) {
				return
			}
			if r.PathValue("id") != "" {
				in.Credential = r.PathValue("id")
			}
			if n := r.PathValue("native"); n != "" {
				if in.Native != "" && in.Native != n {
					failMsg(w, r, 400, "invalid_input", "httpapi.quota_groups", fmt.Sprintf("JSON body native=%q conflicts with URL path native=%q", in.Native, n))
					return
				}
				in.Native = n
			}
		}
		if action == "list" {
			in.Credential = r.URL.Query().Get("credential_id")
		}
		v, e := a.QuotaGroupAction(r.Context(), p, action, in)
		if e != nil {
			status, code, msg := QuotaGroupError(e)
			failMsg(w, r, status, code, "httpapi.quota_groups."+action, msg)
			return
		}
		status := 200
		if action == "bind" {
			status = 201
		}
		respond(w, status, v)
	}
}

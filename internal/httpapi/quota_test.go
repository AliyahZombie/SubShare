package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

func TestQuotaAPISeparation(t *testing.T) {
	f := setup(t, "sqlite")
	root := browserHeaders(t, f, "root")
	user := browserHeaders(t, f, "alice")
	r := request(t, f.api, "GET", "/api/credentials/synthetic/quota/estimates", nil, root)
	expect(t, r, 200)
	body := r.Body.String()
	if !containsAll(body, `"n":0`, `"mean_usd":null`, `"population_variance_usd_squared":null`, `conditional_gateway_observed_usd_base`, `not subscription price`) {
		t.Fatal("empty estimate semantics", body)
	}
	expect(t, request(t, f.api, "GET", "/api/credentials/synthetic/quota/estimates", nil, user), 403)
	r = request(t, f.api, "GET", "/api/pool/status", nil, user)
	expect(t, r, 200)
	if strings.Contains(r.Body.String(), "alias@example") || strings.Contains(r.Body.String(), "credential_id") || strings.Contains(r.Body.String(), "quota_group") {
		t.Fatal("anonymous pool leaked identity/quota", r.Body.String())
	}
	expect(t, request(t, f.api, "GET", "/api/credentials/synthetic/quota/history", nil, user), 403)
	r = request(t, f.api, "POST", "/api/credentials/synthetic/quota/sample", map[string]any{"idempotency_key": "fixture-manual-key"}, root)
	expect(t, r, 503)
	r = request(t, f.api, "GET", "/api/credentials/synthetic/quota/estimates?from_ms=bad", nil, root)
	expect(t, r, 400)
	r = request(t, f.api, "GET", "/api/credentials/synthetic/quota/estimates?from_ms=2&to_ms=1", nil, root)
	expect(t, r, 400)
}

func TestAdminAuditRBACAndStableCursor(t *testing.T) {
	f := setup(t, "sqlite")
	root := browserHeaders(t, f, "root")
	user := browserHeaders(t, f, "alice")
	for i := 0; i < 3; i++ {
		if e := f.store.Write(context.Background(), func(tx *store.Tx) error {
			return auth.Audit(context.Background(), tx, f.root.ID, "fixture_action", "target", 100)
		}); e != nil {
			t.Fatal(e)
		}
	}
	r := request(t, f.api, "GET", "/api/admin/audit?limit=2", nil, root)
	expect(t, r, 200)
	var first struct {
		Events []struct {
			ID string `json:"id"`
			At int64  `json:"created_at"`
		} `json:"events"`
		Next string `json:"next_before"`
	}
	if e := json.Unmarshal(r.Body.Bytes(), &first); e != nil {
		t.Fatal(e)
	}
	if len(first.Events) != 2 || first.Next == "" {
		t.Fatal(first)
	}
	r = request(t, f.api, "GET", "/api/admin/audit?limit=2&before="+url.QueryEscape(first.Next), nil, root)
	expect(t, r, 200)
	var second struct {
		Events []struct {
			ID string `json:"id"`
		} `json:"events"`
	}
	if e := json.Unmarshal(r.Body.Bytes(), &second); e != nil {
		t.Fatal(e)
	}
	if len(second.Events) != 2 || second.Events[0].ID == first.Events[0].ID || second.Events[0].ID == first.Events[1].ID || second.Events[1].ID == first.Events[0].ID || second.Events[1].ID == first.Events[1].ID {
		t.Fatal("duplicate or skipped timestamp cursor", first, second)
	}
	expect(t, request(t, f.api, "GET", "/api/admin/audit", nil, user), 403)
}
func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

func TestQuotaEstimatesWindowKindAndBuckets(t *testing.T) {
	f := setup(t, "sqlite")
	root := browserHeaders(t, f, "root")
	f.api.Credentials = &upstream.Repository{Store: f.store, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32)}}}
	c, err := f.api.Credentials.Save(context.Background(), f.root.ID, "", upstream.CredentialInput{
		Credential: upstream.Credential{Provider: "agy", Status: "active", AliasEmail: "est@example.invalid", AliasName: "Est", EgressMode: "direct", Models: []string{"gemini-3-pro"}, MaxConcurrency: 1},
		Secret:     upstream.Secret{AccessToken: "fictional"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wkJSON := `{"credential_id":"` + c.ID + `","quota_group":"Gemini Models","limit_id":"gemini-weekly","window_kind":"weekly","window_id":"2030-01-07T00:00:00Z","From":"o1","To":"o2","from_at_ms":1000,"observed_at_ms":2000,"delta_u":"1/10","usd_base":"12","window_value_usd":"120","unit_value_usd":"120","exclusion_reason":"","model_mix":"gemini-3-pro@1","price_version":"v1","sources":[]}`
	h5JSON := `{"credential_id":"` + c.ID + `","quota_group":"Gemini Models","limit_id":"gemini-5h","window_kind":"5h","window_id":"2030-01-01T05:00:00Z","From":"o1","To":"o2","from_at_ms":1000,"observed_at_ms":2000,"delta_u":"1/4","usd_base":"6","window_value_usd":"24","unit_value_usd":"24","exclusion_reason":"","model_mix":"gemini-3-pro@1","price_version":"v1","sources":[]}`
	if _, err := f.store.DB.Exec(f.store.SQL(`INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES('pk-w',?,'Gemini Models','gemini-weekly','2030-01-07T00:00:00Z',2000,?),('pk-h',?,'Gemini Models','gemini-5h','2030-01-01T05:00:00Z',2000,?)`), c.ID, wkJSON, c.ID, h5JSON); err != nil {
		t.Fatal(err)
	}

	// Unfiltered: both buckets returned separately, average.pooled_value_usd is null (never mixes weekly + 5h).
	r := request(t, f.api, "GET", "/api/credentials/"+c.ID+"/quota/estimates", nil, root)
	expect(t, r, 200)
	var allResp struct {
		Average struct {
			N              int     `json:"n"`
			Mean           *string `json:"mean_usd"`
			PooledValueUSD *string `json:"pooled_value_usd"`
			Buckets        []struct {
				WindowKind     string `json:"window_kind"`
				PooledValueUSD string `json:"pooled_value_usd"`
			} `json:"buckets"`
		} `json:"average"`
		Buckets []struct {
			WindowKind     string `json:"window_kind"`
			PooledValueUSD string `json:"pooled_value_usd"`
		} `json:"buckets"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &allResp); err != nil {
		t.Fatal(err)
	}
	if allResp.Average.N != 2 || allResp.Average.Mean != nil || allResp.Average.PooledValueUSD != nil || len(allResp.Buckets) != 2 || allResp.Buckets[0].WindowKind != "weekly" || allResp.Buckets[0].PooledValueUSD != "120" || allResp.Buckets[1].WindowKind != "5h" || allResp.Buckets[1].PooledValueUSD != "24" {
		t.Fatalf("unexpected unfiltered estimates response: %+v", allResp)
	}

	// Filtered by window_kind=weekly: narrows to 1 bucket and sets pooled_value_usd=120.
	r = request(t, f.api, "GET", "/api/credentials/"+c.ID+"/quota/estimates?window_kind=weekly", nil, root)
	expect(t, r, 200)
	var wkResp struct {
		Average struct {
			N              int     `json:"n"`
			PooledValueUSD *string `json:"pooled_value_usd"`
		} `json:"average"`
		Buckets []struct {
			WindowKind     string `json:"window_kind"`
			PooledValueUSD string `json:"pooled_value_usd"`
		} `json:"buckets"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &wkResp); err != nil {
		t.Fatal(err)
	}
	if wkResp.Average.N != 1 || wkResp.Average.PooledValueUSD == nil || *wkResp.Average.PooledValueUSD != "120" || len(wkResp.Buckets) != 1 || wkResp.Buckets[0].WindowKind != "weekly" {
		t.Fatalf("unexpected weekly estimates response: %+v", wkResp)
	}
}

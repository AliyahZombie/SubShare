package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/billing"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

func checkCancelAPI(t *testing.T, d string) {
	ctx := context.Background()
	s := testutil.Attempt(t, d)
	if _, e := s.DB.Exec(s.SQL("UPDATE api_keys SET key_hash=? WHERE id='key'"), auth.Hash(testToken("owner"))); e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{"root", "other"} {
		if _, e := s.DB.Exec(s.SQL("INSERT INTO api_keys(id,user_id,key_hash,prefix,label,created_at) VALUES(?,?,?,?,'fixture',0)"), u, u, auth.Hash(testToken(u)), u); e != nil {
			t.Fatal(e)
		}
	}
	a := httpapi.New(s, httpapi.Options{Keys: &upstream.Keyring{Active: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{4}, 32)}}})
	t.Cleanup(a.Gateway.Factory.Close)
	testutil.AddAttempt(t, s, "bill-attempt")
	p := pricing.Snapshot{CatalogHash: "fixture", Mapping: pricing.Mapping{Native: "fixture-model", Canonical: "google/fixture", Version: 1, Fixture: true, ResponseModels: []string{"fixture"}, ThoughtsInOutput: true, MaxOutput: 50}, Model: pricing.Model{Context: 10000, Output: 50, Prices: pricing.Prices{"input": "1", "output": "4", "cache_read": "0.1"}}}
	in := metering.Input{Tokens: 100, Upper: 100, MaxOutput: 10, Method: "local-bytes-v1", Version: "local-bytes-v1"}
	if _, e := a.Gateway.Billing.Reserve(ctx, "bill-attempt", 1, p, in); e != nil {
		t.Fatal(e)
	}
	headers := func(u string) map[string]string { return map[string]string{"Authorization": "Bearer " + testToken(u)} }
	expect(t, request(t, a, "POST", "/api/attempts/bill-attempt/cancel", nil, headers("other")), 403)
	expect(t, request(t, a, "GET", "/api/attempts/bill-attempt/bill", nil, headers("other")), 403)
	expect(t, request(t, a, "POST", "/api/attempts/bill-attempt/cancel", nil, headers("owner")), 202)
	if _, e := a.Gateway.Billing.Settle(ctx, "bill-attempt", billing.SettleInput{Reason: "cancelled", Dispatched: false}); e != nil {
		t.Fatal(e)
	}
	w := request(t, a, "GET", "/api/attempts/bill-attempt/bill", nil, headers("owner"))
	expect(t, w, 200)
	if !bytes.Contains(w.Body.Bytes(), []byte(`"basis":"not_sent"`)) {
		t.Fatal("bill source hidden")
	}
	expect(t, request(t, a, "GET", "/api/attempts/bill-attempt/bill", nil, headers("root")), 403)

	// Revoked API key rejects subsequent API access while existing attempt settles cleanly.
	testutil.AddAttempt(t, s, "revoked")
	if _, e := a.Gateway.Billing.Reserve(ctx, "revoked", 1, p, in); e != nil {
		t.Fatal(e)
	}
	if e := a.Auth.RevokeAPIKey(ctx, "user", "user", "key"); e != nil {
		t.Fatal(e)
	}
	if _, e := a.Gateway.Billing.Settle(ctx, "revoked", billing.SettleInput{Reason: "cancelled", Dispatched: true, Progress: metering.Progress{Seq: 1, Usage: metering.Usage{Input: metering.Ptr(50)}}}); e != nil {
		t.Fatal(e)
	}
	_, events, e := a.Gateway.Billing.Bill(ctx, "root", "revoked")
	if e != nil || len(events) != 1 || events[0].Basis != "last_known" || events[0].Charge != 50000 {
		t.Fatal(events, e)
	}
	expect(t, request(t, a, "GET", "/api/attempts/revoked/bill", nil, headers("owner")), 401)
	expect(t, request(t, a, "POST", "/api/pricing/sync", nil, headers("other")), 403)
	expect(t, request(t, a, "POST", "/api/model-mappings", map[string]any{}, headers("other")), 403)
	expect(t, request(t, a, "GET", "/api/models", nil, headers("root")), 200)
	expect(t, request(t, a, "PUT", "/api/model-prices", map[string]any{"model_name": "custom", "prices": map[string]string{"input": "1"}, "context": 100, "output": 20}, headers("other")), 403)
	expect(t, request(t, a, "GET", "/api/model-prices?model=unpriced", nil, headers("root")), 200)
	expect(t, request(t, a, "GET", "/api/model-name-mappings", nil, headers("root")), 200)
	expect(t, request(t, a, "PUT", "/api/model-name-mappings", map[string]any{"source_model": "alias", "target_model": "alias"}, headers("root")), 403)
}

func TestCancelOwnershipSessionRevocationSettlement(t *testing.T) { checkCancelAPI(t, "sqlite") }
func TestPostgresCancelOwnershipSessionRevocationSettlement(t *testing.T) {
	checkCancelAPI(t, "postgres")
}

func testToken(u string) string {
	return base64.RawURLEncoding.EncodeToString(append([]byte(u), make([]byte, 32-len(u))...))
}

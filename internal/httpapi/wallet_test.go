package httpapi_test

import (
	"testing"
)

func walletAPI(t *testing.T, dialect string) {
	f := setup(t, dialect)
	rh := browserHeaders(t, f, "root")
	uh := browserHeaders(t, f, "alice")
	path := "/api/users/" + f.user.ID + "/adjustments"
	body := map[string]any{"delta": "1.000000001", "currency": "CNY", "reason": "manual topup", "idempotency_key": "topup-test-0001"}
	expect(t, request(t, f.api, "POST", path, body, uh), 403)
	expect(t, request(t, f.api, "POST", path, body, rh), 201)
	expect(t, request(t, f.api, "POST", path, body, rh), 200)
	body["delta"] = "2"
	expect(t, request(t, f.api, "POST", path, body, rh), 409)
	r := request(t, f.api, "GET", "/api/me/wallet", nil, uh)
	expect(t, r, 200)
	if fields(t, r)["posted_nanos"] != "1000000001" || fields(t, r)["available_nanos"] != "1000000001" {
		t.Fatal("balance", r.Body.String())
	}
	expect(t, request(t, f.api, "GET", "/api/users/"+f.root.ID+"/wallet", nil, uh), 403)
	expect(t, request(t, f.api, "GET", "/api/users/"+f.root.ID+"/ledger", nil, uh), 403)
	expect(t, request(t, f.api, "GET", "/api/me/ledger?limit=0", nil, uh), 400)
	r = request(t, f.api, "GET", "/api/me/ledger?limit=1", nil, uh)
	expect(t, r, 200)
	if len(fields(t, r)["entries"].([]any)) != 1 {
		t.Fatal("ledger")
	}
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.root.ID, map[string]any{"role": "user", "disabled": false}, rh), 409)
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.root.ID, map[string]any{"role": "root", "disabled": true}, rh), 409)
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.user.ID, map[string]any{"role": "root", "disabled": false}, uh), 403)
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.user.ID, map[string]any{"role": "user"}, rh), 400)
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.user.ID, map[string]any{"role": "user", "disabled": true}, rh), 200)
	expect(t, request(t, f.api, "GET", "/api/me", nil, uh), 401)
	expect(t, request(t, f.api, "PUT", "/api/users/"+f.user.ID, map[string]any{"role": "user", "disabled": false}, rh), 200)
	uh = browserHeaders(t, f, "alice")
	expect(t, request(t, f.api, "POST", "/api/users/"+f.user.ID+"/revoke-sessions", nil, rh), 200)
	expect(t, request(t, f.api, "GET", "/api/me", nil, uh), 401)
}
func TestWalletAdjustmentLedgerIsolation(t *testing.T)         { walletAPI(t, "sqlite") }
func TestPostgresWalletAdjustmentLedgerIsolation(t *testing.T) { walletAPI(t, "postgres") }

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

func TestUserAPIContracts(t *testing.T) {
	v := &clienttest.Vault{}
	c := testClient(t, clienttest.StateDir(t), CLI, v)
	s, e := c.Direct(clienttest.Server(t), clienttest.Key)
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	if b, e := s.Balance(ctx); e != nil || b.Posted != "9223372036854775807" || b.Version != "9007199254740993" {
		t.Fatal(b, e)
	}
	if p, e := s.Ledger(ctx, ""); e != nil || p.Next != "9" || len(p.Entries) != 1 || p.Entries[0].Delta != "-11" {
		t.Fatal(p, e)
	}
	if p, e := s.Ledger(ctx, "9"); e != nil || p.Next != "" || p.Entries == nil || len(p.Entries) != 0 {
		t.Fatal(p, e)
	}
	if a, e := s.Requests(ctx); e != nil || len(a.Attempts) != 1 || a.Attempts[0].Model != "test-model" {
		t.Fatal(a, e)
	} else {
		data, _ := json.Marshal(a)
		if strings.Contains(string(data), "hidden-field") {
			t.Fatal("unrelated server field exposed")
		}
	}
	if bill, e := s.Bill(ctx, "attempt-1"); e != nil || bill.Reservation.Charge != "11" || len(bill.Settlements) != 1 || bill.Settlements[0].Usage.Total == nil || *bill.Settlements[0].Usage.Total != 17 {
		t.Fatal(bill, e)
	}
	if e = s.Cancel(ctx, "attempt-1"); e != nil {
		t.Fatal(e)
	}
	if p, e := s.Pool(ctx); e != nil || p.Available != 3 {
		t.Fatal(p, e)
	}
	if m, e := s.Models(ctx); e != nil || len(m.Models) != 1 || m.Models[0] != "test-model" {
		t.Fatal(m, e)
	}
	if strings.Contains(fmt.Sprintf("%#v %v", s, s), clienttest.Key) {
		t.Error("printable session exposed token")
	}
	if v.Count() != 0 {
		t.Fatal("one-time command wrote to the keyring")
	}
	for _, id := range []string{"", "..", "../../me", "X?foo", "a%20b", "test x", strings.Repeat("a", 129)} {
		_, e = s.Bill(ctx, id)
		expectError(t, e, "invalid_attempt")
		expectError(t, s.Cancel(ctx, id), "invalid_attempt")
	}
	for _, cursor := range []string{"0", "-1", "14&test=1", "bad", "9223372036854775808"} {
		_, e = s.Ledger(ctx, cursor)
		expectError(t, e, "invalid_cursor")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.Me(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestServerValidationAndInvalidResponses(t *testing.T) {
	v := &clienttest.Vault{}
	c := testClient(t, clienttest.StateDir(t), Desktop, v)
	for _, origin := range []string{"", "http://gateway.example", "https://sample:user@example.org", "https://example.org/abc", "https://example.org?", "https://example.org#", "https://example.org:99999", "https://:443", "https://example.org/%2f"} {
		_, e := c.Direct(origin, clienttest.Key)
		expectError(t, e, "invalid_server")
	}
	for _, origin := range []string{"https://server.example:1234", "http://[::1]", "http://127.0.0.1:8000/"} {
		if _, e := c.Direct(origin, clienttest.Key); e != nil {
			t.Fatal(e)
		}
	}
	_, e := c.Direct("https://server.example", "invalid")
	expectError(t, e, "invalid_api_key")
	for _, tc := range []struct{ body, code string }{
		{`{"id":"a","username":"ok","disabled":true}`, "invalid_account"},
		{`{"id":"a","username":"\u001b[31m"}`, "invalid_account"},
		{`{"id":"a","username":"` + clienttest.Key + `"}`, "invalid_response"},
		{"null", "invalid_response"}, {"{}", "invalid_account"}, {"oops", "invalid_response"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, tc.body) }))
		_, e = c.Login(t.Context(), "demo", srv.URL, clienttest.Key, false)
		srv.Close()
		expectError(t, e, tc.code)
		if v.Count() != 0 {
			t.Fatal("saved an invalid account")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/me/wallet":
			fmt.Fprint(w, `{"available_nanos":"9223372036854775808","posted_nanos":"0","open_holds_nanos":"0","currency":"USD"}`)
		case "/api/me/ledger":
			fmt.Fprint(w, `{"entries":[],"next_before_version":"30"}`)
		case "/api/attempts/a/bill":
			fmt.Fprint(w, `{"reservation":{"attempt_id":"b","charge_nanos":"0","hold_nanos":"0","snapshot":{"currency":"CNY"}}}`)
		case "/api/attempts/a/cancel":
			fmt.Fprint(w, `{"cancel_requested":false}`)
		case "/api/models":
			http.Redirect(w, r, "/elsewhere", 302)
		default:
			t.Errorf("unexpected call to %s", r.URL)
		}
	}))
	defer server.Close()
	s, e := c.Direct(server.URL, clienttest.Key)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.Balance(t.Context())
	expectError(t, e, "invalid_wallet")
	_, e = s.Ledger(t.Context(), "30")
	expectError(t, e, "invalid_page")
	_, e = s.Bill(t.Context(), "a")
	expectError(t, e, "invalid_bill")
	expectError(t, s.Cancel(t.Context(), "a"), "cancel_unconfirmed")
	_, e = s.Models(t.Context())
	expectError(t, e, "server_response")
}

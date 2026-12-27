package agy

import (
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"testing"
)

func TestDangerousActionUnknownEndpoint(t *testing.T) {
	for _, host := range []string{"cloudcode-pa.googleapis.com", "daily-cloudcode-pa.googleapis.com", "oauth2.googleapis.com", "www.googleapis.com", "generativelanguage.googleapis.com", "accounts.google.com"} {
		for _, path := range []string{"/revoke", "/logout", "/v1internal:updateAccount", "/v1internal:deleteAccount", "/v1internal:resetQuota", "/v1internal:updateSettings", "/v1internal:enableOverage", "/v1internal:enableBYOK", "/v1internal:generateContent?action=delete", "/v1internal%3AgenerateContent", "/v1internal:GenerateContent", "//v1internal:generateContent", "/v1internal:generateContent?page_size=1000"} {
			for _, method := range []string{"GET", "POST", "DELETE", "PATCH", "CONNECT", "TRACE"} {
				if _, e := CanonicalTarget(method, "https://"+host+path); e == nil {
					t.Fatal(host, path, method)
				}
			}
		}
	}
}

// Trajectory writes are denied by the request gateway; no run-bound ACL
// authorization helper remains. Policy JSON must still reject ambiguous keys.
func TestPolicyJSONDuplicates(t *testing.T) {
	if e := provider.ValidateJSON([]byte(`{"model":"allowed"}`)); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`{"model":"allowed","model":"other"}`, `{"request":{"value":1,"value":2}}`} {
		if e := provider.ValidateJSON([]byte(raw)); e == nil {
			t.Fatal("duplicate policy JSON accepted")
		}
	}
}

func TestProviderUsageReducer(t *testing.T) {
	a, _ := provider.Resolve("agy")
	var reducer metering.Reducer
	// Proto3 omits zero cachedContentTokenCount; input = prompt - 0 = 10.
	p, e := a.ReduceUsage(&reducer, []byte(`{"usageMetadata":{"promptTokenCount":10}}`), false)
	if e != nil || !p.Usage.Reliable() || p.Usage.Final || p.Usage.Output != nil || p.Usage.Input == nil || *p.Usage.Input != 10 {
		t.Fatal(p, e)
	}
	p, e = a.ReduceUsage(&reducer, []byte(`{"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`), true)
	if e != nil || !p.Usage.Final || !p.Usage.Reliable() || *p.Usage.Output != 2 || p.Usage.Input == nil || *p.Usage.Input != 10 || p.Usage.Thoughts == nil || *p.Usage.Thoughts != 0 {
		t.Fatal(p, e)
	}
}

package httpapi_test

import (
	"context"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestHealthReadiness(t *testing.T)         { health(t, "sqlite") }
func TestPostgresHealthReadiness(t *testing.T) { health(t, "postgres") }
func health(t *testing.T, dialect string) {
	s := testutil.Open(t, dialect)
	a := httpapi.New(s, httpapi.Options{Origin: origin})
	expect(t, request(t, a, "GET", "/healthz", nil, nil), 200)
	expect(t, request(t, a, "GET", "/readyz", nil, nil), 503)
	if e := s.Migrate(context.Background()); e != nil {
		t.Fatal(e)
	}
	expect(t, request(t, a, "GET", "/readyz", nil, nil), 503)
	if e := s.Configure(context.Background(), "CNY"); e != nil {
		t.Fatal(e)
	}
	expect(t, request(t, a, "GET", "/readyz", nil, nil), 200)
	a.Drain()
	expect(t, request(t, a, "GET", "/readyz", nil, nil), 503)
	expect(t, request(t, a, "GET", "/healthz", nil, nil), 200)
	expect(t, request(t, a, "POST", "/api/auth/register", map[string]any{}, nil), 503)
	a = httpapi.New(s, httpapi.Options{Origin: origin})
	s.Close()
	expect(t, request(t, a, "GET", "/readyz", nil, nil), 503)
	expect(t, request(t, a, "GET", "/healthz", nil, nil), 200)
}

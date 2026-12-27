package upstream

import (
	"github.com/AliyahZombie/SubShare/internal/provider"
	"net/http/httptest"
	"testing"
)

// Test-only origin/CA injection is absent from production packages and binaries.
func NewLoopbackGatewayForTest(r *Repository, s *httptest.Server, proxies ...*httptest.Server) *Gateway {
	g := NewGateway(r)
	g.Factory = testFactory(s, proxies...)
	g.Factory.testUnbilled = true
	return g
}
func NewProxyForTest(t *testing.T, secure bool, auth string) *httptest.Server {
	s, _ := tunnelProxy(t, secure, auth)
	return s
}

func NewBilledLoopbackGatewayForTest(r *Repository, s *httptest.Server) *Gateway {
	g := NewGateway(r)
	g.Factory = testFactory(s)
	for _, route := range provider.Routes() {
		g.Factory.testOrigins[route.Host] = s.URL
	}
	return g
}

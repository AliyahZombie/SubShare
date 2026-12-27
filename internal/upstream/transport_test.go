package upstream

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func tunnelProxy(t *testing.T, secure bool, auth string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	count := &atomic.Int64{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte(auth)) {
			w.WriteHeader(407)
			return
		}
		count.Add(1)
		dst, e := net.Dial("tcp", r.Host)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		h, ok := w.(http.Hijacker)
		if !ok {
			t.Error("hijack")
			return
		}
		c, b, e := h.Hijack()
		if e != nil {
			dst.Close()
			return
		}
		fmt.Fprint(b, "HTTP/1.1 200 Connection Established\r\n\r\n")
		b.Flush()
		go func() { defer c.Close(); defer dst.Close(); go io.Copy(dst, b); io.Copy(c, dst) }()
	})
	s := httptest.NewUnstartedServer(h)
	if secure {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	return s, count
}
func testFactory(stub *httptest.Server, extra ...*httptest.Server) *Factory {
	f := NewFactory()
	roots := x509.NewCertPool()
	roots.AddCert(stub.Certificate())
	for _, s := range extra {
		if s.TLS != nil {
			roots.AddCert(s.Certificate())
		}
	}
	f.testTLS = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	f.testOrigins = map[string]string{"cloudcode-pa.googleapis.com": stub.URL, "www.googleapis.com": stub.URL, "play.googleapis.com": stub.URL}
	return f
}
func TestPerAccountEgressHTTPProxyHTTPSProxy(t *testing.T) {
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Header.Get("Authorization")) }))
	defer stub.Close()
	p1, n1 := tunnelProxy(t, false, "one:pass")
	p2, n2 := tunnelProxy(t, true, "two:pass")
	f := testFactory(stub, p2)
	defer f.Close()
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	for i, p := range []*httptest.Server{p1, p2} {
		c := input().Credential
		c.ID = strconv.Itoa(i)
		c.Version = 1
		c.EgressMode = "http"
		auth := "one:pass"
		if i == 1 {
			c.EgressMode = "https"
			auth = "two:pass"
		}
		u, _ := url.Parse(p.URL)
		u.User = url.UserPassword(strings.Split(auth, ":")[0], "pass")
		s := Secret{ProxyURL: u.String()}
		cl, e := f.Client(c, s)
		if e != nil {
			t.Fatal(e)
		}
		r, _ := http.NewRequest("GET", stub.URL, nil)
		r.Header.Set("Authorization", "Bearer account-"+c.ID)
		res, e := cl.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if string(b) != "Bearer account-"+c.ID {
			t.Fatal("cross-account")
		}
		c.Version++
		next, _ := f.Client(c, s)
		if next == cl {
			t.Fatal("pool reused across version")
		}
	}
	if n1.Load() != 1 || n2.Load() != 1 {
		t.Fatal("proxy routing", n1.Load(), n2.Load())
	}
}
func TestNoDirectFallbackRedirect(t *testing.T) {
	var hits atomic.Int64
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "https://untrusted.invalid/steal", 302)
	}))
	defer stub.Close()
	f := testFactory(stub)
	defer f.Close()
	c := input().Credential
	c.ID = "one"
	c.Version = 1
	c.EgressMode = "http"
	cl, _ := f.Client(c, Secret{ProxyURL: "http://127.0.0.1:1"})
	r, _ := http.NewRequest("GET", stub.URL, nil)
	if _, e := cl.Do(r); e == nil {
		t.Fatal("bad proxy succeeded")
	}
	if hits.Load() != 0 {
		t.Fatal("direct fallback")
	}
	c.Version++
	c.EgressMode = "direct"
	cl, _ = f.Client(c, Secret{})
	res, e := cl.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 302 || hits.Load() != 1 {
		t.Fatal("redirect followed")
	}
	production := NewFactory()
	u, e := production.Origin(provider.Target{Host: "cloudcode-pa.googleapis.com", Path: "/v1internal:generateContent", Route: provider.Route{Method: "POST"}})
	if e != nil || u.Host != "cloudcode-pa.googleapis.com" {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if c, e := publicDial(ctx, "tcp", "127.0.0.1:80"); e == nil {
		c.Close()
		t.Fatal("private target")
	}
}
func socksServer(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { l.Close() })
	n := &atomic.Int64{}
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				h := make([]byte, 3)
				if _, e := io.ReadFull(r, h); e != nil {
					return
				}
				c.Write([]byte{5, 2})
				v, e := r.ReadByte()
				if e != nil || v != 1 {
					return
				}
				sz, _ := r.ReadByte()
				user := make([]byte, int(sz))
				io.ReadFull(r, user)
				sz, _ = r.ReadByte()
				pass := make([]byte, int(sz))
				io.ReadFull(r, pass)
				if string(user) != "user" || string(pass) != "pass" {
					c.Write([]byte{1, 1})
					return
				}
				c.Write([]byte{1, 0})
				h = make([]byte, 5)
				if _, e := io.ReadFull(r, h); e != nil {
					return
				}
				if h[3] != 3 {
					return
				}
				host := make([]byte, int(h[4]))
				io.ReadFull(r, host)
				port := make([]byte, 2)
				io.ReadFull(r, port)
				dst, e := net.Dial("tcp", net.JoinHostPort(string(host), strconv.Itoa(int(port[0])<<8|int(port[1]))))
				if e != nil {
					return
				}
				defer dst.Close()
				n.Add(1)
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				go io.Copy(dst, r)
				io.Copy(c, dst)
			}()
		}
	}()
	return "socks5://user:pass@" + l.Addr().String(), n
}
func TestSOCKS5(t *testing.T) {
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "socks") }))
	defer stub.Close()
	p, n := socksServer(t)
	f := testFactory(stub)
	defer f.Close()
	c := input().Credential
	c.ID = "socks"
	c.Version = 1
	c.EgressMode = "socks5"
	cl, e := f.Client(c, Secret{ProxyURL: p})
	if e != nil {
		t.Fatal(e)
	}
	res, e := cl.Get(stub.URL)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "socks" || n.Load() != 1 {
		t.Fatal("socks failed")
	}
}

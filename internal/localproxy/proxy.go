package proxy

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/provider"
)

var ErrPolicy = errors.New("proxy_policy_denied")

type Forward func(http.ResponseWriter, *http.Request, string)
type Options struct {
	Adapter               provider.Adapter
	CA                    *CA
	Forward               Forward
	Observe               func(DeniedRoute)
	DirectDial            func(ctx context.Context, network, addr string) (net.Conn, error)
	ListenAddr            string
	DenyDirectPassthrough bool
}
type Stats struct {
	ListenAddr     string    `json:"listen_addr"`
	ActiveRequests int       `json:"active_requests"`
	MaxRequests    int       `json:"max_requests"`
	ActiveConns    int       `json:"active_conns"`
	TotalRequests  int64     `json:"total_requests"`
	DeniedCount    int64     `json:"denied_count"`
	StartedAt      time.Time `json:"started_at"`
}
type Proxy struct {
	adapter               provider.Adapter
	listener              net.Listener
	server                *http.Server
	ca                    *CA
	forward               Forward
	observe               func(DeniedRoute)
	directDial            func(ctx context.Context, network, addr string) (net.Conn, error)
	directTransport       *http.Transport
	denyDirectPassthrough bool
	requests              chan struct{}
	auth                  string
	startedAt             time.Time
	totalRequests         atomic.Int64
	deniedCount           atomic.Int64
	mu                    sync.Mutex
	conns                 map[net.Conn]bool
	closed                bool
}

func hostname(h string) bool {
	if len(h) < 3 || len(h) > 253 || h != strings.ToLower(h) || strings.HasSuffix(h, ".") || net.ParseIP(h) != nil || !strings.Contains(h, ".") {
		return false
	}
	for _, p := range strings.Split(h, ".") {
		if len(p) < 1 || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' {
			return false
		}
		for _, c := range p {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func validPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == p
}

var blockedGoogleDomains = []string{
	"accounts.google.com",
	"generativelanguage.googleapis.com",
	"aiplatform.googleapis.com",
	"firebaselogging.googleapis.com",
	"firebaselogging-pa.googleapis.com",
	"clientmetrics-pa.googleapis.com",
	"crash2.googleapis.com",
	"crashlyticsreports-pa.googleapis.com",
}

var blockedGoogleHostSuffixes = []string{
	"-aiplatform.googleapis.com",
	"-cloudcode-pa.googleapis.com",
}

func normalizePolicyHost(host string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
}

func isBlockedGoogleHost(h string) bool {
	if h == "" {
		return false
	}
	for _, d := range blockedGoogleDomains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	for _, suf := range blockedGoogleHostSuffixes {
		if len(h) > len(suf) && strings.HasSuffix(h, suf) && h[len(h)-len(suf)-1] != '.' {
			return true
		}
	}
	return false
}

// IsManagedHost reports whether host is a managed AGY gateway host.
func IsManagedHost(host string) bool {
	h := normalizePolicyHost(host)
	if h == "" {
		return false
	}
	for _, r := range provider.Routes() {
		if h == r.Host {
			return true
		}
	}
	return false
}

// IsBlockedHost reports whether host is a blocked unmanaged Google/telemetry/AI host
// that must never tunnel directly from the client.
func IsBlockedHost(host string) bool {
	h := normalizePolicyHost(host)
	if h == "" || IsManagedHost(h) {
		return false
	}
	return isBlockedGoogleHost(h)
}

// IsInterceptedOrBlockedHost reports whether host is either intercepted by the
// local MITM gateway proxy or blocked from direct passthrough.
func IsInterceptedOrBlockedHost(host string) bool {
	h := normalizePolicyHost(host)
	if h == "" {
		return false
	}
	return IsManagedHost(h) || isBlockedGoogleHost(h)
}

// MatchesNoProxyBypass reports whether a NO_PROXY entry would bypass the local
// proxy for any managed AGY host or blocked Google host (including wildcard and
// parent-domain suffix entries such as "*", ".googleapis.com", or ".google.com").
func MatchesNoProxyBypass(entry string) bool {
	s := strings.ToLower(strings.TrimSpace(entry))
	if s == "" || s == "*" {
		return true
	}
	// Strip optional :port suffix (skip IPv6 literals like ::1 or [::1]).
	if !strings.HasPrefix(s, "[") && strings.Count(s, ":") == 1 {
		s, _, _ = strings.Cut(s, ":")
	}
	s = strings.TrimLeft(s, "*.")
	s = strings.TrimRight(s, ".")
	if s == "" {
		return true
	}
	if IsInterceptedOrBlockedHost(s) {
		return true
	}
	suffix := "." + s
	for _, r := range provider.Routes() {
		if strings.HasSuffix(r.Host, suffix) {
			return true
		}
	}
	for _, d := range blockedGoogleDomains {
		if strings.HasSuffix(d, suffix) {
			return true
		}
	}
	for _, suf := range blockedGoogleHostSuffixes {
		if s == suf || strings.HasSuffix(suf, suffix) {
			return true
		}
	}
	return false
}
func publicDirectDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: direct passthrough dial address %q is invalid: %v", ErrPolicy, addr, err)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%w: direct passthrough DNS lookup for %q failed: %v", ErrPolicy, host, err)
	}
	for _, ip := range ips {
		if ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsUnspecified() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsLinkLocalMulticast() || !ip.IP.IsGlobalUnicast() {
			return nil, fmt.Errorf("%w: direct passthrough refused non-public IP %s for host %q", ErrPolicy, ip.IP.String(), host)
		}
	}
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		c, dialErr := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if dialErr == nil {
			return c, nil
		}
		lastErr = dialErr
	}
	return nil, fmt.Errorf("%w: direct passthrough TCP dial to %s failed: %v", ErrPolicy, addr, lastErr)
}
func (p *Proxy) managed(h string) bool {
	for _, r := range p.adapter.Routes() {
		if h == r.Host {
			return true
		}
	}
	return false
}
func Start(o Options) (*Proxy, error) {
	if o.CA == nil || o.Forward == nil {
		return nil, fmt.Errorf("%w: local MITM proxy requires both CA and Forward handler (ca_nil=%v, forward_nil=%v)", ErrPolicy, o.CA == nil, o.Forward == nil)
	}
	a := o.Adapter
	if a == nil {
		var err error
		a, err = provider.Resolve("agy")
		if err != nil {
			return nil, err
		}
	}
	dialFn := o.DirectDial
	if dialFn == nil {
		dialFn = publicDirectDial
	}
	directTr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialFn,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
	}
	p := &Proxy{
		adapter:               a,
		requests:              make(chan struct{}, 32),
		ca:                    o.CA,
		forward:               o.Forward,
		observe:               o.Observe,
		directDial:            dialFn,
		directTransport:       directTr,
		denyDirectPassthrough: o.DenyDirectPassthrough,
		startedAt:             time.Now().UTC(),
		conns:                 map[net.Conn]bool{},
	}
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return nil, e
	}
	p.auth = "Basic " + base64.StdEncoding.EncodeToString([]byte("run:"+base64.RawURLEncoding.EncodeToString(b[:])))
	listenAddr := strings.TrimSpace(o.ListenAddr)
	network := "tcp4"
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	} else {
		host, _, splitErr := net.SplitHostPort(listenAddr)
		if splitErr != nil {
			return nil, fmt.Errorf("%w: invalid proxy listen address %q: %v", ErrPolicy, listenAddr, splitErr)
		}
		if host != "localhost" {
			ip := net.ParseIP(host)
			if ip == nil || !ip.IsLoopback() {
				return nil, fmt.Errorf("%w: local proxy must listen on loopback only (got %q)", ErrPolicy, listenAddr)
			}
			if ip.To4() == nil {
				network = "tcp6"
			}
		} else {
			network = "tcp"
		}
	}
	ln, e := net.Listen(network, listenAddr)
	if e != nil {
		return nil, e
	}
	p.listener = ln
	discardLog := slog.NewLogLogger(slog.NewTextHandler(io.Discard, nil), slog.LevelError)
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 32 << 10, IdleTimeout: 30 * time.Second, ErrorLog: discardLog}
	go p.server.Serve(ln)
	return p, nil
}
func (p *Proxy) ListenAddr() string {
	return p.listener.Addr().String()
}
func (p *Proxy) Stats() Stats {
	p.mu.Lock()
	conns := len(p.conns)
	p.mu.Unlock()
	return Stats{
		ListenAddr:     p.listener.Addr().String(),
		ActiveRequests: len(p.requests),
		MaxRequests:    cap(p.requests),
		ActiveConns:    conns,
		TotalRequests:  p.totalRequests.Load(),
		DeniedCount:    p.deniedCount.Load(),
		StartedAt:      p.startedAt,
	}
}
func (p *Proxy) URL() string {
	decoded, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.auth, "Basic "))
	pair := strings.SplitN(string(decoded), ":", 2)
	u := &url.URL{Scheme: "http", Host: p.listener.Addr().String(), User: url.UserPassword(pair[0], pair[1])}
	return u.String()
}
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	for c := range p.conns {
		c.Close()
	}
	p.mu.Unlock()
	if p.directTransport != nil {
		p.directTransport.CloseIdleConnections()
	}
	return p.server.Close()
}
func deny(w http.ResponseWriter, r *http.Request, status int, code, source, message string) {
	apierr.WriteNoLog(w, r, status, apierr.Error{
		Code:    code,
		Message: message,
		Source:  source,
	})
}
func (p *Proxy) track(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(p.conns) >= 128 {
		return false
	}
	p.conns[c] = true
	return true
}
func (p *Proxy) untrack(c net.Conn) { c.Close(); p.mu.Lock(); delete(p.conns, c); p.mu.Unlock() }
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	vals := r.Header.Values("Proxy-Authorization")
	if len(vals) != 1 || subtle.ConstantTimeCompare([]byte(vals[0]), []byte(p.auth)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="SubShare run"`)
		deny(w, r, 407, "proxy_policy_denied", "proxy.auth", fmt.Sprintf("local SubShare proxy rejected request to %q: missing or invalid Proxy-Authorization credentials", r.Host))
		return
	}
	if r.Method != "CONNECT" {
		p.forwardDirectHTTP(w, r)
		return
	}
	host, port, e := net.SplitHostPort(r.Host)
	lowerHost := strings.ToLower(host)
	if e != nil || !validPort(port) || !hostname(lowerHost) || r.URL.Host != r.Host || r.URL.RawQuery != "" || r.URL.User != nil {
		deny(w, r, 403, "proxy_policy_denied", "proxy.connect", fmt.Sprintf("local SubShare proxy rejected CONNECT to invalid host or port (method=%q, host=%q)", r.Method, r.Host))
		return
	}
	if p.managed(lowerHost) {
		if port != "443" || host != lowerHost {
			deny(w, r, 403, "proxy_policy_denied", "proxy.managed_port", fmt.Sprintf("local SubShare proxy requires canonical host:443 for managed AGY host %q (got %q)", lowerHost, r.Host))
			return
		}
		p.serveManaged(w, r, lowerHost)
		return
	}
	if p.denyDirectPassthrough {
		p.deniedCount.Add(1)
		deny(w, r, 403, "proxy_policy_denied", "proxy.direct_denied", fmt.Sprintf("local SubShare proxy denied CONNECT to unmanaged host %q (direct passthrough disabled)", lowerHost))
		return
	}
	if isBlockedGoogleHost(lowerHost) {
		p.deniedCount.Add(1)
		deny(w, r, 403, "proxy_policy_denied", "proxy.allowlist_host", fmt.Sprintf("local SubShare proxy denied CONNECT to blocked unmanaged Google host %q", lowerHost))
		return
	}
	p.tunnelDirect(w, r, lowerHost, port)
}

func (p *Proxy) tunnelDirect(w http.ResponseWriter, r *http.Request, host, port string) {
	dialCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	upstream, err := p.directDial(dialCtx, "tcp", net.JoinHostPort(host, port))
	cancel()
	if err != nil {
		status := http.StatusBadGateway
		code := "proxy_tunnel_failed"
		if errors.Is(err, ErrPolicy) && strings.Contains(err.Error(), "non-public IP") {
			status = http.StatusForbidden
			code = "proxy_policy_denied"
		}
		deny(w, r, status, code, "proxy.direct_dial", fmt.Sprintf("local SubShare proxy direct passthrough CONNECT to %s:%s failed: %v", host, port, err))
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		upstream.Close()
		deny(w, r, 500, "proxy_policy_denied", "proxy.direct_hijack", fmt.Sprintf("local SubShare proxy ResponseWriter does not support hijacking for direct CONNECT %s:%s", host, port))
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	if !p.track(conn) {
		upstream.Close()
		conn.Close()
		return
	}
	defer p.untrack(conn)
	if !p.track(upstream) {
		upstream.Close()
		return
	}
	defer p.untrack(upstream)
	if _, err = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if rw.Flush() != nil {
		return
	}
	buffered := &readConn{Conn: conn, reader: rw.Reader}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, buffered)
		if tc, ok := upstream.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, upstream)
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	_ = upstream.SetDeadline(time.Now().Add(2 * time.Second))
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	<-done
}

func (p *Proxy) forwardDirectHTTP(w http.ResponseWriter, r *http.Request) {
	if p.denyDirectPassthrough {
		p.deniedCount.Add(1)
		deny(w, r, 403, "proxy_policy_denied", "proxy.direct_denied", fmt.Sprintf("local SubShare proxy denied plain HTTP request to %q (direct passthrough disabled)", r.URL.String()))
		return
	}
	if !r.URL.IsAbs() || r.URL.Scheme != "http" || r.URL.User != nil {
		deny(w, r, 403, "proxy_policy_denied", "proxy.http_scheme", fmt.Sprintf("local SubShare proxy only accepts CONNECT or plain http:// absolute-URI forwarding (got method=%q, url=%q)", r.Method, r.URL.String()))
		return
	}
	host := strings.ToLower(r.URL.Hostname())
	port := r.URL.Port()
	if port == "" {
		port = "80"
	}
	if !hostname(host) || !validPort(port) {
		deny(w, r, 403, "proxy_policy_denied", "proxy.http_host", fmt.Sprintf("local SubShare proxy rejected plain HTTP request to invalid host %q", r.URL.Host))
		return
	}
	if p.managed(host) || isBlockedGoogleHost(host) {
		p.deniedCount.Add(1)
		deny(w, r, 403, "proxy_policy_denied", "proxy.http_google", fmt.Sprintf("local SubShare proxy forbids plain HTTP forwarding to Google/AGY host %q", host))
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.Header = r.Header.Clone()
	for _, hop := range []string{"Proxy-Authorization", "Proxy-Connection", "Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		outReq.Header.Del(hop)
	}
	resp, err := p.directTransport.RoundTrip(outReq)
	if err != nil {
		status := http.StatusBadGateway
		code := "proxy_tunnel_failed"
		if errors.Is(err, ErrPolicy) && strings.Contains(err.Error(), "non-public IP") {
			status = http.StatusForbidden
			code = "proxy_policy_denied"
		}
		deny(w, r, status, code, "proxy.direct_http", fmt.Sprintf("local SubShare proxy direct HTTP forwarding to %s failed: %v", r.URL.Host, err))
		return
	}
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		switch strings.ToLower(k) {
		case "connection", "proxy-connection", "keep-alive", "transfer-encoding", "upgrade":
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *Proxy) serveManaged(w http.ResponseWriter, r *http.Request, host string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		deny(w, r, 500, "proxy_policy_denied", "proxy.hijack", fmt.Sprintf("local SubShare proxy ResponseWriter does not support HTTP connection hijacking for CONNECT %q", host))
		return
	}
	conn, rw, e := hj.Hijack()
	if e != nil {
		return
	}
	if !p.track(conn) {
		conn.Close()
		return
	}
	defer p.untrack(conn)
	if _, e = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
		return
	}
	if rw.Flush() != nil {
		return
	}
	buffered := &readConn{Conn: conn, reader: rw.Reader}
	leaf, e := p.ca.Leaf(host)
	if e != nil {
		return
	}
	tlsconn := tls.Server(buffered, &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}, GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != host {
			return nil, fmt.Errorf("%w: TLS SNI server name %q does not match CONNECT host %q", ErrPolicy, hello.ServerName, host)
		}
		return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}, Certificates: []tls.Certificate{leaf}}, nil
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	e = tlsconn.HandshakeContext(ctx)
	cancel()
	if e != nil {
		return
	}
	done := make(chan struct{})
	tc := &closeConn{Conn: tlsconn, done: done}
	discardLog := slog.NewLogLogger(slog.NewTextHandler(io.Discard, nil), slog.LevelError)
	inner := &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, WriteTimeout: 16 * time.Minute, MaxHeaderBytes: 32 << 10, ErrorLog: discardLog, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host && r.Host != host+":443" {
			deny(w, r, 403, "proxy_policy_denied", "proxy.inner_host", fmt.Sprintf("inner HTTPS Host header %q does not match CONNECT tunnel host %q", r.Host, host))
			return
		}
		if r.URL.IsAbs() || r.URL.Host != "" || r.Method == "CONNECT" {
			deny(w, r, 403, "proxy_policy_denied", "proxy.inner_uri", fmt.Sprintf("inner HTTPS request to %q forbids absolute URI or nested CONNECT (method=%q)", host, r.Method))
			return
		}
		raw := "https://" + host + r.URL.RequestURI()
		if _, e := p.adapter.ClassifyRoute(r.Method, raw); e != nil {
			p.deniedCount.Add(1)
			p.deniedRoute(r.Method, raw)
			deny(w, r, 403, "proxy_policy_denied", "proxy.inner_route", fmt.Sprintf("local SubShare proxy denied %s %s: %v", r.Method, "https://"+host+r.URL.Path, apierr.DetailFromSentinel(e, provider.ErrRoute)))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
		defer cancel()
		select {
		case p.requests <- struct{}{}:
			p.totalRequests.Add(1)
			defer func() { <-p.requests }()
		default:
			deny(w, r, 429, "proxy_request_limit", "proxy.concurrency", fmt.Sprintf("local SubShare proxy reached maximum concurrent request limit (32) for %s https://%s%s", r.Method, host, r.URL.Path))
			return
		}
		r = r.WithContext(ctx)
		r.Header.Del("Proxy-Authorization")
		r.Body = http.MaxBytesReader(w, r.Body, provider.BodyLimit)
		p.forward(w, r, raw)
	})}
	inner.Serve(&oneListener{c: tc, done: done, addr: conn.LocalAddr()})
	inner.Close()
}

type readConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *readConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

type closeConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *closeConn) Close() error { c.once.Do(func() { close(c.done) }); return c.Conn.Close() }

type oneListener struct {
	c    net.Conn
	done <-chan struct{}
	addr net.Addr
}

func (l *oneListener) Accept() (net.Conn, error) {
	if l.c != nil {
		c := l.c
		l.c = nil
		return c, nil
	}
	<-l.done
	return nil, io.EOF
}
func (l *oneListener) Close() error   { return nil }
func (l *oneListener) Addr() net.Addr { return l.addr }

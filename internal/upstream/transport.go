package upstream

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

var ErrEgress = errors.New("egress_unavailable")

type transportEntry struct {
	version   int64
	client    *http.Client
	transport *http.Transport
}

// Factory never reads environment proxies. Every account/version owns its pool.
// testTLS is unexported and can only be populated by package tests.
type Factory struct {
	testUnbilled bool // Set exclusively by compiled legacy Batch2 loopback tests.
	mu           sync.Mutex
	pools        map[string]transportEntry
	testTLS      *tls.Config
	testOrigins  map[string]string
}

func NewFactory() *Factory { return &Factory{pools: map[string]transportEntry{}} }
func (f *Factory) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pools {
		p.transport.CloseIdleConnections()
	}
	f.pools = map[string]transportEntry{}
}
func (f *Factory) Evict(id string) {
	f.mu.Lock()
	entry, ok := f.pools[id]
	if ok {
		delete(f.pools, id)
	}
	f.mu.Unlock()
	if ok && entry.transport != nil {
		entry.transport.CloseIdleConnections()
	}
}
func (f *Factory) Origin(t provider.Target) (*url.URL, error) {
	if _, e := provider.CanonicalTarget(t.Route.Method, "https://"+t.Host+t.Path+func() string {
		if t.Query != "" {
			return "?" + t.Query
		}
		return ""
	}()); e != nil {
		return nil, fmt.Errorf("%w: target %s https://%s%s failed canonical origin re-check: %v", ErrEgress, t.Route.Method, t.Host, t.Path, e)
	}
	raw := "https://" + t.Host
	if f.testOrigins != nil {
		if v := f.testOrigins[t.Host]; v != "" {
			u, e := url.Parse(v)
			if e != nil {
				return nil, fmt.Errorf("%w: test origin override for host %q failed to parse: %v", ErrEgress, t.Host, e)
			}
			ip := net.ParseIP(u.Hostname())
			if ip == nil || !ip.IsLoopback() {
				return nil, fmt.Errorf("%w: test origin host %q must resolve to a loopback IP", ErrEgress, u.Hostname())
			}
			raw = v
		} else {
			return nil, fmt.Errorf("%w: no test origin configured for upstream host %q", ErrEgress, t.Host)
		}
	}
	u, e := url.Parse(raw + t.Path)
	if e != nil {
		return nil, fmt.Errorf("%w: constructed upstream origin URL failed to parse: %v", ErrEgress, e)
	}
	u.RawQuery = t.Query
	return u, nil
}
func publicDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(addr)
	if e != nil {
		return nil, fmt.Errorf("%w: invalid upstream dial address %q: %v", ErrEgress, addr, e)
	}
	ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
	if e != nil {
		return nil, fmt.Errorf("%w: DNS lookup for upstream host %q failed: %v", ErrEgress, host, e)
	}
	for _, ip := range ips {
		if ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsUnspecified() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsLinkLocalMulticast() || !ip.IP.IsGlobalUnicast() {
			return nil, fmt.Errorf("%w: DNS resolution for %q returned non-public IP address %s", ErrEgress, host, ip.IP.String())
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if e == nil {
			return c, nil
		}
		lastErr = e
	}
	return nil, fmt.Errorf("%w: TCP dial to %s (%d resolved IPs) failed: %v", ErrEgress, addr, len(ips), lastErr)
}
func (f *Factory) Client(c Credential, s Secret) (*http.Client, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.pools[c.ID]; ok && p.version == c.Version {
		return p.client, nil
	}
	if p, ok := f.pools[c.ID]; ok {
		p.transport.CloseIdleConnections()
		delete(f.pools, c.ID)
	}
	var tlsCfg *tls.Config
	if f.testTLS != nil {
		tlsCfg = f.testTLS.Clone()
	}
	tr := &http.Transport{
		Proxy:                  nil,
		DisableCompression:     true,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           16,
		MaxIdleConnsPerHost:    8,
		MaxConnsPerHost:        c.MaxConcurrency,
		IdleConnTimeout:        60 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  3 * time.Minute,
		MaxResponseHeaderBytes: 32 << 10,
		TLSClientConfig:        tlsCfg,
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if c.EgressMode == "direct" {
		tr.DialContext = publicDial
		if f.testOrigins != nil {
			tr.DialContext = d.DialContext
		}
	} else {
		u, e := url.Parse(s.ProxyURL)
		if e != nil || u.Scheme != c.EgressMode || u.Host == "" {
			return nil, fmt.Errorf("%w: credential %s proxy URL is invalid or does not match egress_mode %q", ErrEgress, c.ID, c.EgressMode)
		}
		if c.EgressMode == "http" || c.EgressMode == "https" {
			tr.Proxy = http.ProxyURL(u)
			tr.DialContext = d.DialContext
		} else if c.EgressMode == "socks5" {
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) { return dialSOCKS(ctx, u, addr) }
		} else {
			return nil, fmt.Errorf("%w: credential %s has unsupported egress_mode %q", ErrEgress, c.ID, c.EgressMode)
		}
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	f.pools[c.ID] = transportEntry{c.Version, client, tr}
	return client, nil
}
func dialSOCKS(ctx context.Context, p *url.URL, target string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	c, e := d.DialContext(ctx, "tcp", p.Host)
	if e != nil {
		return nil, fmt.Errorf("%w: TCP dial to SOCKS5 proxy %s failed: %v", ErrEgress, p.Host, e)
	}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	if dl, yes := ctx.Deadline(); yes && dl.Before(deadline) {
		deadline = dl
	}
	c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	method := byte(0)
	if p.User != nil {
		method = 2
	}
	if _, e = c.Write([]byte{5, 1, method}); e != nil {
		return nil, fmt.Errorf("%w: SOCKS5 greeting write to %s failed: %v", ErrEgress, p.Host, e)
	}
	var reply [2]byte
	if _, e = io.ReadFull(c, reply[:]); e != nil || reply[0] != 5 || reply[1] != method {
		return nil, fmt.Errorf("%w: SOCKS5 greeting negotiation with %s failed (version=%d, method=%d)", ErrEgress, p.Host, reply[0], reply[1])
	}
	if method == 2 {
		user := p.User.Username()
		pass, _ := p.User.Password()
		if len(user) > 255 || len(pass) > 255 {
			return nil, fmt.Errorf("%w: SOCKS5 proxy credentials exceed 255-byte protocol limit", ErrEgress)
		}
		msg := append([]byte{1, byte(len(user))}, []byte(user)...)
		msg = append(msg, byte(len(pass)))
		msg = append(msg, []byte(pass)...)
		if _, e = c.Write(msg); e != nil {
			return nil, fmt.Errorf("%w: SOCKS5 auth write to %s failed: %v", ErrEgress, p.Host, e)
		}
		if _, e = io.ReadFull(c, reply[:]); e != nil || reply[1] != 0 {
			return nil, fmt.Errorf("%w: SOCKS5 proxy %s rejected authentication (status=%d)", ErrEgress, p.Host, reply[1])
		}
	}
	host, port, e := net.SplitHostPort(target)
	if e != nil || len(host) > 255 {
		return nil, fmt.Errorf("%w: SOCKS5 target address %q is invalid or host exceeds 255 bytes", ErrEgress, target)
	}
	pn, e := strconv.Atoi(port)
	if e != nil {
		return nil, fmt.Errorf("%w: SOCKS5 target port %q is not a valid integer", ErrEgress, port)
	}
	msg := append([]byte{5, 1, 0, 3, byte(len(host))}, []byte(host)...)
	msg = append(msg, byte(pn>>8), byte(pn))
	if _, e = c.Write(msg); e != nil {
		return nil, fmt.Errorf("%w: SOCKS5 CONNECT request write to %s failed: %v", ErrEgress, p.Host, e)
	}
	var h [4]byte
	if _, e = io.ReadFull(c, h[:]); e != nil || h[0] != 5 || h[1] != 0 || h[2] != 0 {
		return nil, fmt.Errorf("%w: SOCKS5 CONNECT to %s via %s rejected (reply_code=%d)", ErrEgress, target, p.Host, h[1])
	}
	n := 0
	switch h[3] {
	case 1:
		n = 4
	case 4:
		n = 16
	case 3:
		var b [1]byte
		if _, e = io.ReadFull(c, b[:]); e != nil {
			return nil, fmt.Errorf("%w: SOCKS5 domain-length read from %s failed: %v", ErrEgress, p.Host, e)
		}
		n = int(b[0])
	default:
		return nil, fmt.Errorf("%w: SOCKS5 proxy %s returned unsupported address type %d", ErrEgress, p.Host, h[3])
	}
	b := make([]byte, n+2)
	if _, e = io.ReadFull(c, b); e != nil {
		return nil, fmt.Errorf("%w: SOCKS5 bind-address read from %s failed: %v", ErrEgress, p.Host, e)
	}
	_ = binary.BigEndian.Uint16(b[len(b)-2:])
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%w: SOCKS5 dial to %s cancelled: %v", ErrEgress, target, ctx.Err())
	}
	c.SetDeadline(time.Time{})
	ok = true
	return c, nil
}

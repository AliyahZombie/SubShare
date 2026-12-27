package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var errInvalidOrigin = errors.New("invalid_server: use an HTTPS origin without a path or a loopback HTTP server")

func newHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy:             nil,
		ForceAttemptHTTP2: true,
		IdleConnTimeout:   60 * time.Second,
	}
	return &http.Client{
		Transport: tr, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func serverURL(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil {
		return "", errInvalidOrigin
	}
	if u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", errInvalidOrigin
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errInvalidOrigin
		}
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && ((ip != nil && ip.IsLoopback()) || u.Hostname() == "localhost")) {
		return "", errInvalidOrigin
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

// Only the typed user API calls in account.go construct paths. Never relay a
// server's error body or follow a redirect to another host.
func (s *Session) request(ctx context.Context, method, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, method, s.origin+path, nil)
	if err != nil {
		return errInvalidOrigin
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.key)
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("gateway_unavailable: check the server address, certificate and connection")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errors.New("unauthorized: the server rejected the API key")
	case http.StatusForbidden:
		return errors.New("forbidden: permission denied by the selected server")
	case http.StatusTooManyRequests:
		return errors.New("rate_limited: retry later")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("server_response: HTTP %d for %s", resp.StatusCode, path)
	}
	const maxBody = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("gateway_unavailable: could not read the server response")
	}
	if len(data) > maxBody {
		return errors.New("invalid_response: API response exceeds 4 MiB")
	}
	if len(data) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) || json.Unmarshal(data, dst) != nil {
		return fmt.Errorf("invalid_response: cannot decode %s", path)
	}
	// Only inspect the fields we return. Decoding first catches JSON escapes
	// and avoids exposing a server-echoed API key as e.g. a display name.
	visible, err := json.Marshal(dst)
	if err != nil || bytes.Contains(visible, []byte(s.key)) {
		return errors.New("invalid_response: server returned unsafe profile data")
	}
	return nil
}

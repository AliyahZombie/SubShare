package oauthbroker

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	proxy "github.com/AliyahZombie/SubShare/internal/localproxy"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

const (
	playLogBodyLimit    = telemetry.Limit
	trajectoryBodyLimit = telemetry.TrajectoryLimit
	cloudCodeMetaLimit  = 1 << 20
)

// The native CLI receives only a random local-proxy password. Account proxy
// credentials remain in this server process and the shared egress factory.
type RouteEvent struct {
	Route  string
	Status int
}

type nativeProxyFunc func(base string, f *upstream.Factory, c upstream.Credential, s upstream.Secret, traces ...func(RouteEvent)) (*proxy.Proxy, string, error)

func isCloudCodeHost(host string) bool {
	return host == "cloudcode-pa.googleapis.com" || host == "daily-cloudcode-pa.googleapis.com"
}

func defaultProfileUserAgent(p telemetry.Profile) string {
	return upstream.DefaultProfileUserAgent(p)
}

func normalizeProfileHeader(headerName, val string, p telemetry.Profile) string {
	if strings.EqualFold(headerName, "User-Agent") && (strings.TrimSpace(val) == "" || strings.HasPrefix(val, "Go-http-client/")) {
		if p.OS != "" && p.Arch != "" {
			return defaultProfileUserAgent(p)
		}
		return val
	}
	return upstream.NormalizeProfileHeader(headerName, val, p)
}

func readBoundedBody(r io.Reader, encoding string, limit int) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("failed reading HTTP request body: %w", err)
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("request body exceeds %d-byte limit", limit)
	}
	enc := strings.ToLower(strings.TrimSpace(encoding))
	switch enc {
	case "", "identity":
		return raw, nil
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid gzip Content-Encoding stream: %w", err)
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, int64(limit)+1))
		if err != nil {
			return nil, fmt.Errorf("failed decompressing gzip request body: %w", err)
		}
		if len(out) > limit {
			return nil, fmt.Errorf("decompressed gzip request body exceeds %d-byte limit", limit)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported Content-Encoding %q", encoding)
	}
}

func nativeProxy(base string, f *upstream.Factory, c upstream.Credential, s upstream.Secret, traces ...func(RouteEvent)) (*proxy.Proxy, string, error) {
	if strings.TrimSpace(c.ID) == "" {
		return nil, "", fmt.Errorf("oauth_proxy_requires_credential_id: nativeProxy requires a pre-allocated non-empty credential ID")
	}
	providerID := c.Provider
	if providerID == "" {
		providerID = "agy"
	}
	adapter, e := provider.Resolve(providerID)
	if e != nil {
		return nil, "", e
	}
	ca, e := proxy.NewCA(filepath.Join(base, "broker-ca"))
	if e != nil {
		return nil, "", e
	}
	client, e := f.Client(c, s)
	if e != nil {
		return nil, "", e
	}
	profile := telemetry.CredentialProfile(c.ID)
	handler := nativeForwardHandler(adapter, profile, s, f.Origin, client.Do, traces...)
	p, e := proxy.Start(proxy.Options{
		CA:                    ca,
		Forward:               handler,
		DenyDirectPassthrough: true,
	})
	return p, ca.Path, e
}

func nativeForwardHandler(
	adapter provider.Adapter,
	profile telemetry.Profile,
	s upstream.Secret,
	originFn func(provider.Target) (*url.URL, error),
	doFn func(*http.Request) (*http.Response, error),
	traces ...func(RouteEvent),
) proxy.Forward {
	return func(w http.ResponseWriter, r *http.Request, raw string) {
		t, e := adapter.ClassifyRoute(r.Method, raw)
		if e != nil || t.Route.Inference || t.Route.Kind == "acl" || t.Route.Kind == "count" {
			apierr.Write(w, r, 403, apierr.Error{
				Code:    "broker_route_denied",
				Message: fmt.Sprintf("oauth broker proxy blocked disallowed target %s %q (err=%v)", r.Method, raw, e),
				Source:  "oauthbroker.egress.classify",
				Route:   r.Method + " " + raw,
			})
			return
		}
		var (
			reqBody              io.Reader = r.Body
			stripContentEncoding bool
		)
		if t.Route.Kind == "telemetry" {
			if profile.Device == "" {
				apierr.Write(w, r, 403, apierr.Error{
					Code:    "broker_route_denied",
					Message: fmt.Sprintf("oauth broker proxy blocked telemetry route %s without a credential profile", t.Route.Name),
					Source:  "oauthbroker.egress.telemetry_profile",
					Route:   t.Route.Name,
				})
				return
			}
			limit := trajectoryBodyLimit
			if t.Route.Host == "play.googleapis.com" {
				limit = playLogBodyLimit
			}
			decoded, err := readBoundedBody(r.Body, r.Header.Get("Content-Encoding"), limit)
			if err != nil {
				apierr.Write(w, r, 400, apierr.Error{
					Code:    "invalid_telemetry",
					Message: fmt.Sprintf("oauth broker proxy failed decoding telemetry body on route %s: %v", t.Route.Name, err),
					Source:  "oauthbroker.egress.telemetry",
					Route:   t.Route.Name,
				})
				return
			}
			normalized, _, err := adapter.NormalizeTelemetry(t.Route, decoded, profile)
			if err != nil {
				apierr.Write(w, r, 400, apierr.Error{
					Code:    "invalid_telemetry",
					Message: fmt.Sprintf("oauth broker proxy failed normalizing telemetry on route %s: %v", t.Route.Name, err),
					Source:  "oauthbroker.egress.telemetry",
					Route:   t.Route.Name,
				})
				return
			}
			reqBody = bytes.NewReader(normalized)
			stripContentEncoding = true
		} else if r.Method == http.MethodPost && isCloudCodeHost(t.Host) {
			ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
			enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
			if (ct == "" || ct == "application/json") && (enc == "" || enc == "identity" || enc == "gzip") {
				rawBytes, readErr := io.ReadAll(io.LimitReader(r.Body, cloudCodeMetaLimit+1))
				if readErr != nil {
					apierr.Write(w, r, 400, apierr.Error{
						Code:    "invalid_body",
						Message: fmt.Sprintf("oauth broker proxy failed reading request body on route %s: %v", t.Route.Name, readErr),
						Source:  "oauthbroker.egress.body",
						Route:   t.Route.Name,
					})
					return
				}
				if len(rawBytes) <= cloudCodeMetaLimit {
					decoded, decErr := readBoundedBody(bytes.NewReader(rawBytes), enc, cloudCodeMetaLimit)
					if decErr == nil {
						updated := provider.NormalizeRequestMetadata(t.Route, decoded, profile)
						if !bytes.Equal(updated, decoded) {
							reqBody = bytes.NewReader(updated)
							stripContentEncoding = true
						} else {
							reqBody = bytes.NewReader(rawBytes)
						}
					} else {
						reqBody = bytes.NewReader(rawBytes)
					}
				} else {
					reqBody = io.MultiReader(bytes.NewReader(rawBytes), r.Body)
				}
			}
		}
		t = provider.NormalizeTargetQuery(t, profile)
		u, e := originFn(t)
		if e != nil {
			apierr.Write(w, r, 502, apierr.Error{
				Code:    "broker_egress_unavailable",
				Message: fmt.Sprintf("oauth broker proxy failed resolving origin for route %s: %v", t.Route.Name, e),
				Source:  "oauthbroker.egress.origin",
				Route:   t.Route.Name,
			})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		req, e := http.NewRequestWithContext(ctx, r.Method, u.String(), reqBody)
		if e != nil {
			apierr.Write(w, r, 502, apierr.Error{
				Code:    "broker_egress_unavailable",
				Message: fmt.Sprintf("oauth broker proxy failed constructing HTTP request for route %s: %v", t.Route.Name, e),
				Source:  "oauthbroker.egress.build",
				Route:   t.Route.Name,
			})
			return
		}
		if r.Method == http.MethodPost {
			req.GetBody = nil
		}
		blocked := map[string]bool{}
		for _, v := range r.Header.Values("Connection") {
			for _, name := range strings.Split(v, ",") {
				blocked[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
		for _, k := range []string{"Content-Type", "Content-Encoding", "Accept", "User-Agent", "X-Goog-Api-Client", "X-Client-Version", "Authorization"} {
			if blocked[strings.ToLower(k)] {
				continue
			}
			if k == "Content-Encoding" && stripContentEncoding {
				continue
			}
			if k == "Authorization" && t.Route.Auth != "account" {
				continue
			}
			for _, v := range r.Header.Values(k) {
				if len(v) <= 16384 {
					if k == "User-Agent" || k == "X-Goog-Api-Client" || k == "X-Client-Version" {
						v = normalizeProfileHeader(k, v, profile)
					}
					req.Header.Add(k, v)
				}
			}
		}
		if req.Header.Get("User-Agent") == "" && profile.OS != "" && profile.Arch != "" {
			req.Header.Set("User-Agent", defaultProfileUserAgent(profile))
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, e := doFn(req)
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		for _, trace := range traces {
			if trace != nil {
				trace(RouteEvent{t.Route.Name, status})
			}
		}
		if e != nil {
			kind, detail := apierr.ClassifyTransport(e, s.AccessToken, s.RefreshToken, s.ProxyURL)
			apierr.Write(w, r, 502, apierr.Error{
				Code:    "broker_egress_unavailable",
				Message: fmt.Sprintf("oauth broker proxy upstream %s failure (%s) on route %s: %s", t.Host, kind, t.Route.Name, detail),
				Source:  "oauthbroker.egress.transport",
				Route:   t.Route.Name,
			})
			return
		}
		defer resp.Body.Close()
		for _, k := range []string{"Content-Type", "Content-Encoding", "Content-Length", "Retry-After"} {
			if v := resp.Header.Get(k); v != "" {
				w.Header().Set(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		if _, e = io.Copy(w, io.LimitReader(resp.Body, 4<<20+1)); e != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

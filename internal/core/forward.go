package core

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/provider"
)

func (s *Session) forward(adapter provider.Adapter, observe func(string, int)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, target string) {
		route, err := adapter.ClassifyRoute(r.Method, target)
		if err != nil {
			http.Error(w, "native target is not supported by this gateway", http.StatusForbidden)
			return
		}
		body := io.Reader(r.Body)
		oauth := route.Route.Kind == "local_refresh" || route.Route.Kind == "tokeninfo"
		if route.Route.Kind == "local_refresh" {
			body = strings.NewReader("grant_type=refresh_token&refresh_token=subshare-local-placeholder")
		}
		if route.Route.Kind == "tokeninfo" {
			target = "https://www.googleapis.com/oauth2/v3/tokeninfo?access_token=subshare-local-placeholder"
			body = strings.NewReader("")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, r.Method, s.origin+"/api/gateway/forward", body)
		if err != nil {
			http.Error(w, "cannot construct a native gateway request", http.StatusBadGateway)
			return
		}
		for _, key := range []string{"Content-Type", "Content-Encoding", "Accept", "User-Agent", "X-Client-Version", "X-Goog-Api-Client"} {
			if oauth && (key == "Content-Type" || key == "Content-Encoding") {
				continue
			}
			for _, value := range r.Header.Values(key) {
				if len(value) <= 8192 {
					req.Header.Add(key, value)
				}
			}
		}
		if route.Route.Kind == "local_refresh" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		req.Header.Set("Authorization", "Bearer "+s.key)
		req.Header.Set("X-Subshare-Target", target)
		req.Header.Set("Accept-Encoding", "identity")
		req.GetBody = nil
		// An inference stream can outlive the short account-query timeout.
		client := *s.client
		client.Timeout = 0
		resp, err := client.Do(req)
		if err != nil {
			observe(route.Route.Name, 502)
			http.Error(w, "the selected native gateway is unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		observe(route.Route.Name, resp.StatusCode)
		for _, key := range []string{"Content-Type", "Content-Encoding", "Retry-After", "X-Subshare-Attempt"} {
			if value := resp.Header.Get(key); value != "" {
				w.Header().Set(key, value)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		limited := &io.LimitedReader{R: resp.Body, N: (64 << 20) + 1}
		_, err = io.CopyBuffer(nativeFlusher{w}, limited, make([]byte, 16<<10))
		if err != nil || limited.N == 0 {
			panic(http.ErrAbortHandler)
		}
	}
}

type nativeFlusher struct{ http.ResponseWriter }

func (w nativeFlusher) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}

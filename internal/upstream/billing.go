package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/provider"
)

const telemetryErrorLimit = 64 << 10

var (
	telemetryProjectPathRe = regexp.MustCompile(`(?i)\b(projects|accounts)/[A-Za-z0-9._\-]+`)
	telemetryProjectKVRe   = regexp.MustCompile(`(?i)\b(project_?id|cloudaicompanion_?project|account_?id|gaia_?id)\s*[:=]\s*['"]?[A-Za-z0-9._\-]+['"]?`)
	telemetryProjectNameRe = regexp.MustCompile(`(?i)\b(project)\s+['"][A-Za-z0-9._\-]+['"]`)
)

func sanitizeTelemetryText(msg string, secrets ...string) string {
	msg = apierr.SanitizeUpstream(msg, secrets...)
	msg = telemetryProjectPathRe.ReplaceAllString(msg, "${1}/[redacted]")
	msg = telemetryProjectKVRe.ReplaceAllString(msg, "${1}=[redacted]")
	msg = telemetryProjectNameRe.ReplaceAllString(msg, `${1} "[redacted]"`)
	return msg
}

func sanitizeErrorMessage(msg string) string {
	return sanitizeTelemetryText(msg)
}

func isTelemetrySensitiveKey(k string) bool {
	switch strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "_", ""), "-", "")) {
	case "email", "emailaddress", "useremail", "accountemail",
		"project", "projectid", "cloudaicompanionproject", "consumerproject",
		"accountid", "userid", "sub", "subject", "gaiaid",
		"accesstoken", "refreshtoken", "idtoken":
		return true
	}
	return false
}

func sanitizeTelemetryJSON(v any, depth int, secrets ...string) any {
	if depth > 32 {
		return "[redacted]"
	}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isTelemetrySensitiveKey(k) {
				out[k] = "[redacted]"
				continue
			}
			out[k] = sanitizeTelemetryJSON(val, depth+1, secrets...)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = sanitizeTelemetryJSON(elem, depth+1, secrets...)
		}
		return out
	case string:
		return sanitizeTelemetryText(x, secrets...)
	default:
		return v
	}
}

func sanitizeTelemetryErrorBody(raw []byte, secrets ...string) []byte {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err == nil && d.Decode(new(any)) == io.EOF {
		sanitized := sanitizeTelemetryJSON(v, 0, secrets...)
		if encoded, err := json.Marshal(sanitized); err == nil {
			return encoded
		}
	}
	return []byte(sanitizeTelemetryText(string(raw), secrets...))
}

// forwardSafeTelemetryError preserves the upstream HTTP status code on 4xx/5xx
// telemetry responses while sanitizing upstream PII, tokens, and project/account
// identifiers before returning the body to the downstream client.
func forwardSafeTelemetryError(w http.ResponseWriter, res *http.Response, secrets ...string) {
	var reader io.Reader = io.LimitReader(res.Body, telemetryErrorLimit+1)
	enc := strings.ToLower(strings.TrimSpace(res.Header.Get("Content-Encoding")))
	decodeErr := false
	if enc == "gzip" {
		z, err := gzip.NewReader(reader)
		if err != nil {
			decodeErr = true
		} else {
			defer z.Close()
			reader = io.LimitReader(z, telemetryErrorLimit+1)
		}
	} else if enc != "" && enc != "identity" {
		decodeErr = true
	}
	var out []byte
	if decodeErr {
		out = []byte(fmt.Sprintf(`{"error":{"code":"upstream_error","status":%q,"message":"upstream telemetry error"}}`, http.StatusText(res.StatusCode)))
	} else {
		raw, _ := io.ReadAll(reader)
		if len(raw) > telemetryErrorLimit {
			raw = raw[:telemetryErrorLimit]
		}
		out = sanitizeTelemetryErrorBody(raw, secrets...)
	}
	cleanResponseHeaders(w.Header(), res.Header)
	w.Header().Del("Content-Encoding")
	if decodeErr {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(res.StatusCode)
	if len(out) > 0 {
		_, _ = w.Write(out)
	}
}

// forwardSafeUpstreamError forwards bounded safe structured error JSON for
// upstream 400/429/5xx responses while stripping any email or bearer token.
func forwardSafeUpstreamError(w http.ResponseWriter, r *http.Request, res *http.Response, route, attemptID string) {
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var parsed struct {
		Error struct {
			Code    any    `json:"code"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	var errCode any = "upstream_error"
	errStatus := http.StatusText(res.StatusCode)
	safeMsg := ""
	if json.Unmarshal(raw, &parsed) == nil && (parsed.Error.Code != nil || parsed.Error.Status != "" || parsed.Error.Message != "") {
		if parsed.Error.Code != nil {
			switch v := parsed.Error.Code.(type) {
			case string:
				if len(v) > 0 && len(v) <= 128 {
					errCode = sanitizeErrorMessage(v)
				}
			case float64:
				errCode = int(v)
			}
		}
		if parsed.Error.Status != "" && len(parsed.Error.Status) <= 128 {
			errStatus = sanitizeErrorMessage(parsed.Error.Status)
		}
		if parsed.Error.Message != "" {
			safeMsg = sanitizeErrorMessage(parsed.Error.Message)
		}
	} else if trimmed := sanitizeErrorMessage(string(raw)); trimmed != "" {
		if len(trimmed) > 512 {
			trimmed = trimmed[:512] + "..."
		}
		safeMsg = trimmed
	}
	var message string
	switch {
	case res.StatusCode == http.StatusBadRequest:
		message = fmt.Sprintf("upstream rejected request as HTTP 400 Bad Request on route %s (%s): %s", route, errStatus, safeMsg)
	case res.StatusCode == http.StatusNotFound:
		message = fmt.Sprintf("upstream returned HTTP 404 Not Found on route %s (%s): %s", route, errStatus, safeMsg)
	case res.StatusCode == http.StatusTooManyRequests:
		message = fmt.Sprintf("upstream rate limit / quota exhausted (HTTP 429) on route %s (%s): %s", route, errStatus, safeMsg)
	case res.StatusCode >= 500:
		message = fmt.Sprintf("upstream service outage (HTTP %d %s) on route %s: %s", res.StatusCode, errStatus, route, safeMsg)
	default:
		message = fmt.Sprintf("upstream returned HTTP %d (%s) on route %s: %s", res.StatusCode, errStatus, route, safeMsg)
	}
	if retry := res.Header.Get("Retry-After"); retry != "" && len(retry) <= 64 {
		w.Header().Set("Retry-After", retry)
	}
	apierr.Write(w, r, res.StatusCode, apierr.Error{
		Code:           errCode,
		Status:         errStatus,
		Message:        strings.TrimSuffix(strings.TrimSpace(message), ":"),
		Source:         "upstream.gateway.upstream_http",
		Route:          route,
		AttemptID:      attemptID,
		UpstreamStatus: res.StatusCode,
	})
}

// deliverBilled streams frames straight to the client while accumulating usage
// strictly in memory (zero DB writes per SSE chunk). Settlement happens once in
// the caller's defer.
func (g *Gateway) deliverBilled(ctx context.Context, w http.ResponseWriter, r *http.Request, res *http.Response, src io.Reader, adapter provider.Adapter, route, attemptID string) (progress metering.Progress, reason, code string, received int64, started bool) {
	reason = "failed"
	code = "stream_interrupted"
	var reducer metering.Reducer
	limited := &io.LimitedReader{R: src, N: ResponseLimit + 1}
	defer func() {
		progress = reducer.Progress
	}()
	send := func(raw, b []byte, final bool) error {
		if limited.N <= 0 {
			code = "response_limit"
			return fmt.Errorf("upstream billed response stream exceeded %d-byte limit on route %s", ResponseLimit, route)
		}
		trimmed := bytes.TrimSpace(b)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("[DONE]")) {
			if _, e := adapter.ReduceUsage(&reducer, b, final); e != nil {
				code = "invalid_upstream_event"
				return e
			}
		} else {
			reducer.Progress.Seq++
			reducer.Progress.EstimatorVersion = "text-v1"
		}
		if !started {
			cleanResponseHeaders(w.Header(), res.Header)
			w.Header().Del("Content-Length")
			w.WriteHeader(res.StatusCode)
			started = true
		}
		control := http.NewResponseController(w)
		deadline := time.Now().Add(15 * time.Second)
		if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
			deadline = end
		}
		_ = control.SetWriteDeadline(deadline)
		if _, e := w.Write(raw); e != nil {
			reason = "cancelled"
			code = "downstream_disconnected"
			return e
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	}
	var e error
	if strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		e = metering.SSE(limited, func(raw, b []byte) error { return send(raw, b, false) })
	} else {
		var b []byte
		b, e = io.ReadAll(limited)
		if e == nil && limited.N > 0 {
			e = send(b, b, true)
		}
	}
	if e == nil && ctx.Err() != nil {
		e = ctx.Err()
	}
	received = ResponseLimit + 1 - limited.N
	if limited.N == 0 {
		code = "response_limit"
		e = fmt.Errorf("upstream billed response exceeded %d-byte limit before completion on route %s", ResponseLimit, route)
	}
	if e != nil {
		if ctx.Err() != nil {
			reason = "cancelled"
			code = "request_cancelled"
		}
		if !started {
			switch code {
			case "response_limit":
				gatewayErr(w, r, 502, code, "upstream.gateway.stream_limit", route, attemptID, fmt.Sprintf("upstream response exceeded %d-byte gateway cap on route %s: %v", ResponseLimit, route, e), res.StatusCode)
			case "invalid_upstream_event":
				gatewayErr(w, r, 502, code, "upstream.gateway.stream_parse", route, attemptID, fmt.Sprintf("upstream returned unparseable usage event on route %s: %v", route, apierr.DetailFromSentinel(e, metering.ErrUsage)), res.StatusCode)
			case "request_cancelled":
				gatewayErr(w, r, 502, code, "upstream.gateway.stream_cancel", route, attemptID, fmt.Sprintf("billed upstream response cancelled before first byte on route %s: %v", route, e), res.StatusCode)
			default:
				gatewayErr(w, r, 502, code, "upstream.gateway.stream_read", route, attemptID, fmt.Sprintf("upstream response stream read failed before first byte on route %s: %v", route, e), res.StatusCode)
			}
		}
		return
	}
	reason = "completed"
	code = ""
	return
}

// Package apierr defines the structured error envelope, secret redaction,
// transport error classification, and HTTP error writers shared across SubShare.
package apierr

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
)

var (
	emailRe     = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	bearerRe    = regexp.MustCompile(`(?i)\bbearer\s+(?:ya29\.[A-Za-z0-9._\-]+|[A-Za-z0-9._~+/=\-]{16,})`)
	tokenRe     = regexp.MustCompile(`\b(?:ya29\.[A-Za-z0-9._\-]+|AIza[A-Za-z0-9_\-]{20,})\b`)
	proxyCredRe = regexp.MustCompile(`(https?|socks5)://[^/\s@]+@`)
)

// Error is the structured error payload inside {"error": {...}}.
type Error struct {
	Code           any    `json:"code"`
	Message        string `json:"message"`
	Status         string `json:"status,omitempty"`
	Source         string `json:"source,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Route          string `json:"route,omitempty"`
	Field          string `json:"field,omitempty"`
	AttemptID      string `json:"attempt_id,omitempty"`
	UpstreamStatus int    `json:"upstream_status,omitempty"`
}

// Envelope wraps Error for JSON responses.
type Envelope struct {
	Error Error `json:"error"`
}

// Sanitize strips explicit secrets, Bearer tokens, Google OAuth/API tokens, and
// proxy credentials from diagnostic text while keeping safe troubleshooting details.
func Sanitize(msg string, secrets ...string) string {
	msg = strings.TrimSpace(msg)
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	msg = bearerRe.ReplaceAllString(msg, "Bearer [redacted]")
	msg = tokenRe.ReplaceAllString(msg, "[redacted]")
	msg = proxyCredRe.ReplaceAllString(msg, "$1://[redacted]@")
	if len(msg) > 2048 {
		msg = msg[:2048] + "..."
	}
	return msg
}

// SanitizeUpstream strips upstream account email addresses in addition to Sanitize.
func SanitizeUpstream(msg string, secrets ...string) string {
	msg = Sanitize(msg, secrets...)
	msg = emailRe.ReplaceAllString(msg, "[redacted]")
	if len(msg) > 2048 {
		msg = msg[:2048] + "..."
	}
	return msg
}

// DetailFromSentinel strips a leading "<sentinel>: " prefix so API messages stay concise
// and do not repeat the machine code already returned in error.code.
func DetailFromSentinel(err, sentinel error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if sentinel != nil {
		prefix := sentinel.Error() + ": "
		if strings.HasPrefix(s, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	return s
}

// ClassifyTransport categorizes a Go HTTP/network transport error into a
// distinct, actionable class (timeout, cancelled, dns, tls, connection) and
// returns a sanitized cause string.
func ClassifyTransport(err error, secrets ...string) (kind string, detail string) {
	if err == nil {
		return "unknown", ""
	}
	detail = Sanitize(err.Error(), secrets...)
	var dnsErr *net.DNSError
	var opErr *net.OpError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", detail
	case errors.Is(err, context.Canceled):
		return "cancelled", detail
	case errors.As(err, &dnsErr):
		return "dns_error", detail
	case errors.As(err, &unknownAuth), errors.As(err, &hostErr), errors.As(err, &certInvalid),
		strings.Contains(strings.ToLower(detail), "tls:"), strings.Contains(strings.ToLower(detail), "x509:"):
		return "tls_error", detail
	case errors.As(err, &opErr):
		if opErr.Timeout() {
			return "timeout", detail
		}
		return "network_error", detail
	default:
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "timeout", detail
		}
		return "transport_error", detail
	}
}

// Write writes a structured JSON error response and logs the structured error via slog.
func Write(w http.ResponseWriter, r *http.Request, httpStatus int, e Error) {
	e = prepare(r, e)
	attrs := []any{
		"http_status", httpStatus,
		"code", fmt.Sprint(e.Code),
		"message", e.Message,
	}
	if e.Source != "" {
		attrs = append(attrs, "source", e.Source)
	}
	if e.Route != "" {
		attrs = append(attrs, "route", e.Route)
	}
	if e.Field != "" {
		attrs = append(attrs, "field", e.Field)
	}
	if e.AttemptID != "" {
		attrs = append(attrs, "attempt_id", e.AttemptID)
	}
	if e.UpstreamStatus != 0 {
		attrs = append(attrs, "upstream_status", e.UpstreamStatus)
	}
	if e.Detail != "" {
		attrs = append(attrs, "detail", e.Detail)
	}
	if httpStatus >= 500 {
		slog.Error("api_error", attrs...)
	} else {
		slog.Warn("api_error", attrs...)
	}
	writeBody(w, httpStatus, e)
}

// WriteNoLog writes a structured JSON error response without emitting slog records
// (used by client-side local proxy handlers where logging is opt-in).
func WriteNoLog(w http.ResponseWriter, r *http.Request, httpStatus int, e Error) {
	e = prepare(r, e)
	writeBody(w, httpStatus, e)
}

func prepare(r *http.Request, e Error) Error {
	if e.Route == "" && r != nil && r.URL != nil {
		e.Route = r.Method + " " + r.URL.Path
	}
	e.Message = Sanitize(e.Message)
	e.Detail = Sanitize(e.Detail)
	if e.Status != "" {
		e.Status = Sanitize(e.Status)
	}
	return e
}

func writeBody(w http.ResponseWriter, httpStatus int, e Error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(Envelope{Error: e})
}

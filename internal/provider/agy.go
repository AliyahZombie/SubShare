package provider

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

var ErrRoute = errors.New("unsupported_endpoint")
var ErrNotReady = errors.New("provider_dependency_not_ready")

const BodyLimit = 50 << 20

// PlaceholderToken has no upstream or gateway authority.
const PlaceholderToken = "subshare-local-placeholder"

// Target is a canonical, exact allowlisted destination. Never accept raw tunnels.
type Target struct {
	Host, Path, Query string
	Route             Route
}

var codeHosts = []string{"cloudcode-pa.googleapis.com", "daily-cloudcode-pa.googleapis.com"}

func Routes() []Route {
	var out []Route
	add := func(host, method, path, kind, auth string, read, inference bool) {
		out = append(out, Route{Name: kind + ":" + path, Host: host, Method: method, Path: path, Kind: kind, Auth: auth, ReadOnly: read, Inference: inference})
	}
	for _, h := range codeHosts {
		for _, n := range []string{"streamGenerateContent", "generateContent", "countTokens", "loadCodeAssist", "fetchUserInfo", "fetchAdminControls", "fetchAvailableModels", "retrieveUserQuotaSummary", "listExperiments", "writeTrajectoryAcls", "recordTrajectoryAnalytics"} {
			kind := "auxiliary"
			if n == "generateContent" || n == "streamGenerateContent" {
				kind = "inference"
			}
			if n == "countTokens" {
				kind = "count"
			}
			if n == "loadCodeAssist" || n == "fetchUserInfo" {
				kind = "identity"
			}
			if n == "retrieveUserQuotaSummary" {
				kind = "quota"
			}
			if n == "fetchAvailableModels" {
				kind = "models"
			}
			if n == "writeTrajectoryAcls" {
				kind = "acl"
			}
			if n == "recordTrajectoryAnalytics" {
				kind = "telemetry"
			}
			add(h, "POST", "/v1internal:"+n, kind, "account", kind != "inference" && kind != "acl" && kind != "telemetry", kind == "inference")
		}
		for _, p := range []string{"/v1internal/cascadeNuxes", "/v1internal/buildWithGooglePlugins", "/v1internal/agentPlugins"} {
			add(h, "GET", p, "auxiliary", "account", true, false)
		}
	}
	add("oauth2.googleapis.com", "POST", "/token", "local_refresh", "local", false, false)
	add("www.googleapis.com", "GET", "/oauth2/v2/userinfo", "identity", "account", true, false)
	add("www.googleapis.com", "GET", "/oauth2/v3/tokeninfo", "tokeninfo", "account", true, false)
	add("play.googleapis.com", "POST", "/log", "telemetry", "none", false, false)
	for _, p := range []string{"/v1alpha:fetchConfig", "/v1alpha/remote:searchExtensions"} {
		add("aicode.googleapis.com", "GET", p, "auxiliary", "account", true, false)
	}
	return out
}
func CanonicalTarget(method, raw string) (Target, error) {
	a, err := Resolve("agy")
	if err != nil {
		return Target{}, err
	}
	return a.ClassifyRoute(method, raw)
}
func (*AGY) Routes() []Route { return Routes() }
func (*AGY) ClassifyRoute(method, raw string) (Target, error) {
	var t Target
	if len(raw) > 4096 || strings.ContainsAny(raw, "\\\r\n\t ") {
		return t, fmt.Errorf("%w: target URL rejected (length %d > 4096 or contains forbidden whitespace/backslash)", ErrRoute, len(raw))
	}
	u, e := url.Parse(raw)
	if e != nil {
		return t, fmt.Errorf("%w: target URL failed to parse: %v", ErrRoute, e)
	}
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Host != strings.ToLower(u.Host) || strings.Contains(u.Host, ":") || strings.HasSuffix(u.Host, ".") || u.RawPath != "" || strings.Contains(u.EscapedPath(), "%") || strings.Contains(u.Path, "//") || strings.Contains(u.Path, "..") {
		return t, fmt.Errorf("%w: target URL %q violates canonical https host/path rules (scheme=%q, host=%q, path=%q)", ErrRoute, u.Scheme+"://"+u.Host+u.Path, u.Scheme, u.Host, u.Path)
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return t, fmt.Errorf("%w: target URL query string on %s %s failed to parse: %v", ErrRoute, method, u.Host+u.Path, e)
	}
	for _, r := range Routes() {
		if u.Host != r.Host || u.Path != r.Path || method != r.Method {
			continue
		}
		if r.Kind == "tokeninfo" {
			if len(q) != 1 || len(q["access_token"]) != 1 || q.Get("access_token") == "" {
				return t, fmt.Errorf("%w: tokeninfo route %s %s requires exactly one non-empty access_token query parameter", ErrRoute, method, u.Host+u.Path)
			}
			return Target{Host: u.Host, Path: u.Path, Query: q.Encode(), Route: r}, nil
		}
		if q.Has("access_token") {
			return t, fmt.Errorf("%w: query parameter access_token is forbidden on route %s %s", ErrRoute, method, u.Host+u.Path)
		}
		for k, v := range q {
			if len(v) != 1 || len(v[0]) > 256 || strings.ContainsAny(v[0], "\r\n\x00") {
				return t, fmt.Errorf("%w: query parameter %q on %s %s must have a single safe value up to 256 bytes", ErrRoute, k, method, u.Host+u.Path)
			}
			if k == "alt" {
				if !r.Inference || (v[0] != "sse" && v[0] != "json") {
					return t, fmt.Errorf("%w: query parameter alt=%q is only permitted as sse/json on inference routes (got %s)", ErrRoute, v[0], r.Name)
				}
				continue
			}
			// Allow benign read-only pagination/platform query params on auxiliary GETs.
			if r.Method == "GET" && r.Kind == "auxiliary" && (k == "platform" || k == "page_size" || k == "page_token") {
				continue
			}
			return t, fmt.Errorf("%w: query parameter %q is not allowlisted on route %s", ErrRoute, k, r.Name)
		}
		return Target{Host: u.Host, Path: u.Path, Query: q.Encode(), Route: r}, nil
	}
	return t, fmt.Errorf("%w: endpoint %s https://%s%s is not in the AGY allowlist", ErrRoute, method, u.Host, u.Path)
}

type AGY struct{}

func (*AGY) ID() string { return "agy" }

func ReadBounded(r io.Reader, encoding string) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, BodyLimit+1))
	if e != nil {
		return nil, fmt.Errorf("%w: failed reading HTTP body: %v", ErrRoute, e)
	}
	if len(b) > BodyLimit {
		return nil, fmt.Errorf("%w: HTTP body exceeds %d-byte limit", ErrRoute, BodyLimit)
	}
	enc := strings.ToLower(strings.TrimSpace(encoding))
	if enc == "gzip" {
		z, e := gzip.NewReader(bytes.NewReader(b))
		if e != nil {
			return nil, fmt.Errorf("%w: invalid gzip Content-Encoding header/stream: %v", ErrRoute, e)
		}
		defer z.Close()
		b, e = io.ReadAll(io.LimitReader(z, BodyLimit+1))
		if e != nil {
			return nil, fmt.Errorf("%w: failed decompressing gzip body: %v", ErrRoute, e)
		}
		if len(b) > BodyLimit {
			return nil, fmt.Errorf("%w: decompressed gzip body exceeds %d-byte limit", ErrRoute, BodyLimit)
		}
	} else if enc != "" && enc != "identity" {
		return nil, fmt.Errorf("%w: unsupported Content-Encoding %q (expected identity or gzip)", ErrRoute, encoding)
	}
	return b, nil
}

func (*AGY) ParseRequest(_ context.Context, route Route, r *http.Request) (ParsedRequest, error) {
	b, e := ReadBounded(r.Body, r.Header.Get("Content-Encoding"))
	if e != nil {
		return ParsedRequest{}, e
	}
	p := ParsedRequest{Body: b}
	if route.Method == "POST" && (route.Kind == "identity" || route.Kind == "models" || route.Kind == "quota" || route.Kind == "auxiliary") {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(b, &object); err != nil || object == nil {
			return p, fmt.Errorf("%w: route %s requires a JSON object request body", ErrRoute, route.Name)
		}
	}
	if route.Inference || route.Kind == "count" {
		var env struct {
			Model   string `json:"model"`
			Request struct {
				Model            string `json:"model"`
				GenerationConfig *struct {
					MaxOutputTokens *int64 `json:"maxOutputTokens"`
				} `json:"generationConfig"`
			} `json:"request"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			return p, fmt.Errorf("%w: route %s request body is not valid JSON: %v", ErrRoute, route.Name, err)
		}
		if route.Inference {
			if !modelname.Valid(env.Model) {
				return p, fmt.Errorf("%w: inference route %s requires valid top-level model field (got %q)", ErrRoute, route.Name, env.Model)
			}
			if env.Request.Model != "" {
				return p, fmt.Errorf("%w: inference route %s forbids nested request.model field (got %q)", ErrRoute, route.Name, env.Request.Model)
			}
			p.Model = env.Model
			if env.Request.GenerationConfig != nil && env.Request.GenerationConfig.MaxOutputTokens != nil && *env.Request.GenerationConfig.MaxOutputTokens > 0 {
				p.MaxOutputTokens = env.Request.GenerationConfig.MaxOutputTokens
			}
		} else if env.Model != "" {
			if !modelname.Valid(env.Model) {
				return p, fmt.Errorf("%w: countTokens route %s has invalid model field %q", ErrRoute, route.Name, env.Model)
			}
			p.Model = env.Model
		}
	}
	return p, nil
}
func (*AGY) RewriteResponse(_ context.Context, r *http.Response, i Identity) error {
	return ProjectResponse(r, i)
}
func (*AGY) ReduceUsage(r *metering.Reducer, body []byte, final bool) (metering.Progress, error) {
	return r.Observe(r.Progress.Seq+1, body, final)
}
func (*AGY) NormalizeTelemetry(route Route, body []byte, profile telemetry.Profile) ([]byte, telemetry.Summary, error) {
	kind := "trajectory"
	if route.Host == "play.googleapis.com" {
		kind = "play_log"
	}
	return telemetry.Normalize(kind, body, "", profile)
}
func (*AGY) ParseModels(raw []byte) ([]string, error) {
	var result struct {
		Models map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("%w: fetchAvailableModels response is not valid JSON: %v", ErrRoute, err)
	}
	if len(result.Models) == 0 {
		return nil, fmt.Errorf("%w: fetchAvailableModels response contained no models map entries", ErrRoute)
	}
	names := make([]string, 0, len(result.Models))
	for name, entry := range result.Models {
		if strings.HasSuffix(name, "-disabled") {
			continue
		}
		var meta struct {
			Disabled   bool `json:"disabled"`
			IsDisabled bool `json:"isDisabled"`
		}
		if json.Unmarshal(entry, &meta) == nil && (meta.Disabled || meta.IsDisabled) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: fetchAvailableModels response contained only disabled model entries", ErrRoute)
	}
	return names, nil
}

func profileOSArch(p telemetry.Profile) (string, string) {
	osName := strings.ToLower(strings.TrimSpace(p.OS))
	if osName == "" {
		osName = "linux"
	}
	arch := strings.ToLower(strings.TrimSpace(p.Arch))
	if arch == "" {
		arch = "amd64"
	}
	return osName, arch
}

// NormalizePlatformValue rewrites an OS/platform identifier to match the
// credential profile while preserving the syntactic format expected by the
// upstream endpoint (e.g. "linux", "linux-x64", "LINUX_AMD64", "PLATFORM_LINUX").
func NormalizePlatformValue(raw string, p telemetry.Profile) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return v
	}
	upper := strings.ToUpper(v)
	if upper == "PLATFORM_UNSPECIFIED" || upper == "UNSPECIFIED" {
		return v
	}
	osName, arch := profileOSArch(p)

	isUpper := v == upper && strings.ToLower(v) != v
	if isUpper {
		prefix := ""
		trimmed := upper
		if strings.HasPrefix(trimmed, "PLATFORM_") {
			prefix = "PLATFORM_"
			trimmed = strings.TrimPrefix(trimmed, "PLATFORM_")
		}
		if strings.Contains(trimmed, "_") {
			return prefix + strings.ToUpper(osName) + "_" + strings.ToUpper(arch)
		}
		switch osName {
		case "darwin":
			return prefix + "MACOS"
		case "windows":
			return prefix + "WINDOWS"
		default:
			return prefix + strings.ToUpper(osName)
		}
	}

	if strings.Contains(v, "-") {
		vsOS := osName
		if vsOS == "windows" {
			vsOS = "win32"
		}
		vsArch := arch
		switch arch {
		case "amd64":
			vsArch = "x64"
		case "386":
			vsArch = "ia32"
		}
		return vsOS + "-" + vsArch
	}
	if strings.Contains(v, "_") {
		return osName + "_" + arch
	}
	return osName
}

// NormalizeTargetQuery rewrites allowlisted platform query parameters on GET
// routes to match the credential profile so query values stay consistent with
// normalized headers and telemetry payloads.
func NormalizeTargetQuery(target Target, p telemetry.Profile) Target {
	if target.Query == "" || target.Route.Method != "GET" || target.Route.Kind != "auxiliary" {
		return target
	}
	q, err := url.ParseQuery(target.Query)
	if err != nil || !q.Has("platform") {
		return target
	}
	q.Set("platform", NormalizePlatformValue(q.Get("platform"), p))
	target.Query = q.Encode()
	return target
}

func normalizeMetadataFieldValue(key, val string, p telemetry.Profile) (string, bool) {
	if val == "" {
		return "", false
	}
	osName, arch := profileOSArch(p)
	normKey := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", ""))
	switch normKey {
	case "platform", "clientplatform", "osplatform":
		return NormalizePlatformValue(val, p), true
	case "os", "operatingsystem", "ostype", "osname":
		return osName, true
	case "osversion", "osfullversion", "osrelease":
		if p.OSVersion != "" {
			return p.OSVersion, true
		}
	case "osmajorversion":
		if p.OSVersion != "" {
			if i := strings.IndexByte(p.OSVersion, '.'); i > 0 {
				return p.OSVersion[:i], true
			}
			return p.OSVersion, true
		}
	case "arch", "architecture", "hardware", "cpuarchitecture", "cpuarch":
		return arch, true
	case "machineid", "deviceid", "devicefingerprint", "installationid", "antigravityideinstallationid", "hostidentifier", "hostname", "computername", "machinename", "host", "clientmachineid", "telemetrymachineid":
		if p.Device != "" {
			return p.Device, true
		}
	case "runtime", "environmenttype":
		if p.Runtime != "" {
			return p.Runtime, true
		}
	case "cwd", "workingdirectory", "homedir", "homedirectory", "extensionpath", "executablepath", "installpath", "configdir", "configdirectory", "binary", "workspacepath", "workspaceroot", "projectroot":
		if p.PathRoot != "" {
			return p.PathRoot, true
		}
	}
	return "", false
}

func isMetadataNestedObjectKey(key string) bool {
	switch strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", "")) {
	case "runtimeenvironment", "device", "deviceinfo", "clientmetadata", "environment", "hostinfo":
		return true
	}
	return false
}

func normalizeMetadataMap(m map[string]json.RawMessage, p telemetry.Profile, depth int) bool {
	if depth > 4 {
		return false
	}
	changed := false
	for k, raw := range m {
		if isMetadataNestedObjectKey(k) {
			var nested map[string]json.RawMessage
			if json.Unmarshal(raw, &nested) == nil && nested != nil {
				if normalizeMetadataMap(nested, p, depth+1) {
					if encoded, err := json.Marshal(nested); err == nil {
						m[k] = encoded
						changed = true
					}
				}
			}
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			continue
		}
		if replacement, ok := normalizeMetadataFieldValue(k, text, p); ok && replacement != text {
			if encoded, err := json.Marshal(replacement); err == nil {
				m[k] = encoded
				changed = true
			}
		}
	}
	return changed
}

// NormalizeRequestMetadata normalizes device/OS/arch/platform/path fields inside
// top-level metadata objects on non-telemetry CloudCode POST JSON requests
// consistently with the credential profile. Request contents, model, and billing
// fields are never mutated; bodies without matching metadata fields are returned
// byte-for-byte unchanged.
func NormalizeRequestMetadata(route Route, body []byte, p telemetry.Profile) []byte {
	if route.Method != "POST" || route.Kind == "telemetry" || route.Kind == "local_refresh" || route.Kind == "acl" || len(body) == 0 {
		return body
	}
	if !bytes.Contains(body, []byte("metadata")) && !bytes.Contains(body, []byte("clientMetadata")) && !bytes.Contains(body, []byte("client_metadata")) {
		return body
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return body
	}
	changed := false
	for _, key := range []string{"metadata", "clientMetadata", "client_metadata"} {
		raw, ok := obj[key]
		if !ok {
			continue
		}
		var meta map[string]json.RawMessage
		if json.Unmarshal(raw, &meta) != nil || meta == nil {
			continue
		}
		if normalizeMetadataMap(meta, p, 0) {
			if encoded, err := json.Marshal(meta); err == nil {
				obj[key] = encoded
				changed = true
			}
		}
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

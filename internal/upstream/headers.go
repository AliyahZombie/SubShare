package upstream

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

var (
	uaBrowserOSRe   = regexp.MustCompile(`(?i)\((?:Macintosh;[^)]*|Windows NT[^)]*|X11;[^)]*(?:Linux|Ubuntu|Fedora|Debian)[^)]*)\)`)
	uaKVOSRe        = regexp.MustCompile(`(?i)\b(os_type|os|os_name|operating_system)=([A-Za-z0-9._-]+)`)
	uaKVArchRe      = regexp.MustCompile(`(?i)\b(arch|architecture|cpu|cpu_arch)=([A-Za-z0-9._-]+)`)
	uaKVPlatformRe  = regexp.MustCompile(`(?i)\b(platform)=([A-Za-z0-9._-]+)`)
	uaKVOSVersionRe = regexp.MustCompile(`(?i)\b(os_version|os_ver)=([A-Za-z0-9._-]+)`)
	uaOSArchSlashRe = regexp.MustCompile(`(?i)\b(?:darwin|macos|osx|windows|win32|win64|linux)/(?:amd64|x86_64|x64|arm64|aarch64|ia32|i386|386|x86)\b`)
	uaOSArchDashRe  = regexp.MustCompile(`(?i)\b(?:darwin|macos|windows|win32|linux)[-_](?:amd64|x86_64|x64|arm64|aarch64|ia32|i386|386)\b`)
	uaParenOSArchRe = regexp.MustCompile(`(?i)\(\s*(?:darwin|macos|osx|windows|win32|win64|linux)\s*([;,])\s*(?:amd64|x86_64|x64|arm64|aarch64|ia32|i386|386|x86)\s*\)`)
)

func profileHeaderOSArch(p telemetry.Profile) (string, string) {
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

func safeHeaderToken(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func browserPlatformComment(osName, arch string) string {
	switch osName {
	case "darwin":
		return "(Macintosh; Intel Mac OS X 10_15_7)"
	case "windows":
		if arch == "arm64" {
			return "(Windows NT 10.0; ARM64)"
		}
		return "(Windows NT 10.0; Win64; x64)"
	default:
		if arch == "arm64" {
			return "(X11; Linux aarch64)"
		}
		return "(X11; Linux x86_64)"
	}
}

func scrubHostname(val string, p telemetry.Profile) string {
	if p.Device == "" || val == "" {
		return val
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 4 && !strings.EqualFold(host, "localhost") {
		switch strings.ToLower(host) {
		case "linux", "darwin", "windows", "macos", "google", "antigravity", "gemini", "curl":
		default:
			if strings.Contains(val, host) {
				return strings.ReplaceAll(val, host, p.Device)
			}
		}
	}
	return val
}

func agyDiscoveryUserAgent(p telemetry.Profile) string {
	osName, arch := profileHeaderOSArch(p)
	return fmt.Sprintf("antigravity/cli/1.5.29 (aidev_client; os_type=%s; arch=%s; auth_method=consumer)", osName, arch)
}

// DefaultProfileUserAgent returns the canonical synthetic AGY CLI User-Agent
// aligned with the credential's telemetry profile.
func DefaultProfileUserAgent(p telemetry.Profile) string {
	return agyDiscoveryUserAgent(p)
}

func normalizeUserAgent(ua string, p telemetry.Profile) string {
	if ua == "" {
		return ua
	}
	if strings.HasPrefix(ua, "Go-http-client/") {
		return DefaultProfileUserAgent(p)
	}
	osName, arch := profileHeaderOSArch(p)
	out := scrubHostname(ua, p)
	out = uaBrowserOSRe.ReplaceAllString(out, browserPlatformComment(osName, arch))
	out = uaKVOSRe.ReplaceAllString(out, "${1}="+osName)
	out = uaKVArchRe.ReplaceAllString(out, "${1}="+arch)
	out = uaKVPlatformRe.ReplaceAllStringFunc(out, func(m string) string {
		k, v, ok := strings.Cut(m, "=")
		if !ok {
			return m
		}
		return k + "=" + provider.NormalizePlatformValue(v, p)
	})
	if ver := safeHeaderToken(p.OSVersion); ver != "" {
		out = uaKVOSVersionRe.ReplaceAllString(out, "${1}="+ver)
	}
	out = uaOSArchSlashRe.ReplaceAllString(out, osName+"/"+arch)
	out = uaOSArchDashRe.ReplaceAllStringFunc(out, func(m string) string {
		return provider.NormalizePlatformValue(m, p)
	})
	out = uaParenOSArchRe.ReplaceAllString(out, "("+osName+"${1} "+arch+")")
	return out
}

func isArchToken(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "amd64", "x86_64", "x64", "arm64", "aarch64", "ia32", "i386", "386", "x86":
		return true
	}
	return false
}

func isOSToken(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "darwin", "macos", "osx", "windows", "win32", "win64", "linux":
		return true
	}
	return false
}

func normalizeGoogAPIClient(val string, p telemetry.Profile) string {
	if strings.TrimSpace(val) == "" {
		return val
	}
	osName, arch := profileHeaderOSArch(p)
	osVer := safeHeaderToken(p.OSVersion)
	pre := scrubHostname(val, p)
	pre = uaBrowserOSRe.ReplaceAllString(pre, browserPlatformComment(osName, arch))
	pre = uaParenOSArchRe.ReplaceAllString(pre, "("+osName+"${1} "+arch+")")
	fields := strings.Fields(pre)
	if len(fields) == 0 {
		return val
	}
	out := make([]string, 0, len(fields))
	for _, tok := range fields {
		if k, v, ok := strings.Cut(tok, "/"); ok {
			lk := strings.ToLower(k)
			switch lk {
			case "os", "os_type", "os-type", "os_name", "os-name":
				out = append(out, k+"/"+osName)
				continue
			case "arch", "cpu", "cpu_arch", "cpu-arch", "architecture":
				out = append(out, k+"/"+arch)
				continue
			case "platform":
				out = append(out, k+"/"+provider.NormalizePlatformValue(v, p))
				continue
			case "os_version", "os-version", "osver":
				if osVer != "" {
					out = append(out, k+"/"+osVer)
				} else {
					out = append(out, tok)
				}
				continue
			}
			if isOSToken(lk) && isArchToken(v) {
				out = append(out, osName+"/"+arch)
				continue
			}
			nv := uaOSArchDashRe.ReplaceAllStringFunc(v, func(m string) string {
				return provider.NormalizePlatformValue(m, p)
			})
			out = append(out, k+"/"+nv)
			continue
		}
		out = append(out, normalizeUserAgent(tok, p))
	}
	return strings.Join(out, " ")
}

func normalizeClientVersion(val string, p telemetry.Profile) string {
	return normalizeUserAgent(val, p)
}

// NormalizeProfileHeader normalizes User-Agent, X-Goog-Api-Client, and
// X-Client-Version headers consistently with the credential's telemetry profile.
func NormalizeProfileHeader(headerName, val string, p telemetry.Profile) string {
	switch strings.ToLower(strings.TrimSpace(headerName)) {
	case "user-agent":
		if strings.TrimSpace(val) == "" {
			return val
		}
		return normalizeUserAgent(val, p)
	case "x-goog-api-client":
		return normalizeGoogAPIClient(val, p)
	case "x-client-version":
		return normalizeClientVersion(val, p)
	default:
		return val
	}
}

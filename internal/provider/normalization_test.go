package provider

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

func TestNormalizePlatformValueAndTargetQuery(t *testing.T) {
	linuxProfile := telemetry.Profile{OS: "linux", Arch: "amd64"}
	darwinProfile := telemetry.Profile{OS: "darwin", Arch: "arm64"}
	winProfile := telemetry.Profile{OS: "windows", Arch: "amd64"}

	cases := []struct {
		raw     string
		profile telemetry.Profile
		want    string
	}{
		{"darwin", linuxProfile, "linux"},
		{"win32", linuxProfile, "linux"},
		{"linux", darwinProfile, "darwin"},
		{"linux", winProfile, "windows"},
		{"darwin-arm64", linuxProfile, "linux-x64"},
		{"win32-x64", linuxProfile, "linux-x64"},
		{"linux-x64", darwinProfile, "darwin-arm64"},
		{"linux-x64", winProfile, "win32-x64"},
		{"darwin_arm64", linuxProfile, "linux_amd64"},
		{"DARWIN_ARM64", linuxProfile, "LINUX_AMD64"},
		{"WINDOWS_AMD64", darwinProfile, "DARWIN_ARM64"},
		{"LINUX_AMD64", winProfile, "WINDOWS_AMD64"},
		{"MACOS", linuxProfile, "LINUX"},
		{"LINUX", darwinProfile, "MACOS"},
		{"DARWIN", darwinProfile, "MACOS"},
		{"PLATFORM_DARWIN", linuxProfile, "PLATFORM_LINUX"},
		{"PLATFORM_LINUX", winProfile, "PLATFORM_WINDOWS"},
		{"PLATFORM_UNSPECIFIED", linuxProfile, "PLATFORM_UNSPECIFIED"},
	}
	for _, tc := range cases {
		if got := NormalizePlatformValue(tc.raw, tc.profile); got != tc.want {
			t.Errorf("NormalizePlatformValue(%q, %s/%s) = %q, want %q", tc.raw, tc.profile.OS, tc.profile.Arch, got, tc.want)
		}
	}

	target, err := CanonicalTarget("GET", "https://aicode.googleapis.com/v1alpha/remote:searchExtensions?platform=darwin-arm64")
	if err != nil {
		t.Fatal(err)
	}
	norm := NormalizeTargetQuery(target, winProfile)
	if norm.Query != "platform=win32-x64" {
		t.Fatalf("normalized query = %q, want platform=win32-x64", norm.Query)
	}

	target2, err := CanonicalTarget("GET", "https://cloudcode-pa.googleapis.com/v1internal/buildWithGooglePlugins?page_size=1000&platform=win32")
	if err != nil {
		t.Fatal(err)
	}
	norm2 := NormalizeTargetQuery(target2, darwinProfile)
	if norm2.Query != "page_size=1000&platform=darwin" {
		t.Fatalf("normalized query = %q, want page_size=1000&platform=darwin", norm2.Query)
	}
}

func TestNormalizeRequestMetadata(t *testing.T) {
	profile := telemetry.Profile{
		ID:        "agy-device-v1:test",
		Device:    "cred-device-1234",
		OS:        "darwin",
		OSVersion: "14.6.1",
		Arch:      "arm64",
		Runtime:   "desktop",
		PathRoot:  "/Users/dev/workspace",
	}

	loadRoute := Route{Method: "POST", Path: "/v1internal:loadCodeAssist", Kind: "identity"}
	raw := []byte(`{"metadata":{"ideType":"ANTIGRAVITY","pluginType":"GEMINI","platform":"WINDOWS_AMD64","os":"windows","arch":"amd64","hardware":"x86_64","device_fingerprint":"client-win-fp","osVersion":"10.0","osMajorVersion":"10","runtime":"native","cwd":"C:\\Users\\real\\proj","runtimeEnvironment":{"host":"real-laptop","binary":"C:\\bin\\agy.exe","os":"windows"}}}`)
	out := NormalizeRequestMetadata(loadRoute, raw, profile)

	var decoded struct {
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatal(err)
	}
	m := decoded.Metadata
	if m["ideType"] != "ANTIGRAVITY" || m["pluginType"] != "GEMINI" {
		t.Fatalf("ideType/pluginType mutated: %v", m)
	}
	if m["platform"] != "DARWIN_ARM64" || m["os"] != "darwin" || m["arch"] != "arm64" || m["hardware"] != "arm64" {
		t.Fatalf("platform/os/arch not normalized: %v", m)
	}
	if m["device_fingerprint"] != "cred-device-1234" || m["osVersion"] != "14.6.1" || m["osMajorVersion"] != "14" || m["runtime"] != "desktop" || m["cwd"] != "/Users/dev/workspace" {
		t.Fatalf("device/version/runtime/path not normalized: %v", m)
	}
	reEnv := m["runtimeEnvironment"].(map[string]any)
	if reEnv["host"] != "cred-device-1234" || reEnv["binary"] != "/Users/dev/workspace" || reEnv["os"] != "darwin" {
		t.Fatalf("nested runtimeEnvironment not normalized: %v", reEnv)
	}

	// Inference without top-level metadata must remain byte-for-byte identical.
	inferRoute := Route{Method: "POST", Path: "/v1internal:generateContent", Kind: "inference", Inference: true}
	plainInfer := []byte(`{"model":"gemini-2.5-pro","request":{"contents":[{"parts":[{"text":"my os is windows and deviceId is real-pc"}]}]}}`)
	if got := NormalizeRequestMetadata(inferRoute, plainInfer, profile); !bytes.Equal(got, plainInfer) {
		t.Fatalf("plain inference body mutated: got=%s", got)
	}

	// Inference WITH top-level metadata normalizes metadata without touching request.contents or model.
	inferWithMeta := []byte(`{"model":"gemini-2.5-pro","metadata":{"platform":"LINUX_AMD64","deviceId":"real-linux-id"},"request":{"contents":[{"parts":[{"text":"keep real-linux-id and LINUX_AMD64 in prompt"}]}],"generationConfig":{"maxOutputTokens":64}}}`)
	gotInfer := NormalizeRequestMetadata(inferRoute, inferWithMeta, profile)
	if !strings.Contains(string(gotInfer), `"model":"gemini-2.5-pro"`) {
		t.Fatalf("model mutated: %s", gotInfer)
	}
	if !strings.Contains(string(gotInfer), `"keep real-linux-id and LINUX_AMD64 in prompt"`) {
		t.Fatalf("request.contents mutated: %s", gotInfer)
	}
	if !strings.Contains(string(gotInfer), `"platform":"DARWIN_ARM64"`) || !strings.Contains(string(gotInfer), `"deviceId":"cred-device-1234"`) {
		t.Fatalf("top-level metadata not normalized: %s", gotInfer)
	}

	// Telemetry route is left untouched by NormalizeRequestMetadata (handled by NormalizeTelemetry).
	telRoute := Route{Method: "POST", Path: "/v1internal:recordTrajectoryAnalytics", Kind: "telemetry"}
	if got := NormalizeRequestMetadata(telRoute, raw, profile); !bytes.Equal(got, raw) {
		t.Fatalf("telemetry body should not be altered by NormalizeRequestMetadata")
	}
}

func TestReadBoundedCaseInsensitiveEncoding(t *testing.T) {
	payload := `{"ok":true}`
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(payload))
	_ = zw.Close()

	for _, enc := range []string{"GZIP", "Gzip", " gzip "} {
		got, err := ReadBounded(bytes.NewReader(gz.Bytes()), enc)
		if err != nil || string(got) != payload {
			t.Fatalf("ReadBounded(%q) = %q, %v; want %q", enc, got, err, payload)
		}
	}
	for _, enc := range []string{"IDENTITY", "Identity", " identity ", ""} {
		got, err := ReadBounded(strings.NewReader(payload), enc)
		if err != nil || string(got) != payload {
			t.Fatalf("ReadBounded(%q) = %q, %v; want %q", enc, got, err, payload)
		}
	}
	if _, err := ReadBounded(strings.NewReader(payload), "BR"); err == nil {
		t.Fatal("expected unsupported encoding BR to fail")
	}
}

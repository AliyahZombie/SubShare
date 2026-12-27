// Package native manages private state and process lifecycles for official CLIs.
package native

import (
	"context"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const Version = "1.5.27"
const TokenRelative = ".gemini/antigravity-cli/antigravity-oauth-token"

var ErrNative = errors.New("native_cli_unavailable")

type Home struct {
	Path string
	Env  []string
	Root *os.Root
}
type Options struct {
	Base, Proxy, CA string
	Profile         []byte
	ShortTemp       bool
}

func New(o Options) (*Home, error) {
	path, e := os.MkdirTemp(o.Base, "subshare-native-")
	if e != nil {
		return nil, fmt.Errorf("%w: create isolated native home directory under %q failed: %v", ErrNative, o.Base, e)
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		os.RemoveAll(path)
		return nil, fmt.Errorf("%w: open isolated native home root %q failed: %v", ErrNative, path, e)
	}
	h := &Home{Path: path, Root: root}
	ok := false
	defer func() {
		if !ok {
			h.Close()
		}
	}()
	for _, rel := range []string{".gemini/antigravity-cli/cache", ".gemini/config", ".config", ".cache", ".local/share", ".local/state", "runtime", "tmp", "workspace"} {
		target := filepath.Join(path, rel)
		if e = os.MkdirAll(target, 0700); e != nil {
			return nil, fmt.Errorf("%w: create isolated native subdirectory %q failed: %v", ErrNative, target, e)
		}
	}
	if runtime.GOOS == "windows" {
		for _, rel := range []string{"AppData", "AppData/Roaming", "AppData/Local", "AppData/Local/Temp"} {
			target := filepath.Join(path, filepath.FromSlash(rel))
			if e = os.MkdirAll(target, 0700); e != nil {
				return nil, fmt.Errorf("%w: create isolated native Windows subdirectory %q failed: %v", ErrNative, target, e)
			}
		}
	}
	app, e := privatefs.Open(filepath.Join(path, ".gemini/antigravity-cli"))
	if e != nil {
		return nil, e
	}
	defer app.Close()
	if len(o.Profile) > 0 {
		if e = app.Write("antigravity-oauth-token", o.Profile); e != nil {
			return nil, e
		}
	}
	if e = app.Write("settings.json", []byte(`{}`)); e != nil {
		return nil, e
	}
	cache, e := privatefs.Open(filepath.Join(path, ".gemini/antigravity-cli/cache"))
	if e != nil {
		return nil, e
	}
	e = cache.Write("onboarding.json", []byte(`{"consumerOnboardingComplete":true,"onboardingComplete":true,"enterpriseOnboardingComplete":false}`))
	cache.Close()
	if e != nil {
		return nil, e
	}
	env := map[string]string{
		"HOME":                             path,
		"USERPROFILE":                      path,
		"XDG_CONFIG_HOME":                  filepath.Join(path, ".config"),
		"XDG_DATA_HOME":                    filepath.Join(path, ".local", "share"),
		"XDG_CACHE_HOME":                   filepath.Join(path, ".cache"),
		"XDG_STATE_HOME":                   filepath.Join(path, ".local", "state"),
		"XDG_RUNTIME_DIR":                  filepath.Join(path, "runtime"),
		"TMPDIR":                           filepath.Join(path, "tmp"),
		"TMP":                              filepath.Join(path, "tmp"),
		"TEMP":                             filepath.Join(path, "tmp"),
		"PATH":                             "/usr/local/bin:/usr/bin:/bin",
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "true",
		"AGY_CLI_DISABLE_AUTO_UPDATE":      "true",
		"AGY_CLI_MODEL_API_MAX_RETRIES":    "0",
		"NO_PROXY":                         "",
		"no_proxy":                         "",
		"DBUS_SESSION_BUS_ADDRESS":         "unix:path=" + filepath.Join(path, "no-keyring"),
		"SSH_CONNECTION":                   "subshare-isolated",
		"LANG":                             "C.UTF-8",
	}
	if runtime.GOOS == "windows" {
		env["APPDATA"] = filepath.Join(path, "AppData", "Roaming")
		env["LOCALAPPDATA"] = filepath.Join(path, "AppData", "Local")
		env["TEMP"] = filepath.Join(path, "AppData", "Local", "Temp")
		env["TMP"] = env["TEMP"]
		for _, k := range []string{"PATH", "SystemRoot", "ComSpec", "PATHEXT"} {
			if v := os.Getenv(k); v != "" {
				env[k] = v
			}
		}
	} else if runtime.GOOS == "darwin" {
		env["PATH"] = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
	}
	if o.ShortTemp {
		scratch, e := shortScratch(h)
		if e != nil {
			return nil, e
		}
		for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
			env[k] = filepath.Join(scratch, "tmp")
		}
		env["XDG_RUNTIME_DIR"] = filepath.Join(scratch, "runtime")
	}
	// Only terminal presentation crosses the environment boundary.
	for _, k := range []string{"TERM", "COLORTERM", "NO_COLOR", "COLUMNS", "LINES"} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	if o.Proxy != "" {
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
			env[k] = o.Proxy
		}
	}
	if o.CA != "" {
		for _, k := range []string{"SSL_CERT_FILE", "AGY_CA_CERT", "NODE_EXTRA_CA_CERTS"} {
			env[k] = o.CA
		}
	}
	for k, v := range env {
		h.Env = append(h.Env, k+"="+v)
	}
	ok = true
	return h, nil
}
func (h *Home) Close() error {
	StopHomeProcesses(h.Path)
	CleanupScratch(h.Path)
	if h.Root != nil {
		h.Root.Close()
	}
	return os.RemoveAll(h.Path)
}
func (h *Home) ReadProfile() ([]byte, error) {
	d, e := privatefs.OpenWithin(h.Root, ".gemini/antigravity-cli")
	if e != nil {
		return nil, e
	}
	defer d.Close()
	return d.Read("antigravity-oauth-token", 65536)
}

// IsExecutable reports whether info/path represents an executable regular file on the current OS.
func IsExecutable(info os.FileInfo, path string) bool {
	if info == nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".exe", ".cmd", ".bat", ".com":
			return true
		default:
			return false
		}
	}
	return info.Mode().Perm()&0111 != 0
}

func Resolve(path string) (string, error) {
	if path == "" {
		switch runtime.GOOS {
		case "windows":
			if p, err := exec.LookPath("agy.exe"); err == nil {
				path = p
			} else if local := os.Getenv("LOCALAPPDATA"); local != "" {
				path = filepath.Join(local, "agy", "bin", "agy.exe")
			}
		case "darwin":
			if p, err := exec.LookPath("agy"); err == nil {
				path = p
			} else if _, err := os.Stat("/opt/homebrew/bin/agy"); err == nil {
				path = "/opt/homebrew/bin/agy"
			} else {
				path = "/usr/local/bin/agy"
			}
		default:
			path = "/usr/local/bin/agy"
		}
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: native agy executable path %q must be an absolute path", ErrNative, path)
	}
	info, e := os.Stat(path)
	if e != nil {
		return "", fmt.Errorf("%w: stat native agy executable %q failed: %v", ErrNative, path, e)
	}
	if !IsExecutable(info, path) {
		return "", fmt.Errorf("%w: native agy path %q is not an executable regular file (mode=%s)", ErrNative, path, info.Mode())
	}
	return path, nil
}
func CheckVersion(ctx context.Context, path string, h *Home) error {
	_, e := DetectVersion(ctx, path, h)
	return e
}
func DetectVersion(ctx context.Context, path string, h *Home) (string, error) {
	// Version probing must never load account credentials or initiate renewal.
	probe, e := New(Options{Base: h.Path})
	if e != nil {
		return "", e
	}
	defer probe.Close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = probe.Env
	cmd.Dir = filepath.Join(probe.Path, "workspace")
	var output limitedBuffer
	output.limit = 256
	cmd.Stdout = &output
	var stderr limitedBuffer
	stderr.limit = 1024
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("native_version_probe_failed: running %q --version failed: %v (stderr=%q)", path, err, strings.TrimSpace(stderr.String()))
	}
	version := strings.TrimSpace(output.String())
	if version != "1.5.27" && version != "1.5.28" && version != "1.5.29" && version != "1.5.30" {
		return "", fmt.Errorf("unsupported_native_version: %q reported version %q (supported: 1.5.27, 1.5.28, 1.5.29, 1.5.30)", path, version)
	}
	return version, nil
}

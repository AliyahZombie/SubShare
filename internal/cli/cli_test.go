package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/core/targets/antigravity"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

type harness struct {
	apps  []targets.Adapter
	dir   string
	vault *clienttest.Vault
}

func setup(t *testing.T) harness {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return harness{dir: filepath.Join(home, "state folder"), vault: &clienttest.Vault{}}
}
func (h harness) invoke(t *testing.T, want int, key string, args ...string) string {
	t.Helper()
	in, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer in.Close()
	if _, e := io.WriteString(w, key+"\n"); e != nil {
		t.Fatal(e)
	}
	w.Close()
	var out, diag bytes.Buffer
	code := run(t.Context(), append([]string{"--state-dir", h.dir}, args...), in, &out, &diag, func(o core.Options) (*core.Core, error) {
		if o.Kind != core.CLI || o.StateDir != h.dir {
			t.Fatalf("options %+v", o)
		}
		o.Vault = h.vault
		o.Applications = h.apps
		return core.Open(o)
	})
	if strings.Contains(diag.String()+out.String(), clienttest.Key) {
		t.Fatal("key echoed")
	}
	if code != want {
		t.Fatalf("%v returned %d, want %d: %s %s", args, code, want, diag.String(), out.String())
	}
	if want != 0 {
		return diag.String()
	}
	return out.String()
}
func TestProfileWorkflowAndScriptOutput(t *testing.T) {
	h := setup(t)
	url := clienttest.Server(t)
	result := h.invoke(t, 0, clienttest.Key, "--non-interactive", "profile", "add", "--server", url, "--name", "team", "--json")
	var p core.Profiles
	if err := json.Unmarshal([]byte(result), &p); err != nil || p.Active != "team" || len(p.Profiles) != 1 {
		t.Fatal(result, err)
	}
	if got := h.invoke(t, 0, "", "profile", "list", "--json"); json.Unmarshal([]byte(got), &p) != nil || len(p.Profiles) != 1 || p.Profiles[0].Name != "team" {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"balance"}, {"requests"}, {"status"}, {"billing", "--json"}, {"billing", "attempt-1", "--json"}, {"models", "--json"}, {"cancel", "attempt-1", "--json"}} {
		if got := h.invoke(t, 0, "", args...); !json.Valid([]byte(got)) {
			t.Fatal(got)
		}
	}
	if got := h.invoke(t, 0, "", "use", "local", "--quiet"); got != "" {
		t.Fatal(got)
	}
	if msg := h.invoke(t, 1, "", "balance", "--json"); !json.Valid([]byte(msg)) || !strings.Contains(msg, "login_required") {
		t.Fatal(msg)
	}
	h.invoke(t, 0, "", "profile", "use", "team")
	h.invoke(t, 0, "", "logout")
	if h.vault.Count() != 0 {
		t.Fatal("left key in keyring")
	}
	if got := h.invoke(t, 0, "", "profile", "list", "--json"); json.Unmarshal([]byte(got), &p) != nil || len(p.Profiles) != 0 || p.Active != core.Local {
		t.Fatal(got)
	}
}
func TestNonInteractiveAndEphemeralAccount(t *testing.T) {
	h := setup(t)
	url := clienttest.Server(t)
	h.vault.Locked = true
	got := h.invoke(t, 0, clienttest.Key, "--json", "--non-interactive", "balance", "--server", url, "--key-stdin")
	if !strings.Contains(got, `"posted_nanos":"9223372036854775807"`) {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "profiles-v2.json")); !os.IsNotExist(err) || h.vault.Count() != 0 {
		t.Fatalf("one-off persisted state: %v", err)
	}
	for _, args := range [][]string{{"use", "--non-interactive"}, {"balance", "--key-stdin"}, {"requests", "--server", url}, {"login", "--name", "x"}, {"config", "clear", "unknown"}, {"no-such-command"}, {"profile", "unknown"}, {"config", "bad"}, {"shim", "bad"}} {
		if msg := h.invoke(t, 2, "", args...); msg == "" {
			t.Fatal(args)
		}
	}
	if got := h.invoke(t, 1, "bad", "login", "--server", url, "--name", "team"); !strings.Contains(got, "invalid_api_key") {
		t.Fatal(got)
	}
	if got := h.invoke(t, 0, "", "completion", "powershell"); !strings.Contains(got, "subshare") {
		t.Fatal("no completions")
	}
	if got := h.invoke(t, 0, "", "version", "--json"); !json.Valid([]byte(got)) {
		t.Fatal(got)
	}
	if decimal("0") != "0" || decimal("10000000000") != "10" || decimal("-1") != "-0.000000001" || decimal("9223372036854775807") != "9223372036.854775807" {
		t.Fatal("money rounding regression")
	}
}
func TestShellAndConfigUseOnlyIsolatedPaths(t *testing.T) {
	h := setup(t)
	if got := h.invoke(t, 0, "", "config", "get"); !json.Valid([]byte(got)) {
		t.Fatal(got)
	}
	h.invoke(t, 1, "", "config", "set", "app-path", filepath.Join(h.dir, "missing"))
	h.invoke(t, 0, "", "config", "clear", "app-path")
	h.invoke(t, 0, "", "shim", "install")
	if got := h.invoke(t, 0, "", "shim", "status", "--json"); !strings.Contains(got, `"managed":true`) || strings.Contains(got, "stale_target") {
		t.Fatal(got)
	}
	h.invoke(t, 0, "", "shim", "remove")
	path := filepath.Join(h.dir, "bin", antigravity.ShimFileName())
	if err := os.WriteFile(path, []byte("unmanaged"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "repair", "remove"} {
		if got := h.invoke(t, 1, "", "shim", action); !strings.Contains(got, "shim_path_conflict") {
			t.Fatal(got)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "unmanaged" {
		t.Fatal("clobbered a user file")
	}
}

func TestNativeCLIChild(t *testing.T) {
	if os.Getenv("SUBSHARE_CLI_TEST_CHILD") != "yes" {
		return
	}
	args := os.Args
	if len(args) != 6 || args[2] != "--" || args[3] != "--json" || args[4] != "with space" || args[5] != "中文" {
		os.Exit(3)
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil || string(data) != "input text\n" {
		os.Exit(4)
	}
	_, _ = io.WriteString(os.Stderr, "native diagnostic")
	os.Exit(17)
}

func TestNativePassthroughPreservesArgumentsAndExitCode(t *testing.T) {
	h := setup(t)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "example cli.exe")
	if e = os.WriteFile(path, data, 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("SUBSHARE_AGY", path)
	t.Setenv("SUBSHARE_CLI_TEST_CHILD", "yes")
	msg := h.invoke(t, 17, "input text", "run-agy", "-test.run=^TestNativeCLIChild$", "--", "--json", "with space", "中文")
	if !strings.Contains(msg, "native diagnostic") {
		t.Fatal(msg)
	}
	if _, err := os.Stat(h.dir); err != nil {
		t.Fatal("root --state-dir was not respected", err)
	}
}

func TestApplicationCommandsUseSelectedCapabilities(t *testing.T) {
	h := setup(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli := &clienttest.Executable{Kind: "cli", Path: exe}
	desktop := &clienttest.Executable{Kind: "app", Path: exe}
	h.apps = []targets.Adapter{
		antigravity.Application(h.dir),
		{ID: "terminal", Name: "Terminal", CLI: cli},
		{ID: "viewer", Name: "Viewer", Desktop: desktop},
	}
	out := h.invoke(t, 0, "", "apps", "--json")
	var apps []targets.Info
	if json.Unmarshal([]byte(out), &apps) != nil || len(apps) != 3 || apps[1].ID != "terminal" || apps[1].Desktop || !apps[2].Desktop || apps[2].CLI {
		t.Fatal(out)
	}
	if cli.Detections.Load() != 0 || desktop.Detections.Load() != 0 {
		t.Fatal("listing probed executables")
	}
	h.invoke(t, 0, "", "--app", "terminal", "config", "set", "cli-path", "test-cli")
	h.invoke(t, 0, "", "--app", "viewer", "config", "set", "app-path", "test-app")
	h.invoke(t, 0, "", "--app", "viewer", "config", "reset")
	if got := h.invoke(t, 0, "", "config", "get", "--app", "terminal"); !strings.Contains(got, "test-cli") {
		t.Fatal(got)
	}
	if got := h.invoke(t, 0, "", "--app", "viewer", "config", "get"); strings.Contains(got, "test-app") {
		t.Fatal(got)
	}
	var report targets.TargetsReport
	if got := h.invoke(t, 0, "", "--app", "terminal", "detect", "--json"); json.Unmarshal([]byte(got), &report) != nil || report.CLI == nil || report.App != nil || report.Application.ID != "terminal" || report.CLI.ConfiguredPath != "test-cli" {
		t.Fatal(got)
	}
	if got := h.invoke(t, 0, "", "--app", "viewer", "doctor"); !strings.Contains(got, "Viewer") || strings.Contains(got, "Native CLI") {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"terminal", "run-app"}, {"viewer", "run"}, {"viewer", "config", "set", "cli-path", "invalid"}} {
		if got := h.invoke(t, 1, "", append([]string{"--app"}, args...)...); !strings.Contains(got, "unsupported_target") {
			t.Fatal(got)
		}
	}
	for _, args := range [][]string{{"terminal", "shim", "install"}, {"terminal", "run-agy"}, {"viewer", "run-agy-app"}} {
		if got := h.invoke(t, 2, "", append([]string{"--app"}, args...)...); !strings.Contains(got, "agy_only") {
			t.Fatal(got)
		}
	}
	for _, id := range []string{"", "missing", "../agy"} {
		if got := h.invoke(t, 2, "", "--app", id, "run"); !strings.Contains(got, "unknown_app") {
			t.Fatal(got)
		}
	}
	t.Setenv("SUBSHARE_CLI_TEST_CHILD", "yes")
	for _, run := range [][]string{{"--app", "terminal", "run"}, {"--app", "viewer", "run-app", "--foreground"}} {
		msg := h.invoke(t, 17, "input text", append(run, "-test.run=^TestNativeCLIChild$", "--", "--json", "with space", "中文")...)
		if !strings.Contains(msg, "native diagnostic") {
			t.Fatal(msg)
		}
	}
}

func TestDefaultUsesCatalogOrderWhileAGYCommandsStayPinned(t *testing.T) {
	h := setup(t)
	h.apps = []targets.Adapter{{ID: "other", Name: "Other", CLI: &clienttest.Executable{Kind: "cli"}}}
	if got := h.invoke(t, 0, "", "config", "get"); !strings.Contains(got, `"app_id":"other"`) {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"run-agy"}, {"run-agy-app"}, {"shim", "install"}} {
		if got := h.invoke(t, 2, "", args...); !strings.Contains(got, "unknown_app") {
			t.Fatal(got)
		}
	}
}

func TestRecoverLocalCLIIsExplicitAndRepeatable(t *testing.T) {
	h := setup(t)
	h.vault.Locked = true
	h.invoke(t, 0, "", "recover-local", "--json")
	path := filepath.Join(h.dir, "state.json")
	const original = `{"active_profile":"test-previous","local_existed":false}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var preview core.LegacyStatus
	got := h.invoke(t, 0, "", "recover-local", "--json")
	if json.Unmarshal([]byte(got), &preview) != nil || !preview.Pending || strings.Contains(got, "test-previous") {
		t.Fatal(got)
	}
	if text := h.invoke(t, 0, "", "recover-local"); !strings.Contains(text, "--apply") {
		t.Fatal(text)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != original {
		t.Fatal("preview applied changes", err)
	}
	var result core.RecoveryResult
	got = h.invoke(t, 0, "", "--non-interactive", "recover-local", "--apply", "--json")
	if json.Unmarshal([]byte(got), &result) != nil || result.Archive == "" || result.Status.Pending || strings.Contains(got, "test-previous") {
		t.Fatal(got)
	}
	if b, err := os.ReadFile(filepath.Join(h.dir, result.Archive)); err != nil || string(b) != original {
		t.Fatal("incorrect CLI backup", err)
	}
	if text := h.invoke(t, 0, "", "recover-local", "--apply"); !strings.Contains(text, "No changes needed") {
		t.Fatal(text)
	}
	if h.vault.Count() != 0 {
		t.Fatal("used the system vault")
	}
}

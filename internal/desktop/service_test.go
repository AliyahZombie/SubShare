package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

type testHost struct {
	report, picked string
	start, quit    bool
	prefs          core.Preferences
}

func (h *testHost) PickApp(name string) (string, error) { h.picked = name; return "test app", nil }
func (h *testHost) SaveReport() (string, error)         { return h.report, nil }
func (h *testHost) Autostart() (bool, error)            { return h.start, nil }
func (h *testHost) SetAutostart(on bool) error          { h.start = on; return nil }
func (h *testHost) Configure(p core.Preferences)        { h.prefs = p }
func (h *testHost) Quit()                               { h.quit = true }
func openTestClient(t *testing.T, o core.Options) *core.Core {
	t.Helper()
	c, e := core.Open(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func TestDesktopAndCLIShareOnlySavedProfiles(t *testing.T) {
	dir := clienttest.StateDir(t)
	v := &clienttest.Vault{}
	c := openTestClient(t, core.Options{Kind: core.Desktop, StateDir: dir, Vault: v})
	cli := openTestClient(t, core.Options{Kind: core.CLI, StateDir: dir, Vault: v})
	svc := New(c, &testHost{})
	ctx := t.Context()
	server := clienttest.Server(t)
	if _, e := cli.Login(ctx, "demo", server, clienttest.Key, false); e != nil {
		t.Fatal(e)
	}
	if p, e := svc.Profiles(); e != nil || p.Active != core.Local || len(p.Profiles) != 1 {
		t.Fatal(p, e)
	}
	if _, e := svc.Account(ctx, ""); e == nil {
		t.Fatal("accepted empty revision")
	}
	p, e := svc.Select("demo")
	if e != nil {
		t.Fatal(e)
	}
	r := p.Revision
	if _, e = cli.Select(core.Local); e != nil {
		t.Fatal(e)
	}
	if a, e := svc.Account(ctx, r); e != nil || a.Username != "sample-user" {
		t.Fatal(a, e)
	}
	if b, e := svc.Balance(ctx, r); e != nil || b.Holds != "1" {
		t.Fatal(b, e)
	}
	if rows, e := svc.Requests(ctx, r); e != nil || len(rows.Attempts) != 1 {
		t.Fatal(rows, e)
	}
	if p, e := svc.Pool(ctx, r); e != nil || p.Available != 3 {
		t.Fatal(p, e)
	}
	if m, e := svc.Models(ctx, r); e != nil || len(m.Models) != 1 {
		t.Fatal(m, e)
	}
	if p, e := svc.Ledger(ctx, r, ""); e != nil || p.Next != "9" {
		t.Fatal(p, e)
	}
	if b, e := svc.Bill(ctx, r, "attempt-1"); e != nil || b.Reservation.ID != "attempt-1" {
		t.Fatal(b, e)
	}
	if e := svc.Cancel(ctx, r, "attempt-1"); e != nil {
		t.Fatal(e)
	}
	if _, e := cli.Login(ctx, "demo", server, clienttest.Key, true); e != nil {
		t.Fatal(e)
	}
	if e := svc.Cancel(ctx, r, "attempt-1"); e == nil || !strings.Contains(e.Error(), "stale_profile") {
		t.Fatal(e)
	}
	if _, e := svc.Remove(""); e == nil {
		t.Fatal("accepted implicit deletion")
	}
	if _, e := svc.Remove("demo"); e != nil {
		t.Fatal(e)
	}
	if p, e := cli.Profiles(); e != nil || p.Active != core.Local || len(p.Profiles) != 0 {
		t.Fatal(p, e)
	}
}
func TestHostPreferencesAndRedactedDiagnostics(t *testing.T) {
	dir := clienttest.StateDir(t)
	c := openTestClient(t, core.Options{Kind: core.Desktop, StateDir: dir, Vault: &clienttest.Vault{}})
	h := &testHost{}
	svc := New(c, h)
	server := clienttest.Server(t)
	if _, e := svc.Login(t.Context(), "private-demo", server, clienttest.Key, false); e != nil {
		t.Fatal(e)
	}
	p := core.Preferences{Language: "en", Theme: "dark", CloseToTray: false}
	if e := svc.SavePreferences(p); e != nil || h.prefs != p {
		t.Fatal(e)
	}
	if got, e := svc.Preferences(); e != nil || got != p {
		t.Fatal(got, e)
	}
	if e := svc.SavePreferences(core.Preferences{}); e == nil || h.prefs != p {
		t.Fatal("applied invalid preferences")
	}
	if path, e := svc.PickApp("agy"); e != nil || path != "test app" {
		t.Fatal(path, e)
	}
	if e := svc.SetAutostart(true); e != nil {
		t.Fatal(e)
	}
	if on, e := svc.Autostart(); e != nil || !on {
		t.Fatal(e)
	}
	if ok, e := svc.ExportReport(t.Context(), "agy"); e != nil || ok {
		t.Fatal("save cancel", e)
	}
	h.report = filepath.Join(t.TempDir(), "report.json")
	if ok, e := svc.ExportReport(t.Context(), "agy"); e != nil || !ok {
		t.Fatal(e)
	}
	data, e := os.ReadFile(h.report)
	if e != nil || !json.Valid(data) {
		t.Fatal(e)
	}
	for _, value := range []string{dir, "private-demo", "sample-user", server, clienttest.Key, "state_dir", "profile", "resolved_path"} {
		if strings.Contains(string(data), value) {
			t.Fatal("unexpected identifying information in export")
		}
	}
	if ok, e := svc.ExportReport(t.Context(), "agy"); e == nil || ok || !strings.Contains(e.Error(), "report_exists") {
		t.Fatal(e)
	}
	svc.Quit()
	if !h.quit {
		t.Error("quit not forwarded to host")
	}
}

func TestDesktopDispatchesByApplicationWithoutInvokingCLI(t *testing.T) {
	terminal := &clienttest.Executable{Kind: "cli"}
	alpha := &clienttest.Executable{Kind: "app", PIDs: []int{66}}
	beta := &clienttest.Executable{Kind: "app"}
	c := openTestClient(t, core.Options{Kind: core.Desktop, StateDir: clienttest.StateDir(t), Vault: &clienttest.Vault{},
		Applications: []targets.Adapter{
			{ID: "alpha", Name: "Alpha", CLI: terminal, Desktop: alpha},
			{ID: "terminal", Name: "Terminal", CLI: terminal},
			{ID: "beta", Name: "Beta", Desktop: beta},
		}})
	h := &testHost{}
	svc := New(c, h)
	if apps := svc.Applications(); len(apps) != 2 || apps[0].ID != "alpha" || apps[1].ID != "beta" {
		t.Fatal(apps)
	}
	ctx := t.Context()
	p, err := svc.Login(ctx, "studio", clienttest.Server(t), clienttest.Key, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SavePreferences(core.Preferences{Theme: "light", Language: "en", AppID: "beta"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PickApp("beta"); err != nil || h.picked != "Beta" {
		t.Fatal(h.picked, err)
	}
	if i, err := svc.SaveAppPath(ctx, "beta", "beta.exe"); err != nil || i.AppID != "beta" || i.App.ConfiguredPath != "beta.exe" {
		t.Fatal(i, err)
	}
	if i, err := svc.Installation(ctx, "alpha"); err != nil || i.AppID != "alpha" || i.App.ConfiguredPath != "" {
		t.Fatal(i, err)
	}
	if state, err := svc.AppState("alpha"); err != nil || state.AppID != "alpha" || state.PID != 66 {
		t.Fatal(state, err)
	}
	if state, err := svc.AppState("beta"); err != nil || state.Phase != "idle" {
		t.Fatal(state, err)
	}
	if state, err := svc.Launch(ctx, "alpha", p.Revision); err == nil || state.PID != 66 || !strings.Contains(err.Error(), "Alpha") {
		t.Fatal(state, err)
	}
	h.report = filepath.Join(t.TempDir(), "report.json")
	for _, id := range []string{"", "terminal", "unregistered"} {
		if _, err := svc.PickApp(id); err == nil {
			t.Fatal(id)
		}
		if _, err := svc.Installation(ctx, id); err == nil {
			t.Fatal(id)
		}
		if _, err := svc.SaveAppPath(ctx, id, "new.exe"); err == nil {
			t.Fatal(id)
		}
		if _, err := svc.Launch(ctx, id, ""); err == nil {
			t.Fatal(id)
		}
		if _, err := svc.AppState(id); err == nil {
			t.Fatal(id)
		}
		if _, err := svc.ExportReport(ctx, id); err == nil {
			t.Fatal(id)
		}
	}
	if ok, err := svc.ExportReport(ctx, "beta"); !ok || err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(h.report)
	var report map[string]any
	if err != nil || json.Unmarshal(data, &report) != nil || report["app_id"] != "beta" || report["runtime"] != "idle" || strings.Contains(string(data), "beta.exe") {
		t.Fatal(string(data), err)
	}
	if terminal.Detections.Load() != 0 || alpha.Detections.Load() != 1 || beta.Detections.Load() != 2 {
		t.Fatal("unexpected detection activity")
	}
	if got, err := svc.Profiles(); err != nil || got.Revision != p.Revision || got.Active != p.Active {
		t.Fatal(got, err)
	}
	if _, err := svc.Select(core.Local); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Preferences(); err != nil || got.AppID != "beta" {
		t.Fatal(got, err)
	}
}

func TestRecoveryThroughDesktopWithoutCLIOrLogin(t *testing.T) {
	dir := clienttest.StateDir(t)
	c := openTestClient(t, core.Options{Kind: core.Desktop, StateDir: dir, Vault: &clienttest.Vault{Locked: true}})
	svc := New(c, &testHost{})
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(state, []byte(`{"active_profile":"before"}`), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := svc.LegacyStatus()
	if err != nil || !preview.Pending || preview.Revision == "" {
		t.Fatal(preview, err)
	}
	if _, err := svc.RecoverLocal(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "legacy_changed") {
		t.Fatal(err)
	}
	done, err := svc.RecoverLocal(t.Context(), preview.Revision)
	if err != nil || done.Status.Pending || done.Archive == "" {
		t.Fatal(done, err)
	}
	if again, err := svc.LegacyStatus(); err != nil || again.Pending {
		t.Fatal(again, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles-v2.json")); !os.IsNotExist(err) {
		t.Fatal("created account state", err)
	}
}

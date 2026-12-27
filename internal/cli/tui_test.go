package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

func tuiFixture(t *testing.T) (tuiModel, *clienttest.Vault) {
	t.Helper()
	h := setup(t)
	c, err := core.Open(core.Options{StateDir: h.dir, Kind: core.CLI, Vault: h.vault, Applications: []targets.Adapter{{ID: "test-cli", Name: "Test CLI", CLI: &clienttest.Executable{Kind: "cli", Path: "test-cli"}}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	m := newTUIModel(ctx, c, false)
	t.Cleanup(func() { cancel(); m.work.close(); c.Close() })
	m.loading = false
	loaded := m.load()().(tuiLoadedMsg)
	m.data = loaded.data
	m.recomputeStats(time.Now())
	return m, h.vault
}

func tuiResult(t *testing.T, cmd tea.Cmd) tuiResultMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("missing command")
	}
	switch msg := cmd().(type) {
	case tuiResultMsg:
		return msg
	case tea.BatchMsg:
		for _, c := range msg {
			if c == nil {
				continue
			}
			switch r := c().(type) {
			case tuiResultMsg:
				return r
			}
		}
	}
	t.Fatal("missing operation result")
	return tuiResultMsg{}
}

func key(s string) tea.KeyPressMsg {
	special := map[string]rune{
		"tab":       tea.KeyTab,
		"enter":     tea.KeyEnter,
		"esc":       tea.KeyEscape,
		"backspace": tea.KeyBackspace,
		"left":      tea.KeyLeft,
		"right":     tea.KeyRight,
		"up":        tea.KeyUp,
		"down":      tea.KeyDown,
	}
	if c, ok := special[s]; ok {
		return tea.KeyPressMsg{Code: c}
	}
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

func TestTUIServerFormLifecycleAndSecretRetentionOnError(t *testing.T) {
	m, vault := tuiFixture(t)
	url := clienttest.Server(t)
	m.activate(tuiAction{kind: actAddServer})
	// Type name with cursor edit (bubbles textinput), paste URL and API key.
	for _, msg := range []tea.Msg{
		key("w"), key("r"), key("k"), key("left"), key("left"), key("o"),
		key("tab"),
		tea.PasteMsg{Content: url},
		key("tab"),
		tea.PasteMsg{Content: clienttest.Key},
	} {
		next, _ := m.Update(msg)
		m = next.(tuiModel)
	}
	screen, _ := m.render()
	if strings.Contains(screen, clienttest.Key) {
		t.Fatal("key exposed in form")
	}
	if m.form.focus != 2 || m.form.value(0) != "work" {
		t.Fatalf("form state not retained: focus=%d name=%q", m.form.focus, m.form.value(0))
	}

	// Submitting an invalid server URL delegates to core and retains the key for correction.
	m.form.fields[1].input.SetValue("http://not-https.example")
	cmd := m.submit()
	if !m.busy {
		t.Fatal("submission did not lock form")
	}
	if m.submit() != nil {
		t.Fatal("duplicate submission allowed")
	}
	badRes := tuiResult(t, cmd)
	if badRes.err == nil {
		t.Fatal("expected core URL validation error")
	}
	next, _ := m.Update(badRes)
	m = next.(tuiModel)
	if m.form == nil || m.form.value(2) != clienttest.Key {
		t.Fatal("API key should be retained in form so user can fix URL without re-pasting")
	}

	// Fix URL and succeed.
	m.form.fields[1].input.SetValue(url)
	cmd = m.submit()
	result := tuiResult(t, cmd)
	if result.err != nil {
		t.Fatal(result.err)
	}
	next, loadCmd := m.Update(result)
	m = next.(tuiModel)
	var loaded tuiLoadedMsg
	switch msg := loadCmd().(type) {
	case tuiLoadedMsg:
		loaded = msg
	case tea.BatchMsg:
		for _, c := range msg {
			if c == nil {
				continue
			}
			if lm, ok := c().(tuiLoadedMsg); ok {
				loaded = lm
			}
		}
	}
	next, _ = m.Update(loaded)
	m = next.(tuiModel)
	if m.data.profiles.Active != "work" || vault.Count() != 1 {
		t.Fatal("login not saved")
	}

	// Edit server.
	m.activate(tuiAction{kind: actEditServer, value: "work"})
	if m.form.focus != 1 {
		t.Fatalf("edit form should skip readonly name field, got focus=%d", m.form.focus)
	}
	m.form.fields[2].input.SetValue(clienttest.Key)
	r := tuiResult(t, m.submit())
	if r.err != nil {
		t.Fatal(r.err)
	}

	// Confirmation opening and dismissing must never delete a profile.
	m.busy = false
	m.form = nil
	m.activate(tuiAction{kind: actRemoveServer, value: "work"})
	m.formKey(key("esc"))
	p, _ := m.client.Profiles()
	if len(p.Profiles) != 1 {
		t.Fatal("unconfirmed removal")
	}
	m.activate(tuiAction{kind: actRemoveServer, value: "work"})
	r = tuiResult(t, m.submit())
	if r.err != nil {
		t.Fatal(r.err)
	}
	p, _ = m.client.Profiles()
	if len(p.Profiles) != 0 || vault.Count() != 0 {
		t.Fatal("profile/key not removed")
	}
}

func TestTUIRemoteDetailsPaginationPoolAndDetailNavigation(t *testing.T) {
	m, _ := tuiFixture(t)
	url := clienttest.Server(t)
	if _, e := m.client.Login(m.ctx, "work", url, clienttest.Key, false); e != nil {
		t.Fatal(e)
	}
	d := m.load()().(tuiLoadedMsg)
	m.data = d.data
	m.recomputeStats(time.Now())
	if len(d.data.problems) != 0 || len(d.data.requests.Attempts) != 1 || len(d.data.models.Models) != 1 || !d.data.poolLoaded {
		t.Fatalf("load %#v", d)
	}
	// Open bill detail.
	result := tuiResult(t, m.activate(tuiAction{kind: actBill, value: "attempt-1"}))
	if result.err != nil || result.bill == nil || len(result.bill.Settlements) != 1 {
		t.Fatal(result.err)
	}
	next, _ := m.Update(result)
	m = next.(tuiModel)

	// In detail view, j/k scroll detail instead of moving list selection, and c targets billID.
	m.data.requests.Attempts = append(m.data.requests.Attempts, core.Attempt{ID: "attempt-2", Model: "m2", State: "completed"})
	m.selected = 1
	next, _ = m.Update(key("j"))
	m = next.(tuiModel)
	if m.selected != 1 {
		t.Fatalf("detail view j/k mutated hidden list selection: %d", m.selected)
	}
	next, _ = m.Update(key("c"))
	m = next.(tuiModel)
	if m.form == nil || m.form.kind != formCancelRequest || m.form.target != "attempt-1" {
		t.Fatalf("detail view cancel did not target open billID: %#v", m.form)
	}
	// Stale selection check on cancel confirmation.
	m.client.Select(core.Local)
	result = tuiResult(t, m.submit())
	if result.err == nil || !strings.Contains(result.err.Error(), "stale_profile") {
		t.Fatal("cancel not rejected after selection change")
	}
	m.busy = false
	m.form = nil
	m.client.Select("work")

	// Reload and test pagination.
	d = m.load()().(tuiLoadedMsg)
	m.data = d.data
	if m.data.ledger.Next != "" {
		result = tuiResult(t, m.activate(tuiAction{kind: actLoadMore}))
		if result.err != nil || result.ledger == nil {
			t.Fatal("pagination failed", result.err)
		}
	}

	// A delayed response from a previous generation cannot replace fresh data.
	m.generation = 7
	next, _ = m.Update(tuiLoadedMsg{generation: 6, data: tuiData{}})
	if next.(tuiModel).data.profiles.Active != "work" {
		t.Fatal("stale data accepted")
	}
}

func TestTUIFocusPreservesContextAndPollWorksWithNextCursor(t *testing.T) {
	m, _ := tuiFixture(t)
	url := clienttest.Server(t)
	if _, e := m.client.Login(m.ctx, "work", url, clienttest.Key, false); e != nil {
		t.Fatal(e)
	}
	d := m.load()().(tuiLoadedMsg)
	m.data = d.data
	m.page = tuiRequests
	m.billID = "attempt-1"
	m.offset = 4

	// FocusMsg must NOT wipe data or billID while refreshing.
	next, cmd := m.Update(tea.FocusMsg{})
	m = next.(tuiModel)
	if cmd == nil || m.billID != "attempt-1" || m.data.profiles.Active != "work" {
		t.Fatalf("FocusMsg wiped screen state: billID=%q active=%q", m.billID, m.data.profiles.Active)
	}
	// When loaded with the same revision, billID and offset stay intact.
	sameRev := m.data
	next, _ = m.Update(tuiLoadedMsg{generation: m.generation, data: sameRev})
	m = next.(tuiModel)
	if m.billID != "attempt-1" {
		t.Fatal("same-revision refresh cleared open detail")
	}
	// When revision actually changes, billID is cleared.
	otherRev := m.data
	otherRev.profiles.Revision = "different-rev"
	next, _ = m.Update(tuiLoadedMsg{generation: m.generation, data: otherRev})
	m = next.(tuiModel)
	if m.billID != "" {
		t.Fatal("changed revision did not clear stale detail")
	}

	// Poll must STILL trigger when ledger.Next != "" as long as user didn't manually page.
	m.data.ledger.Next = "99"
	m.manualPaged = false
	next, cmd = m.Update(tuiPollMsg{})
	m = next.(tuiModel)
	if !m.loading || cmd == nil {
		t.Fatal("poll should still run when ledger has Next cursor before manual pagination")
	}
	m.loading = false
	m.manualPaged = true
	next, _ = m.Update(tuiPollMsg{})
	m = next.(tuiModel)
	if m.loading {
		t.Fatal("poll should pause after manual pagination")
	}
}

func TestTUIShortcutScopingAndCleanRendering(t *testing.T) {
	m, _ := tuiFixture(t)
	// On Overview, '/' and 'n' must do nothing.
	m.page = tuiOverview
	next, _ := m.Update(key("/"))
	if next.(tuiModel).form != nil {
		t.Fatal("search opened on overview page")
	}
	m.data.ledger.Next = "50"
	next, _ = m.Update(key("n"))
	if next.(tuiModel).busy {
		t.Fatal("load-more triggered on overview page")
	}

	// On Servers page, local mode card must not show edit/remove buttons.
	m.page = tuiServers
	_, hits := m.render()
	for _, h := range hits {
		if (h.action.kind == actEditServer || h.action.kind == actRemoveServer) && h.action.value == core.Local {
			t.Fatalf("local mode rendered invalid action button: %+v", h.action)
		}
	}

	// Apps page must render human-readable recovery status, never raw Go struct syntax.
	m.page = tuiApps
	screen, _ := m.render()
	if strings.Contains(screen, "{Pending:") {
		t.Fatalf("raw Go struct leaked into diagnostics view: %s", screen)
	}

	// No-color mode must render cleanly without ANSI color codes.
	m.noColor = true
	m.pal = newTUIPalette(true)
	screen, _ = m.render()
	if strings.Contains(screen, "\x1b[38;") || strings.Contains(screen, "\x1b[48;") {
		t.Fatal("no-color mode emitted ANSI RGB color sequences")
	}
}

func TestTUIErrorsDoNotMasqueradeAsEmptyAccounts(t *testing.T) {
	m, vault := tuiFixture(t)
	m.client.Login(m.ctx, "work", clienttest.Server(t), clienttest.Key, false)
	vault.Locked = true
	d := m.load()().(tuiLoadedMsg)
	if len(d.data.problems) == 0 {
		t.Fatal("keyring failure swallowed")
	}
	m.data = d.data
	screen, _ := m.render()
	if !strings.Contains(screen, "keyring_locked") {
		t.Fatal("failure missing from UI")
	}
}

func TestTUIRenderedMouseTargetsFormsAndBounds(t *testing.T) {
	m, _ := tuiFixture(t)
	for _, size := range [][2]int{{64, 18}, {80, 24}, {120, 40}, {150, 48}} {
		m.width, m.height = size[0], size[1]
		for page := tuiOverview; page <= tuiModels; page++ {
			m.page = page
			screen, hits := m.render()
			lines := strings.Split(screen, "\n")
			if len(lines) > m.height {
				t.Fatalf("height overflow page %d: %d > %d", page, len(lines), m.height)
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > m.width {
					t.Fatalf("width overflow page %d", page)
				}
			}
			for _, hit := range hits {
				if hit.x < 0 || hit.y < 0 || hit.x+hit.w > m.width || hit.y+hit.h > m.height {
					t.Fatalf("invalid hit: %+v", hit)
				}
			}
		}
	}
	m.width, m.height = 120, 40
	m.page = tuiServers
	_, hits := m.render()
	clicked := false
	for _, h := range hits {
		if h.action.kind == actAddServer {
			next, _ := m.Update(tea.MouseClickMsg{X: h.x, Y: h.y, Button: tea.MouseLeft})
			m = next.(tuiModel)
			clicked = true
			break
		}
	}
	if !clicked || m.form == nil {
		t.Fatal("rendered add button does not work")
	}
	_, hits = m.render()
	for _, h := range hits {
		if h.action.kind == actField && h.action.value == "1" {
			next, _ := m.Update(tea.MouseClickMsg{X: h.x, Y: h.y, Button: tea.MouseLeft})
			m = next.(tuiModel)
			break
		}
	}
	if m.form.focus != 1 {
		t.Fatal("mouse field focus failed")
	}
	next, _ := m.Update(key("esc"))
	if next.(tuiModel).form != nil {
		t.Fatal("escape did not close form")
	}
}

func TestTUIExactSpendingAndEmptySeries(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.FixedZone("test", -8*60*60))
	e := []core.Entry{{Delta: "-9223372036854775807", Reason: "billing:a", CreatedAt: now.Unix()}, {Delta: "-9223372036854775807", Reason: "billing:b", CreatedAt: now.Unix()}, {Delta: "11", Reason: "billing:refund", CreatedAt: now.Unix()}, {Delta: "-500", Reason: "topup", CreatedAt: now.Unix()}, {Delta: "-200", Reason: "billing:old", CreatedAt: now.AddDate(0, 0, -30).Unix()}}
	series, total := tuiSpending(e, 7, now)
	if total.String() != "18446744073709551603" || series[6].Cmp(total) != 0 || tuiBigMoney(total) != "18446744073.709551603" {
		t.Fatal("precision lost", total)
	}
	empty, n := tuiSpending(nil, 7, now)
	if len(empty) != 7 || n.Sign() != 0 {
		t.Fatal("empty spending fabricated")
	}
}

func TestTUIPathAndExportNoRefreshAndErrorDetail(t *testing.T) {
	m, _ := tuiFixture(t)
	m.activate(tuiAction{kind: actSetCLIPath})
	m.form.fields[0].input.SetValue("test-cli")
	r := tuiResult(t, m.submit())
	if r.err != nil {
		t.Fatal(r.err)
	}
	cfg, _ := m.target().LoadConfig()
	if cfg.CLIPath != "test-cli" {
		t.Fatal("path not saved")
	}
	m.busy = false
	m.form = nil

	// Export through form must set noRefresh=true so dashboard does not reload.
	path := filepath.Join(t.TempDir(), "diagnostics.json")
	m.activate(tuiAction{kind: actExport})
	m.form.fields[0].input.SetValue(path)
	res := tuiResult(t, m.submit())
	if res.err != nil || !res.noRefresh {
		t.Fatalf("expected noRefresh export result, got %+v", res)
	}
	next, refreshCmd := m.Update(res)
	m = next.(tuiModel)
	if refreshCmd != nil || m.loading {
		t.Fatal("export unexpectedly triggered full refresh")
	}
	data, _ := os.ReadFile(path)
	var v map[string]any
	if json.Unmarshal(data, &v) != nil || v["app_id"] != "test-cli" || v["storage"] != "system_keyring" || strings.Contains(string(data), m.client.Diagnostics().StateDir) {
		t.Fatal("bad export", string(data))
	}
	// Existing file produces report_exists, missing parent dir preserves underlying OS error.
	if e := m.exportReport(m.ctx, path); e == nil || !strings.Contains(e.Error(), "report_exists") {
		t.Fatalf("expected report_exists, got %v", e)
	}
	missing := filepath.Join(t.TempDir(), "no-such-dir", "diagnostics.json")
	if e := m.exportReport(m.ctx, missing); e == nil || strings.Contains(e.Error(), "report_exists") {
		t.Fatalf("expected underlying path error, got %v", e)
	}
}

func TestTUISplitCLIArgs(t *testing.T) {
	args, err := splitCLIArgs(`--model "gemini 2.5" --flag='a b' path\ with\ space`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--model", "gemini 2.5", "--flag=a b", "path with space"}
	if len(args) != len(want) {
		t.Fatalf("got %#v want %#v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("arg[%d]=%q want %q", i, args[i], want[i])
		}
	}
	if _, err := splitCLIArgs(`--unclosed "quote`); err == nil {
		t.Fatal("expected unclosed quote error")
	}
}

func TestTUIQueuedWorkAfterCloseDoesNotTouchCore(t *testing.T) {
	var w tuiWork
	var calls atomic.Int32
	cmd := w.command(func() tea.Msg { calls.Add(1); return tuiResultMsg{err: errors.New("unexpected")} })
	w.close()
	if cmd() != nil || calls.Load() != 0 {
		t.Fatal("queued work started after close")
	}
}

func TestTUIRecoveryUsesPreviewAndKeepsV2Profiles(t *testing.T) {
	m, _ := tuiFixture(t)
	if _, err := m.client.Login(m.ctx, "work", clienttest.Server(t), clienttest.Key, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.client.Diagnostics().StateDir, "state.json")
	if err := os.WriteFile(path, []byte(`{"active_profile":"old-server"}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.data.legacy, _ = m.client.LegacyStatus()
	m.activate(tuiAction{kind: actRecoverLocal})
	if m.form == nil || m.form.legacyRevision == "" {
		t.Fatal("no preview revision")
	}
	// An intervening old-client change must invalidate the confirmation.
	os.WriteFile(path, []byte(`{"active_profile":"changed"}`), 0600)
	r := tuiResult(t, m.submit())
	if r.err == nil || !strings.Contains(r.err.Error(), "legacy_changed") {
		t.Fatal("stale recovery applied")
	}
	m.busy = false
	m.form = nil
	m.data.legacy, _ = m.client.LegacyStatus()
	m.activate(tuiAction{kind: actRecoverLocal})
	r = tuiResult(t, m.submit())
	if r.err != nil {
		t.Fatal(r.err)
	}
	p, _ := m.client.Profiles()
	if p.Active != "work" || len(p.Profiles) != 1 {
		t.Fatal("v2 selections altered")
	}
	backups, _ := filepath.Glob(filepath.Join(m.client.Diagnostics().StateDir, "legacy-state-*.json.bak"))
	if len(backups) != 1 {
		t.Fatal("legacy backup missing")
	}
}

func TestTUIScrollClampsSoWheelCanReturnFromBottom(t *testing.T) {
	m, _ := tuiFixture(t)
	m.page = tuiServers
	m.width = 80
	m.height = 24
	for i := 0; i < 20; i++ {
		m.data.profiles.Profiles = append(m.data.profiles.Profiles, core.Profile{Name: strings.Repeat("s", i+1)})
	}
	m.offset = 1 << 20
	m.clampScroll()
	bottom := m.offset
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(tuiModel)
	if bottom == 0 || m.offset != bottom-3 {
		t.Fatal("wheel stuck at bottom", bottom, m.offset)
	}
}

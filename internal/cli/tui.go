package cli

import (
	"cmp"
	"context"
	"errors"
	"io"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/AliyahZombie/SubShare/internal/cli/shell"
	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/nativeprofile"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/core/targets/antigravity"
)

type tuiPage int

const (
	tuiOverview tuiPage = iota
	tuiUsage
	tuiRequests
	tuiBilling
	tuiServers
	tuiApps
	tuiModels
)

var tuiPages = []struct{ name, icon string }{
	{"概览", "◈"}, {"使用统计", "▥"}, {"请求记录", "≡"}, {"账单明细", "◉"},
	{"服务器", "◆"}, {"环境与诊断", "◇"}, {"模型目录", "✦"},
}

type tuiActionKind int

const (
	actNone tuiActionKind = iota
	actPage
	actRefresh
	actField
	actDismiss
	actSubmit
	actAddServer
	actEditServer
	actSelectServer
	actRemoveServer
	actBill
	actCloseBill
	actCancelRequest
	actSearch
	actFilter
	actLoadMore
	actToggleDays
	actNextApp
	actSetCLIPath
	actUseCandidate
	actAutoPath
	actRecoverLocal
	actRecoverNative
	actExport
	actRunCLI
	actShimInstall
	actShimRepair
	actShimRemove
	actShellRCApply
	actShellRCRemove
)

type tuiFormKind int

const (
	formLogin tuiFormKind = iota + 1
	formRemoveServer
	formCancelRequest
	formSearch
	formCLIPath
	formRunCLI
	formRecoverLocal
	formRecoverNative
	formExport
	formShimRemove
	formShellRCApply
	formShellRCRemove
)

type tuiModelCount struct {
	name  string
	count int
}

type tuiStats struct {
	spendSeries   []*big.Int
	spendTotal    *big.Int
	spendPartial  bool
	spendStart    time.Time
	spendEnd      time.Time
	modelCounts   []tuiModelCount
	maxModelCount int
}

type tuiData struct {
	profiles    core.Profiles
	account     core.Account
	wallet      core.Wallet
	requests    core.Attempts
	ledger      core.Ledger
	ledgerPages int
	models      core.Catalog
	pool        core.Pool
	poolLoaded  bool
	apps        targets.TargetsReport
	legacy      core.LegacyStatus
	recovery    nativeprofile.Status
	shim        *shell.ShimStatus
	problems    []string
}

type tuiLoadedMsg struct {
	generation int
	data       tuiData
	err        error
}

type tuiResultMsg struct {
	generation     int
	status         string
	err            error
	bill           *core.Bill
	ledger         *core.Ledger
	noRefresh      bool
	clearOnRefresh bool
}

type tuiTickMsg struct{ id int }
type tuiPollMsg struct{}

// Closing prevents queued commands from starting after the core is closed,
// then waits for operations which already acquired it.
type tuiWork struct {
	mu     sync.Mutex
	wg     sync.WaitGroup
	closed bool
}

func (w *tuiWork) command(f func() tea.Msg) tea.Cmd {
	return func() tea.Msg {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return nil
		}
		w.wg.Add(1)
		w.mu.Unlock()
		defer w.wg.Done()
		return f()
	}
}

func (w *tuiWork) close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.wg.Wait()
}

type tuiField struct {
	label    string
	input    textinput.Model
	readonly bool
	secret   bool
}

type tuiForm struct {
	kind           tuiFormKind
	title          string
	subtitle       string
	target         string
	revision       string
	legacyRevision string
	replace        bool
	fields         []tuiField
	focus          int
}

func newTUIField(label, value, placeholder string, readonly, secret bool, pal tuiPalette) tuiField {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 4096
	ti.Placeholder = placeholder
	ti.SetVirtualCursor(true)
	ti.SetWidth(58)
	if secret {
		ti.EchoMode = textinput.EchoPassword
		ti.EchoCharacter = '•'
	}
	styles := textinput.DefaultDarkStyles()
	styles.Focused.Text = lipgloss.NewStyle().Foreground(pal.text).Background(pal.border)
	styles.Focused.Placeholder = lipgloss.NewStyle().Foreground(pal.muted).Background(pal.border)
	styles.Blurred.Text = lipgloss.NewStyle().Foreground(pal.text).Background(pal.border)
	styles.Blurred.Placeholder = lipgloss.NewStyle().Foreground(pal.muted).Background(pal.border)
	styles.Cursor.Color = pal.orange
	ti.SetStyles(styles)
	ti.SetValue(value)
	ti.CursorEnd()
	return tuiField{label: label, input: ti, readonly: readonly, secret: secret}
}

func newTUIForm(kind tuiFormKind, title, subtitle string, fields ...tuiField) *tuiForm {
	f := &tuiForm{kind: kind, title: title, subtitle: subtitle, fields: fields}
	for i := range f.fields {
		if !f.fields[i].readonly {
			f.focusField(i)
			return f
		}
	}
	return f
}

func (f *tuiForm) focusField(idx int) {
	if len(f.fields) == 0 {
		f.focus = 0
		return
	}
	idx = max(0, min(len(f.fields)-1, idx))
	if f.fields[idx].readonly {
		return
	}
	for i := range f.fields {
		f.fields[i].input.Blur()
	}
	f.focus = idx
	f.fields[idx].input.Focus()
}

func (f *tuiForm) moveFocus(delta int) {
	n := len(f.fields)
	if n <= 1 {
		return
	}
	for step := 1; step <= n; step++ {
		next := (f.focus + delta*step%n + n) % n
		if !f.fields[next].readonly {
			f.focusField(next)
			return
		}
	}
}

func (f *tuiForm) value(idx int) string {
	if idx < 0 || idx >= len(f.fields) {
		return ""
	}
	return f.fields[idx].input.Value()
}

type tuiModel struct {
	ctx                             context.Context
	client                          *core.Core
	work                            *tuiWork
	pal                             tuiPalette
	noColor                         bool
	appID                           string
	page                            tuiPage
	data                            tuiData
	stats                           tuiStats
	loading, busy, ticking          bool
	manualPaged                     bool
	err                             error
	status                          string
	generation, frame, tickID       int
	width, height, offset, selected int
	query, filter                   string
	lastCLIArgs                     string
	days                            int
	form                            *tuiForm
	bill                            *core.Bill
	billID                          string
}

func (c *commandLine) tui() *cobra.Command {
	return c.command("tui", "Open the interactive terminal dashboard", cobra.NoArgs, func(ctx context.Context, _ []string) error {
		if !c.interactive() || !tty(c.out) || c.quiet {
			c.exit = 2
			return errors.New("tui_terminal: subshare tui requires terminal input/output without --json, --quiet or --non-interactive")
		}
		ctx, cancel := context.WithCancel(ctx)
		m := newTUIModel(ctx, c.core, c.noColor || os.Getenv("NO_COLOR") != "")
		if c.appID != "" {
			t, err := c.core.Targets.Get(c.appID)
			if err != nil {
				cancel()
				return err
			}
			m.appID = t.Info().ID
		}
		defer func() { cancel(); m.work.close() }()
		_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(c.input), tea.WithOutput(c.out)).Run()
		return err
	})
}

func newTUIModel(ctx context.Context, client *core.Core, noColor bool) tuiModel {
	m := tuiModel{
		ctx:     ctx,
		client:  client,
		work:    &tuiWork{},
		pal:     newTUIPalette(noColor),
		noColor: noColor,
		appID:   client.Targets.Default().Info().ID,
		width:   120,
		height:  40,
		loading: true,
		days:    7,
		filter:  "all",
	}
	m.recomputeStats(time.Now())
	return m
}

func (m tuiModel) Init() tea.Cmd {
	return tea.Batch(m.load(), m.tick(m.tickID), m.poll())
}

func (m tuiModel) poll() tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-m.ctx.Done():
			return nil
		case <-timer.C:
			return tuiPollMsg{}
		}
	}
}

func (m tuiModel) tick(id int) tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-m.ctx.Done():
			return nil
		case <-timer.C:
			return tuiTickMsg{id: id}
		}
	}
}

func (m *tuiModel) ensureTick() tea.Cmd {
	if m.ticking || (!m.loading && !m.busy) {
		return nil
	}
	m.ticking = true
	m.tickID++
	return m.tick(m.tickID)
}

func loadLedgerWindow(ctx context.Context, s *core.Session, days, maxPages int) (core.Ledger, int, error) {
	firstDay := startOfLocalDay(time.Now(), days).Unix()
	var merged core.Ledger
	pages := 0
	cursor := ""
	for pages < maxPages {
		page, err := s.Ledger(ctx, cursor)
		if err != nil {
			if pages > 0 {
				return merged, pages, nil
			}
			return core.Ledger{}, 0, err
		}
		pages++
		merged.Entries = append(merged.Entries, page.Entries...)
		merged.Next = page.Next
		if page.Next == "" || len(page.Entries) == 0 {
			break
		}
		if page.Entries[len(page.Entries)-1].CreatedAt < firstDay {
			break
		}
		cursor = page.Next
	}
	return merged, pages, nil
}

func (m tuiModel) load() tea.Cmd {
	gen, appID, days := m.generation, m.appID, m.days
	return m.work.command(func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		d := tuiData{}
		var err error
		d.profiles, err = m.client.Profiles()
		if err != nil {
			return tuiLoadedMsg{generation: gen, err: err}
		}
		var mu sync.Mutex
		problem := func(label string, e error) {
			if e != nil {
				mu.Lock()
				d.problems = append(d.problems, label+": "+e.Error())
				mu.Unlock()
			}
		}

		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			v, e := m.client.LegacyStatus()
			d.legacy = v
			problem("本地恢复", e)
		}()
		go func() {
			defer wg.Done()
			v, e := m.client.NativeRecovery(appID)
			d.recovery = v
			problem("会话恢复", e)
		}()
		go func() {
			defer wg.Done()
			target, e := m.client.Targets.Get(appID)
			if e != nil {
				problem("路径检测", e)
				return
			}
			report, e := target.DetectTargets(ctx)
			d.apps = report
			problem("路径检测", e)
			if appID == antigravity.ID && target.Info().CLI {
				if mgr, closeDir, openErr := openShimManager(m.client.Diagnostics().StateDir); openErr == nil {
					defer closeDir()
					if st, stErr := mgr.ShimStatus(); stErr == nil {
						d.shim = &st
					} else {
						problem("Shim", stErr)
					}
				}
			}
		}()

		if d.profiles.Active != core.Local {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, e := m.client.Session(d.profiles.Revision)
				if e != nil {
					problem("账户", e)
					return
				}
				acct, e := s.Me(ctx)
				if e != nil {
					problem("账户", e)
					return
				}
				d.account = acct

				var rwg sync.WaitGroup
				rwg.Add(5)
				go func() {
					defer rwg.Done()
					v, e := s.Balance(ctx)
					d.wallet = v
					problem("余额", e)
				}()
				go func() {
					defer rwg.Done()
					v, e := s.Requests(ctx)
					d.requests = v
					problem("请求", e)
				}()
				go func() {
					defer rwg.Done()
					v, pages, e := loadLedgerWindow(ctx, s, days, 5)
					d.ledger = v
					d.ledgerPages = pages
					problem("账单", e)
				}()
				go func() {
					defer rwg.Done()
					v, e := s.Models(ctx)
					d.models = v
					problem("模型", e)
				}()
				go func() {
					defer rwg.Done()
					v, e := s.Pool(ctx)
					if e == nil {
						d.pool = v
						d.poolLoaded = true
					}
					problem("服务池", e)
				}()
				rwg.Wait()
			}()
		}
		wg.Wait()
		slices.Sort(d.problems)
		return tuiLoadedMsg{generation: gen, data: d}
	})
}

func (m *tuiModel) refresh(clear bool) tea.Cmd {
	if m.busy || m.loading {
		return nil
	}
	m.generation++
	if clear {
		m.data = tuiData{}
		m.bill = nil
		m.billID = ""
		m.selected = 0
		m.offset = 0
		m.manualPaged = false
		m.recomputeStats(time.Now())
	}
	m.loading = true
	m.err = nil
	return tea.Batch(m.load(), m.ensureTick())
}

func (m *tuiModel) navigate(page tuiPage) {
	m.page = page
	m.offset = 0
	m.selected = 0
	m.query = ""
	m.filter = "all"
	m.bill = nil
	m.billID = ""
}

func (m *tuiModel) recomputeStats(now time.Time) {
	series, total := tuiSpending(m.data.ledger.Entries, m.days, now)
	start := startOfLocalDay(now, m.days)
	partial := false
	if m.data.ledger.Next != "" {
		if len(m.data.ledger.Entries) == 0 {
			partial = true
		} else {
			oldest := m.data.ledger.Entries[len(m.data.ledger.Entries)-1].CreatedAt
			partial = oldest >= start.Unix()
		}
	}
	counts := map[string]int{}
	for _, r := range m.data.requests.Attempts {
		name := r.Model
		if strings.TrimSpace(name) == "" {
			name = "未指定模型"
		}
		counts[name]++
	}
	ordered := make([]tuiModelCount, 0, len(counts))
	maxCount := 0
	for name, n := range counts {
		ordered = append(ordered, tuiModelCount{name: name, count: n})
		if n > maxCount {
			maxCount = n
		}
	}
	slices.SortFunc(ordered, func(a, b tuiModelCount) int {
		if c := cmp.Compare(b.count, a.count); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	m.stats = tuiStats{
		spendSeries:   series,
		spendTotal:    total,
		spendPartial:  partial,
		spendStart:    start,
		spendEnd:      now,
		modelCounts:   ordered,
		maxModelCount: maxCount,
	}
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampScroll()
	case tuiLoadedMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		prevRev := m.data.profiles.Revision
		prevActive := m.data.profiles.Active
		m.loading = false
		m.data = msg.data
		m.err = msg.err
		// Preserve UI context unless the active account/revision actually changed.
		if prevActive != "" && (prevActive != msg.data.profiles.Active || prevRev != msg.data.profiles.Revision) {
			m.bill = nil
			m.billID = ""
			m.selected = 0
			m.offset = 0
			m.manualPaged = false
		}
		m.clampSelection()
		m.recomputeStats(time.Now())
		m.clampScroll()
	case tuiResultMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.busy = false
		m.err = msg.err
		if msg.err != nil {
			return m, nil
		}
		m.status = msg.status
		if msg.bill != nil {
			m.bill = msg.bill
			return m, nil
		}
		if msg.ledger != nil {
			m.data.ledger.Entries = append(m.data.ledger.Entries, msg.ledger.Entries...)
			m.data.ledger.Next = msg.ledger.Next
			m.data.ledgerPages++
			m.manualPaged = true
			m.recomputeStats(time.Now())
			return m, nil
		}
		m.form = nil
		if msg.noRefresh {
			return m, nil
		}
		cmd := m.refresh(msg.clearOnRefresh)
		return m, cmd
	case tuiTickMsg:
		if msg.id != m.tickID {
			return m, nil
		}
		m.frame++
		if m.loading || m.busy {
			m.ticking = true
			return m, m.tick(m.tickID)
		}
		m.ticking = false
		return m, nil
	case tuiPollMsg:
		if m.form == nil && !m.busy && !m.loading && m.billID == "" && !m.manualPaged {
			cmd := m.refresh(false)
			return m, tea.Batch(cmd, m.poll())
		}
		return m, m.poll()
	case tea.FocusMsg:
		if m.form == nil && !m.busy && !m.loading {
			cmd := m.refresh(false)
			return m, cmd
		}
	case tea.PasteMsg:
		if m.form != nil && !m.busy {
			cmd := m.updateFocusedInput(msg)
			return m, cmd
		}
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			_, hits := m.render()
			for i := len(hits) - 1; i >= 0; i-- {
				h := hits[i]
				if h.contains(msg.X, msg.Y) {
					cmd := m.activate(h.action)
					return m, cmd
				}
			}
		}
	case tea.MouseWheelMsg:
		if m.form != nil {
			return m, nil
		}
		delta := 3
		if msg.Button == tea.MouseWheelUp {
			delta = -3
		}
		m.offset = max(0, m.offset+delta)
		m.clampScroll()
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.form != nil {
			cmd := m.formKey(msg)
			return m, cmd
		}
		if m.busy {
			return m, nil
		}
		key := msg.String()
		switch key {
		case "q":
			return m, tea.Quit
		case "esc":
			if m.billID != "" {
				m.bill = nil
				m.billID = ""
				m.offset = 0
			} else if m.query != "" {
				m.query = ""
				m.selected = 0
				m.offset = 0
			} else {
				m.offset = 0
			}
		case "r":
			cmd := m.activate(tuiAction{kind: actRefresh})
			return m, cmd
		case "tab", "right", "l":
			m.navigate((m.page + 1) % tuiPage(len(tuiPages)))
		case "shift+tab", "left", "h":
			m.navigate((m.page + tuiPage(len(tuiPages)) - 1) % tuiPage(len(tuiPages)))
		case "1", "2", "3", "4", "5", "6", "7":
			m.navigate(tuiPage(key[0] - '1'))
		case "down", "j":
			m.move(1)
		case "up", "k":
			m.move(-1)
		case "pgdown":
			m.offset += max(1, m.height-10)
			m.clampScroll()
		case "pgup":
			m.offset = max(0, m.offset-max(1, m.height-10))
			m.clampScroll()
		case "home":
			m.offset = 0
		case "end":
			m.offset = 1 << 20
			m.clampScroll()
		default:
			action := m.shortcutAction(key)
			if action.kind != actNone {
				cmd := m.activate(action)
				return m, cmd
			}
		}
	}
	return m, nil
}

func (m tuiModel) shortcutAction(key string) tuiAction {
	switch key {
	case "a":
		if m.page == tuiServers {
			return tuiAction{kind: actAddServer}
		}
	case "e":
		if m.page == tuiServers && m.serverName() != core.Local {
			return tuiAction{kind: actEditServer, value: m.serverName()}
		}
	case "x":
		if m.page == tuiServers && m.serverName() != core.Local {
			return tuiAction{kind: actRemoveServer, value: m.serverName()}
		}
	case "enter":
		if m.page == tuiServers {
			return tuiAction{kind: actSelectServer, value: m.serverName()}
		}
		if m.page == tuiRequests && m.billID == "" {
			return tuiAction{kind: actBill, value: m.requestID()}
		}
	case "c":
		if m.page == tuiRequests {
			id := m.requestID()
			if m.billID != "" {
				id = m.billID
			}
			return tuiAction{kind: actCancelRequest, value: id}
		}
	case "/":
		if m.page == tuiRequests && m.billID == "" || m.page == tuiBilling || m.page == tuiModels {
			return tuiAction{kind: actSearch}
		}
	case "f":
		if m.page == tuiRequests && m.billID == "" {
			return tuiAction{kind: actFilter}
		}
	case "n":
		if m.page == tuiBilling || m.page == tuiUsage {
			return tuiAction{kind: actLoadMore}
		}
	case "p":
		if m.page == tuiApps {
			return tuiAction{kind: actSetCLIPath}
		}
	case "u":
		if m.page == tuiApps {
			return tuiAction{kind: actRecoverLocal}
		}
	}
	return tuiAction{}
}

func (m *tuiModel) clampSelection() {
	count := 0
	if m.page == tuiServers {
		count = len(m.data.profiles.Profiles) + 1
	} else if m.page == tuiRequests {
		count = len(m.requests())
	}
	if count == 0 {
		m.selected = 0
		return
	}
	m.selected = max(0, min(count-1, m.selected))
}

func (m tuiModel) bodyWidth() int {
	side := 24
	if m.width < 95 {
		side = 18
	}
	return max(1, m.width-side-4)
}

func (m *tuiModel) clampScroll() {
	if m.form != nil {
		return
	}
	b := tuiBody{width: m.bodyWidth(), pal: m.pal}
	m.body(&b)
	m.clampScrollTo(len(b.lines))
}

func (m *tuiModel) clampScrollTo(totalLines int) {
	m.offset = max(0, min(m.offset, max(0, totalLines-max(1, m.height-7))))
}

func (m *tuiModel) move(delta int) {
	// Inside request detail view, ↑/↓ scroll the detail content instead of mutating the hidden list.
	if m.page == tuiRequests && m.billID != "" {
		m.offset = max(0, m.offset+delta)
		m.clampScroll()
		return
	}
	count := 0
	if m.page == tuiServers {
		count = len(m.data.profiles.Profiles) + 1
	} else if m.page == tuiRequests {
		count = len(m.requests())
	}
	if count == 0 {
		m.offset = max(0, m.offset+delta)
		m.clampScroll()
		return
	}
	m.selected = max(0, min(count-1, m.selected+delta))
	// Build body once to keep the selected item's action button visible and clamp scroll.
	body := tuiBody{width: m.bodyWidth(), pal: m.pal}
	m.body(&body)
	kind, value := actSelectServer, m.serverName()
	if m.page == tuiRequests {
		kind, value = actBill, m.requestID()
	}
	viewport := max(1, m.height-7)
	for _, hit := range body.hits {
		if hit.action.kind != kind || hit.action.value != value {
			continue
		}
		if hit.y >= m.offset+viewport-1 {
			m.offset = max(0, hit.y-viewport+2)
		}
		if hit.y-5 < m.offset {
			m.offset = max(0, hit.y-5)
		}
		break
	}
	m.clampScrollTo(len(body.lines))
}

func (m tuiModel) serverName() string {
	if m.selected > 0 && m.selected <= len(m.data.profiles.Profiles) {
		return m.data.profiles.Profiles[m.selected-1].Name
	}
	return core.Local
}

func (m tuiModel) requests() []core.Attempt {
	var items []core.Attempt
	q := strings.ToLower(strings.TrimSpace(m.query))
	for _, r := range m.data.requests.Attempts {
		if (m.filter == "all" || m.filter == r.State) && (q == "" || strings.Contains(strings.ToLower(r.ID+" "+r.Model), q)) {
			items = append(items, r)
		}
	}
	return items
}

func (m tuiModel) requestID() string {
	rows := m.requests()
	if m.selected >= 0 && m.selected < len(rows) {
		return rows[m.selected].ID
	}
	return ""
}

func activeAttempt(state string) bool {
	switch state {
	case "prepared", "running", "streaming", "cancel_requested":
		return true
	}
	return false
}

func (m *tuiModel) runAction(status string, clearOnRefresh, noRefresh bool, f func(context.Context) error) tea.Cmd {
	if m.busy || m.loading {
		return nil
	}
	gen := m.generation
	m.busy = true
	m.err = nil
	cmd := m.work.command(func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
		defer cancel()
		err := f(ctx)
		return tuiResultMsg{
			generation:     gen,
			status:         status,
			err:            err,
			noRefresh:      noRefresh,
			clearOnRefresh: clearOnRefresh,
		}
	})
	return tea.Batch(cmd, m.ensureTick())
}

func (m *tuiModel) activate(a tuiAction) tea.Cmd {
	if m.busy {
		return nil
	}
	switch a.kind {
	case actField:
		if m.form != nil {
			idx, _ := strconv.Atoi(a.value)
			m.form.focusField(idx)
		}
		return nil
	case actDismiss:
		m.form = nil
		m.err = nil
		return nil
	case actSubmit:
		return m.submit()
	}
	if m.form != nil {
		return nil
	}
	switch a.kind {
	case actPage:
		p, _ := strconv.Atoi(a.value)
		if p >= 0 && p < len(tuiPages) {
			m.navigate(tuiPage(p))
		}
		return nil
	case actRefresh:
		m.manualPaged = false
		return m.refresh(false)
	}
	if m.loading {
		return nil
	}
	switch a.kind {
	case actAddServer:
		m.err = nil
		m.form = newTUIForm(formLogin, "添加服务器", "",
			newTUIField("服务器名称", "", "例如 work", false, false, m.pal),
			newTUIField("HTTPS 根地址", "", "https://gateway.example", false, false, m.pal),
			newTUIField("API Key", "", "43 位 SubShare API Key", false, true, m.pal),
		)
	case actEditServer:
		for _, p := range m.data.profiles.Profiles {
			if p.Name == a.value {
				m.err = nil
				f := newTUIForm(formLogin, "编辑服务器", p.Name,
					newTUIField("服务器名称（固定）", p.Name, "", true, false, m.pal),
					newTUIField("HTTPS 根地址", p.Server, "https://gateway.example", false, false, m.pal),
					newTUIField("API Key（重新验证）", "", "输入 API Key 以重新验证", false, true, m.pal),
				)
				f.target = p.Name
				f.replace = true
				m.form = f
				break
			}
		}
	case actSelectServer:
		return m.runAction("已切换服务器", true, false, func(context.Context) error { _, e := m.client.Select(a.value); return e })
	case actRemoveServer:
		if a.value != core.Local && a.value != "" {
			m.err = nil
			f := newTUIForm(formRemoveServer, "从 CLI 和 Desktop 移除服务器及保存的密钥？", a.value)
			f.target = a.value
			m.form = f
		}
	case actCancelRequest:
		for _, r := range m.data.requests.Attempts {
			if r.ID == a.value && activeAttempt(r.State) {
				m.err = nil
				f := newTUIForm(formCancelRequest, "提交取消请求？最终状态以刷新结果为准。", r.Model+" · "+r.ID)
				f.target = r.ID
				f.revision = m.data.profiles.Revision
				m.form = f
				break
			}
		}
	case actBill:
		if a.value == "" || m.data.profiles.Active == core.Local {
			return nil
		}
		m.page = tuiRequests
		id, revision, gen := a.value, m.data.profiles.Revision, m.generation
		m.billID = id
		m.bill = nil
		m.busy = true
		m.err = nil
		m.offset = 0
		cmd := m.work.command(func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
			defer cancel()
			s, e := m.client.Session(revision)
			var b core.Bill
			if e == nil {
				b, e = s.Bill(ctx, id)
			}
			if e != nil {
				return tuiResultMsg{generation: gen, err: e}
			}
			return tuiResultMsg{generation: gen, bill: &b}
		})
		return tea.Batch(cmd, m.ensureTick())
	case actCloseBill:
		m.bill = nil
		m.billID = ""
		m.offset = 0
	case actSearch:
		m.err = nil
		m.form = newTUIForm(formSearch, "搜索已加载的数据", "",
			newTUIField("关键词（模型、请求 ID 或流水原因）", m.query, "输入关键词，留空清除", false, false, m.pal),
		)
	case actFilter:
		states := []string{"all", "prepared", "running", "streaming", "completed", "failed", "cancel_requested", "cancelled"}
		for i, s := range states {
			if s == m.filter {
				m.filter = states[(i+1)%len(states)]
				break
			}
		}
		m.selected = 0
		m.offset = 0
	case actLoadMore:
		if m.data.ledger.Next == "" || m.data.profiles.Active == core.Local {
			return nil
		}
		cursor, revision, gen := m.data.ledger.Next, m.data.profiles.Revision, m.generation
		m.busy = true
		m.err = nil
		cmd := m.work.command(func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
			defer cancel()
			s, e := m.client.Session(revision)
			var l core.Ledger
			if e == nil {
				l, e = s.Ledger(ctx, cursor)
			}
			if e != nil {
				return tuiResultMsg{generation: gen, err: e}
			}
			return tuiResultMsg{generation: gen, ledger: &l}
		})
		return tea.Batch(cmd, m.ensureTick())
	case actToggleDays:
		if m.days == 7 {
			m.days = 30
		} else {
			m.days = 7
		}
		m.recomputeStats(time.Now())
		// If switching to 30 days and history isn't covered yet, fetch up to 5 pages cleanly.
		if m.stats.spendPartial && m.data.profiles.Active != core.Local && m.data.ledgerPages < 5 {
			return m.refresh(false)
		}
	case actSetCLIPath:
		if m.data.apps.CLI != nil && m.data.apps.CLI.EnvOverride != "" {
			m.err = errors.New("env_override: 当前路径由环境变量指定，取消环境变量后可修改")
			return nil
		}
		cfg, e := m.target().LoadConfig()
		if e != nil {
			m.err = e
			return nil
		}
		m.err = nil
		f := newTUIForm(formCLIPath, "设置 CLI 路径（留空恢复自动检测）", m.appID,
			newTUIField("可执行文件绝对路径", cfg.CLIPath, "/path/to/cli", false, false, m.pal),
		)
		f.target = m.appID
		m.form = f
	case actUseCandidate:
		path := a.value
		return m.runAction("CLI 路径已保存", false, false, func(ctx context.Context) error {
			_, e := m.target().SetTargetPath(ctx, targets.TargetKindCLI, path)
			return e
		})
	case actAutoPath:
		return m.runAction("CLI 已恢复自动检测", false, false, func(ctx context.Context) error {
			_, e := m.target().SetTargetPath(ctx, targets.TargetKindCLI, "")
			return e
		})
	case actNextApp:
		items := m.client.Targets.List()
		for i, p := range items {
			if p.ID == m.appID {
				m.appID = items[(i+1)%len(items)].ID
				break
			}
		}
		return m.refresh(false)
	case actRecoverLocal:
		m.err = nil
		sub := "将先备份旧版 state.json，再把旧版选择重置为本地。"
		if m.data.legacy.Damaged {
			sub = "旧版状态文件异常，将原样备份后重置。"
		}
		f := newTUIForm(formRecoverLocal, "备份旧版状态并恢复本地模式？", sub)
		f.legacyRevision = m.data.legacy.Revision
		m.form = f
	case actRecoverNative:
		m.err = nil
		f := newTUIForm(formRecoverNative, "恢复上次中断会话的原生凭证？请先关闭原生应用。", m.appID)
		f.target = m.appID
		m.form = f
	case actExport:
		m.err = nil
		m.form = newTUIForm(formExport, "导出脱敏诊断（不会覆盖已有文件）", "",
			newTUIField("目标 JSON 文件路径", "subshare-diagnostics.json", "subshare-diagnostics.json", false, false, m.pal),
		)
	case actRunCLI:
		m.err = nil
		m.form = newTUIForm(formRunCLI, "运行原生 CLI", m.appID,
			newTUIField("命令行参数（可留空直接运行）", m.lastCLIArgs, "例如 --version", false, false, m.pal),
		)
	case actShimInstall:
		return m.runShimAction("install", "Shim 已安装")
	case actShimRepair:
		return m.runShimAction("repair", "Shim 已修复")
	case actShimRemove:
		m.err = nil
		m.form = newTUIForm(formShimRemove, "移除 agy Shim？", "仅移除 SubShare 托管的 shim 文件。")
	case actShellRCApply:
		if a.value != "" {
			m.err = nil
			f := newTUIForm(formShellRCApply, "写入 Shell PATH 配置？", a.value)
			f.target = a.value
			m.form = f
		}
	case actShellRCRemove:
		if a.value != "" {
			m.err = nil
			f := newTUIForm(formShellRCRemove, "移除 Shell PATH 配置？", a.value)
			f.target = a.value
			m.form = f
		}
	}
	return nil
}

func (m *tuiModel) runShimAction(action, okMsg string) tea.Cmd {
	stateDir := m.client.Diagnostics().StateDir
	return m.runAction(okMsg, false, false, func(context.Context) error {
		mgr, closeDir, err := openShimManager(stateDir)
		if err != nil {
			return err
		}
		defer closeDir()
		return mgr.Shim(action, io.Discard)
	})
}

func (m tuiModel) target() *targets.Target { t, _ := m.client.Targets.Get(m.appID); return t }

func (m *tuiModel) updateFocusedInput(msg tea.Msg) tea.Cmd {
	if m.form == nil || len(m.form.fields) == 0 {
		return nil
	}
	f := m.form
	if f.focus < 0 || f.focus >= len(f.fields) || f.fields[f.focus].readonly {
		return nil
	}
	var cmd tea.Cmd
	f.fields[f.focus].input, cmd = f.fields[f.focus].input.Update(msg)
	return cmd
}

func (m *tuiModel) formKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.busy {
		return nil
	}
	f := m.form
	switch msg.String() {
	case "esc":
		m.form = nil
		m.err = nil
		return nil
	case "enter":
		return m.submit()
	case "tab", "down":
		f.moveFocus(1)
		return nil
	case "shift+tab", "up":
		f.moveFocus(-1)
		return nil
	default:
		return m.updateFocusedInput(msg)
	}
}

func (m *tuiModel) submit() tea.Cmd {
	if m.form == nil || m.busy {
		return nil
	}
	f := m.form
	switch f.kind {
	case formSearch:
		m.query = f.value(0)
		m.form = nil
		m.err = nil
		m.offset = 0
		m.selected = 0
		return nil
	case formRunCLI:
		raw := f.value(0)
		args, err := splitCLIArgs(raw)
		if err != nil {
			m.err = err
			return nil
		}
		m.lastCLIArgs = raw
		m.form = nil
		m.err = nil
		gen := m.generation
		runner := &tuiCLIExec{
			ctx:         m.ctx,
			client:      m.client,
			appID:       m.appID,
			args:        args,
			pauseOnExit: true,
		}
		return tea.Exec(runner, func(err error) tea.Msg {
			return tuiResultMsg{generation: gen, status: "CLI 已退出", err: err}
		})
	case formLogin:
		name, server, key := strings.TrimSpace(f.value(0)), strings.TrimSpace(f.value(1)), strings.TrimSpace(f.value(2))
		replace := f.replace
		return m.runAction("服务器已验证并保存", true, false, func(ctx context.Context) error {
			_, e := m.client.Login(ctx, name, server, key, replace)
			return e
		})
	case formRemoveServer:
		target := f.target
		return m.runAction("服务器及保存的密钥已移除", true, false, func(context.Context) error {
			_, e := m.client.Remove(target)
			return e
		})
	case formCancelRequest:
		target, rev := f.target, f.revision
		return m.runAction("已提交取消申请，请刷新查看最终状态", false, false, func(ctx context.Context) error {
			s, e := m.client.Session(rev)
			if e != nil {
				return e
			}
			return s.Cancel(ctx, target)
		})
	case formCLIPath:
		target, path := f.target, strings.TrimSpace(f.value(0))
		return m.runAction("CLI 路径已保存", false, false, func(ctx context.Context) error {
			t, e := m.client.Targets.Get(target)
			if e != nil {
				return e
			}
			_, e = t.SetTargetPath(ctx, targets.TargetKindCLI, path)
			return e
		})
	case formRecoverLocal:
		legacyRev := f.legacyRevision
		return m.runAction("本地模式已恢复", false, false, func(ctx context.Context) error {
			_, e := m.client.RecoverLocal(ctx, legacyRev)
			return e
		})
	case formRecoverNative:
		target := f.target
		return m.runAction("中断会话已恢复", false, false, func(ctx context.Context) error {
			_, e := m.client.RecoverNative(ctx, target)
			return e
		})
	case formExport:
		path := strings.TrimSpace(f.value(0))
		return m.runAction("脱敏诊断已导出", false, true, func(ctx context.Context) error {
			return m.exportReport(ctx, path)
		})
	case formShimRemove:
		return m.runShimAction("remove", "Shim 已移除")
	case formShellRCApply:
		shName := f.target
		stateDir := m.client.Diagnostics().StateDir
		return m.runAction("已写入 "+shName+" 配置", false, false, func(context.Context) error {
			mgr, closeDir, err := openShimManager(stateDir)
			if err != nil {
				return err
			}
			defer closeDir()
			_, err = mgr.ApplyShellRC(shName)
			return err
		})
	case formShellRCRemove:
		shName := f.target
		stateDir := m.client.Diagnostics().StateDir
		return m.runAction("已移除 "+shName+" 配置", false, false, func(context.Context) error {
			mgr, closeDir, err := openShimManager(stateDir)
			if err != nil {
				return err
			}
			defer closeDir()
			_, err = mgr.RemoveShellRC(shName)
			return err
		})
	}
	return nil
}

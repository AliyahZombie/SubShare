package cli

import (
	"fmt"
	"image/color"
	"math/big"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/AliyahZombie/SubShare/internal/core"
)

// tuiPalette follows desktop/frontend/src/theme.css (.dark) unless noColor is enabled.
type tuiPalette struct {
	bg, ink, panel, hero, border color.Color
	text, muted, orange, active  color.Color
	green, red                   color.Color
	noColor                      bool
}

func newTUIPalette(noColor bool) tuiPalette {
	if noColor {
		return tuiPalette{
			bg: lipgloss.NoColor{}, ink: lipgloss.NoColor{}, panel: lipgloss.NoColor{},
			hero: lipgloss.NoColor{}, border: lipgloss.NoColor{}, text: lipgloss.NoColor{},
			muted: lipgloss.NoColor{}, orange: lipgloss.NoColor{}, active: lipgloss.NoColor{},
			green: lipgloss.NoColor{}, red: lipgloss.NoColor{}, noColor: true,
		}
	}
	return tuiPalette{
		bg:     lipgloss.Color("#141619"),
		ink:    lipgloss.Color("#191c20"),
		panel:  lipgloss.Color("#1d2025"),
		hero:   lipgloss.Color("#2f2522"),
		border: lipgloss.Color("#31363e"),
		text:   lipgloss.Color("#f1f2f5"),
		muted:  lipgloss.Color("#a4adba"),
		orange: lipgloss.Color("#ff8759"),
		active: lipgloss.Color("#402b22"),
		green:  lipgloss.Color("#65d6ae"),
		red:    lipgloss.Color("#f16c70"),
	}
}

type tuiAction struct {
	kind  tuiActionKind
	value string
}

type tuiButton struct {
	label  string
	action tuiAction
}

func button(label string, kind tuiActionKind, value string) tuiButton {
	return tuiButton{label: label, action: tuiAction{kind: kind, value: value}}
}

type tuiHit struct {
	x, y, w, h int
	action     tuiAction
}

func (h tuiHit) contains(x, y int) bool { return x >= h.x && x < h.x+h.w && y >= h.y && y < h.y+h.h }

type tuiBody struct {
	width int
	pal   tuiPalette
	lines []string
	hits  []tuiHit
}

func (p tuiPalette) textStyle(s string, c color.Color) string {
	if p.noColor {
		return clean(s)
	}
	return lipgloss.NewStyle().Foreground(c).Render(clean(s))
}

func (p tuiPalette) strongStyle(s string, c color.Color) string {
	if p.noColor {
		return lipgloss.NewStyle().Bold(true).Render(clean(s))
	}
	return lipgloss.NewStyle().Foreground(c).Bold(true).Render(clean(s))
}

func (p tuiPalette) fill(s string, w int, bg color.Color) string {
	st := lipgloss.NewStyle().Width(w).MaxWidth(w)
	if !p.noColor {
		st = st.Background(bg)
	}
	return st.Render(ansi.Truncate(s, w, "…"))
}

func (b *tuiBody) text(s string, c color.Color) string   { return b.pal.textStyle(s, c) }
func (b *tuiBody) strong(s string, c color.Color) string { return b.pal.strongStyle(s, c) }
func (b *tuiBody) line(s string)                         { b.lines = append(b.lines, b.pal.fill(s, b.width, b.pal.bg)) }
func (b *tuiBody) gap()                                  { b.line("") }

func (b *tuiBody) heading(title, sub string) {
	b.line(b.strong(title, b.pal.text))
	if sub != "" {
		b.line(b.text(sub, b.pal.muted))
	}
	b.gap()
}

func (b *tuiBody) panel(lines []string, bg color.Color) {
	b.line(b.pal.fill("", b.width, bg))
	for _, s := range lines {
		b.line(b.pal.fill("  "+s, b.width, bg))
	}
	b.line(b.pal.fill("", b.width, bg))
	b.gap()
}

func (b *tuiBody) buttons(buttons ...tuiButton) {
	if len(buttons) == 0 {
		return
	}
	x := 0
	y := len(b.lines)
	var row strings.Builder
	for _, v := range buttons {
		display := v.label
		if b.pal.noColor {
			display = "[" + v.label + "]"
		}
		pad := 2
		if b.pal.noColor {
			pad = 0
		}
		w := ansi.StringWidth(display) + pad*2
		if w > b.width {
			continue
		}
		if x+w > b.width {
			b.line(row.String())
			row.Reset()
			x = 0
			y = len(b.lines)
		}
		var rendered string
		if b.pal.noColor {
			rendered = display
		} else {
			rendered = lipgloss.NewStyle().Foreground(b.pal.orange).Background(b.pal.active).Padding(0, 2).Render(display)
		}
		row.WriteString(rendered)
		row.WriteString(" ")
		b.hits = append(b.hits, tuiHit{x: x, y: y, w: w, h: 1, action: v.action})
		x += w + 1
	}
	if row.Len() > 0 {
		b.line(row.String())
		b.gap()
	}
}

func (m tuiModel) View() tea.View {
	content, _ := m.render()
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true
	if !m.noColor {
		v.BackgroundColor = m.pal.bg
		v.ForegroundColor = m.pal.text
	}
	v.WindowTitle = "SubShare"
	return v
}

func (m tuiModel) render() (string, []tuiHit) {
	w, h := m.width, m.height
	if w < 64 || h < 18 {
		return m.pal.fill("SubShare\n请将终端调整到至少 64 列 × 18 行。\nq 退出", max(1, w), m.pal.bg), nil
	}
	if m.form != nil {
		return m.renderForm()
	}
	side := 24
	if w < 95 {
		side = 18
	}
	cw := w - side - 4
	b := tuiBody{width: cw, pal: m.pal}
	m.body(&b)
	viewport := h - 7
	offset := min(m.offset, max(0, len(b.lines)-viewport))
	var hits []tuiHit

	nav := make([]string, h)
	for i := range nav {
		nav[i] = m.pal.fill("", side, m.pal.ink)
	}
	nav[1] = m.pal.fill("  "+m.pal.strongStyle("◈", m.pal.orange)+" "+m.pal.strongStyle("SubShare", m.pal.text), side, m.pal.ink)
	nav[3] = m.pal.fill("  "+m.pal.textStyle("工作区", m.pal.muted), side, m.pal.ink)
	for i, p := range tuiPages {
		y := 5 + i*2
		if y >= h-3 {
			break
		}
		bg, fg := m.pal.ink, m.pal.muted
		prefix := "  "
		if tuiPage(i) == m.page {
			bg, fg = m.pal.active, m.pal.orange
			if m.noColor {
				prefix = "> "
			}
		}
		nav[y] = m.pal.fill(prefix+m.pal.strongStyle(p.icon+"  "+p.name, fg), side-1, bg) + m.pal.fill(" ", 1, m.pal.ink)
		hits = append(hits, tuiHit{x: 0, y: y, w: side, h: 1, action: tuiAction{kind: actPage, value: strconv.Itoa(i)}})
	}
	nav[h-2] = m.pal.fill("  "+m.pal.textStyle("q 退出 · r 刷新", m.pal.muted), side, m.pal.ink)

	pageTitle := m.pal.strongStyle(tuiPages[m.page].name, m.pal.text)
	server := m.data.profiles.Active
	if server == "" || server == core.Local {
		server = "本地模式"
	}
	statusPlain := "● " + short(server, 16)
	rightPlain := "[ 刷新 ]"
	statusRendered := m.pal.textStyle(statusPlain, m.pal.green)
	rightRendered := m.pal.textStyle(rightPlain, m.pal.orange)
	headerRight := statusRendered + " " + rightRendered
	rightW := ansi.StringWidth(rightPlain)
	statusW := ansi.StringWidth(statusPlain)
	headerGap := max(1, cw-ansi.StringWidth(pageTitle)-statusW-1-rightW)
	header := pageTitle + strings.Repeat(" ", headerGap) + headerRight

	main := make([]string, h)
	for i := range main {
		main[i] = m.pal.fill("  "+m.pal.fill("", cw, m.pal.bg)+"  ", w-side, m.pal.bg)
	}
	main[1] = m.pal.fill("  "+m.pal.fill(header, cw, m.pal.bg)+"  ", w-side, m.pal.bg)

	// Compute exact header button hit-targets from rendered widths.
	contentStart := side + 2
	contentEnd := contentStart + cw
	refreshX := max(contentStart, contentEnd-rightW)
	hits = append(hits, tuiHit{x: refreshX, y: 1, w: min(rightW, contentEnd-refreshX), h: 1, action: tuiAction{kind: actRefresh}})
	serverEnd := refreshX - 1
	serverX := max(contentStart, serverEnd-statusW)
	if serverEnd > serverX {
		hits = append(hits, tuiHit{x: serverX, y: 1, w: serverEnd - serverX, h: 1, action: tuiAction{kind: actPage, value: strconv.Itoa(int(tuiServers))}})
	}

	banner := m.status
	if m.loading || m.busy {
		banner = []string{"◜", "◝", "◞", "◟"}[m.frame%4] + " 正在处理…"
	}
	if m.err != nil {
		banner = m.err.Error()
	}
	bannerColor := m.pal.green
	if m.err != nil {
		bannerColor = m.pal.red
	}
	main[2] = m.pal.fill("  "+m.pal.textStyle(short(banner, cw), bannerColor), w-side, m.pal.bg)

	for i := 0; i < viewport && i+offset < len(b.lines); i++ {
		main[4+i] = m.pal.fill("  "+b.lines[i+offset]+"  ", w-side, m.pal.bg)
	}

	footer := "点击按钮操作 · Tab 切页 · ↑↓ 选择 · 滚轮翻阅"
	if len(b.lines) > viewport {
		footer += fmt.Sprintf("  %d/%d", offset+1, len(b.lines))
	}
	main[h-2] = m.pal.fill("  "+m.pal.textStyle(short(footer, cw), m.pal.muted), w-side, m.pal.bg)

	for _, hit := range b.hits {
		y := hit.y - offset + 4
		if y >= 4 && y < 4+viewport {
			hit.x += side + 2
			hit.y = y
			hits = append(hits, hit)
		}
	}
	lines := make([]string, h)
	for i := range lines {
		lines[i] = nav[i] + main[i]
	}
	return strings.Join(lines, "\n"), hits
}

func (m tuiModel) body(b *tuiBody) {
	// Local pages remain usable when the account is disconnected.
	if len(m.data.problems) > 0 {
		b.panel([]string{b.text(strings.Join(m.data.problems, " · "), m.pal.red)}, m.pal.panel)
	}
	if m.loading && m.data.profiles.Active == "" {
		b.heading("正在加载工作区", "服务器、余额和本地环境…")
		return
	}
	switch m.page {
	case tuiServers:
		m.serversBody(b)
	case tuiRequests:
		m.requestsBody(b)
	case tuiBilling:
		m.billingBody(b)
	case tuiApps:
		m.appsBody(b)
	case tuiModels:
		m.modelsBody(b)
	case tuiUsage:
		m.usageBody(b)
	default:
		m.overviewBody(b)
	}
}

func (m tuiModel) overviewBody(b *tuiBody) {
	if m.data.legacy.Pending {
		b.panel([]string{
			b.strong("检测到旧版运行状态", m.pal.orange),
			b.text("可在「环境与诊断」备份旧版状态并恢复本地模式，新版配置不受影响。", m.pal.muted),
		}, m.pal.panel)
		b.buttons(button("前往恢复本地模式", actPage, strconv.Itoa(int(tuiApps))))
	}
	if m.data.recovery.Pending && !m.data.recovery.Active {
		b.panel([]string{
			b.strong("上次原生会话尚未恢复", m.pal.orange),
			b.text("原凭证备份已保留。请确认原生应用已关闭后在「环境与诊断」恢复。", m.pal.muted),
		}, m.pal.panel)
		b.buttons(button("前往恢复会话", actPage, strconv.Itoa(int(tuiApps))))
	}

	name := m.data.account.Username
	if name == "" {
		name = "欢迎使用 SubShare"
	} else {
		name = "欢迎回来，" + name
	}
	b.panel([]string{b.strong(name, m.pal.text), b.text("账户、请求与本地 CLI，集中管理。", m.pal.muted)}, m.pal.hero)
	b.buttons(
		button("连接服务器", actPage, strconv.Itoa(int(tuiServers))),
		button("运行 CLI", actRunCLI, ""),
		button("环境与诊断", actPage, strconv.Itoa(int(tuiApps))),
	)

	if m.data.profiles.Active == core.Local || m.data.profiles.Active == "" {
		cliInfo := "尚未检测到本地 CLI"
		if st := m.data.apps.CLI; st != nil {
			if st.Installed {
				cliInfo = fmt.Sprintf("%s CLI 就绪 · %s (%s)", m.data.apps.Application.Name, st.Version, st.ResolvedPath)
			} else {
				cliInfo = fmt.Sprintf("%s CLI 状态: %s", m.data.apps.Application.Name, st.Status)
			}
		}
		b.panel([]string{
			b.strong("当前为本地模式", m.pal.text),
			b.text("使用原生应用自身登录；连接已保存服务器后可查看余额、请求和账单。", m.pal.muted),
			b.text(cliInfo, m.pal.muted),
		}, m.pal.panel)
		return
	}

	currency := m.data.wallet.Currency
	cw := (b.width - 4) / 3
	cards := []struct {
		label, value string
		c            color.Color
	}{
		{"可用余额", amount(m.data.wallet.Available) + " " + currency, m.pal.green},
		{"最近请求", strconv.Itoa(len(m.data.requests.Attempts)), m.pal.orange},
		{"已完成", strconv.Itoa(m.completed()), m.pal.text},
	}
	for row := 0; row < 4; row++ {
		var s strings.Builder
		for i, v := range cards {
			line := ""
			if row == 1 {
				line = " " + b.text(v.label, m.pal.muted)
			}
			if row == 2 {
				line = " " + b.strong(v.value, v.c)
			}
			width := cw
			if i == 2 {
				width = b.width - (cw+2)*2
			}
			s.WriteString(m.pal.fill(line, width, m.pal.panel))
			if i < 2 {
				s.WriteString("  ")
			}
		}
		b.line(s.String())
	}
	b.gap()
	m.spendPanel(b)

	// Recent requests summary matching Desktop Home.
	recent := m.data.requests.Attempts
	if len(recent) > 4 {
		recent = recent[:4]
	}
	if len(recent) > 0 {
		b.heading("最近请求", "")
		for _, r := range recent {
			model := r.Model
			if strings.TrimSpace(model) == "" {
				model = "未指定模型"
			}
			b.panel([]string{
				b.strong(model, m.pal.text) + "  " + b.text(r.State, m.pal.orange),
				b.text(fmt.Sprintf("%s · %s", r.ID, formatBytes(r.Bytes)), m.pal.muted),
			}, m.pal.panel)
			b.buttons(button("查看详情", actBill, r.ID))
		}
	}
}

func (m tuiModel) completed() int {
	n := 0
	for _, r := range m.data.requests.Attempts {
		if r.State == "completed" {
			n++
		}
	}
	return n
}

func (m tuiModel) serversBody(b *tuiBody) {
	b.heading("服务器", "列表与 Desktop 共享；各自记住选择。↑↓ 选择，Enter 切换。")
	topActions := []tuiButton{button("+ 添加 a", actAddServer, "")}
	if sel := m.serverName(); sel != core.Local {
		topActions = append(topActions, button("编辑 e", actEditServer, sel), button("移除 x", actRemoveServer, sel))
	}
	b.buttons(topActions...)

	items := append([]core.Profile{{Name: core.Local, Label: "原生登录", Server: "使用本地原生应用账户"}}, m.data.profiles.Profiles...)
	for i, p := range items {
		label := p.Name
		if p.Name == core.Local {
			label = "本地模式"
		}
		if p.Name == m.data.profiles.Active {
			label += "  ✓ 当前选择"
		}
		bg := m.pal.panel
		if i == m.selected {
			bg = m.pal.active
		}
		meta := p.Server
		if p.Label != "" && p.Name != core.Local {
			meta = p.Label + " · " + p.Server
		}
		b.panel([]string{b.strong(label, m.pal.text), b.text(meta, m.pal.muted)}, bg)
		if p.Name == core.Local {
			b.buttons(button("选择", actSelectServer, p.Name))
		} else {
			b.buttons(
				button("选择", actSelectServer, p.Name),
				button("编辑", actEditServer, p.Name),
				button("移除", actRemoveServer, p.Name),
			)
		}
	}
}

func (m tuiModel) requestsBody(b *tuiBody) {
	if m.billID != "" {
		b.heading("请求详情", "↑↓ 滚动查看 · c 取消活跃请求 · Esc 返回列表")
		m.billBody(b)
		return
	}
	b.heading("请求记录", "搜索模型或请求 ID；Enter 查看详情，c 提交取消申请。")
	b.buttons(button("搜索 /", actSearch, ""), button("状态: "+m.filter+" f", actFilter, ""))
	if m.query != "" {
		b.line(b.text("搜索: "+m.query+"（Esc 清除）", m.pal.muted))
		b.gap()
	}
	rows := m.requests()
	if len(rows) == 0 {
		b.panel([]string{b.text("暂无匹配的请求", m.pal.muted)}, m.pal.panel)
		return
	}
	for i, r := range rows {
		bg := m.pal.panel
		if i == m.selected {
			bg = m.pal.active
		}
		model := r.Model
		if strings.TrimSpace(model) == "" {
			model = "未指定模型"
		}
		b.panel([]string{
			b.strong(model, m.pal.text) + "  " + b.text(r.State, m.pal.orange),
			b.text(r.ID, m.pal.muted),
			b.text(fmt.Sprintf("%s · 计量 %s · %s", r.Route, nonEmpty(r.Metering, "—"), formatBytes(r.Bytes)), m.pal.muted),
		}, bg)
		actions := []tuiButton{button("详情", actBill, r.ID)}
		if activeAttempt(r.State) {
			actions = append(actions, button("取消请求", actCancelRequest, r.ID))
		}
		b.buttons(actions...)
	}
}

func (m tuiModel) billBody(b *tuiBody) {
	var found *core.Attempt
	for i := range m.data.requests.Attempts {
		if m.data.requests.Attempts[i].ID == m.billID {
			found = &m.data.requests.Attempts[i]
			break
		}
	}
	actions := []tuiButton{button("← 返回请求", actCloseBill, "")}
	if found != nil && activeAttempt(found.State) {
		actions = append(actions, button("取消请求 c", actCancelRequest, found.ID))
	}
	b.buttons(actions...)
	b.panel([]string{b.strong("请求 ID", m.pal.text), b.text(m.billID, m.pal.muted)}, m.pal.panel)
	if found != nil {
		lines := []string{
			b.text("模型  "+nonEmpty(found.Model, "未指定模型"), m.pal.text),
			b.text("状态  "+found.State+" · 计量 "+nonEmpty(found.Metering, "—")+" · 响应 "+formatBytes(found.Bytes), m.pal.muted),
			b.text("路由  "+nonEmpty(found.Route, "—"), m.pal.muted),
		}
		if found.ErrorCode != "" {
			lines = append(lines, b.text("错误码  "+found.ErrorCode, m.pal.red))
		}
		b.panel(lines, m.pal.panel)
	}
	if m.bill == nil {
		return
	}
	r := m.bill.Reservation
	b.panel([]string{
		b.strong("请求账单 · "+r.Phase, m.pal.text),
		b.text("预留 "+amount(r.Hold)+" / 扣款 "+amount(r.Charge)+" "+r.Snapshot.Currency, m.pal.orange),
	}, m.pal.panel)
	if len(m.bill.Settlements) == 0 {
		b.panel([]string{b.text("暂无结算记录", m.pal.muted)}, m.pal.panel)
		return
	}
	for _, s := range m.bill.Settlements {
		count := func(n *int64) string {
			if n == nil {
				return "—"
			}
			return strconv.FormatInt(*n, 10)
		}
		usageLine := "输入 " + count(s.Usage.Input) + " · 输出 " + count(s.Usage.Output) + " · 缓存 " + count(s.Usage.Cache)
		if s.Usage.Thoughts != nil {
			usageLine += " · 思考 " + count(s.Usage.Thoughts)
		}
		usageLine += " · 总计 " + count(s.Usage.Total)
		b.panel([]string{
			b.strong(fmt.Sprintf("结算 #%d · %s %s", s.Revision, amount(s.Charge), r.Snapshot.Currency), m.pal.text),
			b.text(s.Source+" / "+s.Completeness, m.pal.muted),
			b.text(usageLine, m.pal.muted),
		}, m.pal.panel)
	}
}

func (m tuiModel) billingBody(b *tuiBody) {
	b.heading("账单明细", "精确纳单位金额 · 搜索当前已加载的流水")
	actions := []tuiButton{button("搜索 /", actSearch, "")}
	if m.data.ledger.Next != "" {
		actions = append(actions, button("加载更多 n", actLoadMore, ""))
	}
	b.buttons(actions...)
	if m.query != "" {
		b.line(b.text("搜索: "+m.query+"（Esc 清除）", m.pal.muted))
		b.gap()
	}
	b.panel([]string{
		b.text("可用 "+amount(m.data.wallet.Available)+" · 账面 "+amount(m.data.wallet.Posted)+" · 冻结 "+amount(m.data.wallet.Holds)+" "+m.data.wallet.Currency, m.pal.text),
	}, m.pal.panel)
	q := strings.ToLower(strings.TrimSpace(m.query))
	n := 0
	for _, r := range m.data.ledger.Entries {
		if q != "" && !strings.Contains(strings.ToLower(r.Reason+" "+r.Version+" "+r.ID), q) {
			continue
		}
		n++
		c := m.pal.green
		if strings.HasPrefix(r.Delta, "-") {
			c = m.pal.red
		}
		b.panel([]string{
			b.strong(amount(r.Delta)+" "+r.Currency, c) + "  " + b.text(r.Reason, m.pal.text),
			b.text("#"+r.Version+" · 余额 "+amount(r.After)+" · "+time.Unix(r.CreatedAt, 0).Local().Format("2006-01-02 15:04"), m.pal.muted),
		}, m.pal.panel)
	}
	if n == 0 {
		b.line(b.text("暂无匹配流水", m.pal.muted))
	}
	if m.data.ledger.Next != "" {
		b.buttons(button("加载更多流水", actLoadMore, ""))
	} else {
		b.line(b.text("已加载全部流水", m.pal.muted))
	}
}

func (m tuiModel) modelsBody(b *tuiBody) {
	b.heading("模型目录", "由所选服务器公开的模型；不会填入示例模型")
	b.buttons(button("搜索 /", actSearch, ""))
	if m.query != "" {
		b.line(b.text("搜索: "+m.query+"（Esc 清除）", m.pal.muted))
		b.gap()
	}
	poolVal := "—"
	if m.data.poolLoaded {
		poolVal = strconv.Itoa(m.data.pool.Available)
	}
	b.panel([]string{
		b.text(fmt.Sprintf("公开模型数 %d · 服务池可用凭证 %s", len(m.data.models.Models), poolVal), m.pal.text),
	}, m.pal.panel)
	if len(m.data.models.Models) == 0 {
		b.panel([]string{b.text("暂无模型或尚未连接服务器", m.pal.muted)}, m.pal.panel)
		return
	}
	q := strings.ToLower(strings.TrimSpace(m.query))
	shown := 0
	for _, name := range m.data.models.Models {
		if q == "" || strings.Contains(strings.ToLower(name), q) {
			shown++
			b.panel([]string{b.strong(name, m.pal.orange)}, m.pal.panel)
		}
	}
	if shown == 0 {
		b.panel([]string{b.text("暂无匹配的模型", m.pal.muted)}, m.pal.panel)
	}
}

func (m tuiModel) appsBody(b *tuiBody) {
	b.heading("环境与诊断", "管理 CLI 路径、Shell Shim、诊断与恢复")
	topActions := []tuiButton{button("切换应用", actNextApp, ""), button("运行 CLI", actRunCLI, ""), button("导出诊断", actExport, "")}
	b.buttons(topActions...)

	d := m.client.Diagnostics()
	b.panel([]string{
		b.strong(m.data.apps.Application.Name+" · "+m.appID, m.pal.text),
		b.text(fmt.Sprintf("版本 %s · 平台 %s · 密钥存储 %s", d.Version, d.Platform, d.Storage), m.pal.muted),
		b.text("配置目录 "+d.StateDir, m.pal.muted),
	}, m.pal.panel)

	if st := m.data.apps.CLI; st != nil {
		lines := []string{
			b.strong("CLI · "+st.Status, m.pal.orange),
			b.text("路径 "+nonEmpty(st.ResolvedPath, nonEmpty(st.ConfiguredPath, "未检测到")), m.pal.text),
			b.text("版本 "+nonEmpty(st.Version, "—")+" · 来源 "+nonEmpty(st.Source, "—"), m.pal.muted),
		}
		if st.EnvOverride != "" {
			lines = append(lines, b.text("已由环境变量指定: "+st.EnvOverride, m.pal.green))
		}
		if st.ErrorDetail != "" {
			lines = append(lines, b.text(st.ErrorDetail, m.pal.red))
		}
		b.panel(lines, m.pal.panel)
		if st.EnvOverride == "" {
			pathActions := []tuiButton{button("设置路径 p", actSetCLIPath, "")}
			if st.ConfiguredPath != "" {
				pathActions = append(pathActions, button("恢复自动检测", actAutoPath, ""))
			}
			b.buttons(pathActions...)
			for _, c := range st.Candidates {
				b.panel([]string{
					b.text("候选路径 · "+nonEmpty(c.Version, c.Source), m.pal.muted),
					b.text(c.ResolvedPath, m.pal.text),
				}, m.pal.panel)
				b.buttons(button("使用该路径", actUseCandidate, c.ResolvedPath))
			}
		}
	} else {
		b.panel([]string{b.text("此适配器未提供 CLI 能力", m.pal.muted)}, m.pal.panel)
	}

	if sh := m.data.shim; sh != nil {
		pathState := "未加入 PATH"
		if sh.InPath {
			pathState = "已在 PATH 中"
		}
		lines := []string{
			b.strong("Shell Shim · "+sh.State, m.pal.text),
			b.text("位置 "+nonEmpty(sh.ShimPath, "—")+" · "+pathState, m.pal.muted),
		}
		if sh.ErrorDetail != "" {
			lines = append(lines, b.text(sh.ErrorDetail, m.pal.red))
		}
		var rcButtons []tuiButton
		for _, rc := range sh.ShellRC {
			rcState := "未写入"
			if rc.Installed {
				if rc.UpToDate {
					rcState = "已配置"
				} else {
					rcState = "需更新"
				}
				rcButtons = append(rcButtons, button("移除 "+rc.Shell+" RC", actShellRCRemove, rc.Shell))
			} else if rc.Exists {
				rcButtons = append(rcButtons, button("写入 "+rc.Shell+" RC", actShellRCApply, rc.Shell))
			}
			lines = append(lines, b.text(fmt.Sprintf("%s (%s): %s", rc.Shell, rc.Path, rcState), m.pal.muted))
		}
		b.panel(lines, m.pal.panel)
		var shimButtons []tuiButton
		if !sh.Installed {
			shimButtons = append(shimButtons, button("安装 Shim", actShimInstall, ""))
		} else {
			shimButtons = append(shimButtons, button("修复 Shim", actShimRepair, ""), button("移除 Shim", actShimRemove, ""))
		}
		shimButtons = append(shimButtons, rcButtons...)
		b.buttons(shimButtons...)
	}

	// Human-readable legacy & native session recovery section.
	nativeText := "正常"
	if m.data.recovery.Active {
		nativeText = "原生会话运行中"
	} else if m.data.recovery.Pending {
		nativeText = "存在未恢复的中断会话（已保留原始凭证备份）"
	}
	legacyText := "无待恢复的旧版状态"
	if m.data.legacy.Pending {
		legacyText = "检测到旧版待恢复状态"
		if m.data.legacy.Damaged {
			legacyText += "（文件异常，将原样备份）"
		}
	}
	var legacyExtras []string
	if m.data.legacy.HasProfiles {
		legacyExtras = append(legacyExtras, "保留有旧版服务器配置")
	}
	if m.data.legacy.HasBackup {
		legacyExtras = append(legacyExtras, "保留有旧版登录备份")
	}
	recoveryLines := []string{
		b.strong("状态恢复", m.pal.text),
		b.text("原生会话: "+nativeText, m.pal.muted),
		b.text("旧版状态: "+legacyText, m.pal.muted),
	}
	if len(legacyExtras) > 0 {
		recoveryLines = append(recoveryLines, b.text(strings.Join(legacyExtras, " · "), m.pal.muted))
	}
	b.panel(recoveryLines, m.pal.panel)
	var recoveryButtons []tuiButton
	if m.data.legacy.Pending {
		recoveryButtons = append(recoveryButtons, button("恢复本地模式 u", actRecoverLocal, ""))
	}
	if m.data.recovery.Pending && !m.data.recovery.Active {
		recoveryButtons = append(recoveryButtons, button("恢复中断会话", actRecoverNative, ""))
	}
	b.buttons(recoveryButtons...)
}

func (m tuiModel) usageBody(b *tuiBody) {
	b.heading("使用统计", "按本机日期汇总已加载账单，退款抵减净支出")
	actions := []tuiButton{button(fmt.Sprintf("近 %d 天（切换）", m.days), actToggleDays, "")}
	if m.data.ledger.Next != "" {
		actions = append(actions, button("加载更多流水 n", actLoadMore, ""))
	}
	b.buttons(actions...)
	m.spendPanel(b)

	b.heading("请求模型分布", "按最近加载的请求降序统计，不代表全部历史")
	if len(m.stats.modelCounts) == 0 {
		b.line(b.text("暂无请求记录", m.pal.muted))
		return
	}
	maxCount := max(1, m.stats.maxModelCount)
	for _, item := range m.stats.modelCounts {
		bars := max(1, (item.count*20+maxCount-1)/maxCount)
		b.line(b.strong(short(item.name, 32), m.pal.text) + " " + b.text(strings.Repeat("▰", bars)+fmt.Sprintf(" %d", item.count), m.pal.orange))
	}
}

// spendPanel renders the pre-aggregated spending series from m.stats (computed on data/days change).
func (m tuiModel) spendPanel(b *tuiBody) {
	series := m.stats.spendSeries
	total := m.stats.spendTotal
	if total == nil {
		total = new(big.Int)
	}
	title := fmt.Sprintf("消费趋势 · 近 %d 天", m.days)
	b.line(b.strong(title, m.pal.text) + "  " + b.text(tuiBigMoney(total)+" "+m.data.wallet.Currency, m.pal.orange))
	b.gap()

	peak := new(big.Int)
	for _, v := range series {
		magnitude := new(big.Int).Abs(v)
		if magnitude.Cmp(peak) > 0 {
			peak.Set(magnitude)
		}
	}
	if peak.Sign() == 0 {
		b.panel([]string{b.text("没有消费记录", m.pal.muted)}, m.pal.panel)
	} else {
		var bars strings.Builder
		chars := []rune("▁▂▃▄▅▆▇█")
		seven := big.NewInt(7)
		for _, v := range series {
			n := new(big.Int).Abs(v)
			n.Mul(n, seven)
			n.Quo(n, peak)
			level := max(0, min(7, int(n.Int64())))
			c := m.pal.orange
			if v.Sign() < 0 {
				c = m.pal.green
			}
			bars.WriteString(b.strong(string(chars[level]), c))
			bars.WriteString(" ")
		}
		rangeText := m.stats.spendStart.Format("01-02") + "  →  " + m.stats.spendEnd.Format("01-02") + " · 橙色净支出 / 绿色净退款"
		b.panel([]string{bars.String(), b.text(rangeText, m.pal.muted)}, m.pal.panel)
	}
	note := "统计已加载的 billing: 流水"
	if m.stats.spendPartial {
		note += " · 当前时间窗历史未加载完，可按 n 加载更多"
	}
	b.line(b.text(note, m.pal.muted))
	b.gap()
}

func startOfLocalDay(now time.Time, days int) time.Time {
	d := now.AddDate(0, 0, 1-days)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, now.Location())
}

func tuiSpending(entries []core.Entry, days int, now time.Time) ([]*big.Int, *big.Int) {
	series := make([]*big.Int, days)
	indices := map[string]int{}
	for i := range series {
		series[i] = new(big.Int)
		indices[now.AddDate(0, 0, i-days+1).Format("2006-01-02")] = i
	}
	total := new(big.Int)
	for _, e := range entries {
		if !strings.HasPrefix(e.Reason, "billing:") {
			continue
		}
		i, ok := indices[time.Unix(e.CreatedAt, 0).In(now.Location()).Format("2006-01-02")]
		if !ok {
			continue
		}
		n, ok := new(big.Int).SetString(e.Delta, 10)
		if !ok {
			continue
		}
		series[i].Sub(series[i], n)
		total.Sub(total, n)
	}
	return series, total
}

func tuiBigMoney(n *big.Int) string {
	sign := ""
	v := new(big.Int).Set(n)
	if v.Sign() < 0 {
		sign = "-"
		v.Abs(v)
	}
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(v, big.NewInt(1_000_000_000), r)
	frac := strings.TrimRight(fmt.Sprintf("%09d", r.Int64()), "0")
	if frac != "" {
		return sign + q.String() + "." + frac
	}
	return sign + q.String()
}

func amount(n string) string {
	if n == "" {
		return "—"
	}
	return decimal(n)
}

func formatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func short(s string, width int) string { return ansi.Truncate(clean(s), max(1, width), "…") }

func (m tuiModel) renderForm() (string, []tuiHit) {
	f := m.form
	w := min(72, m.width-4)
	b := tuiBody{width: w - 4, pal: m.pal}
	b.heading(f.title, f.subtitle)
	if m.err != nil {
		b.line(b.text(short(m.err.Error(), b.width), m.pal.red))
	}
	inputWidth := max(12, b.width-3)
	for i := range f.fields {
		field := f.fields[i]
		c := m.pal.muted
		if i == f.focus && !field.readonly {
			c = m.pal.orange
		}
		b.line(b.strong(field.label, c))
		y := len(b.lines)
		if field.readonly {
			b.line(m.pal.fill(" "+b.text(short(field.input.Value(), b.width-2), m.pal.muted), b.width, m.pal.border))
		} else {
			ti := field.input
			ti.SetWidth(inputWidth)
			b.line(m.pal.fill(" "+ti.View(), b.width, m.pal.border))
			b.hits = append(b.hits, tuiHit{x: 0, y: y, w: b.width, h: 1, action: tuiAction{kind: actField, value: strconv.Itoa(i)}})
		}
		b.gap()
	}
	if len(f.fields) == 0 {
		b.panel([]string{b.text("按 Enter 或点击确认执行，Esc 返回。", m.pal.muted)}, m.pal.panel)
	}
	if m.busy {
		b.line(b.text("正在处理，请稍候…", m.pal.orange))
	} else {
		b.buttons(button("确认 Enter", actSubmit, ""), button("取消 Esc", actDismiss, ""))
	}
	if len(f.fields) > 0 {
		b.line(b.text("Tab 切换 · ←→ 移动光标 · Ctrl+U 清空 · 支持粘贴", m.pal.muted))
	}
	boxH := len(b.lines) + 2
	originX := (m.width - w) / 2
	originY := max(0, (m.height-boxH)/2)
	boxStyle := lipgloss.NewStyle().Width(w).Padding(1, 2)
	if !m.noColor {
		boxStyle = boxStyle.Background(m.pal.panel)
	}
	box := boxStyle.Render(strings.Join(b.lines, "\n"))
	var hits []tuiHit
	for _, hit := range b.hits {
		hit.x += originX + 2
		hit.y += originY + 1
		hits = append(hits, hit)
	}
	if m.noColor {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box), hits
	}
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box, lipgloss.WithWhitespaceStyle(lipgloss.NewStyle().Background(m.pal.bg))), hits
}

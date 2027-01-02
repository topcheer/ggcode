package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"

	"github.com/topcheer/ggcode/internal/provider"
)

// sidebarDashSeg is one styled text fragment on a sidebar dashboard row.
type sidebarDashSeg struct {
	Text  string
	Style core.Style
}

// sidebarDashRow is one line of the sidebar dashboard. Action != nil makes the
// whole row a clickable hotspot.
type sidebarDashRow struct {
	Segments []sidebarDashSeg
	Action   func()
}

func seg(text string, fg core.Color, bold bool) sidebarDashSeg {
	return sidebarDashSeg{Text: text, Style: core.Style{Fg: fg, Bold: bold}}
}

// dseg is seg for a secondary fragment (a counter, a tool name): drawn dim
// until its row is hovered.
func dseg(text string, fg core.Color) sidebarDashSeg {
	return sidebarDashSeg{Text: text, Style: core.Style{Fg: fg, Dim: true}}
}

// sidebarTokenUsage converts SessionInfo token counters into the legacy
// TokenUsage shape so the shared input/cache-ratio algorithms behave
// identically to the Bubble Tea sidebar.
func sidebarTokenUsage(info SessionInfo) provider.TokenUsage {
	return provider.TokenUsage{
		InputTokens:       info.InputTokens,
		OutputTokens:      info.OutputTokens,
		CacheRead:         info.CacheReadTokens,
		CacheWrite:        info.CacheWriteTokens,
		PromptTokensTotal: info.PromptTokensTotal,
	}
}

// cacheRatioPercent mirrors provider.TokenUsage.CacheHitPercent but keeps the
// fractional percentage so the sidebar can render two decimal places.
func cacheRatioPercent(u provider.TokenUsage) float64 {
	totalPromptTokens := u.PromptTokensTotal
	if totalPromptTokens <= 0 || totalPromptTokens < u.CacheRead {
		fallbackTotal := u.InputTokens
		if u.CacheWrite > 0 || u.CacheRead > u.InputTokens {
			fallbackTotal = u.InputTokens + u.CacheRead + u.CacheWrite
		}
		if fallbackTotal > totalPromptTokens {
			totalPromptTokens = fallbackTotal
		}
	}
	if totalPromptTokens <= 0 || u.CacheRead <= 0 {
		return 0
	}
	return float64(u.CacheRead) * 100 / float64(totalPromptTokens)
}

func sidebarTableSegments(label, value string, width int, th Theme) []sidebarDashSeg {
	if width < 4 {
		return nil
	}
	value = textutil.Truncate(value, max(1, width-textutil.Width(label)-1), "\u2026")
	pad := width - textutil.Width(label) - textutil.Width(value)
	if pad < 1 {
		pad = 1
	}
	return []sidebarDashSeg{
		seg(label, th.Muted, false),
		seg(strings.Repeat(" ", pad), th.Muted, false),
		seg(value, th.Muted, false),
	}
}

func (s *Shell) sidebarStatRows(width int) []sidebarDashRow {
	info := s.info()
	usage := sidebarTokenUsage(info)
	input := usage.DisplayInputTokens()
	cached := usage.CacheRead
	ratio := fmt.Sprintf("%.2f%%", cacheRatioPercent(usage))
	th := s.theme
	if s.sidebarCompact {
		row1 := []sidebarDashSeg{
			seg("input ", th.Muted, false), seg(compactTokens(input), th.Text, false),
			seg("  output ", th.Muted, false), seg(compactTokens(usage.OutputTokens), th.Text, false),
		}
		row2 := []sidebarDashSeg{
			seg("cached ", th.Muted, false), seg(compactTokens(cached), th.Text, false),
			seg(" ratio ", th.Muted, false), seg(ratio, th.Cyan, true),
		}
		return []sidebarDashRow{{Segments: row1}, {Segments: row2}}
	}
	return []sidebarDashRow{
		{Segments: sidebarTableSegments("input", compactTokens(input), width, th)},
		{Segments: sidebarTableSegments("output", compactTokens(usage.OutputTokens), width, th)},
		{Segments: sidebarTableSegments("cached input", compactTokens(cached), width, th)},
		{Segments: sidebarTableSegments("cache ratio", ratio, width, th)},
	}
}

func (s *Shell) sidebarLinkRow(label, value string, th Theme, action func()) sidebarDashRow {
	segs := []sidebarDashSeg{seg(label, th.Accent, true)}
	if strings.TrimSpace(value) != "" {
		segs = append(segs, seg(" "+value, th.Muted, false))
	}
	return sidebarDashRow{Segments: segs, Action: action}
}

func (s *Shell) sidebarSkillCount() int {
	if s.backend == nil {
		return 0
	}
	catalog, ok := s.backend.(SkillCatalog)
	if !ok || catalog == nil {
		return 0
	}
	// Enumerating skills walks the command manager and MCP snapshots; that is
	// far too expensive to repeat on every scroll frame. The count is only a
	// dashboard summary, so a short cache is sufficient.
	if time.Since(s.sidebarSkillCountAt) < time.Second {
		return s.sidebarSkillCountCache
	}
	n := len(catalog.Skills())
	s.sidebarSkillCountCache = n
	s.sidebarSkillCountAt = time.Now()
	return n
}

// sidebarMCPStatusCounts counts active (non-disabled) servers by status and
// returns the number of disabled ones separately.
func (s *Shell) sidebarMCPStatusCounts() (up, pending, failed, disabled, total int) {
	if s.opts.MCPProvider == nil {
		return 0, 0, 0, 0, 0
	}
	for _, info := range s.opts.MCPProvider() {
		total++
		if info.Disabled {
			disabled++
			continue
		}
		switch {
		case info.Connected:
			up++
		case info.Pending || info.OAuthRequired:
			pending++
		default:
			failed++
		}
	}
	return up, pending, failed, disabled, total
}

func (s *Shell) sidebarMCPValue() string {
	if time.Since(s.sidebarMCPValueAt) < time.Second {
		return s.sidebarMCPValueCache
	}
	up, pending, failed, disabled, total := s.sidebarMCPStatusCounts()
	if total == 0 {
		s.sidebarMCPValueCache = "0"
		s.sidebarMCPValueAt = time.Now()
		return "0"
	}
	active := up + pending + failed
	if active == 0 {
		return fmt.Sprintf("%d off", disabled)
	}
	parts := make([]string, 0, 3)
	if up > 0 {
		parts = append(parts, fmt.Sprintf("%d up", up))
	}
	if pending > 0 {
		parts = append(parts, fmt.Sprintf("%d pend", pending))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d fail", failed))
	}
	value := strings.Join(parts, " ")
	s.sidebarMCPValueCache = value
	s.sidebarMCPValueAt = time.Now()
	return value
}

// sidebarIMValue summarizes the IM adapters for the dashboard row with the
// same 1-s cache sidebarMCPValue uses. The provider (cmd/ggcode/tui2_open.go
// openTUIIMInfos) re-reads the binding store from disk - os.ReadFile + JSON
// per call, EvalSymlinks per foreign binding, a lock probe per bound adapter
// - and the dashboard is redrawn on every MarkDirty frame (~30/s on the
// surveyed seat, ~3 MB/s for a value that changes once a minute at most). The
// open IM panel keeps reading the provider directly: it is user-facing.
func (s *Shell) sidebarIMValue() string {
	if time.Since(s.sidebarIMValueAt) < time.Second {
		return s.sidebarIMValueCache
	}
	value := s.sidebarIMValueUncached()
	s.sidebarIMValueCache = value
	s.sidebarIMValueAt = time.Now()
	return value
}

func (s *Shell) sidebarIMValueUncached() string {
	if s.opts.IMProvider == nil {
		return "unavailable"
	}
	infos := s.opts.IMProvider()
	if len(infos) == 0 {
		return "not configured"
	}
	connected, muted, off := 0, 0, 0
	for _, info := range infos {
		switch {
		case info.Disabled || !info.Enabled:
			off++
		case info.Muted:
			muted++
		case info.Healthy:
			connected++
		default:
			off++
		}
	}
	parts := []string{fmt.Sprintf("%d/%d connected", connected, len(infos))}
	if muted > 0 {
		parts = append(parts, fmt.Sprintf("%d muted", muted))
	}
	if off > 0 && connected+muted < len(infos) {
		parts = append(parts, fmt.Sprintf("%d off", off))
	}
	return strings.Join(parts, " ")
}

func (s *Shell) sidebarWebUIValue() string {
	local := s.opts.OnWebUIURL != nil && strings.TrimSpace(s.opts.OnWebUIURL()) != ""
	public := s.sidebarETValue() == "active"
	switch {
	case local && public:
		return "local + public"
	case local:
		return "running"
	case public:
		return "public"
	case s.opts.OnWebUIURL == nil && s.opts.OnETunnelStatus == nil && s.opts.OnETunnelStart == nil && s.opts.OnETunnelStop == nil && s.opts.OnETunnelLogin == nil && s.opts.OnETunnelSetup == nil:
		return "unavailable"
	default:
		return "off"
	}
}

func (s *Shell) sidebarETValue() string {
	if s.opts.OnETunnelStatus == nil {
		return "unavailable"
	}
	if s.opts.OnETunnelStatus().Active {
		return "active"
	}
	return "off"
}

func (s *Shell) sidebarShareValue() string {
	if s.opts.OnShareStatus == nil {
		return "unavailable"
	}
	if strings.TrimSpace(s.opts.OnShareStatus()) != "" {
		return "on"
	}
	return "off"
}

func (s *Shell) sidebarSwarmValue() string {
	_, mates, working := s.swarmCounts()
	if mates == 0 {
		return "none"
	}
	failed := 0
	for _, id := range s.agentOrder {
		st := s.agents[id]
		if st != nil && agentKind(st) == "teammate" && (st.IsError || st.Status == "failed") {
			failed++
		}
	}
	idle := mates - working - failed
	if idle < 0 {
		idle = 0
	}
	parts := []string{fmt.Sprintf("%d working", working)}
	if idle > 0 {
		parts = append(parts, fmt.Sprintf("%d idle", idle))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d fail", failed))
	}
	return strings.Join(parts, " ")
}

// sidebarDashboardRows builds the stats + hotspot rows for the sidebar. It is
// recomputed on draw so live provider/usage changes are reflected immediately.
func (s *Shell) sidebarDashboardRows() []sidebarDashRow {
	width := 23
	if s.sidebarWrap != nil && s.sidebarWrap.Bounds.W > 0 {
		width = max(8, s.sidebarWrap.Bounds.W-s.sidebarWrap.Style.Padding.Horizontal())
	}
	th := s.theme
	rows := make([]sidebarDashRow, 0, 13)
	rows = append(rows, s.sidebarStatRows(width)...)
	rows = append(rows, s.sidebarVendorUsageRows(width, th)...)
	if s.sidebarDashSpaced {
		rows = append(rows, sidebarDashRow{})
	}
	rows = append(rows, s.sidebarLinkRow("Skills", fmt.Sprintf("%d", s.sidebarSkillCount()), th, s.OpenSkills))
	rows = append(rows, s.sidebarLinkRow("MCP", s.sidebarMCPValue(), th, s.OpenMCP))
	rows = append(rows, s.sidebarLinkRow("IM", s.sidebarIMValue(), th, s.OpenIM))
	// Connection surfaces live in the right sidebar, but only when the column
	// has room. On short terminals the session list wins; the commands remain
	// available from the palette and slash commands. WebUI and etunnel share
	// one row/panel so the related local and public endpoints stay together.
	if s.sidebarUsableHeight() >= 45 || s.sidebarETValue() == "active" || s.sidebarShareValue() == "on" {
		rows = append(rows, s.sidebarLinkRow("WebUI", s.sidebarWebUIValue(), th, s.OpenWebUIPanel))
		rows = append(rows, s.sidebarLinkRow("Mobile Connection", s.sidebarShareValue(), th, s.OpenSharePanel))
	}
	rows = append(rows, s.sidebarLinkRow("Swarm", s.sidebarSwarmValue(), th, s.OpenSwarm))
	// The unified inbox's unread count ("2 pending (approval)") is a sidebar
	// row since the status bar badge left it (owner report 2027-01-02: the
	// badge, the fleet summary and the agents strip squeezed out the context
	// meter). Click opens /inbox like the badge did.
	if n, top, ok := s.inbox.Unread(); ok && n > 0 {
		rows = append(rows, s.sidebarLinkRow(s.trUI("Inbox"), s.trf("%d pending (%s)", n, s.trUI(top.String())), th, s.OpenInbox))
	}
	// The Subagents notice lives on the Room block while a fleet is shown
	// (sidebar_room.go); a shell that runs alone keeps it here.
	if active, _ := s.subagentCounts(); active > 0 && !s.fleetRoomVisible() {
		rows = append(rows, s.sidebarLinkRow("Subagents", fmt.Sprintf("%d active", active), th, s.OpenSubagents))
	}
	// A pending release (startup check, S6#60) stays visible until /update
	// reviews or applies it; the row opens the review.
	if latest := strings.TrimSpace(s.updateHintTo); latest != "" {
		rows = append(rows, s.sidebarLinkRow(s.trUI("Update"), latest, th, s.openUpdateFromHint))
	}
	return rows
}

// newSidebarSpacer builds a toggleable one-line vertical gap between sidebar
// sections. The height allocator enables only as many gaps as the terminal can
// afford, so compact layouts stay dense while taller ones get breathing room.
func (s *Shell) newSidebarSpacer(id string) *core.Node {
	th := s.theme
	node := core.NewNode(id)
	node.Style.Height = core.Px(0)
	node.Style.FlexShrink = 0
	node.Visible = false
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	}
	return node
}

// newSidebarLogo builds the brand mark node. The legacy block wordmark is
// rendered with a two-tone accent and a small tagline on taller terminals.
func (s *Shell) newSidebarLogo() *core.Node {
	th := s.theme
	node := core.NewNode("tui2.sidebar.logo")
	node.Style.Height = core.Px(4)
	node.Style.FlexShrink = 0
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
		if n.Bounds.H <= 0 || n.Bounds.W <= 0 {
			return
		}
		gg := []string{"\u250f\u2501\u2513 \u250f\u2501\u2513", "\u2503\u257a\u2513 \u2503\u257a\u2513", "\u2517\u2501\u251b \u2517\u2501\u251b"}
		code := []string{
			"\u250f\u2501\u2513\u250f\u2501\u2513\u250f\u2501\u2513\u250f\u2501\u2513",
			"\u2503  \u2503 \u2503\u2503 \u2503\u2523\u2578",
			"\u2517\u2501\u251b\u2517\u2501\u251b\u2517\u2501\u251b\u2517\u2501\u251b",
		}
		logoW := 21
		dx := max(0, (n.Bounds.W-logoW)/2)
		ggX := n.Bounds.X + dx
		codeX := ggX + 9
		ggStyle := core.Style{Fg: th.Accent, Bg: th.Panel, Bold: true, Dim: true}
		codeStyle := core.Style{Fg: th.Thinking, Bg: th.Panel, Bold: true, Dim: true}
		lines := min(3, n.Bounds.H)
		for i := 0; i < lines; i++ {
			y := n.Bounds.Y + i
			ctx.Text(ggX, y, gg[i], ggStyle, "")
			ctx.Text(codeX, y, code[i], codeStyle, "")
		}
		if n.Bounds.H >= 4 {
			tag := "\u00b7 AI CODING CLI TOOL \u00b7"
			tw := textutil.Width(tag)
			tx := n.Bounds.X + max(0, (n.Bounds.W-tw)/2)
			ctx.Text(tx, n.Bounds.Y+3, tag, core.Style{Fg: th.Muted, Bg: th.Panel, Dim: true}, "")
		}
	}
	return node
}

// newSidebarDashboard builds the clickable stats/sections node.
func (s *Shell) newSidebarDashboard() *core.Node {
	th := s.theme
	node := core.NewNode("tui2.sidebar.dashboard")
	node.Style.FlexShrink = 0
	node.Style.Direction = core.Column
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		rows := s.sidebarDashboardRows()
		s.sidebarDashRows = rows
		for i, row := range rows {
			if i >= n.Bounds.H {
				break
			}
			y := n.Bounds.Y + i
			bg := th.Panel
			hovered := row.Action != nil && i == s.sidebarDashHover
			if hovered {
				bg = th.Hover
			}
			ctx.Fill(core.Rect{X: n.Bounds.X, Y: y, W: n.Bounds.W, H: 1}, core.Style{Bg: bg})
			maxW := n.Bounds.W
			if row.Action != nil && maxW > 2 {
				maxW -= 2
			}
			x := n.Bounds.X
			rem := maxW
			for _, sd := range row.Segments {
				if rem <= 0 {
					break
				}
				txt := textutil.Truncate(sd.Text, rem, "\u2026")
				if txt == "" {
					break
				}
				st := sd.Style
				st.Bg = bg
				if hovered {
					st.Bold = true
					st.Dim = false
				} else {
					st.Dim = true
				}
				ctx.Text(x, y, txt, st, "")
				w := textutil.Width(txt)
				x += w
				rem -= w
			}
			if row.Action != nil && n.Bounds.W >= 2 {
				arrowStyle := core.Style{Fg: th.Muted, Bg: bg, Dim: true}
				if hovered {
					arrowStyle = core.Style{Fg: th.Accent, Bg: bg, Bold: true}
				}
				ctx.Text(n.Bounds.X+n.Bounds.W-1, y, "\u203a", arrowStyle, "")
			}
		}
	}
	node.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse {
			return false
		}
		switch ev.Mouse.Action {
		case core.MouseMove, core.MouseEnter:
			idx := ev.Mouse.Y - n.Bounds.Y
			if idx != s.sidebarDashHover {
				s.sidebarDashHover = idx
				n.MarkDirty()
			}
			return true
		case core.MouseLeave:
			if s.sidebarDashHover != -1 {
				s.sidebarDashHover = -1
				n.MarkDirty()
			}
			return true
		case core.MouseClick:
			idx := ev.Mouse.Y - n.Bounds.Y
			rows := s.sidebarDashboardRows()
			if idx >= 0 && idx < len(rows) && rows[idx].Action != nil {
				rows[idx].Action()
				return true
			}
		}
		return false
	}
	return node
}

// refreshSidebarDashboard recomputes dashboard height (the Subagents row is
// conditional) and marks it dirty after usage or agent state changes.
func (s *Shell) refreshSidebarDashboard() {
	if s.sidebarDash == nil {
		return
	}
	rows := s.sidebarDashboardRows()
	s.sidebarDashRows = rows
	h := len(rows)
	if s.sidebarDash.Style.Height != core.Px(h) {
		s.applySidebarHeights()
	}
	s.sidebarDash.MarkDirty()
}

// sidebarUsableHeight estimates the number of rows available to the sidebar
// column (terminal height minus the composer/status chrome; the top header row
// is no longer rendered).
func (s *Shell) sidebarUsableHeight() int {
	h := s.sidebarTerminalH
	if h <= 0 {
		if _, ah := s.app.Size(); ah > 0 {
			h = ah
		}
	}
	if h <= 0 {
		return 21
	}
	return max(6, h-3)
}

// applySidebarHeights distributes the sidebar height across the brand mark,
// the Today/Pinned list, the scrollable History viewport (at most five
// sessions), the dashboard, and vertical gaps between sections. Compact or
// short terminals keep the dense layout; taller terminals trade the shortcut
// hint and two-line history rows (when needed) for visible whitespace.
func (s *Shell) applySidebarHeights() {
	if s.sidebarWrap == nil {
		return
	}
	compact := s.sidebarCompact
	usable := s.sidebarUsableHeight()

	logoH := 4
	if compact {
		logoH = 3
	}
	logoH = min(logoH, max(1, usable/4))
	if s.sidebarLogo != nil {
		s.sidebarLogo.Style.Height = core.Px(logoH)
		s.sidebarLogo.MarkDirty()
	}

	s.sidebarDashSpaced = false
	baseDashH := len(s.sidebarDashboardRows())
	// The TODO section (todo_write list) is a fixed block between the history
	// viewport and the dashboard; it is zero rows while there are no todos.
	todoH := s.sidebarTodoHeight()

	emptyH := 0
	if s.sidebarEmpty != nil && s.sidebarEmpty.Node.Visible {
		emptyH = 1
	}
	workspaceH := 0
	if s.workspaceText != nil && s.workspaceText.Node.Visible {
		workspaceH++
	}
	if s.branchText != nil && s.branchText.Node.Visible {
		workspaceH++
	}

	histRows := 0
	if len(s.sidebarHistoryRows) > 0 {
		histRows = len(s.sidebarHistoryRows) - 1 // minus the History header
	}
	// Dropdown mode: the header is the collapsed History trigger and the
	// rows live in the anchored dropdown, so the section is exactly one row.
	histTrigger := len(s.sidebarHistoryRows) > 0 && histRows == 0 && s.sidebarHistoryCollapsed()
	todayNeeded := 0
	for _, row := range s.sidebarTodayRows {
		if row.IsHeader {
			todayNeeded++
		} else {
			todayNeeded += 2
		}
	}

	controlsH := 3 + emptyH
	// The Room block (the fleet's working seats and notices) and the SubAgents
	// section (between History and the dashboard) are fixed parts of the column
	// budget; zero when hidden. They yield on tight columns, the SubAgents
	// section first: never more than a third of the usable height each, and
	// never at the cost of the fixed chrome.
	roomH := s.sidebarRoomHeight()
	if limit := usable / 3; roomH > limit {
		roomH = max(1, limit)
	}
	agentsH := s.sidebarAgentsHeight()
	if limit := usable / 3; agentsH > limit {
		agentsH = max(1, limit)
	}
	// Structural gaps between the stacked lists (TODO → Room / SubAgents,
	// Room → SubAgents, SubAgents → stats): one row each, only while both
	// neighbours are on screen. They are part of the fixed budget, so a tight
	// column shrinks the lists themselves before it drops the separation.
	gapTodo := (roomH > 0 || agentsH > 0) && todoH > 0
	gapRoomAgents := roomH > 0 && agentsH > 0
	gapAgentsDash := roomH > 0 || agentsH > 0
	agentsGapH := 0
	for _, on := range []bool{gapTodo, gapRoomAgents, gapAgentsDash} {
		if on {
			agentsGapH++
		}
	}
	if over := logoH + controlsH + baseDashH + workspaceH + roomH + agentsH + agentsGapH - usable; over > 0 {
		cut := min(agentsH, over)
		agentsH -= cut
		over -= cut
		if over > 0 {
			roomH = max(0, roomH-over)
		}
		gapTodo = (roomH > 0 || agentsH > 0) && todoH > 0
		gapRoomAgents = roomH > 0 && agentsH > 0
		gapAgentsDash = roomH > 0 || agentsH > 0
		agentsGapH = 0
		for _, on := range []bool{gapTodo, gapRoomAgents, gapAgentsDash} {
			if on {
				agentsGapH++
			}
		}
	}
	// History is the first section to go when the column cannot fit the other
	// sections plus a compact history viewport. The filter still searches every
	// session, and while filtering History is allowed to render so old matches
	// remain visible and selectable.
	if histRows > 0 && s.sidebarFilterText == "" {
		nonHistory := logoH + controlsH + todayNeeded + baseDashH + roomH + agentsH + agentsGapH + workspaceH + todoH
		minHistory := 1 + min(histRows, 5)
		if nonHistory+minHistory > usable {
			histRows = 0
		}
	}
	histCompact := s.sidebarHistoryCompact
	histH := 0
	todayH := 0
	hintVisible := false
	dashSpaced := false
	gapLogo := false
	gapLists := false
	gapTodayHistory := false
	gapHistoryDash := false
	gapFooter := false
	gapFooterSplit := false

	spacious := false
	if !compact {
		oneLine := 0
		twoLine := 0
		if histRows > 0 {
			oneLine = 1 + min(histRows, 5)
			twoLine = 1 + min(histRows, 5)*2
		}
		total := func(h int) int {
			return logoH + controlsH + todayNeeded + h + baseDashH + roomH + agentsH + agentsGapH + workspaceH + todoH
		}
		baseTwo := total(twoLine)
		baseOne := total(oneLine)
		spareTwo := usable - baseTwo
		spareOne := usable - baseOne
		switch {
		case histRows > 0 && spareOne >= 4 && spareTwo < 4:
			// One-line history rows buy enough vertical space for clear gaps
			// between sections; keep the richer two-line rows when the
			// terminal is too short to profit from the exchange.
			histCompact = true
			histH = oneLine
			spacious = true
		case spareTwo >= 0:
			histCompact = false
			histH = twoLine
			spacious = true
		case spareOne >= 0:
			histCompact = true
			histH = oneLine
			spacious = true
		}
		if histTrigger {
			histH = 1
		}
		if spacious {
			todayH = todayNeeded
			spare := usable - total(histH)
			if spare > 0 {
				gapLogo = true
				spare--
			}
			if spare > 0 {
				dashSpaced = true
				spare--
			}
			if spare > 0 && (todayNeeded > 0 || histRows > 0 || histTrigger) {
				gapHistoryDash = true
				spare--
			}
			if spare > 0 && (workspaceH > 0 || spare >= 2) {
				gapFooter = true
				spare--
			}
			if spare > 0 && (todayNeeded > 0 || histRows > 0 || histTrigger) {
				gapLists = true
				spare--
			}
			if spare > 0 && todayNeeded > 0 && (histRows > 0 || histTrigger) {
				gapTodayHistory = true
				spare--
			}
			if spare > 0 {
				hintVisible = true
				spare--
			}
			if spare > 0 && hintVisible && workspaceH > 0 {
				gapFooterSplit = true
				spare--
			}
		}
	}

	if !spacious {
		// Dense layout for compact terminals or when even one-line history
		// rows plus the hint do not fit.
		hintVisible = false
		dashSpaced = false
		gapLogo, gapLists, gapTodayHistory, gapHistoryDash, gapFooter, gapFooterSplit = false, false, false, false, false, false
		fixed := logoH + controlsH + baseDashH + roomH + agentsH + agentsGapH + workspaceH + todoH
		remaining := max(0, usable-fixed)

		historyCompact := false
		histNeeded := 0
		if histTrigger {
			histNeeded = 1
		}
		if histRows > 0 {
			twoLine := 1 + min(histRows, 5)*2
			oneLine := 1 + min(histRows, 5)
			if twoLine+min(todayNeeded, 3) <= remaining {
				histNeeded = twoLine
			} else {
				historyCompact = true
				histNeeded = oneLine
			}
		}
		histCompact = historyCompact
		histH = histNeeded
		todayH = todayNeeded
		if histH+todayH > remaining {
			if histH > remaining {
				histH = remaining
			}
			todayH = min(todayNeeded, max(0, remaining-histH))
			// Keep at least one Today row visible when possible by shaving the
			// history viewport, preserving its header.
			wantToday := min(todayNeeded, 3)
			if todayH < wantToday && histH > 2 && todayNeeded > 0 {
				deficit := wantToday - todayH
				shave := min(deficit, histH-2)
				histH -= shave
				todayH = min(todayNeeded, max(0, remaining-histH))
			}
		}
		if histTrigger {
			// The trigger is the one History row that survives tight heights, but
			// never at the cost of every Today row.
			histH = min(histNeeded, max(0, remaining-todayH))
		} else if histRows == 0 {
			histH = 0
		}
		if histH > histNeeded {
			histH = histNeeded
		}
		if todayH > todayNeeded {
			todayH = todayNeeded
		}
		hintVisible = !compact && usable-(fixed+histH+todayH) >= 1
	}

	if histCompact != s.sidebarHistoryCompact {
		s.sidebarHistoryCompact = histCompact
		if s.sidebarList != nil {
			s.sidebarList.Reload(len(s.sidebarHistoryRows))
		}
	}

	s.sidebarDashSpaced = dashSpaced
	dashH := baseDashH
	if dashSpaced {
		dashH++
	}
	if s.sidebarDash != nil {
		s.sidebarDash.Style.Height = core.Px(dashH)
		s.sidebarDash.MarkDirty()
	}

	setGap := func(node *core.Node, on bool) {
		if node == nil {
			return
		}
		node.Visible = on
		if on {
			node.Style.Height = core.Px(1)
		} else {
			node.Style.Height = core.Px(0)
		}
		node.MarkDirty()
	}
	setGap(s.sidebarGapLogo, gapLogo)
	setGap(s.sidebarGapLists, gapLists && (todayNeeded > 0 || histRows > 0 || histTrigger))
	setGap(s.sidebarGapTodayHistory, gapTodayHistory && todayNeeded > 0 && (histRows > 0 || histTrigger))
	setGap(s.sidebarGapHistoryDash, gapHistoryDash)
	setGap(s.sidebarGapTodoAgents, gapTodo)
	setGap(s.sidebarGapRoomAgents, gapRoomAgents)
	setGap(s.sidebarGapAgentsDash, gapAgentsDash)
	setGap(s.sidebarGapFooter, gapFooter && (hintVisible || workspaceH > 0))
	setGap(s.sidebarGapFooterSplit, gapFooterSplit && hintVisible && workspaceH > 0)

	if s.sidebarList != nil {
		s.sidebarList.Node.Visible = histH > 0
		s.sidebarList.Node.Style.Height = core.Px(histH)
		s.sidebarList.Node.MarkDirty()
	}
	if s.sidebarTodayList != nil {
		s.sidebarTodayList.Node.Visible = todayH > 0
		s.sidebarTodayList.Node.Style.Height = core.Px(todayH)
		s.sidebarTodayList.Node.MarkDirty()
	}
	if s.sidebarTodo != nil {
		// Only touch the node when its budget changed: applySidebarHeights
		// runs on every status/dashboard refresh, and a needless dirty mark
		// here would relayout the sidebar each time.
		if visible := todoH > 0; s.sidebarTodo.Visible != visible || s.sidebarTodo.Style.Height != core.Px(todoH) {
			s.sidebarTodo.Visible = visible
			s.sidebarTodo.Style.Height = core.Px(todoH)
			s.sidebarTodo.MarkDirty()
		}
	}
	if s.sidebarHint != nil {
		s.sidebarHint.Node.Visible = hintVisible
		if hintVisible {
			s.sidebarHint.Node.MarkDirty()
		}
	}
	if s.sidebarRoom != nil {
		s.sidebarRoom.applyHeight(roomH)
	}
	if s.agentSidebar != nil {
		s.agentSidebar.applyHeight(agentsH)
	}
	s.sidebarWrap.MarkDirty()
}

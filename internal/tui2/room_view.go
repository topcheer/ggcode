package tui2

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Room screen: the fleet's shared discussion (internal/peers Room) as a
// full-screen frame. The frame is ONE unparented root node the host shows via
// Screens next to one Shell per agent. The host feeds Update a RoomSnapshot
// whenever the Room or the fleet changes and calls Focus when it shows the
// frame, so typing lands in the composer.
//
// Layout at 120x30:
//
//	Room · 3 agents · ◆ 1 working · ① 2 unread · ⚠ 1 approvals   enter 打开面板 · …
//	│ stream, newest last                        ││ AGENTS
//	│ human  @alpha please check the build       ││ ▌● working 0:12  alpha    ① 2
//	│ alpha_dev  on it, running go test now      ││ ▌go test ./...
//	│                                            ││ ▌/ws/alpha · glm-5.3
//	│                                            ││ ○ idle  room · host        ⚠ 1
//	❯ 发到 Room（@agent 点名，不 @ 交给 room 主持人）…
//	guard ▮▮▮▮▯▯ 4/6                                      Alt+R 切换 · Alt+B board
//
// Keyboard: the composer holds the focus by default, so keys typed anywhere in
// the view go to it; Tab toggles the focus to the AGENTS list, whose KeyFunc
// handles ▲/▼, j/k, enter, x and c only while it has focus.

const (
	// roomSidebarWidth is the fixed width (cells) of the AGENTS column.
	roomSidebarWidth = 40
	// roomAgentBlockH is the height of one agent block: status, tool, workspace.
	roomAgentBlockH = 3
	// roomNameMaxWidth caps a stream row's speaker label so a long name still
	// leaves room for the message.
	roomNameMaxWidth = 20
	// roomMaxGuardBlocks caps the guard bar so a large limit stays on one line
	// (the filled share is scaled to the shown blocks).
	roomMaxGuardBlocks = 20

	roomComposerPlaceholder = "发到 Room（@agent 点名，不 @ 交给 room 主持人）…"
	roomHeaderHint          = "enter 打开面板 · x 关闭 · c 补进度 · Alt+B board"
	roomStatusHint          = "Alt+R 切换 · Alt+B board"
	roomGuardTrippedText    = "guard: 需要人类输入 — /continue"
	roomHostLabel           = "room · host"
	roomLastTaskPlaceholder = "last task"
)

// RoomViewOptions configures the Room screen and its callbacks to the host.
type RoomViewOptions struct {
	App *opentui.App
	// Theme overrides DefaultTheme (nil = default dark palette).
	Theme *Theme
	// OnSay receives the composer's submitted text.
	OnSay func(text string)
	// OnOpenAgent asks the host to show the agent's panel (enter / click).
	OnOpenAgent func(name string)
	// OnCloseAgent asks the host to close the selected agent (x).
	OnCloseAgent func(name string)
	// OnCatchUp asks the host for a catch-up digest (c).
	OnCatchUp func()
	// OnToggle asks the host to show the last agent panel (Alt+R / Alt+B).
	OnToggle func()
	// OnBoard asks the host to show the Board (Alt+B when the host maps it so).
	OnBoard func()
}

// RoomRow is one line of the Room stream.
type RoomRow struct {
	From string
	Text string
	At   time.Time
	Kind peers.MessageKind
	// Mentioned is true when the message @mentions the human ("human" or "you").
	Mentioned bool
}

// AgentRow is one block of the AGENTS sidebar.
type AgentRow struct {
	Name      string
	Role      string
	Status    string
	Tool      string
	Model     string
	Workspace string
	// Elapsed is the running clock; "" when idle.
	Elapsed   string
	Unread    int
	Approvals int
	IsRoom    bool
}

// RoomSnapshot is everything the Room screen shows at one moment.
type RoomSnapshot struct {
	Messages []RoomRow
	Agents   []AgentRow
	// GuardStreak / GuardLimit draw the guard bar; GuardTripped replaces it
	// with the human-input-needed notice.
	GuardStreak  int
	GuardLimit   int
	GuardTripped bool
	Working      int
	Unread       int
	Approvals    int
}

// RoomView is the Room screen: header, stream, AGENTS sidebar, composer and
// status bar under one root node (Frame).
type RoomView struct {
	opts     RoomViewOptions
	app      *opentui.App
	theme    Theme
	root     *core.Node
	header   *core.Node
	stream   *widgets.VirtualList
	agents   *core.Node
	composer *widgets.Textarea
	status   *core.Node

	snap       RoomSnapshot
	agentsRows []AgentRow // Room host first, then the snapshot order
	sel        int        // selected block index into agentsRows; -1 when none
	hover      int        // hovered block index; -1 when none
	top        int        // first block drawn (keeps the selection in view)

	// Tab cycles the @mention being typed: the text up to the "@", the prefix
	// the human typed, the matches and where the cycle is. The state lets a
	// second Tab continue the cycle from the typed prefix although the
	// composer now holds a completed name.
	mentionBase    string
	mentionPrefix  string
	mentionMatches []string
	mentionIdx     int
}

// NewRoomView builds the Room screen and focuses its composer. The host shows
// the frame with Screens (see Frame) and pushes state with Update.
func NewRoomView(opts RoomViewOptions) *RoomView {
	th := DefaultTheme()
	if opts.Theme != nil {
		th = *opts.Theme
	}
	v := &RoomView{
		opts:  opts,
		app:   opts.App,
		theme: th,
		sel:   -1,
		hover: -1,
	}

	root := core.NewNode("tui2.room")
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Height = core.Percent(100)
	root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	root.KeyFunc = func(_ *core.Node, ev *core.KeyEvent) bool { return v.key(ev) }
	v.root = root

	v.buildHeader(root)
	v.buildMain(root)
	v.buildComposer(root)
	v.buildStatus(root)
	v.Focus()
	return v
}

// Frame returns the whole screen as one unparented root node for
// Screens.Show. The host must not reparent its children.
func (v *RoomView) Frame() *core.Node { return v.root }

// Focus moves the keyboard focus to the composer.
func (v *RoomView) Focus() {
	if v.app != nil && v.composer != nil {
		v.app.Focus(v.composer.Node)
	}
}

// SelectedAgent returns the name of the selected AGENTS block ("" when none).
func (v *RoomView) SelectedAgent() string {
	if v.sel < 0 || v.sel >= len(v.agentsRows) {
		return ""
	}
	return v.agentsRows[v.sel].Name
}

// Update applies a new snapshot: the stream re-renders (following its newest
// message unless the reader scrolled up) and the AGENTS selection stays on the
// same agent name, falling back to the first block (the Room host) when that
// agent is gone.
func (v *RoomView) Update(snap RoomSnapshot) {
	prev := v.SelectedAgent()
	v.snap = snap
	v.snap.Messages = append([]RoomRow(nil), snap.Messages...)
	v.snap.Agents = append([]AgentRow(nil), snap.Agents...)
	v.agentsRows = roomAgentsInOrder(snap.Agents)
	v.sel = -1
	if prev != "" {
		for i := range v.agentsRows {
			if v.agentsRows[i].Name == prev {
				v.sel = i
				break
			}
		}
	}
	if v.sel < 0 && len(v.agentsRows) > 0 {
		v.sel = 0
	}
	if v.hover >= len(v.agentsRows) {
		v.hover = -1
	}
	v.top = 0
	v.reloadStream()
	// The custom-drawn rows read the snapshot live; the dirty marks request the
	// frame that repaints them all.
	v.root.MarkDirty()
	v.header.MarkDirty()
	v.status.MarkDirty()
	v.agents.MarkDirty()
}

// reloadStream swaps the stream rows like the agent view does: a viewport at
// the bottom keeps following the newest message, any other offset stays on its
// first visible row.
func (v *RoomView) reloadStream() {
	first := 0
	if idxs := v.stream.VisibleIndices(); len(idxs) > 0 {
		first = idxs[0]
	}
	atBottom := v.stream.MaxOffset() == 0 || v.stream.Offset() >= v.stream.MaxOffset()
	v.stream.Reload(len(v.snap.Messages))
	if atBottom {
		v.stream.ScrollToBottom()
		return
	}
	v.stream.ScrollToTop()
	if first > 0 {
		v.stream.ScrollToIndex(first)
	}
}

// --- Header ---------------------------------------------------------------------

func (v *RoomView) buildHeader(root *core.Node) {
	th := v.theme
	h := core.NewNode("tui2.room.header")
	h.Style.Height = core.Px(1)
	h.Style.FlexShrink = 0
	h.Style.Padding = core.Insets{Left: 1, Right: 1}
	h.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
		x, right := n.Bounds.X+1, n.Bounds.Right()-1
		w := right - x
		if w <= 0 {
			return
		}
		y := n.Bounds.Y
		const title = "Room"
		titleW := textutil.Width(title)
		ctx.Text(x, y, title, core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}, "")
		hint := roomHeaderHint
		hintW := textutil.Width(hint)
		// The summary yields first; the hint only truncates on a very narrow
		// terminal where the title alone leaves no room for it.
		summaryW := w - titleW - hintW - 2
		if summaryW < 0 {
			hint = textutil.Truncate(hint, max(0, w-titleW-1), "…")
			hintW = textutil.Width(hint)
			summaryW = 0
		}
		if summaryW > 0 {
			ctx.Text(x+titleW, y, textutil.Truncate(v.headerSummary(), summaryW, "…"),
				core.Style{Fg: th.Muted, Bg: th.Panel}, "")
		}
		if hintW > 0 {
			ctx.Text(right-hintW, y, hint, core.Style{Fg: th.Muted, Dim: true, Bg: th.Panel}, "")
		}
	}
	root.AddChild(h)
	v.header = h
}

// headerSummary is the counts after the title: " · N agents · ◆ working ·
// ① unread · ⚠ approvals".
func (v *RoomView) headerSummary() string {
	s := v.snap
	return fmt.Sprintf(" · %d agents · ◆ %d working · ① %d unread · ⚠ %d approvals",
		len(s.Agents), s.Working, s.Unread, s.Approvals)
}

// --- Main row: stream + AGENTS sidebar -----------------------------------------

func (v *RoomView) buildMain(root *core.Node) {
	th := v.theme
	row := core.NewNode("tui2.room.main")
	row.Style.Direction = core.Row
	row.Style.FlexGrow = 1
	row.Style.FlexShrink = 1
	row.Style.MinHeight = core.Px(0)
	root.AddChild(row)

	v.stream = widgets.NewVirtualList("tui2.room.stream", widgets.VirtualListOptions{
		StickyBottom:  true,
		ShowScrollbar: true,
		Scrollbar:     core.Style{Fg: th.Border, Dim: true},
		HeightFor:     func(index, width int) int { return 1 },
		Build:         v.buildMessageRow,
	})
	v.stream.Node.Style.FlexGrow = 1
	v.stream.Node.Style.FlexShrink = 1
	v.stream.Node.Style.MinWidth = core.Px(0)
	v.stream.Node.Style.Padding = core.Insets{Left: 1, Right: 1}
	row.AddChild(v.stream.Node)

	v.agents = core.NewNode("tui2.room.agents")
	v.agents.Style.Width = core.Px(roomSidebarWidth)
	v.agents.Style.FlexShrink = 0
	v.agents.Style.Padding = core.Insets{Left: 1, Right: 1}
	v.agents.Focusable = true
	v.agents.DrawFunc = v.drawAgents
	v.agents.EventFunc = v.agentsEvent
	v.agents.KeyFunc = v.agentsKey
	row.AddChild(v.agents)
}

// buildMessageRow returns the node of one stream line; the text is drawn
// live from the snapshot so Update never has to touch cached rows.
func (v *RoomView) buildMessageRow(index int) *core.Node {
	row := core.NewNode(fmt.Sprintf("tui2.room.msg.%d", index))
	row.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { v.drawMessage(n, ctx, index) }
	return row
}

// drawMessage paints one message as "name_role  text": the speaker in its
// palette colour, system rows dim, @mentioned text in the warning colour.
func (v *RoomView) drawMessage(n *core.Node, ctx *core.DrawContext, index int) {
	th := v.theme
	ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	if index < 0 || index >= len(v.snap.Messages) || n.Bounds.W <= 0 || n.Bounds.H <= 0 {
		return
	}
	m := v.snap.Messages[index]
	x, y, w := n.Bounds.X, n.Bounds.Y, n.Bounds.W
	system := m.From == "system" || m.Kind == peers.KindJoin || m.Kind == peers.KindLeave || m.Kind == peers.KindNotice
	name := m.From
	if role := v.roleOf(m.From); role != "" {
		name += "_" + role
	}
	name = textutil.Truncate(name, min(roomNameMaxWidth, w), "…")
	nameStyle := core.Style{Fg: v.speakerColor(m.From), Bold: true, Bg: th.Bg}
	textStyle := core.Style{Fg: th.Text, Bg: th.Bg}
	if system {
		nameStyle = core.Style{Fg: th.Muted, Dim: true, Bg: th.Bg}
		textStyle = nameStyle
	}
	if m.Mentioned {
		textStyle = core.Style{Fg: th.Warning, Bg: th.Bg}
	}
	x = ctx.Text(x, y, name, nameStyle, "")
	if rest := n.Bounds.X + w - x; rest > 2 {
		// One line per message: a newline inside the text reads as a space.
		ctx.Text(x, y, textutil.Truncate("  "+strings.ReplaceAll(m.Text, "\n", " "), rest, "…"), textStyle, "")
	}
}

// roleOf is the Room role of a speaker looked up in the AGENTS snapshot; the
// Room host reads "host" instead of its fleet role "room".
func (v *RoomView) roleOf(name string) string {
	for i := range v.agentsRows {
		if v.agentsRows[i].Name == name {
			if v.agentsRows[i].IsRoom {
				return "host"
			}
			return v.agentsRows[i].Role
		}
	}
	return ""
}

// speakerColor hashes a speaker name into a small theme palette so every Room
// member keeps a stable colour in the stream.
func (v *RoomView) speakerColor(name string) core.Color {
	palette := [...]core.Color{v.theme.Accent, v.theme.Success, v.theme.Warning, v.theme.Cyan, v.theme.Thinking}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return palette[h.Sum32()%uint32(len(palette))]
}

// roomAgentsInOrder puts the Room host first and keeps the snapshot order for
// the rest.
func roomAgentsInOrder(rows []AgentRow) []AgentRow {
	out := make([]AgentRow, 0, len(rows))
	for _, a := range rows {
		if a.IsRoom {
			out = append(out, a)
		}
	}
	for _, a := range rows {
		if !a.IsRoom {
			out = append(out, a)
		}
	}
	return out
}

// drawAgents paints the sidebar: a left rule, the AGENTS title (accent while
// the list holds the focus) and as many agent blocks as fit, scrolled so the
// selected block stays in view.
func (v *RoomView) drawAgents(n *core.Node, ctx *core.DrawContext) {
	th := v.theme
	if n.Bounds.W <= 0 || n.Bounds.H <= 0 {
		return
	}
	ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	for y := n.Bounds.Y; y < n.Bounds.Bottom(); y++ {
		ctx.Text(n.Bounds.X, y, "│", core.Style{Fg: th.Border, Bg: th.Panel}, "")
	}
	inner := n.Bounds.Inset(n.Style.Padding)
	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	titleStyle := core.Style{Fg: th.Muted, Bold: true, Dim: true, Bg: th.Panel}
	if n.Focused {
		titleStyle = core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}
	}
	ctx.Text(inner.X, inner.Y, "AGENTS", titleStyle, "")
	if len(v.agentsRows) == 0 {
		return
	}
	first, visible := v.agentWindow(n)
	for i := 0; i < visible && first+i < len(v.agentsRows); i++ {
		v.drawAgentBlock(ctx, core.Rect{X: inner.X, Y: inner.Y + 1 + i*roomAgentBlockH, W: inner.W, H: roomAgentBlockH}, first+i)
	}
}

// agentWindow returns the first drawn block and how many blocks fit under the
// title, adjusting the scroll so the selected block is in view.
func (v *RoomView) agentWindow(n *core.Node) (first, visible int) {
	inner := n.Bounds.Inset(n.Style.Padding)
	visible = max(0, (inner.Bottom()-(inner.Y+1))/roomAgentBlockH)
	if visible <= 0 {
		return 0, 0
	}
	if v.sel >= 0 {
		if v.sel < v.top {
			v.top = v.sel
		}
		if v.sel >= v.top+visible {
			v.top = v.sel - visible + 1
		}
	}
	v.top = min(max(v.top, 0), max(0, len(v.agentsRows)-visible))
	return v.top, visible
}

// drawAgentBlock paints one three-line block at (x, y): the status line with
// right-aligned badges, the current tool, and the workspace with the model.
// The selected block gets the accent left border and a highlighted background.
func (v *RoomView) drawAgentBlock(ctx *core.DrawContext, r core.Rect, idx int) {
	th := v.theme
	a := v.agentsRows[idx]
	selected := idx == v.sel
	bg := th.Panel
	if selected || idx == v.hover {
		bg = th.Hover
	}
	for i := 0; i < roomAgentBlockH && i < r.H; i++ {
		ctx.Fill(core.Rect{X: r.X, Y: r.Y + i, W: r.W, H: 1}, core.Style{Bg: bg})
	}
	border := core.Style{Fg: th.Border, Bg: bg}
	if selected {
		border.Fg = th.Accent
	}
	for i := 0; i < roomAgentBlockH && i < r.H; i++ {
		ctx.Text(r.X, r.Y+i, "▌", border, "")
	}
	tx, tw := r.X+1, r.W-1
	if tw <= 0 {
		return
	}

	// Line 1: "● working 0:12  name" or "○ idle  name"; the Room host is
	// labelled "room · host". Badges sit right-aligned.
	icon, status, iconColor := v.agentStatus(a)
	x0 := ctx.Text(tx, r.Y, icon, core.Style{Fg: iconColor, Bg: bg, Bold: true}, "")
	lead := " " + status
	if a.Elapsed != "" {
		lead += " " + a.Elapsed
	}
	x0 = ctx.Text(x0, r.Y, lead+"  ", core.Style{Fg: th.Muted, Bg: bg}, "")
	name := a.Name
	if a.IsRoom {
		name = roomHostLabel
	}
	badges := ""
	if a.Unread > 0 {
		badges += fmt.Sprintf("①%d", a.Unread)
	}
	if a.Approvals > 0 {
		if badges != "" {
			badges += " "
		}
		badges += fmt.Sprintf("⚠%d", a.Approvals)
	}
	nameW := tx + tw - x0
	if badgeW := textutil.Width(badges); badgeW > 0 {
		// The name yields first; the badges go only when no name fits at all.
		if nameW-badgeW-1 < 4 {
			badges = ""
		} else {
			nameW -= badgeW + 1
		}
	}
	if nameW > 0 {
		ctx.Text(x0, r.Y, textutil.Truncate(name, nameW, "…"), core.Style{Fg: th.Text, Bg: bg, Bold: selected}, "")
	}
	if badges != "" {
		ctx.Text(tx+tw-textutil.Width(badges), r.Y, badges, core.Style{Fg: th.Warning, Bg: bg, Bold: true}, "")
	}

	// Line 2: the current tool, or the last-task placeholder while idle.
	tool := a.Tool
	if tool == "" {
		tool = roomLastTaskPlaceholder
	}
	ctx.Text(tx, r.Y+1, textutil.Truncate(tool, tw, "…"), core.Style{Fg: th.Muted, Bg: bg, Dim: true}, "")

	// Line 3: the workspace path with the model.
	detail := a.Workspace
	if a.Model != "" {
		if detail != "" {
			detail += " · "
		}
		detail += a.Model
	}
	if detail != "" {
		ctx.Text(tx, r.Y+2, textutil.Truncate(detail, tw, "…"), core.Style{Fg: th.Muted, Bg: bg, Dim: true}, "")
	}
}

// agentStatus is the block's glyph, status word and glyph colour.
func (v *RoomView) agentStatus(a AgentRow) (icon, status string, color core.Color) {
	switch a.Status {
	case peers.StatusWorking:
		return "●", a.Status, v.theme.Accent
	case peers.StatusFailed:
		return "●", a.Status, v.theme.Danger
	case peers.StatusUnavailable:
		return "○", a.Status, v.theme.Danger
	}
	if a.Status == "" {
		return "○", peers.StatusIdle, v.theme.Muted
	}
	return "○", a.Status, v.theme.Muted
}

// agentsEvent tracks the hovered block; a click selects the block and opens it.
func (v *RoomView) agentsEvent(n *core.Node, ev *core.Event) bool {
	if ev.Type != core.EventMouse {
		return false
	}
	switch ev.Mouse.Action {
	case core.MouseMove, core.MouseEnter:
		if idx := v.agentAt(n, ev.Mouse.X, ev.Mouse.Y); idx != v.hover {
			v.hover = idx
			n.MarkDirty()
		}
		return true
	case core.MouseLeave:
		if v.hover != -1 {
			v.hover = -1
			n.MarkDirty()
		}
		return true
	case core.MouseClick:
		if idx := v.agentAt(n, ev.Mouse.X, ev.Mouse.Y); idx >= 0 {
			v.selectAgent(idx)
			v.openSelected()
			return true
		}
	}
	return false
}

// agentAt maps a screen position to the agent block under it (-1 outside).
func (v *RoomView) agentAt(n *core.Node, x, y int) int {
	inner := n.Bounds.Inset(n.Style.Padding)
	if x < inner.X || x >= inner.Right() || y < inner.Y+1 {
		return -1
	}
	first, visible := v.agentWindow(n)
	if visible <= 0 {
		return -1
	}
	idx := first + (y-(inner.Y+1))/roomAgentBlockH
	if idx < first || idx >= first+visible || idx >= len(v.agentsRows) {
		return -1
	}
	return idx
}

// agentsKey handles the list's keys only while it holds the focus: ▲/▼ and j/k
// move the selection, Enter opens, x closes, c catches up. Any other typed
// character goes to the composer and moves the focus there, so typing anywhere
// in the view always lands in the composer.
func (v *RoomView) agentsKey(n *core.Node, ev *core.KeyEvent) bool {
	if !n.Focused {
		return false
	}
	switch ev.Key {
	case core.KeyUp:
		v.moveSelection(-1)
		return true
	case core.KeyDown:
		v.moveSelection(1)
		return true
	case core.KeyEnter:
		v.openSelected()
		return true
	case core.KeyRune:
		if ev.Mods&(core.ModCtrl|core.ModAlt) != 0 {
			return false
		}
		switch strings.ToLower(string(ev.Rune)) {
		case "j":
			v.moveSelection(1)
			return true
		case "k":
			v.moveSelection(-1)
			return true
		case "x":
			v.closeSelected()
			return true
		case "c":
			if fn := v.opts.OnCatchUp; fn != nil {
				fn()
			}
			return true
		}
		if ev.IsText() {
			v.Focus()
			return v.composer.Node.HandleKey(ev)
		}
	}
	return false
}

func (v *RoomView) selectAgent(idx int) {
	if idx < 0 || idx >= len(v.agentsRows) || v.sel == idx {
		return
	}
	v.sel = idx
	v.agents.MarkDirty()
}

func (v *RoomView) moveSelection(delta int) {
	if len(v.agentsRows) == 0 {
		return
	}
	next := v.sel
	if next < 0 {
		next = 0
	} else {
		next = min(max(next+delta, 0), len(v.agentsRows)-1)
	}
	v.selectAgent(next)
}

func (v *RoomView) openSelected() {
	if fn := v.opts.OnOpenAgent; fn != nil {
		if name := v.SelectedAgent(); name != "" {
			fn(name)
		}
	}
}

func (v *RoomView) closeSelected() {
	if fn := v.opts.OnCloseAgent; fn != nil {
		if name := v.SelectedAgent(); name != "" {
			fn(name)
		}
	}
}

// key is the frame's own handler: Tab (and Shift+Tab) toggle the focus between
// the composer and the AGENTS list. Nothing else is claimed here, so keys
// bubble from the focused widget (the composer consumes text itself).
func (v *RoomView) key(ev *core.KeyEvent) bool {
	// Alt+R toggles Room / last panel; Alt+B opens the Board.
	if ev.Key == core.KeyRune && ev.Mods == core.ModAlt && (ev.Rune == 'r' || ev.Rune == 'b') {
		if ev.Rune == 'b' {
			if fn := v.opts.OnBoard; fn != nil {
				fn()
				return true
			}
		}
		if fn := v.opts.OnToggle; fn != nil {
			fn()
		}
		return true
	}
	switch ev.Key {
	case core.KeyTab, core.KeyBacktab:
		if v.app == nil {
			return false
		}
		if v.app.Focused() == v.composer.Node && v.completeMention(ev.Key == core.KeyBacktab) {
			return true
		}
		if v.app.Focused() == v.agents {
			v.Focus()
		} else {
			v.app.Focus(v.agents)
		}
		return true
	}
	return false
}

// completeMention finishes the @mention at the end of the composer text with
// the next matching agent name ("human" and "all" included); Tab cycles
// forward, Shift+Tab backward. It reports whether a mention was completed.
func (v *RoomView) completeMention(backward bool) bool {
	text := v.composer.Value()
	at := strings.LastIndex(text, "@")
	if at < 0 || (at > 0 && !isRoomSpace(rune(text[at-1]))) {
		return false
	}
	for _, r := range text[at+1:] {
		if isRoomSpace(r) {
			return false
		}
	}
	base, prefix := text[:at+1], strings.ToLower(text[at+1:])
	// Continuing a cycle: the composer holds exactly the completion we made.
	cycling := v.mentionPrefix != "" && base == v.mentionBase && len(v.mentionMatches) > 0 &&
		strings.TrimPrefix(text, base) == v.mentionMatches[v.mentionIdx]
	if !cycling {
		candidates := make([]string, 0, len(v.agentsRows)+2)
		for _, a := range v.agentsRows {
			candidates = append(candidates, a.Name)
		}
		candidates = append(candidates, "human", "all")
		matches := make([]string, 0, len(candidates))
		for _, c := range candidates {
			if strings.HasPrefix(strings.ToLower(c), prefix) {
				matches = append(matches, c)
			}
		}
		if len(matches) == 0 {
			return false
		}
		v.mentionBase, v.mentionPrefix, v.mentionMatches, v.mentionIdx = base, prefix, matches, 0
		v.composer.SetValue(base + matches[0])
		return true
	}
	if backward {
		v.mentionIdx--
	} else {
		v.mentionIdx++
	}
	n := len(v.mentionMatches)
	v.mentionIdx = ((v.mentionIdx % n) + n) % n
	v.composer.SetValue(v.mentionBase + v.mentionMatches[v.mentionIdx])
	return true
}

func isRoomSpace(r rune) bool { return r == ' ' || r == '\n' || r == '\t' }

// --- Composer -------------------------------------------------------------------

func (v *RoomView) buildComposer(root *core.Node) {
	th := v.theme
	wrap := core.NewNode("tui2.room.composer.wrap")
	wrap.Style.Direction = core.Row
	wrap.Style.FlexShrink = 0
	wrap.Style.Padding = core.Insets{Top: 1, Left: 1, Right: 1}
	wrap.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
		ctx.Text(n.Bounds.X, n.Bounds.Y, strings.Repeat("─", max(0, n.Bounds.W)),
			core.Style{Fg: th.Border, Bg: th.Panel}, "")
	}
	root.AddChild(wrap)

	prompt := widgets.NewText("tui2.room.composer.prompt", widgets.TextOptions{
		Text:  "❯",
		Style: core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	prompt.Node.Style.Height = core.Px(1)
	prompt.Node.Style.FlexShrink = 0
	prompt.Node.Style.Margin = core.Insets{Right: 1}
	wrap.AddChild(prompt.Node)

	v.composer = widgets.NewTextarea("tui2.room.composer", widgets.TextareaOptions{
		Style:        core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:   core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle:  core.Style{Bg: th.AccentSoft, Fg: th.Text},
		Placeholder:  roomComposerPlaceholder,
		MinLines:     1,
		MaxLines:     4,
		EnterSubmits: true,
		OnSubmit:     v.submit,
	})
	v.composer.Node.Style.FlexGrow = 1
	v.composer.Node.Style.FlexShrink = 1
	wrap.AddChild(v.composer.Node)
}

// submit clears the composer and hands the text to OnSay (blank input is
// dropped, matching the Shell's Submit).
func (v *RoomView) submit(text string) {
	v.composer.Clear()
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if fn := v.opts.OnSay; fn != nil {
		fn(text)
	}
}

// --- Status bar -----------------------------------------------------------------

func (v *RoomView) buildStatus(root *core.Node) {
	th := v.theme
	bar := core.NewNode("tui2.room.status")
	bar.Style.Height = core.Px(1)
	bar.Style.FlexShrink = 0
	bar.Style.Padding = core.Insets{Left: 1, Right: 1}
	bar.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
		x, right := n.Bounds.X+1, n.Bounds.Right()-1
		w := right - x
		if w <= 0 {
			return
		}
		y := n.Bounds.Y
		hint := roomStatusHint
		hintW := textutil.Width(hint)
		leftW := w - hintW - 2
		if leftW < 0 {
			hint = textutil.Truncate(hint, w, "…")
			hintW = textutil.Width(hint)
			leftW = 0
		}
		style := core.Style{Fg: th.Text, Bg: th.Panel}
		if v.snap.GuardTripped {
			style = core.Style{Fg: th.Warning, Bold: true, Bg: th.Panel}
		}
		if leftW > 0 {
			ctx.Text(x, y, textutil.Truncate(v.guardText(), leftW, "…"), style, "")
		}
		if hintW > 0 {
			ctx.Text(right-hintW, y, hint, core.Style{Fg: th.Muted, Dim: true, Bg: th.Panel}, "")
		}
	}
	root.AddChild(bar)
	v.status = bar
}

// guardText is the guard meter: "guard ▮▮▮▮▯▯ 4/6" (filled = streak, total =
// limit), or the human-input-needed notice once the guard tripped.
func (v *RoomView) guardText() string {
	s := v.snap
	if s.GuardTripped {
		return roomGuardTrippedText
	}
	limit := max(0, s.GuardLimit)
	filled := min(max(0, s.GuardStreak), limit)
	// Scale a very large limit onto the shown blocks so the bar stays one line.
	shown := limit
	if shown > roomMaxGuardBlocks {
		shown = roomMaxGuardBlocks
		filled = filled * shown / limit
	}
	return "guard " + strings.Repeat("▮", filled) + strings.Repeat("▯", shown-filled) +
		fmt.Sprintf(" %d/%d", s.GuardStreak, s.GuardLimit)
}

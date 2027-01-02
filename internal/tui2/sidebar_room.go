package tui2

import (
	"strconv"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
)

// Sidebar Room block (owner report 2027-01-02): the fleet summary that used to
// crowd every seat's status bar - "◆ 5 working · ① 129 unread · Alt+R Room"
// beside the inbox badge and the "N agents" strip, squeezing out the context
// meter - lives in the right sidebar instead, where it has room to be useful:
// every WORKING seat is a row that opens that seat's panel, the unread count
// opens the Room at its first unread seat, the approvals count opens the seat
// that waits, and this seat's own subagent / cron notices sit below them. The
// host (cmd/ggcode/fleet_ui.go) pushes the fleet through SetFleetRoom.

// FleetSeat is one working seat of the Room block.
type FleetSeat struct {
	// Name is the seat's id as the Room lists it (the host's OnShowAgent takes
	// the same string).
	Name string
	// Tool is the tool the seat runs now ("" while it thinks).
	Tool string
}

// FleetRoom is the fleet summary the host pushes to every panel's sidebar.
type FleetRoom struct {
	// Agents is the number of seats in the fleet (the Room host included).
	Agents int
	// Working lists the working seats, the Room host first.
	Working []FleetSeat
	// Unread is the fleet's unread output count; Approvals its open approvals.
	Unread    int
	Approvals int
}

// fleetRoomMaxRows caps the working rows listed inline; the rest fold into a
// "+N more working" row that expands the list (remembered on the Shell for
// the session).
const fleetRoomMaxRows = 5

// sidebarRoomRow is one line of the Room block. Action != nil makes the row a
// click / Enter target; more > 0 is the "+N more working" row and fewer the
// "− fewer" row (both expand / collapse the working list).
type sidebarRoomRow struct {
	segments []sidebarDashSeg
	action   func()
	more     int
	fewer    bool
}

// sidebarRoomState is the Room block: its node, the rows the last rebuild
// produced, the hovered / selected row and the row budget the height allocator
// granted.
type sidebarRoomState struct {
	node   *core.Node
	rows   []sidebarRoomRow
	hover  int
	sel    int
	budget int
}

// newSidebarRoom builds the (initially hidden) Room block.
func (s *Shell) newSidebarRoom() *sidebarRoomState {
	r := &sidebarRoomState{hover: -1, sel: -1}
	node := core.NewNode("tui2.sidebar.room")
	node.Style.Height = core.Px(0)
	node.Style.FlexShrink = 0
	node.Visible = false
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { r.draw(s, n, ctx) }
	node.EventFunc = func(n *core.Node, ev *core.Event) bool { return r.event(s, n, ev) }
	node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool { return r.key(s, n, ev) }
	r.node = node
	return r
}

// SetFleetRoom shows the fleet in the right sidebar's Room block: the working
// seats, the unread and approval counts (the former status bar badge). The
// zero value hides the block (a shell that runs alone). Must run on the UI
// thread; the host pushes it on every roster refresh.
func (s *Shell) SetFleetRoom(room FleetRoom) {
	if s == nil {
		return
	}
	room.Working = append([]FleetSeat(nil), room.Working...)
	s.fleetRoom = room
	s.refreshSidebarRoom()
}

// FleetRoom returns the fleet summary the host last pushed.
func (s *Shell) FleetRoom() FleetRoom {
	if s == nil {
		return FleetRoom{}
	}
	room := s.fleetRoom
	room.Working = append([]FleetSeat(nil), room.Working...)
	return room
}

// fleetRoomVisible reports whether the Room block has something to show: a
// fleet of two or more seats, or unread / approvals / working seats waiting.
func (s *Shell) fleetRoomVisible() bool {
	r := s.fleetRoom
	return r.Agents > 1 || r.Unread > 0 || r.Approvals > 0 || len(r.Working) > 0
}

// sidebarRoomHeight is the block's row budget; zero while hidden.
func (s *Shell) sidebarRoomHeight() int {
	if s == nil || !s.fleetRoomVisible() {
		return 0
	}
	return len(s.sidebarRoomRows())
}

// sidebarRoomRows builds the block's rows with the default working-row cap.
func (s *Shell) sidebarRoomRows() []sidebarRoomRow {
	if !s.fleetRoomVisible() {
		return nil
	}
	limit := fleetRoomMaxRows
	if s.fleetRoomExpanded {
		limit = len(s.fleetRoom.Working)
	}
	return s.sidebarRoomRowsWith(limit)
}

// sidebarRoomRowsWith builds the block's rows listing at most limit working
// seats. The header summarises the fleet ("Room · ◆ 5 working") and opens the
// Room; each working seat is a row that opens its panel; the unread row opens
// the Room at its first unread seat and the approvals row the seat that waits.
// This seat's own notices follow as one line each: the live subagents and the
// cron results waiting in the inbox - the status bar's "N agents" strip and
// inbox badge used to carry them.
func (s *Shell) sidebarRoomRowsWith(limit int) []sidebarRoomRow {
	th := s.theme
	r := s.fleetRoom
	rows := make([]sidebarRoomRow, 0, fleetRoomMaxRows+6)
	head := []sidebarDashSeg{seg(s.trUI("Room"), th.Accent, true)}
	if n := len(r.Working); n > 0 {
		head = append(head, dseg(" · "+s.trf("◆ %d working", n), th.Muted))
	}
	rows = append(rows, sidebarRoomRow{segments: head, action: s.fleetRoomOpen(false)})

	working := r.Working
	shown := min(max(limit, 0), len(working))
	for _, seat := range working[:shown] {
		segs := []sidebarDashSeg{dseg("▸ ", th.Muted), seg(seat.Name, th.Text, false)}
		if tool := strings.TrimSpace(seat.Tool); tool != "" {
			segs = append(segs, dseg(" · "+tool, th.Muted))
		}
		rows = append(rows, sidebarRoomRow{segments: segs, action: s.fleetRoomOpenSeat(seat.Name)})
	}
	switch {
	case s.fleetRoomExpanded && len(working) > fleetRoomMaxRows:
		rows = append(rows, sidebarRoomRow{segments: []sidebarDashSeg{dseg(s.trUI("− fewer"), th.Muted)}, fewer: true})
	case s.fleetRoomExpanded:
		// Everything is listed; nothing to fold.
	default:
		if rest := len(working) - shown; rest > 0 {
			rows = append(rows, sidebarRoomRow{segments: []sidebarDashSeg{dseg(s.trf("+%d more working", rest), th.Muted)}, more: rest})
		}
	}
	if r.Unread > 0 {
		rows = append(rows, roomRow(s.sidebarLinkRow(s.trUI("Unread"), strconv.Itoa(r.Unread), th, s.fleetRoomOpen(true))))
	}
	if r.Approvals > 0 {
		rows = append(rows, roomRow(s.sidebarLinkRow(s.trUI("Approvals"), strconv.Itoa(r.Approvals), th, s.fleetRoomOpenApprovals)))
	}
	if active, _ := s.agentLiveCounts(); active > 0 {
		rows = append(rows, roomRow(s.sidebarLinkRow("Subagents", s.trf("%d running", active), th, s.OpenSubagents)))
	}
	if due := s.inboxUnreadOfKind(InboxCronResult); due > 0 {
		rows = append(rows, roomRow(s.sidebarLinkRow("Cron", s.trf("%d due", due), th, s.OpenCron)))
	}
	return rows
}

// roomRow adapts a dashboard link row to the block's row shape: the label
// stays accent, the value dims like the dashboard's rows.
func roomRow(row sidebarDashRow) sidebarRoomRow {
	segs := make([]sidebarDashSeg, len(row.Segments))
	for i, sd := range row.Segments {
		segs[i] = sd
		if !sd.Style.Bold {
			segs[i].Style.Dim = true
		}
	}
	return sidebarRoomRow{segments: segs, action: row.Action}
}

// refreshSidebarRoom rebuilds the rows and re-runs the sidebar height budget
// when the row count changed.
func (s *Shell) refreshSidebarRoom() {
	r := s.sidebarRoom
	if r == nil {
		return
	}
	r.rows = s.sidebarRoomRows()
	if len(r.rows) != r.budget {
		r.budget = len(r.rows)
		s.applySidebarHeights()
	}
	r.node.MarkDirty()
}

// applyHeight is called from applySidebarHeights with the budgeted rows.
func (r *sidebarRoomState) applyHeight(h int) {
	if r == nil || r.node == nil {
		return
	}
	r.node.Visible = h > 0
	r.node.Style.Height = core.Px(max(0, h))
	if !r.node.Visible {
		r.hover = -1
	}
	r.node.MarkDirty()
}

// fleetRoomOpen returns the header / unread row's action: the host shows the
// Room (at its first unread seat when firstUnread); without a hook the row is
// inert.
func (s *Shell) fleetRoomOpen(firstUnread bool) func() {
	if s.opts.OnShowRoom == nil {
		return nil
	}
	return func() { s.opts.OnShowRoom(firstUnread) }
}

func (s *Shell) fleetRoomOpenSeat(name string) func() {
	if s.opts.OnShowAgent == nil {
		return nil
	}
	return func() { s.opts.OnShowAgent(name) }
}

// fleetRoomOpenApprovals opens the seat with pending approvals (the host's
// approval queue: a hidden panel keeps its dialogs queued until shown).
func (s *Shell) fleetRoomOpenApprovals() {
	if fn := s.opts.OnShowApprovals; fn != nil {
		fn()
	}
}

// visibleRows returns the rows drawn in a section of the given height. The
// budget never cuts a notice row: a capped block lists fewer working seats
// (the header still counts them all) and folds the rest into "+N more working".
func (r *sidebarRoomState) visibleRows(s *Shell, h int) []sidebarRoomRow {
	rows := s.sidebarRoomRows()
	if h <= 0 || len(rows) <= h {
		return rows
	}
	shown := min(len(s.fleetRoom.Working), fleetRoomMaxRows)
	if s.fleetRoomExpanded {
		shown = len(s.fleetRoom.Working)
	}
	return s.sidebarRoomRowsWith(shown - (len(rows) - h))
}

func (r *sidebarRoomState) draw(s *Shell, n *core.Node, ctx *core.DrawContext) {
	th := s.theme
	ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	width := n.Bounds.W
	if width <= 0 {
		return
	}
	for i, row := range r.visibleRows(s, n.Bounds.H) {
		y := n.Bounds.Y + i
		if y >= n.Bounds.Bottom() {
			break
		}
		bg := th.Panel
		hovered := i == r.hover && row.action != nil
		if hovered {
			bg = th.Hover
		}
		ctx.Fill(core.Rect{X: n.Bounds.X, Y: y, W: width, H: 1}, core.Style{Bg: bg})
		maxW := width
		if row.action != nil && maxW > 2 {
			maxW -= 2
		}
		x, rem := n.Bounds.X, maxW
		for _, sd := range row.segments {
			if rem <= 0 {
				break
			}
			txt := textutil.Truncate(sd.Text, rem, "…")
			if txt == "" {
				break
			}
			st := sd.Style
			st.Bg = bg
			if hovered {
				st.Bold = true
				st.Dim = false
			}
			ctx.Text(x, y, txt, st, "")
			w := textutil.Width(txt)
			x += w
			rem -= w
		}
		if row.action != nil && width >= 2 {
			arrow := core.Style{Fg: th.Muted, Bg: bg, Dim: true}
			if hovered {
				arrow = core.Style{Fg: th.Accent, Bg: bg, Bold: true}
			}
			ctx.Text(n.Bounds.X+width-1, y, "›", arrow, "")
		}
	}
}

func (r *sidebarRoomState) event(s *Shell, n *core.Node, ev *core.Event) bool {
	if ev.Type != core.EventMouse {
		return false
	}
	switch ev.Mouse.Action {
	case core.MouseMove, core.MouseEnter:
		idx := ev.Mouse.Y - n.Bounds.Y
		if idx != r.hover {
			r.hover = idx
			n.MarkDirty()
		}
		return true
	case core.MouseLeave:
		if r.hover != -1 {
			r.hover = -1
			n.MarkDirty()
		}
		return true
	case core.MouseClick:
		idx := ev.Mouse.Y - n.Bounds.Y
		if rows := r.visibleRows(s, n.Bounds.H); idx >= 0 && idx < len(rows) {
			r.openRow(s, rows[idx])
			return true
		}
	}
	return false
}

// key lets Enter (or Space) open the selected row when the block holds focus;
// Up/Down move the selection.
func (r *sidebarRoomState) key(s *Shell, n *core.Node, ev *core.KeyEvent) bool {
	switch ev.Key {
	case core.KeyUp:
		if r.sel > 0 {
			r.sel--
			n.MarkDirty()
		}
		return true
	case core.KeyDown:
		if r.sel < len(r.rows)-1 {
			r.sel++
			n.MarkDirty()
		}
		return true
	case core.KeyEnter, core.KeyRune:
		if ev.Key == core.KeyRune && ev.Rune != ' ' {
			return false
		}
		if rows := r.visibleRows(s, n.Bounds.H); r.sel >= 0 && r.sel < len(rows) {
			r.openRow(s, rows[r.sel])
		}
		return true
	}
	return false
}

// openRow runs a row: "+N more working" expands the list (the choice stays on
// the Shell for the session), "− fewer" collapses it, every other row its own
// action.
func (r *sidebarRoomState) openRow(s *Shell, row sidebarRoomRow) {
	switch {
	case row.more > 0:
		s.fleetRoomExpanded = true
		s.refreshSidebarRoom()
	case row.fewer:
		s.fleetRoomExpanded = false
		s.refreshSidebarRoom()
	default:
		if row.action != nil {
			row.action()
		}
	}
}

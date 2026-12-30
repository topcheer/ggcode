package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Board screen: the fleet's plans and tasks grouped by plan, with the human's
// acceptance actions. Like the Room it is ONE unparented root node shown via
// Screens; the host feeds Update a BoardSnapshot (fleet.Board().Plans()) and
// implements the callbacks with the Board's CAS API (current rev).
//
// Layout at 120x30:
//
//	Board · 2 plans · 5 tasks · 2 active · 1 delivered · 1 unassigned
//	plan-1  完成登录页重构 · coordinator reviewer · active · 验收 human
//	  ▸ T1  写登录表单        reviewer   active   60%  2h
//	  ▸ T2  接口联调          (unassigned)        blocked by T1
//	  ▸ T3  补测试            alpha      delivered 1d · 改了 login_test.go
//	plan-2  ...
//	↑↓ task · enter accepts a delivered task · a accept · r reopen · o reassign · p drop plan · d delegate acceptance · Alt+B back
//
// Keyboard: the root holds the focus; ↑/↓ and j/k move between task rows,
// Enter accepts a delivered task, r/o open a one-line prompt (note / owner),
// Esc leaves a prompt or the Board.
const (
	// English keys through tr (the host's catalog), like the Room view.
	boardHeaderHint   = "↑↓ task · enter accept"
	boardStatusHint   = "a accept · r reopen · o reassign · p drop plan · d delegate acceptance · Alt+B back"
	boardNotePrompt   = "Reopen reason (enter submit · esc cancel)"
	boardOwnerPrompt  = "Reassign to which agent (type a name · enter submit · esc cancel)"
	boardSubjectWidth = 48
	boardOwnerWidth   = 14
)

// BoardSnapshot is what the Board screen shows: the plans (with tasks) and
// the roster names (for reassignment validation).
type BoardSnapshot struct {
	Plans  []peers.Plan
	Agents []string
}

// BoardViewOptions configures the Board screen and the host's actions. The
// host applies them with the plan's current rev and pushes a new snapshot.
type BoardViewOptions struct {
	App   *opentui.App
	Theme *Theme
	// OnAccept accepts a delivered task (human acceptance).
	OnAccept func(planID, taskID string)
	// OnReopen reopens a task with the human's note.
	OnReopen func(planID, taskID, note string)
	// OnReassign hands a task to another agent.
	OnReassign func(planID, taskID, owner string)
	// OnDropPlan drops the whole plan.
	OnDropPlan func(planID string)
	// Tr translates the view's fixed strings (the host's catalog); nil keeps
	// the English keys.
	Tr func(string) string
	// OnDelegate hands the plan's acceptance to its coordinator.
	OnDelegate func(planID string)
	// OnBack leaves the Board (Alt+B / Esc from the list).
	OnBack func()
}

// boardRow is one rendered line: a plan header or a task.
type boardRow struct {
	plan       int // index into the snapshot
	task       int // -1 for a plan header
	taskID     string
	planID     string
	selectable bool
}

// BoardView is the Board screen.
type BoardView struct {
	opts   BoardViewOptions
	app    *opentui.App
	theme  Theme
	root   *core.Node
	header *core.Node
	body   *core.Node
	input  *widgets.Textarea
	status *core.Node

	snap BoardSnapshot
	rows []boardRow
	sel  int // index into rows (a task row), -1 when none
	top  int // first drawn row

	// mode: "" list, "note" reopen note, "owner" reassignment target.
	mode string
	// message is the last action's result shown in the status bar.
	message string
}

// NewBoardView builds the Board screen. The host shows the frame with
// Screens (see Frame) and pushes state with Update.
func NewBoardView(opts BoardViewOptions) *BoardView {
	th := DefaultTheme()
	if opts.Theme != nil {
		th = *opts.Theme
	}
	v := &BoardView{opts: opts, app: opts.App, theme: th, sel: -1}

	root := core.NewNode("tui2.board")
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Height = core.Percent(100)
	root.Focusable = true
	root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	root.KeyFunc = func(_ *core.Node, ev *core.KeyEvent) bool { return v.key(ev) }
	v.root = root

	v.buildHeader(root)
	v.buildBody(root)
	v.buildInput(root)
	v.buildStatus(root)
	return v
}

// Frame returns the whole screen as one unparented root node for
// Screens.Show.
func (v *BoardView) Frame() *core.Node { return v.root }

// Focus moves the keyboard focus to the Board (its root) or, while a prompt
// is open, to the prompt.
func (v *BoardView) Focus() {
	if v.app == nil {
		return
	}
	if v.mode != "" {
		v.app.Focus(v.input.Node)
		return
	}
	v.app.Focus(v.root)
}

// Selected returns the selected task's plan id and task id ("" when none).
func (v *BoardView) Selected() (planID, taskID string) {
	if v.sel < 0 || v.sel >= len(v.rows) {
		return "", ""
	}
	return v.rows[v.sel].planID, v.rows[v.sel].taskID
}

// Update applies a new snapshot, keeping the selection on the same task.
func (v *BoardView) Update(snap BoardSnapshot) {
	_, prevTask := v.Selected()
	v.snap = snap
	v.snap.Plans = append([]peers.Plan(nil), snap.Plans...)
	for i := range v.snap.Plans {
		// Tasks are copied too: a caller reusing its slice must not reshape
		// the Board's rows behind its back.
		v.snap.Plans[i].Tasks = append([]peers.Task(nil), snap.Plans[i].Tasks...)
	}
	v.snap.Agents = append([]string(nil), snap.Agents...)
	v.rebuildRows()
	v.sel = -1
	if prevTask != "" {
		for i, r := range v.rows {
			if r.selectable && r.taskID == prevTask {
				v.sel = i
				break
			}
		}
	}
	if v.sel < 0 {
		v.sel = v.firstTaskRow()
	}
	v.keepSelectionVisible()
	v.root.MarkDirty()
	v.header.MarkDirty()
	v.body.MarkDirty()
	v.status.MarkDirty()
}

// rebuildRows lays the plans out as header rows followed by their task rows.
func (v *BoardView) rebuildRows() {
	v.rows = v.rows[:0]
	for pi := range v.snap.Plans {
		p := &v.snap.Plans[pi]
		v.rows = append(v.rows, boardRow{plan: pi, task: -1, planID: p.ID})
		for ti := range p.Tasks {
			v.rows = append(v.rows, boardRow{plan: pi, task: ti, taskID: p.Tasks[ti].ID, planID: p.ID, selectable: true})
		}
	}
	if v.sel >= len(v.rows) {
		v.sel = -1
	}
}

func (v *BoardView) firstTaskRow() int {
	for i, r := range v.rows {
		if r.selectable {
			return i
		}
	}
	return -1
}

// keepSelectionVisible scrolls just enough to show the selected row.
func (v *BoardView) keepSelectionVisible() {
	h := v.body.Bounds.H
	if h <= 0 || v.sel < 0 {
		v.top = 0
		return
	}
	if v.sel < v.top {
		v.top = v.sel
	}
	if v.sel >= v.top+h {
		v.top = v.sel - h + 1
	}
}

// --- Header ---------------------------------------------------------------------

func (v *BoardView) buildHeader(root *core.Node) {
	th := v.theme
	h := core.NewNode("tui2.board.header")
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
		const title = "Board"
		titleW := textutil.Width(title)
		ctx.Text(x, y, title, core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}, "")
		hint := v.tr(boardHeaderHint)
		hintW := textutil.Width(hint)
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

// headerSummary counts plans and tasks by state.
func (v *BoardView) headerSummary() string {
	counts := map[string]int{}
	tasks := 0
	for _, p := range v.snap.Plans {
		for _, t := range p.Tasks {
			counts[t.State]++
			tasks++
		}
	}
	parts := make([]string, 0, 4)
	for _, s := range []string{"active", "delivered", "unassigned", "assigned"} {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	if len(parts) == 0 {
		if tasks == 0 {
			return v.trf(" · %d plans · no tasks", len(v.snap.Plans))
		}
		// The rows still list every accepted or dropped task (UX journey
		// 2026-12-29: "no tasks" over a listed, just-accepted task).
		return v.trf(" · %d plans · %d tasks · all closed", len(v.snap.Plans), tasks)
	}
	return v.trf(" · %d plans · %d tasks · %s", len(v.snap.Plans), tasks, strings.Join(parts, " · "))
}

// tr localizes a fixed UI string; trf localizes a format string and fills it in.
func (v *BoardView) tr(s string) string {
	if v == nil || v.opts.Tr == nil {
		return s
	}
	return v.opts.Tr(s)
}

func (v *BoardView) trf(format string, args ...any) string {
	return fmt.Sprintf(v.tr(format), args...)
}

// --- Body -----------------------------------------------------------------------

func (v *BoardView) buildBody(root *core.Node) {
	body := core.NewNode("tui2.board.body")
	body.Style.FlexGrow = 1
	body.Style.FlexShrink = 1
	body.Style.Padding = core.Insets{Left: 1, Right: 1}
	body.DrawFunc = v.drawBody
	root.AddChild(body)
	v.body = body
}

// drawBody paints the rows from v.top, the selected task highlighted.
func (v *BoardView) drawBody(n *core.Node, ctx *core.DrawContext) {
	th := v.theme
	ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	if n.Bounds.H <= 0 {
		return
	}
	y := n.Bounds.Y
	for i := v.top; i < len(v.rows) && y < n.Bounds.Bottom(); i++ {
		r := v.rows[i]
		if r.task < 0 {
			v.drawPlanHeader(ctx, n, y, r.plan)
		} else {
			v.drawTask(ctx, n, y, r, i == v.sel && v.mode == "")
		}
		y++
	}
}

func (v *BoardView) drawPlanHeader(ctx *core.DrawContext, n *core.Node, y, pi int) {
	th := v.theme
	p := v.snap.Plans[pi]
	x, w := n.Bounds.X, n.Bounds.W
	subject := textutil.Truncate(p.Subject, max(10, min(boardSubjectWidth, w/2)), "…")
	style := core.Style{Fg: th.Accent, Bold: true, Bg: th.Bg}
	x = ctx.Text(x, y, subject, style, "")
	stateStyle := core.Style{Fg: th.Muted, Bg: th.Bg}
	x = ctx.Text(x+1, y, "· "+p.State, stateStyle, "")
	x = ctx.Text(x+1, y, v.tr("· coordinator ")+p.Coordinator, stateStyle, "")
	if n.Bounds.X+w-x > 8 {
		ctx.Text(x+1, y, v.tr("· acceptance ")+p.Acceptance, stateStyle, "")
	}
}

// drawTask paints "  ▸ T1  title · owner · state · progress · age [· blocked by]",
// with the evidence (first line) of a delivered task when it fits.
func (v *BoardView) drawTask(ctx *core.DrawContext, n *core.Node, y int, r boardRow, selected bool) {
	th := v.theme
	p := v.snap.Plans[r.plan]
	t := p.Tasks[r.task]
	x, right := n.Bounds.X, n.Bounds.Right()
	bg := th.Bg
	if selected {
		bg = th.AccentSoft
	}
	ctx.Fill(core.Rect{X: x, Y: y, W: n.Bounds.W, H: 1}, core.Style{Bg: bg})
	marker := "  "
	if selected {
		marker = "▌"
	}
	x = ctx.Text(x, y, marker, core.Style{Fg: th.Accent, Bg: bg}, "")
	x = ctx.Text(x+1, y, t.ID, core.Style{Fg: th.Muted, Bg: bg}, "")
	title := textutil.Truncate(t.Title, max(12, n.Bounds.W/3), "…")
	x = ctx.Text(x+1, y, title, core.Style{Fg: th.Text, Bold: selected, Bg: bg}, "")
	owner := t.Owner
	if owner == "" {
		owner = "(unassigned)"
	}
	x = ctx.Text(x+2, y, textutil.Truncate(owner, boardOwnerWidth, "…"), core.Style{Fg: ownerColor(th, t.Owner), Bg: bg}, "")
	stateStyle := core.Style{Fg: taskStateColor(th, t.State), Bg: bg}
	x = ctx.Text(x+1, y, t.State, stateStyle, "")
	if t.Progress != "" {
		x = ctx.Text(x+1, y, t.Progress, core.Style{Fg: th.Muted, Bg: bg}, "")
	}
	if blocked := blockedBy(p, t); len(blocked) > 0 {
		x = ctx.Text(x+1, y, v.tr("blocked by ")+strings.Join(blocked, ","), core.Style{Fg: th.Warning, Bg: bg}, "")
	}
	if right-x > 6 {
		ctx.Text(right-ageWidth(t.UpdatedAt), y, age(t.UpdatedAt), core.Style{Fg: th.Muted, Dim: true, Bg: bg}, "")
	}
}

// blockedBy lists the ids of the task's dependencies that are not accepted.
func blockedBy(p peers.Plan, t peers.Task) []string {
	var out []string
	for _, dep := range t.DependsOn {
		for _, x := range p.Tasks {
			if x.ID == dep && x.State != "accepted" {
				out = append(out, dep)
			}
		}
	}
	return out
}

func taskStateColor(th Theme, state string) core.Color {
	switch state {
	case "active":
		return th.Accent
	case "delivered":
		return th.Warning
	case "accepted":
		return th.Success
	case "declined":
		return th.Danger
	}
	return th.Muted
}

func ownerColor(th Theme, owner string) core.Color {
	if owner == "" {
		return th.Warning
	}
	return th.Text
}

func ageWidth(t time.Time) int { return textutil.Width(age(t)) }

// age renders "now", "5m", "3h", "2d".
func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// --- Prompt (reopen note / reassignment owner) -----------------------------------

func (v *BoardView) buildInput(root *core.Node) {
	th := v.theme
	v.input = widgets.NewTextarea("tui2.board.input", widgets.TextareaOptions{
		Style:        core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:   core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle:  core.Style{Bg: th.AccentSoft, Fg: th.Text},
		Placeholder:  v.tr(boardNotePrompt),
		MinLines:     1,
		MaxLines:     2,
		EnterSubmits: true,
		OnSubmit:     v.submitPrompt,
	})
	v.input.Node.Style.Height = core.Px(2)
	v.input.Node.Style.FlexShrink = 0
	v.input.Node.Style.Margin = core.Insets{Left: 1, Right: 1}
	v.input.Node.Visible = false
	root.AddChild(v.input.Node)
}

func (v *BoardView) submitPrompt(text string) {
	text = strings.TrimSpace(text)
	mode := v.mode
	v.closePrompt()
	if text == "" {
		return
	}
	planID, taskID := v.Selected()
	switch mode {
	case "note":
		if fn := v.opts.OnReopen; fn != nil {
			fn(planID, taskID, text)
		}
	case "owner":
		if !containsString(v.snap.Agents, text) {
			v.message = "unknown agent " + text
			v.status.MarkDirty()
			return
		}
		if fn := v.opts.OnReassign; fn != nil {
			fn(planID, taskID, text)
		}
	}
}

func (v *BoardView) openPrompt(mode, placeholder string) {
	v.mode = mode
	v.input.Placeholder = placeholder
	v.input.Clear()
	v.input.Node.Visible = true
	v.input.Node.MarkDirty()
	v.status.MarkDirty()
	v.Focus()
}

func (v *BoardView) closePrompt() {
	v.mode = ""
	v.input.Clear()
	v.input.Node.Visible = false
	v.input.Node.MarkDirty()
	v.app.Focus(v.root)
}

// --- Status bar -----------------------------------------------------------------

func (v *BoardView) buildStatus(root *core.Node) {
	th := v.theme
	bar := core.NewNode("tui2.board.status")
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
		hint := v.tr(boardStatusHint)
		if v.mode != "" {
			hint = v.tr("enter submit · esc cancel")
		}
		hintW := textutil.Width(hint)
		msgW := w - hintW - 2
		if msgW > 0 && v.message != "" {
			ctx.Text(x, y, textutil.Truncate(v.message, msgW, "…"), core.Style{Fg: th.Warning, Bg: th.Panel}, "")
		}
		if hintW > 0 {
			ctx.Text(right-hintW, y, hint, core.Style{Fg: th.Muted, Dim: true, Bg: th.Panel}, "")
		}
	}
	root.AddChild(bar)
	v.status = bar
}

// SetMessage shows the result of an action in the status bar ("" clears).
func (v *BoardView) SetMessage(text string) {
	v.message = text
	if v.status != nil {
		v.status.MarkDirty()
	}
}

// --- Keys -----------------------------------------------------------------------

func (v *BoardView) key(ev *core.KeyEvent) bool {
	if v.mode != "" {
		// The prompt has the focus; its own KeyFunc handles text and Enter.
		return false
	}
	switch ev.Key {
	case core.KeyUp:
		v.move(-1)
		return true
	case core.KeyDown:
		v.move(1)
		return true
	case core.KeyTab:
		// Tab / Shift+Tab move down / up.
		if ev.Mods == 0 {
			v.move(1)
		} else {
			v.move(-1)
		}
		return true
	case core.KeyEnter:
		if _, taskID := v.Selected(); taskID != "" {
			if fn := v.opts.OnAccept; fn != nil {
				planID, id := v.Selected()
				fn(planID, id)
			}
		}
		return true
	case core.KeyEsc:
		if fn := v.opts.OnBack; fn != nil {
			fn()
		}
		return true
	}
	// Alt+B and Alt+R leave the Board (as in the Room).
	if ev.Key == core.KeyRune && ev.Mods == core.ModAlt && (ev.Rune == 'b' || ev.Rune == 'r') {
		if fn := v.opts.OnBack; fn != nil {
			fn()
		}
		return true
	}
	if ev.Key == core.KeyRune && ev.Mods == 0 {
		switch ev.Rune {
		case 'j':
			v.move(1)
			return true
		case 'k':
			v.move(-1)
			return true
		case 'a':
			v.act(v.opts.OnAccept)
			return true
		case 'r':
			if _, id := v.Selected(); id != "" {
				v.openPrompt("note", v.tr(boardNotePrompt))
			}
			return true
		case 'o':
			if _, id := v.Selected(); id != "" {
				v.openPrompt("owner", v.tr(boardOwnerPrompt))
			}
			return true
		case 'p':
			if planID, _ := v.Selected(); planID != "" {
				if fn := v.opts.OnDropPlan; fn != nil {
					fn(planID)
				}
			}
			return true
		case 'd':
			if planID, _ := v.Selected(); planID != "" {
				if fn := v.opts.OnDelegate; fn != nil {
					fn(planID)
				}
			}
			return true
		}
	}
	return false
}

// act runs fn for the selected task.
func (v *BoardView) act(fn func(planID, taskID string)) {
	planID, taskID := v.Selected()
	if taskID == "" || fn == nil {
		return
	}
	fn(planID, taskID)
}

// move moves the selection by delta task rows (plan headers are skipped).
func (v *BoardView) move(delta int) {
	if len(v.rows) == 0 {
		return
	}
	i := v.sel
	if i < 0 {
		i = v.firstTaskRow()
		if i < 0 {
			return
		}
		if delta < 0 {
			v.sel = i
			v.keepSelectionVisible()
			v.body.MarkDirty()
			return
		}
		delta--
	}
	for step := 0; step < delta; step++ {
		next := v.nextTask(i, 1)
		if next < 0 {
			break
		}
		i = next
	}
	for step := 0; step > delta; step-- {
		prev := v.nextTask(i, -1)
		if prev < 0 {
			break
		}
		i = prev
	}
	v.sel = i
	v.keepSelectionVisible()
	v.body.MarkDirty()
}

// nextTask returns the next (or previous) selectable row after i, -1 at the end.
func (v *BoardView) nextTask(i, dir int) int {
	for j := i + dir; j >= 0 && j < len(v.rows); j += dir {
		if v.rows[j].selectable {
			return j
		}
	}
	return -1
}

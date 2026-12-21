package tui2

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// agentViewFetchTimeout bounds one AgentContext read so a wedged runtime can
// never leave the view stuck on "loading".
const agentViewFetchTimeout = 5 * time.Second

type agentViewRowKind uint8

const (
	agentViewText agentViewRowKind = iota
	agentViewReasoning
	agentViewTool
	agentViewNotice
)

// agentViewRow is one rendered block of the full-screen agent view. Tool rows
// keep an EntryTool Entry so the main panel's label/body helpers render them.
type agentViewRow struct {
	kind    agentViewRowKind
	text    string
	isError bool
	entry   *Entry
}

// agentViewState is the open full-screen agent view: header line, VirtualList
// of rows built like the main transcript, live refresh bookkeeping.
type agentViewState struct {
	agentID string
	dlg     *widgets.Dialog
	list    *widgets.VirtualList
	header  *widgets.Text
	hint    *widgets.Text
	rows    []agentViewRow
	// expanded is keyed by a stable row identity (tool id/args, reasoning
	// prefix) so toggles survive live rebuilds that shift row indices.
	expanded map[string]bool
	snapshot *AgentContextSnapshot
	// fallback is set when the runtime exposed no event ring and the view
	// renders AgentState text/reasoning instead.
	fallback  bool
	loading   bool
	gen       int
	lastFetch time.Time
	dirty     bool
	tickStop  func()
	// hintText is the footer hint last pushed to the Text widget (which has
	// no getter), so refreshHeader only rewrites it when it changes.
	hintText string
}

// OpenAgentView opens a full-screen view of one subagent/teammate: a one-line
// header (name · status · elapsed · kind · model) followed by its conversation
// rendered with the main panel's row vocabulary. Unknown IDs fall back to the
// agent list. Esc (or the dialog close) returns to the transcript.
func (s *Shell) OpenAgentView(agentID string) {
	if s.agentView != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" || s.agents[agentID] == nil {
		s.OpenAgents()
		return
	}
	th := s.theme
	v := &agentViewState{agentID: agentID, expanded: map[string]bool{}}
	cleanup := func() {
		if v.tickStop != nil {
			v.tickStop()
			v.tickStop = nil
		}
		if s.agentView == v {
			s.agentView = nil
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "agent.view",
		Title:       s.trUI("Agent view"),
		Width:       80,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	// Full-screen card, like the image preview.
	dlg.Root.Style.Padding = core.Symmetric(0, 0)
	dlg.Card.Style.Width = core.Percent(100)
	dlg.Card.Style.Height = core.Percent(100)
	dlg.Card.Style.MaxWidth = core.Percent(100)
	dlg.Card.Style.MaxHeight = core.Percent(100)
	dlg.Body.Style.Direction = core.Column
	dlg.Body.Style.FlexGrow = 1
	dlg.Body.Style.FlexShrink = 1
	dlg.Body.Style.MinHeight = core.Px(1)

	header := widgets.NewText("agent.view.header", widgets.TextOptions{
		Style:    core.Style{Fg: th.Accent, Bold: true},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	header.Node.Style.Height = core.Px(1)
	header.Node.Style.FlexShrink = 0
	dlg.Body.AddChild(header.Node)

	list := widgets.NewVirtualList("agent.view.list", widgets.VirtualListOptions{
		StickyBottom:  true,
		ShowScrollbar: true,
		Scrollbar:     core.Style{Fg: th.Border, Dim: true},
		HeightFor:     func(index, width int) int { return v.heightFor(s, index, width) },
		Build:         func(index int) *core.Node { return v.build(s, index) },
	})
	list.Node.Style.FlexGrow = 1
	list.Node.Style.FlexShrink = 1
	dlg.Body.AddChild(list.Node)

	hint := widgets.NewText("agent.view.hint", widgets.TextOptions{
		Text:  s.trUI("esc back \u00b7 click rows to expand"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	origKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		switch ev.Key {
		case core.KeyLeft:
			if s.switchAgentView(v, -1) {
				return true
			}
		case core.KeyRight:
			if s.switchAgentView(v, 1) {
				return true
			}
		}
		if v.key(ev) {
			return true
		}
		if origKey != nil {
			return origKey(n, ev)
		}
		return false
	}

	v.dlg, v.list, v.header, v.hint = dlg, list, header, hint
	s.agentView = v
	// Show the streamed text immediately, then replace it with the event ring.
	v.refreshHeader(s)
	v.setRows(s, s.agentRowsFromState(s.agents[agentID]))
	v.reload(s)
	v.tickStop = s.app.AddTicker(agentViewTickInterval(s), func(time.Time) {
		if v.dirty {
			v.dirty = false
			v.reload(s)
		}
	})

	r := route.Route{Kind: route.Dialog, ID: "agent.view"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func agentViewTickInterval(s *Shell) time.Duration {
	if s.elapsedTickInterval > 0 {
		return s.elapsedTickInterval
	}
	return time.Second
}

// refreshAgentViewFor pushes an agent update into the open view when it is
// the one being displayed. Fetches are throttled to one per tick interval;
// updates inside the window mark the view dirty for the view ticker.
func (s *Shell) refreshAgentViewFor(agentID string) {
	v := s.agentView
	if v == nil || v.agentID != agentID {
		return
	}
	v.refreshHeader(s)
	if !v.loading && time.Since(v.lastFetch) >= agentViewTickInterval(s) {
		v.reload(s)
		return
	}
	v.dirty = true
}

// reload re-reads the snapshot off the UI thread and applies it. Stale
// results (a newer fetch already started, or the view closed) are dropped.
func (v *agentViewState) reload(s *Shell) {
	v.lastFetch = time.Now()
	v.gen++
	gen := v.gen
	if s.backend == nil {
		v.apply(s, nil, nil)
		return
	}
	v.loading = true
	ctx, cancel := context.WithTimeout(context.Background(), agentViewFetchTimeout)
	safego.Go("tui2-agent-view", func() {
		defer cancel()
		snap, err := s.backend.AgentContext(ctx, v.agentID)
		s.ui(func() {
			if s.agentView != v || gen != v.gen {
				return
			}
			v.loading = false
			v.apply(s, snap, err)
		})
	})
}

// apply swaps in a new snapshot. Without events (no runtime ring, a brand-new
// agent, or a fetch error) the view falls back to the AgentState stream and
// says so in a notice row.
func (v *agentViewState) apply(s *Shell, snap *AgentContextSnapshot, err error) {
	v.refreshHeader(s)
	if err != nil {
		debug.Log("tui2", "agent context %s: %v", v.agentID, err)
	}
	if snap == nil || len(snap.Events) == 0 {
		v.fallback = true
		rows := s.agentRowsFromState(s.agents[v.agentID])
		notice := agentViewRow{kind: agentViewNotice, text: s.trUI("structured events unavailable \u00b7 showing live text only")}
		if snap != nil && snap.EventsDropped > 0 {
			notice.text += fmt.Sprintf(" \u00b7 %d older events evicted", snap.EventsDropped)
		}
		if err != nil {
			notice.text += " \u00b7 " + err.Error()
		}
		v.setRows(s, append([]agentViewRow{notice}, rows...))
		return
	}
	v.fallback = false
	v.snapshot = snap
	rows := agentRowsFromSnapshot(snap)
	if snap.EventsDropped > 0 {
		rows = append([]agentViewRow{{kind: agentViewNotice, text: fmt.Sprintf("%d older events evicted from the ring", snap.EventsDropped)}}, rows...)
	}
	v.setRows(s, rows)
}

// refreshHeader renders "name · status · elapsed · kind[ · model]"; empty
// parts (unknown timing) are skipped.
func (v *agentViewState) refreshHeader(s *Shell) {
	st := s.agents[v.agentID]
	if v.header == nil || st == nil {
		return
	}
	parts := []string{agentDisplayName(st), statusWord(st)}
	if elapsed := agentElapsed(st, time.Now()); elapsed != "" {
		parts = append(parts, elapsed)
	}
	parts = append(parts, agentKind(st))
	if v.snapshot != nil && strings.TrimSpace(v.snapshot.Model) != "" {
		parts = append(parts, v.snapshot.Model)
	}
	v.header.SetText(strings.Join(parts, " \u00b7 "))
	v.header.Node.MarkDirty()
	// The footer hint advertises ←/→ only when there is another agent to
	// switch to; teammates may be idle, they still count.
	if v.hint != nil {
		hint := s.trUI("esc back \u00b7 click rows to expand")
		if s.trackedAgentCount() > 1 {
			hint += " \u00b7 " + s.trUI("\u2190/\u2192 switch agent")
		}
		if v.hintText != hint {
			v.hintText = hint
			v.hint.SetText(hint)
		}
	}
}

// switchAgentView moves the open full-screen view to the previous/next
// tracked agent in place (←/→), like flipping channels: header, rows and the
// live follow all move to the target agent. It reports whether the view
// changed; with a single agent there is nothing to switch to.
func (s *Shell) switchAgentView(v *agentViewState, delta int) bool {
	if v == nil || s.agentView != v || delta == 0 {
		return false
	}
	ids := make([]string, 0, len(s.agentOrder))
	cur := 0
	for _, id := range s.agentOrder {
		if s.agents[id] == nil {
			continue
		}
		if id == v.agentID {
			cur = len(ids)
		}
		ids = append(ids, id)
	}
	if len(ids) < 2 {
		return false
	}
	next := ids[(cur+delta+len(ids))%len(ids)]
	if next == v.agentID {
		return false
	}
	v.agentID = next
	v.expanded = map[string]bool{}
	v.snapshot = nil
	v.fallback = false
	v.dirty = false
	v.loading = false
	// Bump the generation so a fetch still in flight for the previous agent
	// is dropped when it lands.
	v.gen++
	v.refreshHeader(s)
	v.setRows(s, s.agentRowsFromState(s.agents[next]))
	v.reload(s)
	return true
}

// agentRowsFromState builds rows from the streamed AgentState text/reasoning.
func (s *Shell) agentRowsFromState(st *AgentState) []agentViewRow {
	if st == nil {
		return nil
	}
	var rows []agentViewRow
	if r := strings.TrimSpace(st.Reasoning); r != "" {
		rows = append(rows, reasoningRow(r))
	}
	if t := strings.TrimSpace(st.Text); t != "" {
		rows = append(rows, agentViewRow{kind: agentViewText, text: t})
	}
	if st.Done {
		if res := strings.TrimSpace(st.Result); res != "" && !strings.Contains(st.Text, res) {
			rows = append(rows, agentViewRow{kind: agentViewText, text: res})
		}
	}
	if len(rows) == 0 {
		if st.Done {
			rows = append(rows, agentViewRow{kind: agentViewNotice, text: s.trUI("completed without textual output")})
		} else {
			rows = append(rows, agentViewRow{kind: agentViewNotice, text: s.trUI("waiting for output\u2026")})
		}
	}
	return rows
}

// reasoningRow builds a thinking row. It carries a reasoning Entry so the
// header and body reuse the main panel's helpers (entryHeader /
// reasoningMarkdownOpts) instead of a second rendering path.
func reasoningRow(text string) agentViewRow {
	return agentViewRow{kind: agentViewReasoning, text: text, entry: &Entry{Kind: EntryReasoning, Text: text}}
}

// agentRowsFromSnapshot converts the ordered event ring into transcript-like
// rows. Consecutive text AND reasoning events merge into one block: the ring
// only coalesces deltas that land within its 50 ms window (subagent
// manager appendEvent), so a slow stream hands the view one event per chunk,
// and the main panel shows the same stream as a single thinking block. Any
// other event kind starts a new block, mirroring the model's own block
// boundaries; a tool result fills the matching open tool call so the call
// and its output share one expandable row, exactly like the main panel pairs
// a tool call with its result.
func agentRowsFromSnapshot(snap *AgentContextSnapshot) []agentViewRow {
	rows := make([]agentViewRow, 0, len(snap.Events))
	for _, ev := range snap.Events {
		switch ev.Kind {
		case AgentContextText:
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			if n := len(rows); n > 0 && rows[n-1].kind == agentViewText {
				rows[n-1].text += ev.Text
				continue
			}
			rows = append(rows, agentViewRow{kind: agentViewText, text: ev.Text})
		case AgentContextReasoning:
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			if n := len(rows); n > 0 && rows[n-1].kind == agentViewReasoning {
				rows[n-1].text += ev.Text
				rows[n-1].entry.Text = rows[n-1].text
				continue
			}
			rows = append(rows, reasoningRow(ev.Text))
		case AgentContextToolCall:
			rows = append(rows, agentViewRow{kind: agentViewTool, entry: &Entry{
				Kind: EntryTool,
				Tool: ToolState{ID: ev.ToolID, Name: ev.ToolName, Args: ev.ToolArgs, Running: true},
			}})
		case AgentContextToolResult:
			// Prefer an exact id match, then a name match, and finally the
			// newest open call (rings that carry neither id nor name).
			idx, byName, newest := -1, -1, -1
			for i := len(rows) - 1; i >= 0; i-- {
				if rows[i].kind != agentViewTool || !rows[i].entry.Tool.Running {
					continue
				}
				t := rows[i].entry.Tool
				if newest < 0 {
					newest = i
				}
				if ev.ToolID != "" && t.ID == ev.ToolID {
					idx = i
					break
				}
				if byName < 0 && t.Name != "" && t.Name == ev.ToolName {
					byName = i
				}
			}
			if idx < 0 {
				idx = byName
			}
			if idx < 0 {
				idx = newest
			}
			if idx >= 0 {
				t := &rows[idx].entry.Tool
				t.Result = ev.ToolResult
				t.IsError = ev.IsError
				t.Running = false
				rows[idx].entry.Done = true
				continue
			}
			rows = append(rows, agentViewRow{kind: agentViewTool, entry: &Entry{
				Kind: EntryTool, Done: true,
				Tool: ToolState{ID: ev.ToolID, Name: ev.ToolName, Result: ev.ToolResult, IsError: ev.IsError},
			}})
		case AgentContextError:
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			rows = append(rows, agentViewRow{kind: agentViewNotice, text: ev.Text, isError: true})
		}
	}
	return rows
}

func (v *agentViewState) rowKey(index int) string {
	if index < 0 || index >= len(v.rows) {
		return ""
	}
	r := v.rows[index]
	switch r.kind {
	case agentViewTool:
		return "t:" + r.entry.Tool.ID + "\x00" + r.entry.Tool.Name + "\x00" + r.entry.Tool.Args
	case agentViewReasoning:
		return "r:" + r.text[:min(len(r.text), 64)]
	}
	return ""
}

func (v *agentViewState) isExpanded(index int) bool {
	key := v.rowKey(index)
	return key != "" && v.expanded[key]
}

func (v *agentViewState) toggle(index int) {
	key := v.rowKey(index)
	if key == "" {
		return
	}
	v.expanded[key] = !v.expanded[key]
	v.list.Refresh(index)
}

// setRows replaces the rows and keeps the reader's place: a viewport at the
// bottom keeps following, any other offset stays on its first visible row.
func (v *agentViewState) setRows(s *Shell, rows []agentViewRow) {
	first := 0
	if idxs := v.list.VisibleIndices(); len(idxs) > 0 {
		first = idxs[0]
	}
	atBottom := v.list.MaxOffset() == 0 || v.list.Offset() >= v.list.MaxOffset()
	v.rows = rows
	v.list.Reload(len(rows))
	if atBottom {
		v.list.ScrollToBottom()
	} else {
		// Reload re-arms StickyBottom auto-follow; a reader away from the
		// bottom keeps their place instead of being yanked down.
		v.list.ScrollToTop()
		if first > 0 {
			v.list.ScrollToIndex(first)
		}
	}
	v.list.Node.MarkDirty()
}

func (v *agentViewState) heightFor(s *Shell, index, width int) int {
	if index < 0 || index >= len(v.rows) {
		return 1
	}
	r := v.rows[index]
	cw := s.contentWidth(width)
	var h int
	switch r.kind {
	case agentViewText:
		h = max(1, s.markdownHeightWithTables(r.text, cw))
	case agentViewReasoning:
		if v.isExpanded(index) {
			// Expanded reasoning drops its header, like the main panel.
			h = max(1, s.markdownHeightWithTables(r.text, cw))
		} else {
			h = 1 // "Thinking - N chars" header
		}
	case agentViewTool:
		// Same anatomy as the main panel: header plus a 12-line preview, or
		// the full body once the row is expanded. The plan applies the cap so
		// measurement and drawing stay in sync.
		r.entry.Tool.Expanded = v.isExpanded(index)
		h = 1 + s.toolBodyHeight(r.entry, cw)
	case agentViewNotice:
		h = wrappedHeight(r.text, cw, textutil.WrapWord)
	}
	// One blank row between blocks, matching entryHeight.
	return h + 1
}

// build renders one row with the main panel's anatomy: a status glyph in the
// gutter, an optional one-line header, then the body (Markdown text, muted
// reasoning, or the tool's expandable body).
func (v *agentViewState) build(s *Shell, index int) *core.Node {
	th := s.theme
	row := core.NewNode(fmt.Sprintf("agent.view.row.%d", index))
	row.Style.Direction = core.Column
	row.Style.AlignItems = core.AlignStretch
	row.Style.Padding = core.Symmetric(0, 1)
	if index < 0 || index >= len(v.rows) {
		return row
	}
	r := v.rows[index]
	var roleColor core.Color
	glyph := "\u25cf"
	head := ""
	headStyle := core.Style{Fg: th.Muted}
	expanded := v.isExpanded(index)
	clickable := false
	switch r.kind {
	case agentViewText:
		roleColor = th.Accent
	case agentViewReasoning:
		roleColor = th.Thinking
		glyph = "\u2726"
		clickable = true
		r.entry.Expanded = expanded
		// Same header as the main panel: the char count, since snapshots carry
		// no timing; and the same toned-down markdown body.
		head = s.entryHeader(r.entry)
	case agentViewTool:
		roleColor = s.entryRoleColor(r.entry)
		glyph = s.toolMarkerGlyph(r.entry)
		headStyle = s.entryHeaderStyle(r.entry, roleColor)
		r.entry.Tool.Expanded = expanded
		head = toolDisplayLabel(r.entry.Tool.Name, r.entry.Tool.Args) + s.toolHeaderSuffix(r.entry)
		clickable = true
	case agentViewNotice:
		roleColor = th.Muted
		glyph = "\u25cb"
		if r.isError {
			roleColor = th.Danger
			glyph = "\u25cf"
		}
	}
	row.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		bg := th.Bg
		if n.Hovered && clickable {
			bg = th.Hover
		}
		ctx.Fill(n.Bounds, core.Style{Bg: bg})
		if n.Bounds.H <= 0 || n.Bounds.W <= 0 {
			return
		}
		ctx.Text(n.Bounds.X+1, n.Bounds.Y, glyph, core.Style{Fg: roleColor, Bg: bg, Bold: true}, "")
	}
	if clickable {
		row.EventFunc = func(n *core.Node, ev *core.Event) bool {
			if ev.Type != core.EventMouse {
				return false
			}
			switch ev.Mouse.Action {
			case core.MouseEnter:
				n.Hovered = true
				n.MarkDirty()
			case core.MouseLeave:
				n.Hovered = false
				n.MarkDirty()
			case core.MouseClick:
				v.toggle(index)
				return true
			}
			return false
		}
	}
	content := core.NewNode(row.ID + ".content")
	content.Style.Direction = core.Column
	content.Style.Margin = core.Insets{Left: 2}
	content.Style.FlexGrow = 1
	content.Style.FlexShrink = 1
	row.AddChild(content)

	if head != "" {
		header := widgets.NewText(row.ID+".header", widgets.TextOptions{
			Text:     head,
			Style:    headStyle,
			Wrap:     textutil.NoWrap,
			Truncate: true,
		})
		header.Node.Style.Height = core.Px(1)
		header.Node.Style.FlexShrink = 0
		content.AddChild(header.Node)
	}
	add := func(n *core.Node) { content.AddChild(n) }
	switch r.kind {
	case agentViewText:
		add(s.newMarkdownNode(row.ID+".body", r.text))
	case agentViewReasoning:
		if expanded {
			add(s.newMarkdownNodeWith(row.ID+".body", r.text, s.reasoningMarkdownOpts))
		}
	case agentViewTool:
		s.addToolBodyNodes(row.ID, r.entry, add)
	case agentViewNotice:
		style := core.Style{Fg: th.Muted}
		if r.isError {
			style = core.Style{Fg: th.Danger}
		}
		body := widgets.NewText(row.ID+".body", widgets.TextOptions{Text: r.text, Style: style, Wrap: textutil.WrapWord})
		add(body.Node)
	}
	return row
}

// key scrolls the list from the keyboard; Esc is left to the dialog.
func (v *agentViewState) key(ev *core.KeyEvent) bool {
	page := func() int {
		h := v.list.Node.Bounds.H - 1
		if h < 1 {
			h = 10
		}
		return h
	}
	switch ev.Key {
	case core.KeyDown:
		v.list.ScrollBy(1)
		return true
	case core.KeyUp:
		v.list.ScrollBy(-1)
		return true
	case core.KeyPgDn:
		v.list.ScrollBy(page())
		return true
	case core.KeyPgUp:
		v.list.ScrollBy(-page())
		return true
	case core.KeyHome:
		v.list.ScrollToTop()
		return true
	case core.KeyEnd:
		v.list.ScrollToBottom()
		return true
	}
	return false
}

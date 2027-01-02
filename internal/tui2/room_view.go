package tui2

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/util"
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
//	Room · 3 agents · ◆ 1 working · ① 2 unread · ⚠ 1 approvals  enter 打开 · Alt+B board
//	│ stream, newest last                        ││ AGENTS
//	│ human  @alpha please check the build       ││ ▌● working 0:12  alpha    ① 2
//	│ alpha_dev  ↳ on it, running go test now    ││ ▌go test ./...
//	│                                            ││ ▌/ws/alpha · glm-5.3
//	│                                            ││ ○ idle  room · host        ⚠ 1
//	@re  @room  @reviewer          Tab 切换 · Enter 补全 · Esc 关闭   ← mention strip
//	────────────────────────────────────────────────────────────────
//	❯ 发到 Room（@agent 点名，不 @ 交给 room 主持人）…
//	guard ▮▮▮▮▯▯ 4/6     Tab 选 agent · enter 打开 · x 关闭 · c 进度 · Alt+B board · Ctrl+P 命令 · Shift+Enter 换行
//
// Keyboard: the composer holds the focus by default, so keys typed anywhere in
// the view go to it; Tab toggles the focus to the AGENTS list, whose KeyFunc
// handles ▲/▼, j/k, enter, x and c only while it has focus (x arms the close;
// a second x within roomCloseArmTTL closes). While an @mention is being typed
// the strip above the composer claims ▲/▼ (highlight), Tab (cycle), Enter
// (complete instead of submit) and Esc (close); PgUp/PgDn page the stream.
// Enter in the composer returns the stream to its newest row at once (the
// message is sent, or an empty line just jumps), and while the reader is away
// from the bottom a "↓ Back to bottom" pill floats over the stream's
// bottom-right corner - a click scrolls back down (owner report 2027-01-01).
// A seat's post renders as markdown (room_view_markdown.go); the human's own
// rows, system rows, task rows and LAN-relayed rows stay plain text. A seat's
// card to the human pins in an "awaiting your reply" inbox between the stream
// and the composer (room_view_inbox.go): Alt+Q hands the keys to it, Enter or
// a click on an option answers.

const (
	// The AGENTS column takes roomSidebarPercent of the terminal width,
	// clamped to [roomSidebarMinWidth, roomSidebarWidth]: a 60-col terminal
	// keeps a readable stream, a wide one gets the full 40 cells.
	roomSidebarPercent  = 35
	roomSidebarMinWidth = 24
	roomSidebarWidth    = 40
	// roomAgentLines is the text height of one agent block: status, tool,
	// workspace. roomAgentBlockH adds a blank line between agents (owner
	// report 2026-12-29: 31 packed blocks "根本看不清哪个是哪个").
	roomAgentLines  = 3
	roomAgentBlockH = roomAgentLines + 1
	// roomAgentWheelStep is how many blocks one wheel notch scrolls.
	roomAgentWheelStep = 2
	// roomAgentsCollapseBelow is the roster size above which the AGENTS list is
	// collapsible (owner report 2027-01-02: a 14-seat Room listed every block,
	// idle ones included, and left no room for the stream). Collapsed - the
	// default - it lists the Room host, the working seats and the seats that
	// need attention (failed, unavailable, approvals pending) under a "▸ AGENTS
	// 14 · ◆ 5 working" header plus a "+N more" row; expanded ("▾") every
	// seat. The header toggles on click and Space toggles while the list holds
	// the focus; the view remembers the choice for the session.
	roomAgentsCollapseBelow = 6
	// roomNameMaxWidth caps a stream row's speaker label so a long name still
	// leaves room for the message. A seat is named by its LAN identity (its
	// nick_role agent nick, "DapperPanda_developer_agent" - seat ids, owner
	// ruling 2027-01-01), longer than a roster name: the column fits one.
	roomNameMaxWidth = 28
	// roomMaxGuardBlocks caps the guard bar so a large limit stays on one line
	// (the filled share is scaled to the shown blocks).
	roomMaxGuardBlocks = 20

	roomTitle       = "Room"
	roomAgentsTitle = "AGENTS"
	// roomBackToBottomLabel is the pill over the stream's bottom-right corner
	// while the reader is away from the newest row (owner report 2027-01-01:
	// 当主界面不在底部的时候增加回到底部浮层，点击回到底部).
	roomBackToBottomLabel = "↓ Back to bottom"
	// The keys are English and go through tr (the host's catalog): zhUIStrings
	// carries today's Chinese for each, the other catalogs their own (owner
	// question 2026-12-29: Room mode had the translator wired but Chinese
	// keys, so nothing translated; the Board and the fleet notices were
	// hardcoded).
	roomComposerPlaceholder = "Post to the Room (@agent names one; otherwise the room host takes it)…"
	// roomHeaderSummary is the former all-in-one header (kept for the test
	// catalogs); headerSummary composes the per-counter segments below so a
	// zero counter is not shown.
	roomHeaderSummary = " · %d agents · ◆ %d working · ① %d unread · ⚠ %d approvals"
	roomHeaderHint    = "Tab agent · enter open · Alt+B board"
	roomStatusHint    = "Tab agent · enter open · x close · c catch up · Alt+B board · Ctrl+P commands · Shift+Enter newline"
	roomMentionHint   = "Tab switch · Enter complete · Esc close"
	// roomCloseDoneNotice names the agent the second x closed (the block is
	// gone from the list, so the strip says which one it was).
	roomCloseDoneNotice     = "Closed %s"
	roomCloseArmNotice      = "Press x again to close %s"
	roomGuardTrippedText    = "guard: human input needed — /continue"
	roomHostLabel           = "room · host"
	roomThinkingPlaceholder = "thinking…"
)

// roomCloseArmTTL is how long the first x stays armed: a second x within it
// closes the selected agent, any other key or the timeout disarms it. A
// variable so tests can shorten it.
var roomCloseArmTTL = 3 * time.Second

// roomCloseDoneTTL is how long the strip keeps the "Closed <name>" notice.
var roomCloseDoneTTL = 3 * time.Second

// roomReplyTokenRE matches the raw reply marker a message may still carry
// ("[reply_to=12]"): the stream draws the ↳ arrow from it (or from
// RoomRow.InReplyTo) instead of the token, and leaves the model text alone.
var roomReplyTokenRE = regexp.MustCompile(`\[reply_to=\d+\]`)

// RoomViewOptions configures the Room screen and its callbacks to the host.
type RoomViewOptions struct {
	App *opentui.App
	// Theme overrides DefaultTheme (nil = default dark palette).
	Theme *Theme
	// Tr localizes the view's fixed UI strings (placeholder, hints, status
	// placeholders, the close notice); nil keeps the default Chinese text.
	Tr func(string) string
	// OnSay receives the composer's submitted text.
	OnSay func(text string)
	// OnSayImages receives a submit that carries pasted images (the paths
	// under the Room's attachments dir, AttachmentsDir); nil keeps OnSay for
	// every submit and the images go with it as markers only (OnSay gets the
	// text, the host's post carries no image).
	OnSayImages func(text string, images []string)
	// AttachmentsDir is the Room's attachments directory
	// (image.AttachmentsDir of the host's Room data dir), where a pasted image
	// is saved; nil or "" leaves Ctrl+V to the text paste - the view cannot
	// keep an image for the post.
	AttachmentsDir func() string
	// ClipboardImages overrides clipboard image discovery in tests (the Shell's
	// ClipboardImageProvider); nil reads the OS clipboard.
	ClipboardImages func() ([]ggimage.Image, error)
	// OnReply receives the composer's submitted answer to a card (the
	// inbox's Enter or an option click prefilled it): the host threads the
	// post under the card's row (in_reply_to). nil keeps OnSay for every
	// submit.
	OnReply func(text string, inReplyTo int64)
	// OnSlashSuggest completes a composer text that starts with "/" (the
	// host asks its shell: command names, then the host's argument
	// completions); nil leaves the strip to mentions only. Name is the text
	// Tab applies, trailing space included.
	OnSlashSuggest func(text string) []SlashSuggestion
	// OnOpenAgent asks the host to show the agent's panel (enter / click).
	OnOpenAgent func(name string)
	// OnCloseAgent asks the host to close the selected agent (x twice).
	OnCloseAgent func(name string)
	// OnCatchUp asks the host for a catch-up digest (c).
	OnCatchUp func()
	// OnToggle asks the host to show the last agent panel (Alt+R / Alt+B).
	OnToggle func()
	// OnBoard asks the host to show the Board (Alt+B when the host maps it so).
	OnBoard func()
	// OnAddAgents asks the host to open the add-agents picker (the + on
	// the AGENTS title row, or Alt+N): old sessions picked across
	// directories join the Room as agents (2026-12-29).
	OnAddAgents func()
}

// RoomRow is one line of the Room stream.
type RoomRow struct {
	// ID is the Room message's id (0 for rows the host makes up: console
	// lines, test rows): the reply target of a card the human answers.
	ID   int64
	From string
	Text string
	At   time.Time
	Kind peers.MessageKind
	// Mentioned is true when the message @mentions the human ("human" or "you").
	Mentioned bool
	// InReplyTo is the sequence number of the message this one replies to
	// (0 = not a reply); the stream prefixes such rows with "↳".
	InReplyTo int64
	// Card is the structured card a seat addressed to the human (room_say
	// with `card`); the view pins it in the inbox (room_view_inbox.go).
	Card *peers.RoomCard
	// CardResolved is true when the card's author closed it (room_say with
	// `close_card`): the inbox drops it like an answered card.
	CardResolved bool
	// Images is how many image attachments the message carries (the Room
	// message's Images): the row shows one [image] marker per attachment
	// after the text - the files themselves go to the seats the post woke.
	Images int
}

// AgentRow is one block of the AGENTS sidebar.
type AgentRow struct {
	Name      string
	Role      string
	Status    string
	Tool      string
	Model     string
	Workspace string
	// Elapsed is the running clock the host formats; "" when idle.
	Elapsed string
	// Reason is why the agent is failed or unavailable ("" otherwise).
	Reason    string
	Unread    int
	Approvals int
	IsRoom    bool
}

// RoomSnapshot is everything the Room screen shows at one moment.
type RoomSnapshot struct {
	// Name is the Room's name shown in the header after "Room" ("" = no
	// name: just "Room"). The host decides it - the human's /room setname,
	// else the process's LAN nick.
	Name     string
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

// RoomView is the Room screen: header, stream, AGENTS sidebar, mention strip,
// composer and status bar under one root node (Frame).
type RoomView struct {
	opts   RoomViewOptions
	app    *opentui.App
	theme  Theme
	root   *core.Node
	header *core.Node
	stream *widgets.VirtualList
	// streamWrap is the stream's own box so backToBottom can float over its
	// bottom-right corner without covering the composer.
	streamWrap   *core.Node
	backToBottom *widgets.Button
	agents       *core.Node
	strip        *core.Node
	stripH       int
	composer     *widgets.Textarea
	status       *core.Node

	snap           RoomSnapshot
	agentsAll      []AgentRow // the whole roster, Room host first
	agentsRows     []AgentRow // the blocks drawn: agentsAll, or its essential rows while collapsed
	agentsExpanded bool       // the human's collapse choice for the session
	sel            int        // selected block index into agentsRows; -1 when none
	hover          int        // hovered block index; -1 when none
	hoverAdd       bool       // the mouse is on the + of the AGENTS title row
	hoverTitle     bool       // the mouse is on the AGENTS title row (the collapse toggle)
	hoverMore      bool       // the mouse is on the collapsed list's "+N more" row
	top            int        // first block drawn (wheel) or scrolled so the selection is in view
	agentsVis      int        // blocks that fit under the title at the last layout

	// mention is the @mention being typed at the end of the composer; while
	// it is active the strip lists the matches and ▲▼/Tab move the highlight.
	mention roomMention

	// slash is the command completion in the strip (OnSlashSuggest) while the
	// composer text starts with "/" and no mention is being typed.
	slash roomSlash

	// armedName is the agent the first x selected ("" = disarmed); the strip
	// shows the notice until armedUntil, and armGen lets a stale timer
	// callback see that the arm it belonged to is gone.
	armedName  string
	armedUntil time.Time
	armGen     int
	armTimer   *time.Timer

	// closedName is the agent the second x closed, shown in the strip until
	// closedUntil; copiedURL is the link a click on a seat row's link copied
	// ("Copied <url>"). One strip notice at a time - a new one replaces the
	// old - and noticeTimer clears whichever shows on the UI thread.
	closedName  string
	closedUntil time.Time
	copiedURL   string
	noticeTimer *time.Timer
	// stripNotice is a transient strip line (an image that could not be
	// attached, a removed one): shown in the warning colour until its timer.
	stripNotice string

	// pendingImages are the paths of the images pasted in the composer and
	// waiting for the next post (room_view_images.go), oldest first.
	pendingImages []string

	// mdRows caches each seat row's markdown body across refreshes (UI thread
	// only; room_view_markdown.go).
	mdRows map[int]*roomMarkdown

	// The "awaiting your reply" inbox (room_view_inbox.go): the cards the
	// seats addressed to the human, pinned between the stream and the
	// composer until the human answers or dismisses them.
	inbox             *core.Node
	inboxCards        []roomInboxCard
	inboxSeen         map[string]bool
	inboxSel          int  // selected card index into inboxCards; -1 when none
	inboxActive       bool // the inbox mode is on: the composer's keys navigate the inbox
	inboxOpt          int  // chosen option of the selected card's first ask; -1 = its default
	inboxHover        int  // hovered card index; -1 when none
	inboxHoverDismiss bool // the mouse is on the Dismiss button
	inboxW            int  // content width at the last layout
	inboxRootH        int  // the frame's height at the last layout (the plan's height cap)
	inboxStripH       int  // the strip's rows the last plan counted
	inboxComposerH    int  // the composer's rows the last plan counted
	inboxVer          int  // bumped on every change the plan depends on
	inboxPlan         *roomInboxPlan
	inboxBodies       map[string]*roomInboxBody
	inboxShownBody    *roomInboxBody // the selected card's body, attached to the inbox
	replyTarget       int64          // the card row the composer's next submit answers (0 = none)

	// flashKey is the hint key the human just used ("tab", "x", "alt+b");
	// every hint draws it bold on the hover background until flashUntil.
	flashKey   string
	flashUntil time.Time
	flashTimer *time.Timer
}

// roomSlash is the command completion the strip shows for a composer text
// that starts with "/": the host's suggestions and the highlighted one. Esc
// closes it for exactly that text.
type roomSlash struct {
	active        bool
	matches       []SlashSuggestion
	idx           int
	dismissedText string
}

// roomMention is the @mention being typed: the text up to and including the
// "@", the typed partial name, the matches and the highlighted one. The list
// built for the first prefix survives while the human types on (narrowed) or
// after the keys wrote one of its matches, so Tab keeps cycling through the
// siblings although the composer now holds a completed name.
type roomMention struct {
	active        bool
	base          string   // the text up to and including the "@"
	prefix        string   // the typed partial name, lowercased
	matches       []string // agents (host first), then "human" and "all"
	idx           int      // highlighted match
	dismissedText string   // Esc closed the strip for exactly this composer text ("" = none)
}

// holding reports whether the composer text is the base plus the highlighted
// match, i.e. the keys already wrote the completion.
func (m *roomMention) holding(text string) bool {
	return m.active && m.idx >= 0 && m.idx < len(m.matches) &&
		strings.EqualFold(text, m.base+m.matches[m.idx])
}

// NewRoomView builds the Room screen and focuses its composer. The host shows
// the frame with Screens (see Frame) and pushes state with Update.
func NewRoomView(opts RoomViewOptions) *RoomView {
	th := DefaultTheme()
	if opts.Theme != nil {
		th = *opts.Theme
	}
	v := &RoomView{
		opts:       opts,
		app:        opts.App,
		theme:      th,
		sel:        -1,
		hover:      -1,
		inboxSel:   -1,
		inboxHover: -1,
		inboxOpt:   -1,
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
	v.buildInbox(root)
	v.buildStrip(root)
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

// tr localizes a fixed UI string through the host's translator.
func (v *RoomView) tr(s string) string {
	if v.opts.Tr == nil {
		return s
	}
	return v.opts.Tr(s)
}

// trf localizes a format string and fills it in.
func (v *RoomView) trf(format string, args ...any) string {
	return fmt.Sprintf(v.tr(format), args...)
}

// SelectedAgent returns the name of the selected AGENTS block ("" when none).
func (v *RoomView) SelectedAgent() string {
	if v.sel < 0 || v.sel >= len(v.agentsRows) {
		return ""
	}
	return v.agentsRows[v.sel].Name
}

// SelectFirstUnread selects the first seat with unread output in roster order
// (the host's answer to a panel's "Unread N" row): a seat hidden behind the
// collapsed list's "+N more" expands the list first.
func (v *RoomView) SelectFirstUnread() {
	for _, a := range v.agentsAll {
		if a.Unread <= 0 {
			continue
		}
		if roomRowIndex(v.agentsRows, a.Name) < 0 {
			v.SetAgentsExpanded(true)
		}
		if idx := roomRowIndex(v.agentsRows, a.Name); idx >= 0 {
			v.selectAgent(idx)
		}
		return
	}
}

// Update applies a new snapshot: the stream re-renders (following its newest
// message unless the reader scrolled up); the AGENTS selection stays on the
// same agent name (falling back to the first block, the Room host, when that
// agent is gone) and the list's window stays pinned to the block at its top
// edge. Owner report 2027-01-01: with 30+ seats working, every roster refresh
// scrolled the list back to the top, so it could not be scrolled and a
// keyboard selection was sent back with it.
func (v *RoomView) Update(snap RoomSnapshot) {
	place := v.rosterPlace()
	v.snap = snap
	v.snap.Messages = append([]RoomRow(nil), snap.Messages...)
	v.snap.Agents = append([]AgentRow(nil), snap.Agents...)
	v.agentsAll = roomAgentsInOrder(snap.Agents)
	v.layoutRoster(place)
	if v.armedName != "" && v.SelectedAgent() != v.armedName {
		v.disarmClose()
	}
	v.reloadStream()
	v.pruneMarkdownBodies()
	v.syncInbox()
	v.refreshInbox()
	if v.mention.active {
		// The roster may have changed the candidates.
		v.recomputeMention()
	} else {
		v.refreshStrip()
	}
	v.recomputeSlash()
	// The custom-drawn rows read the snapshot live; the dirty marks request the
	// frame that repaints them all.
	v.root.MarkDirty()
	v.header.MarkDirty()
	v.status.MarkDirty()
	v.agents.MarkDirty()
}

// roomRosterPlace is the human's place in the AGENTS list before a roster
// change: the selected agent, the window's pin (the block on top, else its
// next then previous neighbour in the old list) and whether the selection was
// in the old window.
type roomRosterPlace struct {
	sel, pin, next, prev string
	top, selIdx, vis     int
}

// rosterPlace captures the place layoutRoster restores after the change.
func (v *RoomView) rosterPlace() roomRosterPlace {
	return roomRosterPlace{
		sel:    v.SelectedAgent(),
		pin:    roomRowNameAt(v.agentsRows, v.top),
		next:   roomRowNameAt(v.agentsRows, v.top+1),
		prev:   roomRowNameAt(v.agentsRows, v.top-1),
		top:    v.top,
		selIdx: v.sel,
		vis:    v.agentsVis,
	}
}

// layoutRoster rebuilds the drawn blocks (shownAgents) and keeps the human's
// place across the change: the selection stays on the same agent name (falling
// back to the first block when that agent is gone) and the list's window stays
// pinned to the block at its top edge.
func (v *RoomView) layoutRoster(p roomRosterPlace) {
	v.agentsRows = v.shownAgents()
	v.sel = -1
	if p.sel != "" {
		for i := range v.agentsRows {
			if v.agentsRows[i].Name == p.sel {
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
	v.top = p.top
	for _, name := range []string{p.pin, p.next, p.prev} {
		if i := roomRowIndex(v.agentsRows, name); i >= 0 {
			v.top = i
			break
		}
	}
	if p.selIdx >= 0 && p.selIdx >= p.top && p.selIdx < p.top+max(p.vis, 1) && v.sel >= 0 {
		// A selection that was in view stays in view when the roster moved
		// around it (agentWindow clamps the window to the roster on render).
		if visible := max(v.agentsVis, 1); v.sel < v.top {
			v.top = v.sel
		} else if v.sel >= v.top+visible {
			v.top = v.sel - visible + 1
		}
	}
}

// agentsCollapsible reports whether the roster is large enough to collapse.
func (v *RoomView) agentsCollapsible() bool {
	return len(v.agentsAll) > roomAgentsCollapseBelow
}

// shownAgents is the roster as drawn: everything while expanded (or too short
// to collapse), else its essential rows - the Room host, the working seats and
// the seats that need attention - in roster order.
func (v *RoomView) shownAgents() []AgentRow {
	if v.agentsExpanded || !v.agentsCollapsible() {
		return v.agentsAll
	}
	out := make([]AgentRow, 0, roomAgentsCollapseBelow)
	for _, a := range v.agentsAll {
		if a.IsRoom || roomAgentNeedsAttention(a) {
			out = append(out, a)
		}
	}
	return out
}

// roomAgentNeedsAttention reports whether a seat must stay visible in the
// collapsed list: it is working, it failed or is unavailable, or an approval
// waits on it.
func roomAgentNeedsAttention(a AgentRow) bool {
	switch a.Status {
	case peers.StatusWorking, peers.StatusFailed, peers.StatusUnavailable:
		return true
	}
	return a.Approvals > 0
}

// SetAgentsExpanded expands (true) or collapses the AGENTS list; the choice
// stays on the view for the session. A roster too short to collapse shows every
// block either way.
func (v *RoomView) SetAgentsExpanded(expanded bool) {
	if v == nil || v.agentsExpanded == expanded {
		return
	}
	place := v.rosterPlace()
	v.agentsExpanded = expanded
	v.layoutRoster(place)
	v.agents.MarkDirty()
}

// toggleAgents is the header click / Space: expand the collapsed list, collapse
// the expanded one.
func (v *RoomView) toggleAgents() {
	if v.agentsCollapsible() {
		v.SetAgentsExpanded(!v.agentsExpanded)
	}
}

// hiddenAgents is how many seats the collapsed list leaves out (the "+N more"
// row's N); zero while expanded.
func (v *RoomView) hiddenAgents() int {
	return len(v.agentsAll) - len(v.agentsRows)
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

// syncBackToBottom toggles the "back to bottom" pill: it is visible whenever
// the stream is scrolled away from its newest row - the wheel, a scrollbar
// drag, PgUp, or rows that arrived while the reader was up there - and hidden
// again once the list follows the bottom. Called after every stream event and
// layout (the layout after Update's reload included), after the page keys and
// after a submit.
func (v *RoomView) syncBackToBottom() {
	if v.backToBottom == nil || v.stream == nil {
		return
	}
	away := v.stream.MaxOffset() > 0 && v.stream.Offset() < v.stream.MaxOffset()
	if v.backToBottom.Node.Visible == away {
		return
	}
	v.backToBottom.Node.Visible = away
	v.backToBottom.Node.MarkDirty()
}

// backToLatest scrolls the stream to its newest row, resumes following it and
// hides the pill (the pill's click and the composer's Enter both land here).
func (v *RoomView) backToLatest() {
	if v.stream == nil {
		return
	}
	v.stream.ScrollToBottom()
	v.syncBackToBottom()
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
		title := v.tr(roomTitle)
		// A Room still carrying the default name adds nothing to the title
		// ("Room · Room" read as a bug - owner report 2026-12-28).
		if name := roomDisplayName(v.snap.Name); name != "" && !strings.EqualFold(name, title) {
			title += " · " + name
		}
		titleW := textutil.Width(title)
		ctx.Text(x, y, title, core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}, "")
		// The counts have priority: the hint sits right-aligned beside them
		// and is dropped entirely when both do not fit, so "⚠ N approvals"
		// survives on an 80-col terminal instead of being truncated first.
		avail := w - titleW
		summary := v.headerSummary()
		hint := v.tr(roomHeaderHint)
		hintW := textutil.Width(hint)
		if hintW > 0 && textutil.Width(summary)+1+hintW > avail {
			hint, hintW = "", 0
		}
		if hintW > 0 {
			v.drawHint(ctx, right, y, hint)
		}
		if avail > 0 {
			ctx.Text(x+titleW, y, textutil.Truncate(summary, avail, "…"),
				core.Style{Fg: th.Muted, Bg: th.Panel}, "")
		}
	}
	root.AddChild(h)
	v.header = h
}

// roomDisplayName reduces a host-supplied Room name to one printable line
// (empty when nothing usable is left).
func roomDisplayName(name string) string {
	name = strings.TrimSpace(strings.Join(strings.Fields(name), " "))
	if utf8.RuneCountInString(name) > peers.MaxRoomName {
		name = string([]rune(name)[:peers.MaxRoomName])
	}
	return name
}

// headerSummary is the counts after the title: " · N agents", then only the
// counters that are not zero - " · ◆ N working", " · ① N unread", " · ⚠ N
// approvals". A zero counter says nothing (owner report 2026-12-31: every
// seat header carried "◆ 1 working · ① 0 unread · ⚠ 0 approvals").
func (v *RoomView) headerSummary() string {
	s := v.snap
	out := v.trf(" · %d agents", len(s.Agents))
	if s.Working > 0 {
		out += v.trf(" · ◆ %d working", s.Working)
	}
	if s.Unread > 0 {
		out += v.trf(" · ① %d unread", s.Unread)
	}
	if s.Approvals > 0 {
		out += v.trf(" · ⚠ %d approvals", s.Approvals)
	}
	return out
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
		HeightFor:     v.heightFor,
		Build:         v.buildMessageRow,
	})
	v.stream.Node.Style.FlexGrow = 1
	v.stream.Node.Style.FlexShrink = 1
	v.stream.Node.Style.MinWidth = core.Px(0)
	v.stream.Node.Style.Padding = core.Insets{Left: 1, Right: 1}

	// The stream gets its own box so the "back to bottom" pill can float over
	// the transcript's bottom-right corner without covering the composer (the
	// home shell's "↓ Latest" hotspot, owner report 2027-01-01). It is hidden
	// while the list follows the bottom; syncBackToBottom toggles it.
	v.streamWrap = core.NewNode("tui2.room.stream.wrap")
	v.streamWrap.Style.Direction = core.Column
	v.streamWrap.Style.FlexGrow = 1
	v.streamWrap.Style.FlexShrink = 1
	v.streamWrap.Style.MinWidth = core.Px(0)
	v.streamWrap.AddChild(v.stream.Node)
	v.backToBottom = widgets.NewButton("tui2.room.backToBottom", widgets.ButtonOptions{
		Label:   v.tr(roomBackToBottomLabel),
		Style:   core.Style{Fg: th.Accent, Bg: th.Panel, Bold: true},
		Hover:   core.Style{Fg: th.Panel, Bg: th.Accent, Bold: true},
		Padding: core.Symmetric(0, 1),
		OnClick: v.backToLatest,
	})
	// Not focusable: a click must not pull the keyboard out of the composer
	// (Enter there is the keyboard path to the same action).
	v.backToBottom.Node.Focusable = false
	v.backToBottom.Node.Style.Position = core.PositionAbsolute
	v.backToBottom.Node.Style.Bottom = core.Px(0)
	v.backToBottom.Node.Style.Right = core.Px(2)
	v.backToBottom.Node.Z = 1
	v.backToBottom.Node.Visible = false
	v.streamWrap.AddChild(v.backToBottom.Node)
	row.AddChild(v.streamWrap)

	// The list handles the wheel and scrollbar drags inside itself and
	// re-clamps its offset at every layout (a resize, a reload), so the pill is
	// synced after each of its events and layouts rather than polled.
	listEvent, listLayout := v.stream.Node.EventFunc, v.stream.Node.OnLayoutFunc
	v.stream.Node.EventFunc = func(n *core.Node, ev *core.Event) bool {
		handled := listEvent(n, ev)
		v.syncBackToBottom()
		return handled
	}
	v.stream.Node.OnLayoutFunc = func(n *core.Node) {
		listLayout(n)
		v.syncBackToBottom()
	}

	v.agents = core.NewNode("tui2.room.agents")
	// 35% of the width clamped to [24, 40] cells (roomSidebarWidthFor).
	v.agents.Style.Width = core.Percent(roomSidebarPercent)
	v.agents.Style.MinWidth = core.Px(roomSidebarMinWidth)
	v.agents.Style.MaxWidth = core.Px(roomSidebarWidth)
	v.agents.Style.FlexShrink = 0
	v.agents.Style.Padding = core.Insets{Left: 1, Right: 1}
	v.agents.Focusable = true
	v.agents.DrawFunc = v.drawAgents
	v.agents.EventFunc = v.agentsEvent
	v.agents.KeyFunc = v.agentsKey
	row.AddChild(v.agents)
}

// roomSidebarWidthFor is the AGENTS column width at a terminal width: 35% of
// it, clamped to [roomSidebarMinWidth, roomSidebarWidth] like the layout.
func roomSidebarWidthFor(w int) int {
	return min(max(w*roomSidebarPercent/100, roomSidebarMinWidth), roomSidebarWidth)
}

// buildMessageRow returns the node of one stream row; the text is drawn
// live from the snapshot so Update never has to touch cached rows. A seat
// row's markdown body is its cached node (markdownBody), re-attached to the
// fresh row: Reload drops the row nodes, never the bodies.
func (v *RoomView) buildMessageRow(index int) *core.Node {
	row := core.NewNode(fmt.Sprintf("tui2.room.msg.%d", index))
	row.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { v.drawMessage(n, ctx, index) }
	if index >= 0 && index < len(v.snap.Messages) && roomRowIsMarkdown(v.snap.Messages[index]) {
		row.AddChild(v.markdownBody(index).body)
	}
	return row
}

// rowColumns splits a row's width into the speaker column and the text
// column: the name ("from_role", truncated to roomNameMaxWidth) and the rest
// behind a two-space gutter. Both the height estimate and the draw use it,
// so a wrapped row never outgrows its slot.
func (v *RoomView) rowColumns(from string, w int) (name string, textW int) {
	name = from
	if role := v.roleOf(from); role != "" {
		name += "_" + role
	}
	name = textutil.Truncate(name, min(roomNameMaxWidth, w), "…")
	return name, w - textutil.Width(name) - 2
}

// messageLines is a stream row's text wrapped to the text column: a newline
// inside the text breaks the line, a long paragraph wraps at words. One row
// per line (room view audit 2026-12-28: a /agent list, the /help rows and a
// long reply were one truncated line each, unreadable anywhere).
func (v *RoomView) messageLines(m RoomRow, textW int) []string {
	return textutil.Wrap(messageText(m), max(textW, 4), textutil.WrapWord)
}

// heightFor is the VirtualList's row height: as many lines as the wrapped
// text takes at the stream width (never less than one). A seat row's body is
// measured by its markdown widgets at the text column's width - the width
// they draw at (markdownBody).
func (v *RoomView) heightFor(index, width int) int {
	if index < 0 || index >= len(v.snap.Messages) {
		return 1
	}
	m := v.snap.Messages[index]
	_, textW := v.rowColumns(m.From, width)
	if roomRowIsMarkdown(m) && textW >= 1 {
		return v.markdownBody(index).heightFor(textW)
	}
	return max(1, len(v.messageLines(m, textW)))
}

// messageText is a stream row's rendered text: line ends are normalised to
// "\n" (the draw wraps on them), a raw "[reply_to=N]" token is dropped (the
// model keeps it) and a reply gets the "↳ " arrow, from RoomRow.InReplyTo or
// from the token the host still sends.
func messageText(m RoomRow) string {
	text := strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\r", "\n")
	reply := m.InReplyTo != 0
	if roomReplyTokenRE.MatchString(text) {
		reply = true
		// Only the token goes: the line breaks stay (the row wraps on them);
		// the blanks it left behind collapse.
		lines := strings.Split(roomReplyTokenRE.ReplaceAllString(text, ""), "\n")
		for i := range lines {
			lines[i] = strings.Join(strings.Fields(lines[i]), " ")
		}
		text = strings.Join(lines, "\n")
	}
	if reply {
		text = "↳ " + text
	}
	// One marker per image attachment (the seats it woke read the files).
	for i := 0; i < m.Images; i++ {
		text = strings.TrimSpace(text + " " + peers.ImageMarker)
	}
	return text
}

// drawMessage paints one message as "name_role  text" over as many lines as
// the wrapped text takes (continuation lines start at the text column): the
// speaker in its palette colour, system rows dim, @mentioned text in the
// warning colour. A seat row's markdown body (the row's child node) draws the
// text column itself, in the same colours.
func (v *RoomView) drawMessage(n *core.Node, ctx *core.DrawContext, index int) {
	th := v.theme
	ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	if index < 0 || index >= len(v.snap.Messages) || n.Bounds.W <= 0 || n.Bounds.H <= 0 {
		return
	}
	m := v.snap.Messages[index]
	x, y, w := n.Bounds.X, n.Bounds.Y, n.Bounds.W
	system := m.From == "system" || m.Kind == peers.KindJoin || m.Kind == peers.KindLeave || m.Kind == peers.KindNotice
	name, textW := v.rowColumns(m.From, w)
	nameStyle := core.Style{Fg: v.speakerColor(m.From), Bold: true, Bg: th.Bg}
	textStyle := core.Style{Fg: th.Text, Bg: th.Bg}
	if system {
		nameStyle = core.Style{Fg: th.Muted, Dim: true, Bg: th.Bg}
		textStyle = nameStyle
	}
	if m.Mentioned {
		textStyle = core.Style{Fg: th.Warning, Bg: th.Bg}
	}
	ctx.Text(x, y, name, nameStyle, "")
	if roomRowIsMarkdown(m) {
		return
	}
	if textW <= 2 {
		return
	}
	textX := n.Bounds.X + w - textW
	bottom := n.Bounds.Y + n.Bounds.H
	for i, line := range v.messageLines(m, textW) {
		if y+i >= bottom {
			break
		}
		ctx.Text(textX, y+i, line, textStyle, "")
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

// roomRowIndex returns the index of the named block, -1 when absent.
func roomRowIndex(rows []AgentRow, name string) int {
	if name == "" {
		return -1
	}
	for i := range rows {
		if rows[i].Name == name {
			return i
		}
	}
	return -1
}

// roomRowNameAt returns the name of the block at idx, "" when out of range.
func roomRowNameAt(rows []AgentRow, idx int) string {
	if idx < 0 || idx >= len(rows) {
		return ""
	}
	return rows[idx].Name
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

// drawAgents paints the sidebar: a left rule, the AGENTS title row ("▸ AGENTS
// 14 · ◆ 5 working", accent while the list holds the focus, a click target
// that toggles the collapse) and as many agent blocks as fit, scrolled so the
// selected block stays in view; a "+N more" row closes the collapsed list.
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
	if n.Focused || v.hoverTitle {
		titleStyle = core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}
	}
	if v.hoverTitle {
		// The title row is the collapse toggle: light the whole row up.
		ctx.Fill(core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, core.Style{Bg: th.Hover})
		titleStyle.Bg = th.Hover
	}
	ctx.Text(inner.X, inner.Y, textutil.Truncate(v.agentsTitle(), v.titleRoom(n), "…"), titleStyle, "")
	// The + at the row's right end opens the add-agents picker (a click
	// target, two cells wide); it lights up under the mouse.
	if v.opts.OnAddAgents != nil && inner.W >= 3 {
		plusStyle := core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}
		if v.hoverAdd {
			plusStyle = core.Style{Fg: th.Accent, Bold: true, Bg: th.Hover}
		}
		ctx.Text(inner.Right()-1, inner.Y, "+", plusStyle, "")
	}
	if len(v.agentsRows) == 0 && v.hiddenAgents() == 0 {
		return
	}
	first, visible := v.agentWindow(n)
	scrolls := len(v.agentsRows) > visible
	w := inner.W
	if scrolls {
		w-- // the scrollbar's column
	}
	for i := 0; i < visible && first+i < len(v.agentsRows); i++ {
		v.drawAgentBlock(ctx, core.Rect{X: inner.X, Y: inner.Y + 1 + i*roomAgentBlockH, W: w, H: roomAgentLines}, first+i)
	}
	if scrolls && visible > 0 {
		// A thumb on the right edge says the list continues: where the window
		// sits in the whole roster.
		trackH := visible*roomAgentBlockH - 1
		if trackH > inner.Bottom()-(inner.Y+1) {
			trackH = inner.Bottom() - (inner.Y + 1)
		}
		thumbH := max(1, trackH*visible/len(v.agentsRows))
		thumbY := inner.Y + 1
		if room := len(v.agentsRows) - visible; room > 0 {
			thumbY += (trackH - thumbH) * first / room
		}
		x := inner.Right() - 1
		for y := 0; y < trackH; y++ {
			st := core.Style{Fg: th.Border, Bg: th.Panel, Dim: true}
			glyph := "│"
			if y+inner.Y+1 >= thumbY && y+inner.Y+1 < thumbY+thumbH {
				st = core.Style{Fg: th.Accent, Bg: th.Panel}
				glyph = "┃"
			}
			ctx.Text(x, inner.Y+1+y, glyph, st, "")
		}
	}
	// The collapsed list ends with "+N more": a click (or Space) expands it.
	if y := v.moreRowY(n); y >= 0 {
		style := core.Style{Fg: th.Muted, Bg: th.Panel, Dim: true}
		if v.hoverMore {
			style = core.Style{Fg: th.Accent, Bg: th.Hover, Bold: true}
		}
		ctx.Fill(core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, core.Style{Bg: style.Bg})
		ctx.Text(inner.X, y, textutil.Truncate(fmt.Sprintf(v.tr("+%d more"), v.hiddenAgents()), inner.W, "…"), style, "")
	}
}

// agentsTitle is the AGENTS title row: the collapse chevron while the list is
// collapsible, the title, the seat count and the working count (the Room
// header's segments) while they fit.
func (v *RoomView) agentsTitle() string {
	title := v.tr(roomAgentsTitle)
	if n := len(v.agentsAll); n > 0 {
		title = fmt.Sprintf("%s %d", title, n)
	}
	if v.snap.Working > 0 {
		title += v.trf(" · ◆ %d working", v.snap.Working)
	}
	if v.agentsCollapsible() {
		if v.agentsExpanded {
			title = "▾ " + title
		} else {
			title = "▸ " + title
		}
	}
	return title
}

// titleRoom is the width the title row may use: the inner width less the +
// button's cell.
func (v *RoomView) titleRoom(n *core.Node) int {
	inner := n.Bounds.Inset(n.Style.Padding)
	if v.opts.OnAddAgents != nil && inner.W >= 3 {
		return inner.W - 2
	}
	return inner.W
}

// scrollAgents moves the window by delta blocks (the wheel): the selection
// stays where it is; the window is clamped to the roster.
func (v *RoomView) scrollAgents(delta int, n *core.Node) {
	if len(v.agentsRows) == 0 || delta == 0 {
		return
	}
	_, visible := v.agentWindow(n)
	if visible <= 0 || len(v.agentsRows) <= visible {
		return
	}
	next := min(max(v.top+delta, 0), len(v.agentsRows)-visible)
	if next != v.top {
		v.top = next
		v.hover = -1
		v.agents.MarkDirty()
	}
}

// agentWindow returns the first drawn block and how many blocks fit under the
// title. A block's last gap line is not needed at the bottom edge, so 15 rows
// fit four blocks (3+1+3+1+3+1+3). The collapsed list keeps its last row for
// "+N more". The selection is scrolled into view when it moves (selectAgent),
// not here: the wheel may leave it off screen.
func (v *RoomView) agentWindow(n *core.Node) (first, visible int) {
	inner := n.Bounds.Inset(n.Style.Padding)
	avail := inner.Bottom() - (inner.Y + 1)
	if v.hiddenAgents() > 0 {
		avail--
	}
	visible = max(0, (avail+1)/roomAgentBlockH)
	if visible <= 0 {
		return 0, 0
	}
	v.agentsVis = visible
	v.top = min(max(v.top, 0), max(0, len(v.agentsRows)-visible))
	return v.top, visible
}

// moreRowY is the screen row of the collapsed list's "+N more" row (-1 while
// expanded or when nothing is hidden): the inner bottom row.
func (v *RoomView) moreRowY(n *core.Node) int {
	if v.hiddenAgents() == 0 {
		return -1
	}
	inner := n.Bounds.Inset(n.Style.Padding)
	if inner.H < 2 {
		return -1
	}
	return inner.Bottom() - 1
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
	for i := 0; i < roomAgentLines && i < r.H; i++ {
		ctx.Fill(core.Rect{X: r.X, Y: r.Y + i, W: r.W, H: 1}, core.Style{Bg: bg})
	}
	border := core.Style{Fg: th.Border, Bg: bg}
	if selected {
		border.Fg = th.Accent
	}
	for i := 0; i < roomAgentLines && i < r.H; i++ {
		ctx.Text(r.X, r.Y+i, "▌", border, "")
	}
	tx, tw := r.X+1, r.W-1
	if tw <= 0 {
		return
	}

	// Line 1: "● working 0:12  name" or "○ idle  name"; the Room host is
	// labelled "room · host". Badges sit right-aligned.
	icon, status, iconColor := v.agentStatus(a)
	clock := ""
	if a.Elapsed != "" {
		clock = " " + a.Elapsed
	}
	name := a.Name
	if a.IsRoom {
		name = v.tr(roomHostLabel)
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
	// The name is the identity (screen audit 2026-12-29): it yields to the
	// badges, and the status word goes before the name is cut - the glyph
	// and the clock still say working or idle. The badges go only when no
	// name fits at all.
	nameRoom := func(lead string) int {
		w := tw - textutil.Width(icon) - textutil.Width(lead)
		if badgeW := textutil.Width(badges); badgeW > 0 && w-badgeW-1 >= 4 {
			w -= badgeW + 1
		}
		return w
	}
	lead := " " + status + clock + "  "
	if status != "" && textutil.Width(name) > nameRoom(lead) {
		lead = clock + "  "
	}
	x0 := ctx.Text(tx, r.Y, icon, core.Style{Fg: iconColor, Bg: bg, Bold: true}, "")
	x0 = ctx.Text(x0, r.Y, lead, core.Style{Fg: th.Muted, Bg: bg}, "")
	nameW := tx + tw - x0
	if badgeW := textutil.Width(badges); badgeW > 0 {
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

	// Line 2: a failed or unavailable agent says why; otherwise the
	// current tool, "thinking…" for a working agent without one, nothing
	// for an idle one that has not used a tool.
	tool, toolStyle := a.Tool, core.Style{Fg: th.Muted, Bg: bg, Dim: true}
	if tool == "" && a.Status == peers.StatusWorking {
		tool = v.tr(roomThinkingPlaceholder)
	}
	if a.Reason != "" && (a.Status == peers.StatusFailed || a.Status == peers.StatusUnavailable) {
		tool = a.Reason
		toolStyle = core.Style{Fg: th.Danger, Bg: bg}
	}
	if tool != "" {
		ctx.Text(tx, r.Y+1, textutil.Truncate(tool, tw, "…"), toolStyle, "")
	}

	// Line 3: the directory the agent runs in - its name only, no path and
	// no model (owner report 2026-12-29 on a 29-agent Room: "/Users/zhanju ·
	// default model" and "../new/ggai/team-claw · default model" read
	// terribly; the name is what tells agents apart), in the path colour so
	// it reads as a place, not as a second status line.
	if detail := workspaceName(a.Workspace); detail != "" {
		ctx.Text(tx, r.Y+2, textutil.Truncate(detail, tw, "…"), core.Style{Fg: th.Cyan, Bg: bg}, "")
	}
}

// workspaceName is the display name of an agent's workspace: the directory's
// name ("ggcode", "team-claw", "peer-agents-spec"), "~" for the home
// directory, "" for none.
func workspaceName(ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	if home := util.HomeDir(); home != "" && (ws == home || ws == home+"/") {
		return "~"
	}
	c := filepath.Clean(ws)
	if c == "." {
		// "." is the process directory (the Room host's workspace): name it.
		if wd, err := os.Getwd(); err == nil && wd != "" {
			return filepath.Base(wd)
		}
		return "."
	}
	return filepath.Base(c)
}

// agentStatus is the block's glyph, status word and glyph colour.
func (v *RoomView) agentStatus(a AgentRow) (icon, status string, color core.Color) {
	switch a.Status {
	case peers.StatusWorking:
		return "●", v.tr(a.Status), v.theme.Accent
	case peers.StatusFailed:
		return "●", v.tr(a.Status), v.theme.Danger
	case peers.StatusUnavailable:
		return "○", v.tr(a.Status), v.theme.Danger
	}
	if a.Status == "" {
		return "○", v.tr(peers.StatusIdle), v.theme.Muted
	}
	return "○", v.tr(a.Status), v.theme.Muted
}

// agentsEvent tracks the hovered block; a click selects the block and opens it.
// A click on the title row (outside the +) toggles the collapse, one on the
// "+N more" row expands the list.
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
		if over := v.addAt(n, ev.Mouse.X, ev.Mouse.Y); over != v.hoverAdd {
			v.hoverAdd = over
			n.MarkDirty()
		}
		if over := v.titleAt(n, ev.Mouse.X, ev.Mouse.Y); over != v.hoverTitle {
			v.hoverTitle = over
			n.MarkDirty()
		}
		if over := v.moreAt(n, ev.Mouse.X, ev.Mouse.Y); over != v.hoverMore {
			v.hoverMore = over
			n.MarkDirty()
		}
		return true
	case core.MouseLeave:
		if v.hover != -1 || v.hoverAdd || v.hoverTitle || v.hoverMore {
			v.hover = -1
			v.hoverAdd = false
			v.hoverTitle = false
			v.hoverMore = false
			n.MarkDirty()
		}
		return true
	case core.MouseScroll:
		if ev.Mouse.Scroll < 0 {
			v.scrollAgents(-roomAgentWheelStep, n)
		} else {
			v.scrollAgents(roomAgentWheelStep, n)
		}
		return true
	case core.MouseClick:
		if v.addAt(n, ev.Mouse.X, ev.Mouse.Y) {
			if fn := v.opts.OnAddAgents; fn != nil {
				fn()
			}
			return true
		}
		if v.moreAt(n, ev.Mouse.X, ev.Mouse.Y) {
			v.SetAgentsExpanded(true)
			return true
		}
		if v.titleAt(n, ev.Mouse.X, ev.Mouse.Y) {
			v.toggleAgents()
			return true
		}
		if idx := v.agentAt(n, ev.Mouse.X, ev.Mouse.Y); idx >= 0 {
			v.disarmClose()
			v.selectAgent(idx)
			v.openSelected()
			return true
		}
	}
	return false
}

// titleAt reports whether a screen position is on the AGENTS title row outside
// the + button: the collapse toggle's click target while the list is
// collapsible.
func (v *RoomView) titleAt(n *core.Node, x, y int) bool {
	if !v.agentsCollapsible() {
		return false
	}
	inner := n.Bounds.Inset(n.Style.Padding)
	if y != inner.Y || x < inner.X || x >= inner.Right() {
		return false
	}
	return !(v.opts.OnAddAgents != nil && inner.W >= 3 && x >= inner.Right()-1)
}

// moreAt reports whether a screen position is on the "+N more" row.
func (v *RoomView) moreAt(n *core.Node, x, y int) bool {
	row := v.moreRowY(n)
	if row < 0 || y != row {
		return false
	}
	inner := n.Bounds.Inset(n.Style.Padding)
	return x >= inner.X && x < inner.Right()
}

// addAt reports whether a screen position is on the + of the AGENTS title
// row (the add-agents picker's click target).
func (v *RoomView) addAt(n *core.Node, x, y int) bool {
	if v.opts.OnAddAgents == nil {
		return false
	}
	inner := n.Bounds.Inset(n.Style.Padding)
	return inner.W >= 3 && y == inner.Y && x >= inner.Right()-1 && x < inner.Right()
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
	row := y - (inner.Y + 1)
	if row%roomAgentBlockH >= roomAgentLines {
		return -1 // the blank line between agents
	}
	idx := first + row/roomAgentBlockH
	if idx < first || idx >= first+visible || idx >= len(v.agentsRows) {
		return -1
	}
	return idx
}

// roomIsCloseArmKey reports whether ev is the plain "x" that arms or fires the
// close of the selected agent.
func roomIsCloseArmKey(ev *core.KeyEvent) bool {
	return ev.Key == core.KeyRune && ev.Mods&(core.ModCtrl|core.ModAlt) == 0 && strings.EqualFold(string(ev.Rune), "x")
}

// agentsKey handles the list's keys only while it holds the focus: ▲/▼ and j/k
// move the selection, Enter opens, x arms then closes, c catches up, Space
// toggles the collapse. Any other typed character goes to the composer and
// moves the focus there, so typing anywhere in the view always lands in the
// composer. Every key but the arming x cancels a pending close.
func (v *RoomView) agentsKey(n *core.Node, ev *core.KeyEvent) bool {
	if !n.Focused {
		return false
	}
	if !roomIsCloseArmKey(ev) {
		v.disarmClose()
	}
	switch ev.Key {
	case core.KeyUp:
		v.moveSelection(-1)
		return true
	case core.KeyDown:
		v.moveSelection(1)
		return true
	case core.KeyEnter:
		v.flashHint("enter")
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
			v.armOrCloseSelected()
			return true
		case "c":
			v.flashHint("c")
			if fn := v.opts.OnCatchUp; fn != nil {
				fn()
			}
			return true
		case " ":
			if v.agentsCollapsible() {
				v.toggleAgents()
				return true
			}
		}
		if ev.IsText() {
			v.Focus()
			return v.composer.Node.HandleKey(ev)
		}
	}
	return false
}

func (v *RoomView) selectAgent(idx int) {
	if idx < 0 || idx >= len(v.agentsRows) {
		return
	}
	if v.sel != idx {
		v.sel = idx
		// Keep the moved selection in view (the wheel may have scrolled the
		// window away from it).
		if visible := max(v.agentsVis, 1); idx < v.top {
			v.top = idx
		} else if idx >= v.top+visible {
			v.top = idx - visible + 1
		}
	}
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

// --- Close arm (x twice) ---------------------------------------------------------

// armOrCloseSelected is the list's x: the first press arms the close of the
// selected agent and shows the notice in the strip; a second press on the same
// agent within roomCloseArmTTL fires OnCloseAgent.
func (v *RoomView) armOrCloseSelected() {
	name := v.SelectedAgent()
	if name == "" {
		return
	}
	if v.armedName == name && time.Now().Before(v.armedUntil) {
		v.disarmClose()
		if fn := v.opts.OnCloseAgent; fn != nil {
			fn(name)
		}
		// The block leaves the list: say which agent the x closed.
		v.showClosed(name)
		v.flashHint("x")
		return
	}
	v.armClose(name)
	v.flashHint("x")
}

// showClosed keeps "Closed name" in the strip for roomCloseDoneTTL.
func (v *RoomView) showClosed(name string) {
	v.copiedURL = ""
	v.closedName, v.closedUntil = name, time.Now().Add(roomCloseDoneTTL)
	v.refreshStrip()
	v.armNotice(roomCloseDoneTTL)
}

// showCopied keeps "Copied <url>" in the strip for roomCloseDoneTTL: the
// feedback a link click gives, where the transcript's status line would.
func (v *RoomView) showCopied(url string) {
	v.closedName, v.closedUntil = "", time.Time{}
	v.copiedURL = url
	v.refreshStrip()
	v.armNotice(roomCloseDoneTTL)
}

// armNotice schedules the strip notice's expiry on the UI thread.
func (v *RoomView) armNotice(d time.Duration) {
	if v.app == nil {
		return
	}
	if v.noticeTimer != nil {
		v.noticeTimer.Stop()
	}
	v.noticeTimer = time.AfterFunc(d, func() {
		v.app.Post(v.clearNotice)
	})
}

// clearNotice drops the strip's transient notice ("Closed name" / "Copied
// url"): its timer, or the next x.
func (v *RoomView) clearNotice() {
	if v.noticeTimer != nil {
		v.noticeTimer.Stop()
		v.noticeTimer = nil
	}
	v.closedName, v.closedUntil, v.copiedURL = "", time.Time{}, ""
	v.stripNotice = ""
	v.refreshStrip()
}

// armClose arms the close of name for roomCloseArmTTL and schedules the
// disarm on the UI thread.
func (v *RoomView) armClose(name string) {
	v.clearNotice()
	if v.armTimer != nil {
		v.armTimer.Stop()
	}
	v.armedName = name
	v.armedUntil = time.Now().Add(roomCloseArmTTL)
	v.armGen++
	gen := v.armGen
	v.refreshStrip()
	if v.app != nil {
		v.armTimer = time.AfterFunc(roomCloseArmTTL, func() {
			v.app.Post(func() {
				if v.armGen == gen {
					v.disarmClose()
				}
			})
		})
	}
}

// disarmClose cancels a pending close (any other key, a click, the timeout).
func (v *RoomView) disarmClose() {
	if v.armedName == "" {
		return
	}
	if v.armTimer != nil {
		v.armTimer.Stop()
		v.armTimer = nil
	}
	v.armedName, v.armedUntil = "", time.Time{}
	v.armGen++
	v.refreshStrip()
}

// --- Frame keys ------------------------------------------------------------------

// key is the frame's own handler: Tab (and Shift+Tab) toggle the focus between
// the composer and the AGENTS list (unless the composer's mention strip claims
// Tab first), Alt+R / Alt+B toggle panels, PgUp/PgDn page the stream. Nothing
// else is claimed here, so keys bubble from the focused widget.
func (v *RoomView) key(ev *core.KeyEvent) bool {
	v.disarmClose()
	// Alt+N opens the add-agents picker (Alt+A is the agents panel's).
	if ev.Key == core.KeyRune && ev.Mods == core.ModAlt && ev.Rune == 'n' {
		if fn := v.opts.OnAddAgents; fn != nil {
			fn()
			return true
		}
	}
	// Alt+R toggles Room / last panel; Alt+B opens the Board.
	if ev.Key == core.KeyRune && ev.Mods == core.ModAlt && (ev.Rune == 'r' || ev.Rune == 'b') {
		if ev.Rune == 'b' {
			v.flashHint("alt+b")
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
	// Alt+Q turns the inbox mode on while cards wait (the composer keeps the
	// focus and its key hook routes the navigation keys to the inbox; the
	// chord ends the mode again) - a free chord: the shell's Alt+arrows are
	// bound to session cycling and never reach the Room.
	if roomIsInboxChord(ev) && len(v.inboxCards) > 0 {
		v.inboxEnter()
		return true
	}
	switch ev.Key {
	case core.KeyTab, core.KeyBacktab:
		if v.app == nil {
			return false
		}
		v.flashHint("tab")
		if v.app.Focused() == v.agents {
			v.Focus()
		} else {
			v.app.Focus(v.agents)
			// The list shows at once what Tab picked: the first block when
			// nothing is selected yet. The keyboard highlight is the mouse
			// hover's (same background) plus the accent bar and the bold name.
			if v.sel < 0 && len(v.agentsRows) > 0 {
				v.selectAgent(0)
			}
		}
		return true
	case core.KeyPgUp, core.KeyPgDn:
		return v.scrollStream(ev.Key == core.KeyPgDn)
	}
	return false
}

// scrollStream pages the stream (PgUp/PgDn) when it has more rows than fit;
// it reports whether the key was claimed.
func (v *RoomView) scrollStream(down bool) bool {
	if v.stream == nil || v.stream.MaxOffset() <= 0 {
		return false
	}
	page := v.stream.Node.Bounds.Inset(v.stream.Node.Style.Padding).H - 1
	if page < 1 {
		page = 10
	}
	if down {
		v.stream.ScrollBy(page)
	} else {
		v.stream.ScrollBy(-page)
	}
	v.syncBackToBottom()
	return true
}

// --- @mention strip --------------------------------------------------------------

// roomMentionAt returns the index of the "@" whose partial word ends the text
// (the "@" must sit at a word start), or ok=false when the text does not end
// in an @mention.
func roomMentionAt(text string) (at int, ok bool) {
	at = strings.LastIndex(text, "@")
	if at < 0 {
		return 0, false
	}
	if at > 0 {
		prev, _ := utf8.DecodeLastRuneInString(text[:at])
		if !isRoomSpace(prev) {
			return 0, false
		}
	}
	for _, r := range text[at+1:] {
		if isRoomSpace(r) {
			return 0, false
		}
	}
	return at, true
}

// mentionCandidates lists the names matching the typed text (both compared
// case-insensitively): the agents (Room host first, as the sidebar lists
// them), then "human" and "all", ranked by mentionRank - prefixes first,
// then substrings, then subsequences - and in roster order within a rank.
// Owner report 2027-01-01: the list used to hold prefixes only, so "lanchat"
// found neither "ggcode-lanchat" nor "lan-chat-from-..." unless typed from the
// first letter.
func (v *RoomView) mentionCandidates(prefix string) []string {
	prefix = strings.ToLower(prefix)
	seen := make(map[string]bool, len(v.agentsRows)+2)
	type match struct {
		name string
		rank int
	}
	found := make([]match, 0, len(v.agentsRows)+2)
	add := func(name string) {
		if seen[name] {
			return
		}
		rank := mentionRank(name, prefix)
		if rank < 0 {
			return
		}
		seen[name] = true
		found = append(found, match{name, rank})
	}
	for _, a := range v.agentsRows {
		add(a.Name)
	}
	add("human")
	add("all")
	sort.SliceStable(found, func(i, j int) bool { return found[i].rank < found[j].rank })
	out := make([]string, len(found))
	for i, m := range found {
		out[i] = m.name
	}
	return out
}

// mentionRank reports how a name matches the typed mention text: 0 a prefix,
// 1 a substring, 2 a subsequence (its characters in order, not necessarily
// adjacent), -1 no match. Every character is literal - "_", "-" and "&"
// included - so "n-ch" hits "lan-chat-..." as a substring while "lanchat"
// reaches it only as a subsequence.
func mentionRank(name, prefix string) int {
	if prefix == "" {
		return 0
	}
	low := strings.ToLower(name)
	switch {
	case strings.HasPrefix(low, prefix):
		return 0
	case strings.Contains(low, prefix):
		return 1
	case isSubsequence(low, prefix):
		return 2
	}
	return -1
}

// isSubsequence reports whether every rune of sub appears in s in order.
func isSubsequence(s, sub string) bool {
	want := []rune(sub)
	if len(want) == 0 {
		return true
	}
	i := 0
	for _, r := range s {
		if r != want[i] {
			continue
		}
		if i++; i == len(want) {
			return true
		}
	}
	return false
}

// narrowMentionMatches keeps the names of a list built for a shorter text
// that still match the text typed on (mentionRank), keeping the highlighted
// one at its place among the survivors: it returns the kept names and the
// highlighted index (0 when the highlighted name dropped out).
func narrowMentionMatches(matches []string, prefix string, idx int) ([]string, int) {
	kept := make([]string, 0, len(matches))
	at := 0
	for i, name := range matches {
		if mentionRank(name, prefix) < 0 {
			continue
		}
		if i == idx {
			at = len(kept)
		}
		kept = append(kept, name)
	}
	return kept, at
}

// recomputeMention refreshes the mention state from the composer text and
// reports whether the strip is shown. The text must end with an "@" at a word
// start plus a partial name. A list built for a shorter prefix survives while
// the human types on (narrowed to the new prefix) or after the keys wrote one
// of its matches, so Tab keeps cycling through the siblings.
func (v *RoomView) recomputeMention() bool {
	m := &v.mention
	text := v.composer.Value()
	at, ok := roomMentionAt(text)
	if !ok {
		m.active = false
		v.refreshStrip()
		return false
	}
	base, prefix := text[:at+1], strings.ToLower(text[at+1:])
	switch {
	case m.holding(text) && m.base == base:
		// The composer shows the highlighted match (Tab / ▲▼ wrote it).
	case m.active && m.base == base && strings.HasPrefix(prefix, m.prefix):
		// The human typed on: narrow the list with the same rule it was built
		// by, keeping the highlight when the selected name still matches.
		kept, idx := narrowMentionMatches(m.matches, prefix, m.idx)
		m.matches, m.idx, m.prefix, m.active = kept, idx, prefix, len(kept) > 0
	default:
		if m.dismissedText == text {
			// Esc closed the strip for exactly this text; any edit reopens it.
			m.active = false
			break
		}
		m.base, m.prefix = base, prefix
		m.matches = v.mentionCandidates(prefix)
		m.idx, m.active, m.dismissedText = 0, len(m.matches) > 0, ""
	}
	v.refreshStrip()
	return m.active
}

// completeMention finishes the @mention at the end of the composer with a
// matching name (agents first, then "human"/"all"): the first Tab writes the
// highlighted match, the following ones cycle forward, Shift+Tab backward. It
// reports whether a mention was completed.
func (v *RoomView) completeMention(backward bool) bool {
	if !v.recomputeMention() {
		return false
	}
	m := &v.mention
	if m.holding(v.composer.Value()) {
		if backward {
			m.idx--
		} else {
			m.idx++
		}
	} else if backward {
		m.idx--
	}
	n := len(m.matches)
	m.idx = ((m.idx % n) + n) % n
	v.writeMention()
	return true
}

// moveMention moves the highlight by delta (wrapping) and writes the match.
func (v *RoomView) moveMention(delta int) {
	m := &v.mention
	if !m.active || len(m.matches) == 0 {
		return
	}
	n := len(m.matches)
	m.idx = ((m.idx+delta)%n + n) % n
	v.writeMention()
}

// writeMention puts the highlighted match after the "@" (no trailing space, so
// the cycle can continue).
func (v *RoomView) writeMention() {
	m := &v.mention
	v.composer.SetValue(m.base + m.matches[m.idx])
	v.refreshStrip()
}

// acceptMention completes the highlighted mention with a trailing space, which
// closes the strip, instead of submitting.
func (v *RoomView) acceptMention() {
	m := &v.mention
	if !m.active || len(m.matches) == 0 {
		return
	}
	v.composer.SetValue(m.base + m.matches[m.idx] + " ")
	v.recomputeMention()
}

// recomputeSlash refreshes the command completion for the composer text:
// the host's suggestions (OnSlashSuggest) while the text starts with "/"
// and no mention is being typed; Esc's dismissal holds for that text. The
// highlighted entry survives a refresh (the roster may change the list).
func (v *RoomView) recomputeSlash() bool {
	if v.opts.OnSlashSuggest == nil || v.composer == nil {
		v.slash.active = false
		v.refreshStrip()
		return false
	}
	text := v.composer.Value()
	if !strings.HasPrefix(text, "/") || text == v.slash.dismissedText || v.mention.active {
		v.slash.active = false
		v.refreshStrip()
		return false
	}
	matches := v.opts.OnSlashSuggest(text)
	if len(matches) == 0 {
		v.slash.active = false
		v.refreshStrip()
		return false
	}
	sel := ""
	if v.slash.active && v.slash.idx >= 0 && v.slash.idx < len(v.slash.matches) {
		sel = v.slash.matches[v.slash.idx].Name
	}
	v.slash.matches = matches
	v.slash.idx = 0
	for i, m := range matches {
		if m.Name == sel {
			v.slash.idx = i
			break
		}
	}
	v.slash.active = true
	v.refreshStrip()
	return true
}

// slashKey handles the composer keys the strip claims while the command
// completion is shown: ▲/▼ move the highlight, Tab applies it (Esc closes
// it for that text; Enter submits the typed text as it is, like the shell).
func (v *RoomView) slashKey(ev *core.KeyEvent) bool {
	switch ev.Key {
	case core.KeyUp, core.KeyDown, core.KeyTab, core.KeyEsc:
	default:
		return false
	}
	if !v.recomputeSlash() {
		return false
	}
	switch ev.Key {
	case core.KeyUp:
		v.slash.idx = (v.slash.idx - 1 + len(v.slash.matches)) % len(v.slash.matches)
	case core.KeyDown:
		v.slash.idx = (v.slash.idx + 1) % len(v.slash.matches)
	case core.KeyTab:
		if ev.Mods != 0 {
			return false
		}
		v.composer.SetValue(v.slash.matches[v.slash.idx].Name)
		v.composer.Node.MarkDirty()
		v.recomputeSlash()
	case core.KeyEsc:
		v.slash.active = false
		v.slash.dismissedText = v.composer.Value()
		v.refreshStrip()
	}
	v.strip.MarkDirty()
	if v.app != nil {
		v.app.RequestRender()
	}
	return true
}

// dismissMention closes the strip (Esc) and keeps the typed text; the strip
// stays closed for that exact text and reopens once the text changes.
func (v *RoomView) dismissMention() {
	v.mention.active = false
	v.mention.dismissedText = v.composer.Value()
	v.refreshStrip()
}

// mentionKey handles the composer keys the strip claims while a mention is
// open: ▲/▼ move the highlight, Tab/Shift+Tab cycle, Enter completes instead
// of submitting (Shift+Enter still inserts a newline), Esc closes.
func (v *RoomView) mentionKey(ev *core.KeyEvent) bool {
	switch ev.Key {
	case core.KeyUp, core.KeyDown, core.KeyTab, core.KeyBacktab, core.KeyEnter, core.KeyEsc:
	default:
		return false
	}
	if !v.recomputeMention() {
		return false
	}
	switch ev.Key {
	case core.KeyUp:
		v.moveMention(-1)
	case core.KeyDown:
		v.moveMention(1)
	case core.KeyTab, core.KeyBacktab:
		v.completeMention(ev.Key == core.KeyBacktab)
	case core.KeyEnter:
		if ev.Mods&(core.ModShift|core.ModAlt|core.ModCtrl) != 0 {
			return false // Shift+Enter keeps inserting a newline
		}
		v.acceptMention()
	case core.KeyEsc:
		v.dismissMention()
	}
	return true
}

func isRoomSpace(r rune) bool { return r == ' ' || r == '\n' || r == '\t' }

// buildStrip adds the one-line strip between the stream and the composer: the
// @mention candidates while one is being typed, or the pending-close notice.
// Its height is 0 while there is nothing to show.
func (v *RoomView) buildStrip(root *core.Node) {
	s := core.NewNode("tui2.room.strip")
	s.Style.Height = core.Px(0)
	s.Style.FlexShrink = 0
	s.Style.Padding = core.Insets{Left: 1, Right: 1}
	s.DrawFunc = v.drawStrip
	root.AddChild(s)
	v.strip = s
}

// refreshStrip shows the strip while a mention is open or a close is armed
// and hides it otherwise; a height change relayouts the frame.
func (v *RoomView) refreshStrip() {
	if v.strip == nil {
		return
	}
	h := 0
	if v.mention.active || v.slash.active || v.armedName != "" || v.closedName != "" || v.copiedURL != "" || v.stripNotice != "" || len(v.pendingImages) > 0 {
		h = 1
	}
	if h == 0 && v.stripH == 0 {
		return
	}
	v.stripH = h
	v.strip.Style.Height = core.Px(h)
	v.strip.MarkDirty()
	// The inbox's height cap counts the strip's row.
	v.inboxFixedChanged()
}

// drawStrip paints the strip: the pending-close notice first (warning
// colour), else the "Closed name" / "Copied url" notice, else the "@name"
// candidates with the highlighted one in the accent colour and the key hint
// right-aligned when it fits.
func (v *RoomView) drawStrip(n *core.Node, ctx *core.DrawContext) {
	th := v.theme
	if n.Bounds.W <= 0 || n.Bounds.H <= 0 {
		return
	}
	ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	x, right := n.Bounds.X+1, n.Bounds.Right()-1
	w := right - x
	if w <= 0 {
		return
	}
	y := n.Bounds.Y
	if v.armedName != "" || v.closedName != "" {
		text, style := v.trf(roomCloseDoneNotice, v.closedName), core.Style{Fg: th.Text, Bg: th.Panel}
		if v.armedName != "" {
			text, style = v.trf(roomCloseArmNotice, v.armedName), core.Style{Fg: th.Warning, Bold: true, Bg: th.Panel}
		}
		ctx.Text(x, y, textutil.Truncate(text, w, "…"), style, "")
		return
	}
	if v.copiedURL != "" {
		ctx.Text(x, y, textutil.Truncate(v.trf("Copied %s", v.copiedURL), w, "…"), core.Style{Fg: th.Success, Bg: th.Panel}, "")
		return
	}
	if v.stripNotice != "" {
		ctx.Text(x, y, textutil.Truncate(v.stripNotice, w, "…"), core.Style{Fg: th.Warning, Bold: true, Bg: th.Panel}, "")
		return
	}
	if len(v.pendingImages) > 0 {
		// The pasted images waiting for the post (room_view_images.go).
		line := v.trf(roomImagesPendingLine, len(v.pendingImages))
		ctx.Text(x, y, textutil.Truncate(line, w, "…"), core.Style{Fg: th.Accent, Bg: th.Panel}, "")
		return
	}
	if v.slash.active && len(v.slash.matches) > 0 {
		s := v.slash
		line := "\u25b8 " + s.matches[s.idx].Name + "  " + s.matches[s.idx].Desc
		if len(s.matches) > 1 {
			line += fmt.Sprintf("  (%d/%d \u00b7 \u2191\u2193 \u00b7 tab)", s.idx+1, len(s.matches))
		} else {
			line += "  (tab)"
		}
		ctx.Text(x, y, textutil.Truncate(line, w, "\u2026"), core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}, "")
		return
	}
	m := v.mention
	if !m.active || len(m.matches) == 0 {
		return
	}
	avail := w
	hint := v.tr(roomMentionHint)
	hintW := textutil.Width(hint)
	if hintW > 0 && hintW+2 <= w {
		avail = w - hintW - 2
		v.drawHint(ctx, right, y, hint)
	}
	cx := x
	for i, name := range m.matches {
		if avail <= 0 {
			break
		}
		full := "@" + name
		label := textutil.Truncate(full, avail, "…")
		style := core.Style{Fg: th.Muted, Bg: th.Panel}
		if i == m.idx {
			style = core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}
		}
		cx = ctx.Text(cx, y, label, style, "")
		if textutil.Width(label) < textutil.Width(full) {
			break
		}
		avail -= textutil.Width(label) + 2
		cx += 2
	}
}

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
		Placeholder:  v.tr(roomComposerPlaceholder),
		MinLines:     1,
		MaxLines:     4,
		EnterSubmits: true,
		OnChange: func(s string) {
			// A composer emptied by hand is no longer a card's answer.
			if strings.TrimSpace(s) == "" {
				v.replyTarget = 0
			}
			v.recomputeMention()
			v.recomputeSlash()
			// The inbox's height cap counts the composer's rows (syncHeight ran
			// just before OnChange): a composer that grew re-plans it.
			v.inboxFixedChanged()
		},
		OnSubmit: v.submit,
	})
	v.composer.Node.Style.FlexGrow = 1
	v.composer.Node.Style.FlexShrink = 1
	wrap.AddChild(v.composer.Node)

	// The focused textarea claims ▲/▼, Enter, Esc and Tab before they bubble
	// to the frame (Enter goes through OnSubmit inside its own handler), so
	// the mention strip hooks them here. Any key typed in the composer also
	// cancels a pending close.
	orig := v.composer.Node.KeyFunc
	v.composer.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		v.disarmClose()
		// The inbox mode claims the navigation keys first (room_view_inbox.go).
		if v.inboxKey(ev) {
			return true
		}
		if v.paletteKey(ev) {
			return true
		}
		if v.imageKey(ev) {
			return true
		}
		if v.mentionKey(ev) {
			return true
		}
		if v.slashKey(ev) {
			return true
		}
		return orig(n, ev)
	}
}

// paletteKey is Ctrl+P in the Room: the composer becomes a "/" with the
// command strip listing the Room's commands - the panels' Ctrl+P opens their
// command palette, and the chord used to do nothing on the Room (UX journey
// 2026-12-29). Typing continues to filter; Tab completes; Esc closes.
func (v *RoomView) paletteKey(ev *core.KeyEvent) bool {
	if ev.Key != core.KeyRune || ev.Mods&core.ModCtrl == 0 || ev.Mods&(core.ModAlt|core.ModShift) != 0 || (ev.Rune != 'p' && ev.Rune != 'P') {
		return false
	}
	if v.composer == nil {
		return false
	}
	if strings.TrimSpace(v.composer.Value()) == "" {
		v.composer.SetValue("/")
	}
	v.slash.dismissedText = ""
	v.composer.Node.MarkDirty()
	v.Focus()
	v.recomputeSlash()
	return true
}

// submit clears the composer and hands the text to OnSay (blank input is
// dropped, matching the Shell's Submit). Either way Enter returns the stream
// to its newest row at once (owner report 2027-01-01: 输入框回车自动滚动到底部):
// the sent message lands in view when the host's snapshot arrives, and
// Enter on an empty composer is the keyboard way back to the bottom. The
// jump comes first so a host that refreshes inside OnSay finds the list
// following again.
func (v *RoomView) submit(text string) {
	// Read the target before Clear: the empty composer is no longer an answer.
	target := v.replyTarget
	v.replyTarget = 0
	images := v.takePendingImages()
	v.composer.Clear()
	v.recomputeMention()
	v.backToLatest()
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return
	}
	// An answer prefilled by the inbox is threaded under the card's row so
	// the seat sees what it answers; the host falls back to a plain post.
	// With pasted images it goes as a plain post carrying them (the host's
	// reply path takes text only): the seat is mentioned, so it still wakes.
	if target != 0 && v.opts.OnReply != nil && len(images) == 0 {
		v.opts.OnReply(text, target)
		return
	}
	if len(images) > 0 && v.opts.OnSayImages != nil {
		v.opts.OnSayImages(text, images)
		return
	}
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
		// The guard meter wins: the hint takes what is left of the line, kept
		// whole segments at a time, and goes when the first one does not fit.
		left := v.guardText()
		leftW := textutil.Width(left)
		hint := v.tr(roomStatusHint)
		if hintW := textutil.Width(hint); hintW > w-leftW-2 {
			hint = roomHintFit(hint, w-leftW-2)
		}
		style := core.Style{Fg: th.Text, Bg: th.Panel}
		if v.snap.GuardTripped {
			style = core.Style{Fg: th.Warning, Bold: true, Bg: th.Panel}
		}
		if leftW > 0 {
			ctx.Text(x, y, textutil.Truncate(left, w, "…"), style, "")
		}
		if hint != "" {
			v.drawHint(ctx, right, y, hint)
		}
	}
	root.AddChild(bar)
	v.status = bar
}

// guardText is the guard meter: "guard ▮▮▮▮▯▯ 4/6" (filled = streak, total =
// limit), or the human-input-needed notice once the guard tripped.
func (v *RoomView) guardText() string {
	s := v.snap
	if s.GuardLimit <= 0 {
		// The guard is off (the default): no meter, nothing to lift.
		return ""
	}
	if s.GuardTripped {
		return v.tr(roomGuardTrippedText)
	}
	limit := max(0, s.GuardLimit)
	filled := min(max(0, s.GuardStreak), limit)
	// Scale a very large limit onto the shown blocks so the bar stays one line.
	shown := limit
	if shown > roomMaxGuardBlocks {
		shown = roomMaxGuardBlocks
		filled = filled * shown / limit
	}
	// "guard" is the meter's label, left as is (not a catalog key).
	return "guard " + strings.Repeat("▮", filled) + strings.Repeat("▯", shown-filled) +
		fmt.Sprintf(" %d/%d", s.GuardStreak, s.GuardLimit)
}

package tui2

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
)

// --- Cards to the human: the inbox ----------------------------------------------
//
// Owner clarification 2027-01-01 ("@human 的需求实际是 room say 工具其实需要结构化的对人类用户的输出，
// 方便渲染成卡片"): a seat's room_say may carry a `card` (peers.RoomCard) - a
// structured question / decision / report for the human. The Room view pins
// every card that waits for the human in an inbox between the stream and the
// composer, "awaiting your reply (N)": one line per card (sender, a kind
// marker, the title, the deadline), the selected card's body as markdown and
// its asks with numbered options. It takes no space while nothing waits.
//
// Nothing clears the inbox but the human: Enter on a card (or a click on an
// option) prefills "@<sender> <option>" in the composer, threads the post
// under the card's row and removes that card; "d" or the Dismiss button
// clears all; and the human's own later post that answers a card (in_reply_to
// = the card's row) or addresses its sender trims it too. A card also leaves
// on the seat's side of the lifecycle (owner ask 2027-01-02 - the inbox only
// grew): the asker closes it (room_say with close_card: CardResolved on the
// row), a chat reply archives it (a plain human post after the card, then the
// asker's next post), or its deadline passes (a machine-readable one, checked
// at every sync and refresh). New cards still accumulate while none of that
// happens, and the inbox never hides on its own while N > 0.
//
// Keys: the composer keeps the focus. Alt+Q turns the inbox mode on (a free
// chord: the shell binds Alt+arrows to session cycling and would swallow
// them before the Room saw them): while it is on, the composer's key hook
// routes up/down (j/k) to the card selection, left/right to the chosen
// option, Enter to the answer, "d" to dismiss-all and Esc / Alt+Q back to
// the composer; any other typed character ends the mode and is typed. A
// click needs no chord: a click on an option answers with it, a click on a
// card shows its detail. The inbox node itself is never focusable, so a
// click never moves the keyboard.

const (
	// roomInboxTitle is the inbox's head line; %d is the number of cards.
	roomInboxTitle = "Awaiting your reply (%d)"
	// roomInboxDismissLabel is the Dismiss button on the head line.
	roomInboxDismissLabel = "Dismiss all"
	// roomInboxHint sits on the head line while the composer holds the keys;
	// roomInboxFocusHint replaces it while the inbox does.
	roomInboxHint      = "Alt+Q inbox · click an option to answer"
	roomInboxFocusHint = "↑↓ card · ←→ option · enter reply · d dismiss all · Alt+Q back"

	// The inbox yields most of the screen to the stream: at most this many
	// card lines (a window around the selection), body lines and ask lines.
	roomInboxCardsMax     = 8
	roomInboxBodyMaxLines = 8
	roomInboxAsksMaxLines = 8
	// roomInboxSenderMax caps a card line's sender so a long seat name still
	// leaves room for the title; the title column starts at the same cell
	// for every card (roomInboxTitleX).
	roomInboxSenderMax = 18
	// roomInboxAskIndent / roomInboxOptionIndent are the asks' left edges
	// inside the inbox's content (cells): the question, then its options.
	roomInboxAskIndent    = 2
	roomInboxOptionIndent = 4
	roomInboxOptionGap    = 3
)

// roomInboxCard is one pending card: the Room row it came from (its id is the
// reply target), the seat that posted it, the card itself and whether the
// seat closed it (RoomRow.CardResolved).
type roomInboxCard struct {
	key      string
	id       int64
	from     string
	card     *peers.RoomCard
	at       time.Time // the card post's time: a relative deadline counts from it
	resolved bool
}

// roomInboxBody is a card body's rendered markdown, cached per card key like
// the stream's row bodies: the text it was built for, its parts and the node
// they draw through (a clipping wrapper, since a long body is cut at
// roomInboxBodyMaxLines).
type roomInboxBody struct {
	text  string
	parts []mdPart
	node  *core.Node
}

// roomInboxRun is one styled piece of the asks section: a question line or an
// option label (opt >= 0), placed relative to the detail's top-left (the
// asks' first line is y = bodyH).
type roomInboxRun struct {
	x, y   int
	text   string
	ask    int
	opt    int // -1 for a question line
	chosen bool
}

// roomInboxPlan is the inbox's layout at one width: which cards show (a
// window of v.inboxCards, newest last), where each starts, the selected
// card's body height, the asks' runs, where the Dismiss button sits, and the
// total height. Rebuilt whenever the width, the cards, the selection or the
// chosen option change (inboxVer).
type roomInboxPlan struct {
	w        int
	version  int
	shown    []int      // indices into v.inboxCards, display order
	tops     []int      // per shown card: the line of its first row
	lines    [][]string // per shown card: its wrapped title lines
	deadline []string   // per shown card: the deadline on its first line ("" = none)
	detailY  int        // the line the detail (body + asks) starts at; -1 when there is none
	bodyH    int
	runs     []roomInboxRun
	askH     int
	dismissX int // -1 when the button does not fit
	dismissW int
	total    int
}

// buildInbox adds the inbox between the stream and the strip: zero height and
// hidden while no card waits. Never focusable - the composer keeps the focus
// and its key hook routes the inbox mode's keys (inboxKey), so a click on the
// inbox never moves the keyboard.
func (v *RoomView) buildInbox(root *core.Node) {
	n := core.NewNode("tui2.room.inbox")
	n.Style.Height = core.Px(0)
	n.Style.FlexShrink = 0
	n.Style.Padding = core.Insets{Left: 1, Right: 1}
	n.Visible = false
	n.Focusable = false
	n.DrawFunc = v.drawInbox
	n.EventFunc = v.inboxEvent
	// The plan is measured at the content width. The first layout (and a
	// resize) re-measures: the new height is applied by the NEXT frame - a
	// dirty mark made inside the layout pass is cleared before that frame,
	// so the re-plan is posted instead of run here.
	n.OnLayoutFunc = func(n *core.Node) {
		w := roomInboxContentW(n)
		if w > 0 && w != v.inboxW {
			v.inboxW = w
			if v.app != nil {
				v.app.Post(v.refreshInbox)
			}
		}
	}
	root.AddChild(n)
	v.inbox = n
}

// roomInboxContentW is the inbox's width inside its padding.
func roomInboxContentW(n *core.Node) int {
	return max(0, n.Bounds.W-n.Style.Padding.Left-n.Style.Padding.Right)
}

// --- State -----------------------------------------------------------------------

// roomInboxKey identifies a card row across snapshots: its id, or its content
// for rows the host made up without one.
func roomInboxKey(m RoomRow) string {
	if m.ID != 0 {
		return "id:" + strconv.FormatInt(m.ID, 10)
	}
	return "row:" + m.From + "\x00" + m.Card.Title + "\x00" + m.Text
}

// roomRowIsCard reports whether a stream row is a seat's card to the human: a
// seat post (roomRowIsMarkdown's rule) that carries a card.
func roomRowIsCard(m RoomRow) bool { return m.Card != nil && roomRowIsMarkdown(m) }

// roomRowIsHuman reports whether a row is the human's own post (the local
// human, or a remote human relayed from the LAN).
func roomRowIsHuman(m RoomRow) bool {
	return m.From == peers.Human || strings.HasSuffix(m.From, peers.RemoteSep+peers.Human)
}

// roomInboxAnswered reports whether the card that sits at row index cardAt is
// done waiting - the trim rule that works from every surface (a reply typed in
// the TUI, the WebUI, the phone or IM) and from a replay of the same rows:
//
//   - its author closed it (room_say with close_card, CardResolved);
//   - a later human row replies to the card's row (InReplyTo) or mentions the
//     card's sender;
//   - a chat reply archived it (owner ask 2027-01-02): a plain human post after
//     the card, then the asker's next post after that - any post by the sender,
//     a threaded reply or a new card, but never the card post itself. The
//     human's words alone keep the card (the answer may still come); another
//     seat's post is not the asker's confirmation.
func roomInboxAnswered(rows []RoomRow, cardAt int, c roomInboxCard) bool {
	if c.resolved {
		return true
	}
	heard := false // the human posted in the Room after the card
	for j := cardAt + 1; j < len(rows); j++ {
		m := rows[j]
		if roomRowIsHuman(m) {
			if c.id != 0 && m.InReplyTo == c.id {
				return true
			}
			for _, n := range peers.ParseMentions(m.Text) {
				if strings.EqualFold(n, c.from) {
					return true
				}
			}
			heard = heard || m.Kind == peers.KindPost
			continue
		}
		if heard && m.Kind == peers.KindPost && strings.EqualFold(m.From, c.from) {
			return true
		}
	}
	return false
}

// roomInboxNow is the clock the inbox reads a deadline against; tests pin it.
var roomInboxNow = time.Now

// roomInboxExpired reports whether the card's deadline passed at now. The
// deadline is read at the card's post time (its row's At) so a relative form
// ("in 2h") counts from the post - read at the clock it would never expire -
// and a time of day belongs to the post's day; a row without a time counts
// from now. Only a machine-readable deadline expires (peers.RoomCard.
// DeadlineTime); free text like "Fri" never does.
func roomInboxExpired(c roomInboxCard, now time.Time) bool {
	anchor := c.at
	if anchor.IsZero() {
		anchor = now
	}
	t, ok := c.card.DeadlineTime(anchor)
	return ok && !now.Before(t)
}

// syncInbox folds the new snapshot into the inbox: card rows never seen
// before join as pending cards (unless the snapshot already shows them done
// waiting), pending cards that are done waiting since - answered, closed by
// their author, archived by a chat reply (roomInboxAnswered) - are trimmed,
// and the selection stays on its card. Rows the window no longer carries are
// forgotten, so a card is never added twice and a dismissed one never
// returns.
func (v *RoomView) syncInbox() {
	rows := v.snap.Messages
	pos := map[string]int{}
	for i, m := range rows {
		if roomRowIsCard(m) {
			pos[roomInboxKey(m)] = i
		}
	}
	prevSel := ""
	if v.inboxSel >= 0 && v.inboxSel < len(v.inboxCards) {
		prevSel = v.inboxCards[v.inboxSel].key
	}
	kept := make([]roomInboxCard, 0, len(v.inboxCards)+len(pos))
	for _, c := range v.inboxCards {
		if i, ok := pos[c.key]; ok {
			// The row carries the card's current state: its author may have
			// closed it since the view first saw it.
			c.resolved = rows[i].CardResolved
			if roomInboxAnswered(rows, i, c) {
				continue
			}
		}
		kept = append(kept, c)
	}
	seen := map[string]bool{}
	for i, m := range rows {
		if !roomRowIsCard(m) {
			continue
		}
		k := roomInboxKey(m)
		seen[k] = true
		if v.inboxSeen[k] {
			continue
		}
		c := roomInboxCard{key: k, id: m.ID, from: m.From, card: m.Card, at: m.At, resolved: m.CardResolved}
		if roomInboxAnswered(rows, i, c) {
			continue // answered before the view ever showed it
		}
		kept = append(kept, c)
	}
	v.inboxCards = kept
	v.inboxSeen = seen
	if v.inboxHover >= len(kept) {
		v.inboxHover = -1
	}
	v.inboxSel = -1
	for i := range kept {
		if kept[i].key == prevSel {
			v.inboxSel = i
			break
		}
	}
	if v.inboxSel < 0 {
		// Nothing selected (or the selected card is gone): the newest card.
		v.inboxOpt = -1
		if len(kept) > 0 {
			v.inboxSel = len(kept) - 1
		}
	}
}

// refreshInbox re-plans the inbox at the known width and applies its height
// and visibility; an empty inbox takes no space and hands the keys back to
// the composer.
func (v *RoomView) refreshInbox() {
	if v.inbox == nil {
		return
	}
	v.expireInbox(roomInboxNow())
	v.inboxVer++
	if len(v.inboxCards) == 0 {
		v.inbox.Visible = false
		v.inbox.Style.Height = core.Px(0)
		v.attachInboxBody(nil, 0, 0)
		if v.inboxActive {
			v.inboxActive = false
		}
		v.inbox.MarkDirty()
		v.requestRender()
		return
	}
	p := v.planInbox(v.inboxW)
	v.inbox.Visible = true
	v.inbox.Style.Height = core.Px(p.total)
	if p.detailY >= 0 && p.bodyH > 0 && v.inboxSel >= 0 && v.inboxSel < len(v.inboxCards) {
		v.attachInboxBody(v.inboxBody(v.inboxCards[v.inboxSel]), p.detailY, p.bodyH)
	} else {
		v.attachInboxBody(nil, 0, 0)
	}
	v.inbox.MarkDirty()
	v.requestRender()
}

// requestRender asks for the frame that repaints and re-lays out the inbox
// (a changed Style.Height is applied by the next layout, which only a render
// request schedules - MarkDirty alone does not).
func (v *RoomView) requestRender() {
	if v.app != nil {
		v.app.RequestRender()
	}
}

// removeInboxCard drops the card at idx (answered or dismissed) and keeps the
// selection on a neighbour.
func (v *RoomView) removeInboxCard(idx int) {
	if idx < 0 || idx >= len(v.inboxCards) {
		return
	}
	v.inboxCards = append(v.inboxCards[:idx], v.inboxCards[idx+1:]...)
	if v.inboxSel >= len(v.inboxCards) {
		v.inboxSel = len(v.inboxCards) - 1
	}
	v.inboxOpt = -1
	v.refreshInbox()
}

// expireInbox drops the pending cards whose deadline passed at now and keeps
// the selection on its card (else the newest). Runs at every sync and refresh,
// so no timer: a card that expires while the view is open goes at the next
// refresh, and one that does not parse never goes.
func (v *RoomView) expireInbox(now time.Time) {
	prevSel := ""
	if v.inboxSel >= 0 && v.inboxSel < len(v.inboxCards) {
		prevSel = v.inboxCards[v.inboxSel].key
	}
	kept := v.inboxCards[:0]
	for _, c := range v.inboxCards {
		if !roomInboxExpired(c, now) {
			kept = append(kept, c)
		}
	}
	if len(kept) == len(v.inboxCards) {
		return
	}
	v.inboxCards = kept
	v.inboxSel, v.inboxOpt = -1, -1
	for i := range kept {
		if kept[i].key == prevSel {
			v.inboxSel = i
			break
		}
	}
	if v.inboxSel < 0 && len(kept) > 0 {
		v.inboxSel = len(kept) - 1
	}
	if v.inboxHover >= len(kept) {
		v.inboxHover = -1
	}
}

// inboxDismissAll clears every pending card (the human's explicit action).
func (v *RoomView) inboxDismissAll() {
	v.inboxCards = nil
	v.inboxSel, v.inboxOpt = -1, -1
	v.refreshInbox()
}

// selectInboxCard makes idx the selected card: its body and asks show, and
// the chosen option resets to its default.
func (v *RoomView) selectInboxCard(idx int) {
	if idx < 0 || idx >= len(v.inboxCards) {
		return
	}
	if v.inboxSel != idx {
		v.inboxSel = idx
		v.inboxOpt = -1
	}
	v.refreshInbox()
}

func (v *RoomView) inboxMove(delta int) {
	if len(v.inboxCards) == 0 {
		return
	}
	next := v.inboxSel
	if next < 0 {
		next = 0
	} else {
		next = min(max(next+delta, 0), len(v.inboxCards)-1)
	}
	v.selectInboxCard(next)
}

// inboxChosenOption is the index of the selected card's first ask's chosen
// option: the highlighted one, else the ask's default (-1 when neither).
func (v *RoomView) inboxChosenOption() int {
	if v.inboxSel < 0 || v.inboxSel >= len(v.inboxCards) {
		return -1
	}
	asks := v.inboxCards[v.inboxSel].card.Asks
	if len(asks) == 0 {
		return -1
	}
	if v.inboxOpt >= 0 && v.inboxOpt < len(asks[0].Options) {
		return v.inboxOpt
	}
	for i, o := range asks[0].Options {
		if asks[0].Default != "" && strings.EqualFold(o, asks[0].Default) {
			return i
		}
	}
	return -1
}

// inboxChoose cycles the chosen option of the selected card's first ask.
func (v *RoomView) inboxChoose(delta int) {
	if v.inboxSel < 0 || v.inboxSel >= len(v.inboxCards) {
		return
	}
	asks := v.inboxCards[v.inboxSel].card.Asks
	if len(asks) == 0 || len(asks[0].Options) == 0 {
		return
	}
	n := len(asks[0].Options)
	cur := v.inboxChosenOption()
	cur = ((cur+delta)%n + n) % n
	if cur == v.inboxOpt {
		return
	}
	v.inboxOpt = cur
	v.refreshInbox()
}

// replyToCard answers the card at idx: the chosen option (opt, else the ask's
// default) of the ask - or nothing, for a free reply - goes into the composer
// after "@<sender> ", the card's row becomes the reply target so the post is
// threaded, the card leaves the inbox and the composer takes the keys back.
func (v *RoomView) replyToCard(idx, ask, opt int) {
	if idx < 0 || idx >= len(v.inboxCards) || v.composer == nil {
		return
	}
	c := v.inboxCards[idx]
	choice := ""
	if ask >= 0 && ask < len(c.card.Asks) {
		a := c.card.Asks[ask]
		switch {
		case opt >= 0 && opt < len(a.Options):
			choice = a.Options[opt]
		case a.Default != "":
			choice = a.Default
		}
	}
	text := "@" + c.from + " "
	if choice != "" {
		text += choice
	}
	v.inboxActive = false
	v.removeInboxCard(idx)
	v.replyTarget = c.id
	v.composer.SetValue(text)
	v.composer.Node.MarkDirty()
	v.recomputeMention()
	v.Focus()
}

// --- Keys ------------------------------------------------------------------------

// roomIsInboxChord reports whether ev is Alt+Q (either case).
func roomIsInboxChord(ev *core.KeyEvent) bool {
	return ev.Key == core.KeyRune && ev.Mods&(core.ModCtrl|core.ModShift) == 0 && ev.Mods&core.ModAlt != 0 &&
		(ev.Rune == 'q' || ev.Rune == 'Q')
}

// inboxEnter hands the keys to the inbox while the composer keeps the focus:
// from then on the composer's key hook routes the navigation keys here
// (inboxKey) - the inbox node is not focusable, so a click on it never
// moves the keyboard (opentui focuses a focusable node on mouse-down).
func (v *RoomView) inboxEnter() {
	if len(v.inboxCards) == 0 || v.inbox == nil {
		return
	}
	if v.inboxSel < 0 {
		v.inboxSel = len(v.inboxCards) - 1
	}
	v.inboxActive = true
	v.Focus()
	v.refreshInbox()
}

// inboxLeave ends the inbox mode: the composer takes every key again.
func (v *RoomView) inboxLeave() {
	if !v.inboxActive {
		return
	}
	v.inboxActive = false
	v.refreshInbox()
}

// inboxKey handles the keys while the inbox mode is on: up/down and j/k
// move between cards, left/right cycle the chosen option, Enter answers,
// "d" dismisses all, Esc and Alt+Q end the mode, and any other typed
// character goes to the composer (ending the mode). Runs in the
// composer's key hook before the textarea sees the key.
func (v *RoomView) inboxKey(ev *core.KeyEvent) bool {
	if !v.inboxActive {
		return false
	}
	if len(v.inboxCards) == 0 {
		v.inboxLeave()
		return false
	}
	if roomIsInboxChord(ev) || ev.Key == core.KeyEsc {
		v.inboxLeave()
		return true
	}
	switch ev.Key {
	case core.KeyUp:
		v.inboxMove(-1)
		return true
	case core.KeyDown:
		v.inboxMove(1)
		return true
	case core.KeyLeft:
		v.inboxChoose(-1)
		return true
	case core.KeyRight:
		v.inboxChoose(1)
		return true
	case core.KeyEnter:
		if ev.Mods&(core.ModShift|core.ModAlt|core.ModCtrl) != 0 {
			return false // Shift+Enter keeps inserting a newline
		}
		v.replyToCard(v.inboxSel, 0, v.inboxOpt)
		return true
	case core.KeyRune:
		return v.inboxRuneKey(ev)
	}
	return false
}

// inboxRuneKey is a character key in the inbox mode: j/k move, d dismisses
// all, any other text ends the mode and lands in the composer.
func (v *RoomView) inboxRuneKey(ev *core.KeyEvent) bool {
	if ev.Mods&(core.ModCtrl|core.ModAlt) != 0 {
		return false
	}
	switch strings.ToLower(string(ev.Rune)) {
	case "j":
		v.inboxMove(1)
		return true
	case "k":
		v.inboxMove(-1)
		return true
	case "d":
		v.inboxDismissAll()
		return true
	}
	if ev.IsText() {
		v.inboxLeave()
	}
	return false
}

// --- Mouse -----------------------------------------------------------------------

// inboxEvent tracks the hovered card and Dismiss button and takes clicks: an
// option answers with it, the Dismiss button clears all, a card line selects
// it. The keyboard stays in the composer (mouse-first, like the
// back-to-bottom pill).
func (v *RoomView) inboxEvent(n *core.Node, ev *core.Event) bool {
	if ev.Type != core.EventMouse || len(v.inboxCards) == 0 {
		return false
	}
	switch ev.Mouse.Action {
	case core.MouseMove, core.MouseEnter:
		hover, over := v.inboxCardAt(n, ev.Mouse.X, ev.Mouse.Y), v.inboxDismissAt(n, ev.Mouse.X, ev.Mouse.Y)
		if hover != v.inboxHover || over != v.inboxHoverDismiss {
			v.inboxHover, v.inboxHoverDismiss = hover, over
			v.inbox.MarkDirty()
			v.requestRender()
		}
		return true
	case core.MouseLeave:
		if v.inboxHover != -1 || v.inboxHoverDismiss {
			v.inboxHover, v.inboxHoverDismiss = -1, false
			v.inbox.MarkDirty()
			v.requestRender()
		}
		return true
	case core.MouseClick:
		if v.inboxDismissAt(n, ev.Mouse.X, ev.Mouse.Y) {
			v.inboxDismissAll()
			return true
		}
		if ask, opt, ok := v.inboxOptionAt(n, ev.Mouse.X, ev.Mouse.Y); ok {
			v.replyToCard(v.inboxSel, ask, opt)
			return true
		}
		if idx := v.inboxCardAt(n, ev.Mouse.X, ev.Mouse.Y); idx >= 0 {
			v.selectInboxCard(idx)
			return true
		}
	}
	return false
}

// inboxRel maps a screen position to the inbox's content origin (the first
// cell inside its padding); false when it is outside.
func (v *RoomView) inboxRel(n *core.Node, x, y int) (rx, ry int, ok bool) {
	inner := n.Bounds.Inset(n.Style.Padding)
	if x < inner.X || x >= inner.Right() || y < inner.Y || y >= inner.Bottom() {
		return 0, 0, false
	}
	return x - inner.X, y - inner.Y, true
}

// inboxCardAt maps a screen position to the card whose line sits under it.
func (v *RoomView) inboxCardAt(n *core.Node, x, y int) int {
	_, ry, ok := v.inboxRel(n, x, y)
	if !ok {
		return -1
	}
	p := v.planInbox(roomInboxContentW(n))
	for i, idx := range p.shown {
		if ry >= p.tops[i] && ry < p.tops[i]+len(p.lines[i]) {
			return idx
		}
	}
	return -1
}

// inboxOptionAt maps a screen position to the option label under it.
func (v *RoomView) inboxOptionAt(n *core.Node, x, y int) (ask, opt int, ok bool) {
	rx, ry, in := v.inboxRel(n, x, y)
	if !in {
		return 0, 0, false
	}
	p := v.planInbox(roomInboxContentW(n))
	if p.detailY < 0 {
		return 0, 0, false
	}
	// The runs' y is relative to the detail's top; ry to the content's.
	for _, r := range p.runs {
		if r.opt >= 0 && p.detailY+r.y == ry && rx >= r.x && rx < r.x+textutil.Width(r.text) {
			return r.ask, r.opt, true
		}
	}
	return 0, 0, false
}

// inboxDismissAt reports whether a screen position is on the Dismiss button.
func (v *RoomView) inboxDismissAt(n *core.Node, x, y int) bool {
	rx, ry, ok := v.inboxRel(n, x, y)
	if !ok {
		return false
	}
	p := v.planInbox(roomInboxContentW(n))
	return ry == 0 && p.dismissX >= 0 && rx >= p.dismissX && rx < p.dismissX+p.dismissW
}

// --- Plan ------------------------------------------------------------------------

// roomInboxTitleX is the cell (inside the content) the title column starts
// at for a content width: the fixed label column plus the gutter.
func roomInboxTitleX(w int) int { return min(roomInboxSenderMax+4, max(8, w/2)) + 2 }

// planInbox lays the inbox out at content width w, from cache while nothing
// it depends on changed.
func (v *RoomView) planInbox(w int) *roomInboxPlan {
	if p := v.inboxPlan; p != nil && p.w == w && p.version == v.inboxVer {
		return p
	}
	p := &roomInboxPlan{w: w, version: v.inboxVer, detailY: -1, dismissX: -1}
	v.inboxPlan = p
	n := len(v.inboxCards)
	if n == 0 || w <= 0 {
		return p
	}
	// Which cards show: all of them, or a window of roomInboxCardsMax that
	// keeps the selection in view (newest last).
	first := max(0, n-roomInboxCardsMax)
	if v.inboxSel >= 0 {
		if v.inboxSel < first {
			first = v.inboxSel
		}
		if v.inboxSel >= first+roomInboxCardsMax {
			first = v.inboxSel - roomInboxCardsMax + 1
		}
	}
	titleW := max(4, w-roomInboxTitleX(w))
	p.total = 1 // the head line
	for idx := first; idx < n; idx++ {
		c := v.inboxCards[idx]
		p.shown = append(p.shown, idx)
		p.tops = append(p.tops, p.total)
		title := c.card.Title
		if title == "" {
			title = "(card)"
		}
		// The deadline sits right-aligned on the first line when it leaves
		// the title at least half the column.
		dl, wrapW := strings.TrimSpace(c.card.Deadline), titleW
		if dw := textutil.Width(dl); dl != "" && dw+1 <= titleW/2 {
			wrapW = titleW - dw - 1
		} else {
			dl = ""
		}
		lines := textutil.Wrap(title, max(4, wrapW), textutil.WrapWord)
		p.lines = append(p.lines, lines)
		p.deadline = append(p.deadline, dl)
		p.total += len(lines)
	}
	// The selected card's detail: its body (drawn by the cached node, cut at
	// roomInboxBodyMaxLines) then its asks.
	if v.inboxSel >= 0 && v.inboxSel < n {
		sel := v.inboxCards[v.inboxSel]
		if strings.TrimSpace(sel.card.Body) != "" {
			p.detailY = p.total
			p.bodyH = min(v.inboxBody(sel).heightFor(max(4, w-3)), roomInboxBodyMaxLines)
			p.total += p.bodyH
		}
		if len(sel.card.Asks) > 0 {
			if p.detailY < 0 {
				p.detailY = p.total
			}
			p.askH = v.layoutInboxAsks(p, sel)
			p.total += p.askH
		}
	}
	// The Dismiss button on the head line, right-aligned when it fits beside
	// the title.
	p.dismissW = textutil.Width(v.inboxDismissText())
	if p.dismissW+textutil.Width(v.trf(roomInboxTitle, n))+2 <= w {
		p.dismissX = w - p.dismissW
	}
	return p
}

// inboxDismissText is the Dismiss button's label.
func (v *RoomView) inboxDismissText() string { return "[ " + v.tr(roomInboxDismissLabel) + " ]" }

// layoutInboxAsks lays the card's asks out under its body: each question
// wrapped at its indent, its options numbered on a flowing row (the default
// marked "*", the chosen one highlighted) - both click targets. At most
// roomInboxAsksMaxLines lines; a cut list ends on "...". Returns the lines
// it takes; the runs' y is relative to the detail's top (the asks start at
// bodyH).
func (v *RoomView) layoutInboxAsks(p *roomInboxPlan, sel roomInboxCard) int {
	chosen := v.inboxChosenOption()
	line := p.bodyH
	limit := p.bodyH + roomInboxAsksMaxLines
	cut := false
	put := func(r roomInboxRun) bool {
		if r.y >= limit {
			cut = true
			return false
		}
		p.runs = append(p.runs, r)
		return true
	}
	for ai, a := range sel.card.Asks {
		if line >= limit {
			cut = true
			break
		}
		for _, l := range textutil.Wrap("• "+a.Q, max(4, p.w-roomInboxAskIndent), textutil.WrapWord) {
			if !put(roomInboxRun{x: roomInboxAskIndent, y: line, text: l, ask: ai, opt: -1}) {
				break
			}
			line++
		}
		if len(a.Options) == 0 {
			continue
		}
		// The options get their own row under the question.
		if line >= limit {
			cut = true
			break
		}
		x := roomInboxOptionIndent
		for oi, o := range a.Options {
			label := fmt.Sprintf("%d) %s", oi+1, o)
			isDefault := a.Default != "" && strings.EqualFold(o, a.Default)
			if isDefault {
				label += " *"
			}
			label = textutil.Truncate(label, max(4, p.w-roomInboxOptionIndent), "…")
			lw := textutil.Width(label)
			if x > roomInboxOptionIndent && x+lw > p.w {
				line++
				if line >= limit {
					cut = true
					break
				}
				x = roomInboxOptionIndent
			}
			r := roomInboxRun{x: x, y: line, text: label, ask: ai, opt: oi, chosen: ai == 0 && (oi == chosen || (chosen < 0 && isDefault))}
			if !put(r) {
				break
			}
			x += lw + roomInboxOptionGap
		}
		line++
	}
	if cut {
		// The list ran out of room: its last line says so instead of a
		// half-shown ask.
		last := limit - 1
		kept := p.runs[:0]
		for _, r := range p.runs {
			if r.y < last {
				kept = append(kept, r)
			}
		}
		p.runs = append(kept, roomInboxRun{x: roomInboxAskIndent, y: last, text: "...", opt: -1})
		return roomInboxAsksMaxLines
	}
	return min(line, limit) - p.bodyH
}

// heightFor is the body's rendered height at width (its markdown parts' own
// layouts).
func (b *roomInboxBody) heightFor(width int) int { return markdownHeightOfParts(b.parts, width) }

// inboxBody returns the card body's cached markdown, building it when the
// card is new or its body changed. UI thread only.
func (v *RoomView) inboxBody(c roomInboxCard) *roomInboxBody {
	if v.inboxBodies == nil {
		v.inboxBodies = map[string]*roomInboxBody{}
	}
	body := strings.TrimSpace(c.card.Body)
	if b := v.inboxBodies[c.key]; b != nil && b.text == body {
		return b
	}
	id := "tui2.room.inbox.md." + c.key
	parts := markdownParts(id, body, v.markdownOpts(core.Style{Fg: v.theme.Text}), v.theme)
	// A clipping wrapper: the parts may be taller than the lines the inbox
	// gives the body, and what is cut must not draw over the asks below.
	wrap := core.NewNode(id)
	wrap.Style.Position = core.PositionAbsolute
	wrap.Style.Left = core.Px(roomInboxAskIndent)
	wrap.Style.Right = core.Px(1)
	wrap.AddChild(markdownPartsNode(id, parts))
	b := &roomInboxBody{text: body, parts: parts, node: wrap}
	v.inboxBodies[c.key] = b
	return b
}

// attachInboxBody makes body the inbox's drawn body at top lines below the
// content's first line (0 lines high when nil), detaching the previous
// card's. An absolute child is placed from the content box (inside the
// padding), the same origin the asks are drawn from.
func (v *RoomView) attachInboxBody(body *roomInboxBody, top, height int) {
	if v.inboxShownBody != nil && v.inboxShownBody != body {
		v.inbox.RemoveChild(v.inboxShownBody.node)
		v.inboxShownBody = nil
	}
	if body == nil || height <= 0 {
		return
	}
	body.node.Style.Top = core.Px(top)
	body.node.Style.Height = core.Px(height)
	if v.inboxShownBody != body {
		v.inbox.AddChild(body.node)
		v.inboxShownBody = body
	}
	body.node.MarkDirty()
}

// --- Draw ------------------------------------------------------------------------

// cardMarker is a kind's glyph and colour: question "?", decision "!",
// report "=", blocked "x", done "v".
func (v *RoomView) cardMarker(k peers.CardKind) (string, core.Color) {
	switch k {
	case peers.CardDecision:
		return "!", v.theme.Warning
	case peers.CardReport:
		return "=", v.theme.Muted
	case peers.CardBlocked:
		return "x", v.theme.Danger
	case peers.CardDone:
		return "v", v.theme.Success
	}
	return "?", v.theme.Accent
}

// drawInbox paints the inbox: the head line (title, the hint, the Dismiss
// button), one line per card (newest last) and the selected card's asks; its
// body is drawn by the attached markdown node between them.
func (v *RoomView) drawInbox(n *core.Node, ctx *core.DrawContext) {
	th := v.theme
	if n.Bounds.W <= 0 || n.Bounds.H <= 0 || len(v.inboxCards) == 0 {
		return
	}
	ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	p := v.planInbox(roomInboxContentW(n))
	inner := n.Bounds.Inset(n.Style.Padding)
	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	x, y := inner.X, inner.Y
	// Head line.
	title := v.trf(roomInboxTitle, len(v.inboxCards))
	titleStyle := core.Style{Fg: th.Text, Bold: true, Bg: th.Panel}
	if v.inboxActive {
		titleStyle.Fg = th.Accent
	}
	cx := ctx.Text(x, y, title, titleStyle, "")
	if p.dismissX >= 0 {
		st := core.Style{Fg: th.Muted, Bg: th.Panel}
		if v.inboxHoverDismiss {
			st = core.Style{Fg: th.Text, Bg: th.Hover}
		}
		ctx.Text(x+p.dismissX, y, v.inboxDismissText(), st, "")
	}
	hint := v.tr(roomInboxHint)
	if v.inboxActive {
		hint = v.tr(roomInboxFocusHint)
	}
	hintEnd := inner.Right()
	if p.dismissX >= 0 {
		hintEnd = x + p.dismissX - 1
	}
	if cx+2+textutil.Width(hint) <= hintEnd {
		ctx.Text(cx+2, y, hint, core.Style{Fg: th.Muted, Bg: th.Panel}, "")
	}
	// Card lines: "▸ ? alpha  Title" with the deadline right-aligned on the
	// first line when it fits.
	titleX := roomInboxTitleX(p.w)
	for i, idx := range p.shown {
		c := v.inboxCards[idx]
		sel := idx == v.inboxSel
		bg := th.Panel
		if sel || idx == v.inboxHover {
			bg = th.Hover
		}
		top := y + p.tops[i]
		if top >= inner.Bottom() {
			break
		}
		for ly := 0; ly < len(p.lines[i]) && top+ly < inner.Bottom(); ly++ {
			ctx.Fill(core.Rect{X: inner.X, Y: top + ly, W: inner.W, H: 1}, core.Style{Bg: bg})
		}
		arrow := " "
		if sel {
			arrow = "▸"
		}
		ctx.Text(x, top, arrow, core.Style{Fg: th.Accent, Bg: bg}, "")
		marker, mcolor := v.cardMarker(c.card.Kind)
		ctx.Text(x+2, top, marker, core.Style{Fg: mcolor, Bold: true, Bg: bg}, "")
		sender := textutil.Truncate(c.from, max(4, titleX-6), "…")
		ctx.Text(x+4, top, sender, core.Style{Fg: v.speakerColor(c.from), Bold: true, Bg: bg}, "")
		rowStyle := core.Style{Fg: th.Text, Bg: bg, Bold: sel}
		for ly, l := range p.lines[i] {
			if row := top + ly; row < inner.Bottom() {
				ctx.Text(x+titleX, row, l, rowStyle, "")
			}
		}
		if dl := p.deadline[i]; dl != "" {
			ctx.Text(inner.Right()-textutil.Width(dl), top, dl, core.Style{Fg: th.Warning, Bg: bg}, "")
		}
	}
	// The asks of the selected card (its body is the child node's).
	if p.detailY < 0 {
		return
	}
	for _, r := range p.runs {
		if row := y + p.detailY + r.y; row < inner.Bottom() {
			st := core.Style{Fg: th.Text, Bg: th.Panel}
			if r.opt >= 0 {
				st = core.Style{Fg: th.Muted, Bg: th.Panel}
				if r.chosen {
					st = core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel}
				}
			}
			ctx.Text(x+r.x, row, r.text, st, "")
		}
	}
}

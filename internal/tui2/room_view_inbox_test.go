package tui2

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Cards to the human (owner clarification 2027-01-01): the Room view pins the
// seats' cards in an "awaiting your reply" inbox between the stream and the
// composer - nothing shows while nothing waits, a reply (Enter or a click on
// an option) prefills "@<sender> <option>" and threads the post under the
// card's row, "d" / Dismiss clears all, and the human's own later post trims
// the card it answers.

// roomCardAlpha / roomCardBeta are two seats' cards: a question with a
// default option and a deadline, and a decision with a ref.
func roomCardAlpha() *peers.RoomCard {
	return &peers.RoomCard{Kind: peers.CardQuestion, Title: "Which branch?", Body: "**main** is green\nor dev",
		Asks: []peers.CardAsk{{Q: "Branch?", Options: []string{"main", "dev"}, Default: "main"}}, Deadline: "Fri"}
}

func roomCardBeta() *peers.RoomCard {
	return &peers.RoomCard{Kind: peers.CardDecision, Title: "Choose the database",
		Asks: []peers.CardAsk{{Q: "DB?", Options: []string{"sqlite", "postgres"}}}, Ref: "PR 42"}
}

// roomCardRow is a seat's card post as the host hands it over.
func roomCardRow(id int64, from, text string, card *peers.RoomCard) RoomRow {
	return RoomRow{ID: id, From: from, Text: text, At: time.Now(), Kind: peers.KindPost, Mentioned: true, Card: card}
}

// roomCardSnapshot is the test snapshot with alpha's and beta's cards in the
// stream (ids 11 and 12), beta's the newer.
func roomCardSnapshot() RoomSnapshot {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{ID: 1, From: "room", Text: "welcome to the room", At: time.Now(), Kind: peers.KindNotice},
		{ID: 2, From: "human", Text: "@alpha please check the build", At: time.Now(), Kind: peers.KindPost},
		roomCardRow(11, "alpha", "@human which branch should I ship?", roomCardAlpha()),
		roomCardRow(12, "beta", "@human decide the database", roomCardBeta()),
	}
	return snap
}

// roomInboxState reads the inbox's visibility, height, pending count, the
// selected card's sender and the mode (UI thread).
func roomInboxState(v *RoomView) string {
	sel := ""
	if v.inboxSel >= 0 && v.inboxSel < len(v.inboxCards) {
		sel = v.inboxCards[v.inboxSel].from
	}
	return "visible=" + yesNo(v.inbox.Visible) + " n=" + itoa(len(v.inboxCards)) + " sel=" + sel + " active=" + yesNo(v.inboxActive) +
		" composerFocused=" + yesNo(v.app != nil && v.app.Focused() == v.composer.Node)
}

func yesNo(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func itoa(n int) string { return strconv.Itoa(n) }

// roomInboxEnter turns the inbox mode on with Alt+Q and waits for it.
func roomInboxEnter(t *testing.T, v *RoomView, app *opentui.App, sim tcell.SimulationScreen) {
	t.Helper()
	sim.InjectKey(tcell.KeyRune, 'q', tcell.ModAlt)
	waitForUI(t, app, "Alt+Q turns the inbox mode on", func() bool { return v.inboxActive })
}

// roomInboxClick clicks the inbox cell the plan places want at: an option
// label ("2) dev"), the Dismiss button ("dismiss") or a card line ("card:<sender>").
// The plan is read on the UI thread right before the click, so a frame that
// re-measured in between cannot move the target.
func roomInboxClick(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, v *RoomView, want string) {
	t.Helper()
	c := uiEval(t, app, func() [2]int {
		p := v.planInbox(roomInboxContentW(v.inbox))
		inner := v.inbox.Bounds.Inset(v.inbox.Style.Padding)
		switch {
		case want == "dismiss":
			if p.dismissX >= 0 {
				return [2]int{inner.X + p.dismissX + 1, inner.Y}
			}
		case strings.HasPrefix(want, "card:"):
			for i, idx := range p.shown {
				if v.inboxCards[idx].from == strings.TrimPrefix(want, "card:") {
					return [2]int{inner.X + roomInboxTitleX(p.w) + 1, inner.Y + p.tops[i]}
				}
			}
		default:
			for _, r := range p.runs {
				if r.text == want {
					return [2]int{inner.X + r.x + 1, inner.Y + p.detailY + r.y}
				}
			}
		}
		return [2]int{-1, -1}
	})
	if c[0] < 0 {
		t.Fatalf("the inbox plan has no %q to click", want)
	}
	clickCell(t, sim, c[0], c[1])
}

// (1) Two cards from two seats: the inbox shows both (newest last, each with
// its kind marker and sender), counts them in its title, sits between the
// stream and the composer, and the newest is the selected one whose body and
// options show. Without cards it is hidden and takes no space.
func TestRoomViewInboxListsPendingCards(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomCardSnapshot())
	text := roomWaitText(t, app, sim, "待你回复 (2)")
	roomWantAll(t, strings.ReplaceAll(text, " ", ""),
		"?alpha", "Whichbranch?", "Fri", // alpha's line: question marker, sender, title, deadline
		"!beta", "Choosethedatabase", // beta's line: decision marker
		"•DB?", "1)sqlite", "2)postgres", // the selected (newest) card's ask and options
		"Alt+Q收件箱", "[忽略全部]", // the hint and the Dismiss button
	)
	alpha, beta := roomRowContaining(text, "? alpha"), roomRowContaining(text, "! beta")
	if alpha < 0 || beta < alpha {
		t.Fatalf("newest last: alpha row %d, beta row %d:\n%s", alpha, beta, text)
	}
	if !strings.Contains(strings.Split(text, "\n")[beta], "▸") || strings.Contains(strings.Split(text, "\n")[alpha], "▸") {
		t.Fatalf("the newest card must be the selected one (the arrow):\n%s", text)
	}
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); got != "visible=true n=2 sel=beta active=false composerFocused=true" {
		t.Fatalf("inbox = %s", got)
	}
	// Between the stream and the composer, overlapping neither; the head
	// line, two card lines and two ask lines.
	rects := uiEval(t, app, func() [4]core.Rect {
		return [4]core.Rect{v.inbox.Bounds, v.streamWrap.Bounds, v.composer.Node.Bounds, v.backToBottom.Node.Bounds}
	})
	inbox, stream, composer, pill := rects[0], rects[1], rects[2], rects[3]
	if inbox.Y != stream.Y+stream.H || inbox.Y+inbox.H > composer.Y || inbox.H != 5 {
		t.Fatalf("the inbox %v must sit between the stream %v and the composer %v with 5 lines", inbox, stream, composer)
	}
	if pillShown := uiEval(t, app, func() bool { return v.backToBottom.Node.Visible }); pillShown && pill.Y+pill.H > inbox.Y {
		t.Fatalf("the pill %v must not run into the inbox %v", pill, inbox)
	}
	// alpha's body (markdown) stays out while beta is selected.
	seat := strings.Join(strings.Split(text, "\n")[beta:composer.Y], "\n")
	if strings.Contains(seat, "**main**") || strings.Contains(seat, "or dev") {
		t.Fatalf("alpha's body must not show while beta is selected:\n%s", seat)
	}

	// Selecting alpha (a click on its line) shows its body as markdown (the
	// two source lines are one paragraph) and its default marked; the keys
	// stay in the composer.
	roomInboxClick(t, app, sim, v, "card:alpha")
	text = roomWaitText(t, app, sim, "• Branch?")
	roomWantAll(t, strings.ReplaceAll(text, " ", ""), "mainisgreenordev", "1)main*", "2)dev")
	if strings.Contains(text, "**") {
		t.Fatalf("the body must render as markdown:\n%s", text)
	}
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); !strings.Contains(got, "sel=alpha active=false composerFocused=true") {
		t.Fatalf("a click on a card must select it without moving the keys: %s", got)
	}
	// The inbox grew by the body's line.
	waitForUI(t, app, "the inbox grew to hold alpha's body", func() bool { return v.inbox.Bounds.H == 6 })

	// No cards: hidden, nothing on screen, and the composer sits right under
	// the stream as before.
	v2, app2, sim2, _ := newRoomView(t, roomTestSnapshot())
	_ = waitText(t, app2, sim2, "AGENTS")
	if got := uiEval(t, app2, func() string { return roomInboxState(v2) }); got != "visible=false n=0 sel= active=false composerFocused=true" {
		t.Fatalf("without cards the inbox = %s", got)
	}
	if strings.Contains(roomStripped(t, app2, sim2), "待你回复") {
		t.Fatalf("the inbox must not render without cards:\n%s", uiText(t, app2, sim2))
	}
	sim2.InjectKey(tcell.KeyRune, 'q', tcell.ModAlt)
	if got := uiEval(t, app2, func() bool { return v2.inboxActive }); got {
		t.Fatal("Alt+Q with no cards must not turn the inbox mode on")
	}
}

// (2) A reply through the keyboard: Alt+Q, up to alpha's card, right to
// "dev", Enter prefills "@alpha dev" in the composer, that card leaves the
// inbox and beta's stays, and the mode ends; Enter in the composer hands
// OnReply the text and the card's row id (the post is threaded), and the
// host's snapshot with the reply row keeps N at 1. A plain message still
// goes to OnSay, and a typed character ends the mode and is typed.
func TestRoomViewInboxReplyPrefillsAndThreads(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	// Alt+Q when the agents list holds the keys works too (the frame sees it).
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab moved the keys to the agents list", func() bool { return app.Focused() == v.agents })
	roomInboxEnter(t, v, app, sim)
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node }); !got {
		t.Fatal("the inbox mode must bring the keys back to the composer")
	}
	roomWaitText(t, app, sim, "↑↓ 卡片")
	sim.InjectKey(tcell.KeyUp, 0, tcell.ModNone)
	roomWaitText(t, app, sim, "• Branch?")
	sim.InjectKey(tcell.KeyRight, 0, tcell.ModNone)
	roomWaitText(t, app, sim, "2) dev")
	if got := uiEval(t, app, func() int { return v.inboxOpt }); got != 1 {
		t.Fatalf("right must choose the second option: opt=%d", got)
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitForUI(t, app, "Enter prefilled the composer and removed the card", func() bool {
		return v.composer.Value() == "@alpha dev" && len(v.inboxCards) == 1 && !v.inboxActive
	})
	if got := uiEval(t, app, func() int64 { return v.replyTarget }); got != 11 {
		t.Fatalf("reply target = %d, want alpha's row 11", got)
	}
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitNoText(t, app, sim, "Which branch?")
	roomWaitText(t, app, sim, "Choose the database")
	if got := cb.says(); got != 0 || len(cb.repliesSoFar()) != 0 {
		t.Fatalf("Enter in the inbox must prefill, not send: says=%d replies=%v", got, cb.repliesSoFar())
	}
	// The composer's Enter sends the threaded answer.
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitForUI(t, app, "OnReply received the threaded answer", func() bool {
		r := cb.repliesSoFar()
		return len(r) == 1 && r[0].text == "@alpha dev" && r[0].inReplyTo == 11
	})
	if got := cb.says(); got != 0 {
		t.Fatalf("a prefilled answer must go to OnReply, not OnSay (says=%d)", got)
	}
	if got := uiEval(t, app, func() int64 { return v.replyTarget }); got != 0 {
		t.Fatalf("the reply target must be consumed: %d", got)
	}
	// The host's snapshot carries the reply row: beta's card still waits.
	snap := roomCardSnapshot()
	snap.Messages = append(snap.Messages, RoomRow{ID: 13, From: "human", Text: "@alpha dev", At: time.Now(), Kind: peers.KindPost, InReplyTo: 11})
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); !strings.Contains(got, "n=1 sel=beta") {
		t.Fatalf("inbox after the reply = %s", got)
	}
	// A message typed by hand is a plain post (OnSay), never a reply; typing
	// in the inbox mode ends the mode and the character is typed.
	roomInboxEnter(t, v, app, sim)
	sim.InjectKeyBytes([]byte("thanks all"))
	waitForUI(t, app, "typing ended the inbox mode", func() bool { return !v.inboxActive && v.composer.Value() == "thanks all" })
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitForUI(t, app, "OnSay received the plain message", func() bool { return cb.has("say", "thanks all") })
	if r := cb.repliesSoFar(); len(r) != 1 {
		t.Fatalf("a plain message must not thread: %v", r)
	}
	// Esc ends the mode as well; the keys never left the composer.
	roomInboxEnter(t, v, app, sim)
	sim.InjectKey(tcell.KeyEsc, 0, tcell.ModNone)
	waitForUI(t, app, "Esc ends the inbox mode", func() bool { return !v.inboxActive })
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node }); !got {
		t.Fatal("the composer must hold the keys throughout")
	}
}

// (2b) The mouse path: a click on an option answers with it - the composer
// reads "@<sender> <option>", the card's row is the reply target, the card
// leaves, and the keys never leave the composer. The default option (the one
// marked "*") answers when clicked like any other.
func TestRoomViewInboxClickOptionAnswers(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	// beta's card is selected: its second option is on screen.
	roomInboxClick(t, app, sim, v, "2) postgres")
	waitForUI(t, app, "the click prefilled the answer", func() bool {
		return v.composer.Value() == "@beta postgres" && len(v.inboxCards) == 1
	})
	if got := uiEval(t, app, func() int64 { return v.replyTarget }); got != 12 {
		t.Fatalf("reply target = %d, want beta's row 12", got)
	}
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node && !v.inboxActive }); !got {
		t.Fatal("a click must not move the keys out of the composer")
	}
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitForUI(t, app, "OnReply received the clicked option", func() bool {
		r := cb.repliesSoFar()
		return len(r) == 1 && r[0].text == "@beta postgres" && r[0].inReplyTo == 12
	})
	// alpha's card is now the only one: its default option answers by click.
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomInboxClick(t, app, sim, v, "1) main *")
	waitForUI(t, app, "the default option prefilled", func() bool { return v.composer.Value() == "@alpha main" && len(v.inboxCards) == 0 })
	roomWaitNoText(t, app, sim, "待你回复")
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); got != "visible=false n=0 sel= active=false composerFocused=true" {
		t.Fatalf("inbox after the last answer = %s", got)
	}
}

// (3) "d" clears every card and gives the space back to the stream; the
// dismissed rows stay dismissed on the next snapshot; a later card starts
// accumulating again, and the Dismiss button clears by click.
func TestRoomViewInboxDismissClearsAllAndNewCardsAccumulate(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	withCards := uiEval(t, app, func() int { return v.stream.Node.Bounds.H })
	roomInboxEnter(t, v, app, sim)
	sim.InjectKeyBytes([]byte("d"))
	waitForUI(t, app, "d dismissed every card", func() bool { return len(v.inboxCards) == 0 && !v.inbox.Visible && !v.inboxActive })
	roomWaitNoText(t, app, sim, "待你回复")
	// Hidden means no space: the stream (which takes what is left) grew
	// back by the inbox's lines at the next layout.
	waitForUI(t, app, "the stream grew back after the dismiss", func() bool { return v.stream.Node.Bounds.H > withCards })
	// The same snapshot again: the dismissed rows do not come back.
	roomUpdate(t, v, app, roomCardSnapshot())
	roomWaitNoText(t, app, sim, "待你回复")
	if got := uiEval(t, app, func() int { return len(v.inboxCards) }); got != 0 {
		t.Fatalf("dismissed cards came back: %d", got)
	}
	// A new card starts accumulating again.
	snap := roomCardSnapshot()
	snap.Messages = append(snap.Messages, roomCardRow(14, "gamma", "@human the docs are updated", &peers.RoomCard{Kind: peers.CardDone, Title: "Docs updated"}))
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitText(t, app, sim, "v gamma")
	// The Dismiss button clears by click, and the keys stay in the composer.
	roomInboxClick(t, app, sim, v, "dismiss")
	waitForUI(t, app, "the Dismiss button cleared the inbox", func() bool { return len(v.inboxCards) == 0 && !v.inbox.Visible })
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node }); !got {
		t.Fatal("a click on Dismiss must not take the keys")
	}
	roomUpdate(t, v, app, snap)
	roomWaitNoText(t, app, sim, "待你回复")
}

// (4) The human's own later post trims the card it addresses: a post that
// mentions the card's sender (no InReplyTo) removes that card only; a reply
// with InReplyTo removes its card; a post about someone else changes nothing;
// a seat's post is not an answer; and a card that was already answered before
// the view saw it never shows.
func TestRoomViewInboxTrimsOnLaterHumanPost(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	// A later human post that mentions beta: beta's card goes, alpha's stays.
	snap := roomCardSnapshot()
	snap.Messages = append(snap.Messages, RoomRow{ID: 13, From: "human", Text: "@beta go with sqlite", At: time.Now(), Kind: peers.KindPost})
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitNoText(t, app, sim, "Choose the database")
	roomWaitText(t, app, sim, "Which branch?")
	// Unrelated human words change nothing (and do not mention alpha).
	snap.Messages = append(snap.Messages, RoomRow{ID: 14, From: "human", Text: "@gamma how are you", At: time.Now(), Kind: peers.KindPost})
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	// A threaded reply removes its card: the inbox empties and hides.
	snap.Messages = append(snap.Messages, RoomRow{ID: 15, From: "human", Text: "main, ship it", At: time.Now(), Kind: peers.KindPost, InReplyTo: 11})
	roomUpdate(t, v, app, snap)
	roomWaitNoText(t, app, sim, "待你回复")
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); got != "visible=false n=0 sel= active=false composerFocused=true" {
		t.Fatalf("inbox after both answers = %s", got)
	}
	// A seat's post mentioning a sender is not the human's answer (fresh
	// rows: answered cards never return).
	seatPost := roomTestSnapshot()
	seatPost.Messages = []RoomRow{
		roomCardRow(41, "alpha", "@human which branch?", roomCardAlpha()),
		{ID: 42, From: "gamma", Text: "@alpha @beta fyi", At: time.Now(), Kind: peers.KindPost},
	}
	_, app3, sim3, _ := newRoomView(t, seatPost)
	roomWaitText(t, app3, sim3, "待你回复 (1)")

	// Answered before the view ever saw it: never pending.
	answered := roomTestSnapshot()
	answered.Messages = []RoomRow{
		roomCardRow(21, "alpha", "@human which branch?", roomCardAlpha()),
		{ID: 22, From: "human", Text: "@alpha main", At: time.Now(), Kind: peers.KindPost, InReplyTo: 21},
		roomCardRow(23, "beta", "@human which db?", roomCardBeta()),
	}
	_, app2, sim2, _ := newRoomView(t, answered)
	roomWaitText(t, app2, sim2, "待你回复 (1)")
	roomWaitText(t, app2, sim2, "Choose the database")
	roomWaitNoText(t, app2, sim2, "Which branch?")
}

// (5) A narrow terminal: the card line, the body and the options wrap to the
// inbox's width, the inbox grows to hold them, nothing is clipped (every
// planned line lands inside the inbox, which ends above the composer), the
// status bar keeps its row, and the body node sits at the asks' indent.
func TestRoomViewInboxWrapsAtNarrowWidth(t *testing.T) {
	card := &peers.RoomCard{Kind: peers.CardQuestion, Title: "Which branch should the release go out from once the fix lands?",
		Body:     "The fix is on **dev** but main also has the hotfix.\n\n- dev has the fix\n- main has the hotfix",
		Asks:     []peers.CardAsk{{Q: "Which branch do we release from?", Options: []string{"release from dev", "release from main", "wait for both"}, Default: "release from dev"}},
		Deadline: "tomorrow evening"}
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{roomCardRow(31, "alpha", "@human release decision", card)}
	v, app, sim, _ := newRoomViewAt(t, snap, 64, 25)
	roomWaitText(t, app, sim, "待你回复 (1)")
	// The first layout re-measures the plan at the real width; wait for the
	// inbox to take its final height.
	waitForUI(t, app, "the inbox re-measured at the final width", func() bool {
		return v.inbox.Bounds.H == v.planInbox(roomInboxContentW(v.inbox)).total
	})
	text := roomWaitText(t, app, sim, "• Which branch do")
	stripped := strings.ReplaceAll(text, " ", "")
	roomWantAll(t, stripped, "Whichbranchshould", "releasegoout", "thefix", "lands?", "tomorrow", "•Whichbranchdo", "1)releasefromdev*", "3)waitforboth")
	if strings.Contains(text, "**") {
		t.Fatalf("the body must render as markdown:\n%s", text)
	}
	g := uiEval(t, app, func() inboxGeom {
		p := v.planInbox(roomInboxContentW(v.inbox))
		g := inboxGeom{inbox: v.inbox.Bounds, inner: v.inbox.Bounds.Inset(v.inbox.Style.Padding), composer: v.composer.Node.Bounds,
			h: v.inbox.Bounds.H, total: p.total, planW: p.w, bodyH: p.bodyH, askH: p.askH, runBottom: p.detailY + lastRunY(p) + 1, hasRuns: len(p.runs) > 0, statusY: v.status.Bounds.Y}
		for _, l := range p.lines {
			g.cardLines += len(l)
		}
		if v.inboxShownBody != nil {
			g.body = v.inboxShownBody.node.Bounds
		}
		return g
	})
	t.Logf("narrow: %+v", g)
	if g.planW != g.inner.W || g.h != g.total || g.inbox.Y+g.total > g.composer.Y {
		t.Fatalf("the inbox must be exactly its plan and end above the composer: %+v", g)
	}
	if g.cardLines < 2 || g.bodyH > roomInboxBodyMaxLines || g.askH > roomInboxAsksMaxLines || 1+g.cardLines+g.bodyH+g.askH != g.total {
		t.Fatalf("the plan must be head + wrapped card lines + capped body + asks: %+v", g)
	}
	if g.hasRuns && g.runBottom > g.total {
		t.Fatalf("a run lies past the inbox: %+v", g)
	}
	if g.body.W <= 0 || g.body.X != g.inner.X+roomInboxAskIndent || g.body.Right() > g.inner.Right()-1 || g.body.H != g.bodyH {
		t.Fatalf("the body must sit at the asks' indent inside the inbox: %+v", g)
	}
	// The status bar keeps its row: nothing pushed it off.
	roomWantAll(t, stripped, "guard▮▮▮▮▯▯4/6")
	if g.statusY != 24 {
		t.Fatalf("the status bar must stay on the last row at 25 rows: y=%d", g.statusY)
	}
}

// inboxGeom is the narrow-width test's read of the inbox's layout (UI thread).
type inboxGeom struct {
	inbox, inner, composer, body  core.Rect
	h, total, planW, bodyH, askH  int
	cardLines, runBottom, statusY int
	hasRuns                       bool
}

// lastRunY is the last ask run's line in the plan (0 when none).
func lastRunY(p *roomInboxPlan) int {
	y := 0
	for _, r := range p.runs {
		y = max(y, r.y)
	}
	return y
}

// (6) Every inbox string is catalog text in all ten catalogs: the title, the
// button and both hints translate in every language (TestCatalogKeyParity
// pins the key sets), and the view renders the zh ones through Tr.
func TestRoomViewInboxStringsInAllCatalogs(t *testing.T) {
	keys := []string{roomInboxTitle, roomInboxDismissLabel, roomInboxHint, roomInboxFocusHint}
	if len(catalogs) != 10 {
		t.Fatalf("catalogs = %d, want the ten languages", len(catalogs))
	}
	for lang := range catalogs {
		for _, k := range keys {
			if got := trUILang(lang, k); got == k {
				t.Errorf("%s: %q is untranslated", lang, k)
			}
		}
		if got := trUILang(lang, roomInboxTitle); !strings.Contains(got, "%d") {
			t.Errorf("%s: the title must keep its count verb: %q", lang, got)
		}
	}
	if got := strings.Replace(trUILang("zh", roomInboxTitle), "%d", "2", 1); got != "待你回复 (2)" {
		t.Fatalf("zh title = %q", got)
	}
	if got := trUILang("zh", roomInboxDismissLabel); got != "忽略全部" {
		t.Fatalf("zh dismiss = %q", got)
	}
	// A nil Tr keeps the English keys.
	bare := NewRoomView(RoomViewOptions{OnSay: func(string) {}})
	if got := strings.Replace(bare.tr(roomInboxTitle), "%d", "3", 1); got != "Awaiting your reply (3)" || bare.inboxDismissText() != "[ Dismiss all ]" {
		t.Fatalf("a nil Tr must keep the English strings: %q %q", got, bare.inboxDismissText())
	}
}

// (7) A card its author closed (room_say with close_card: CardResolved on the
// row, set by the Room and replayed from its log) is not pending - whether the
// view watches the flag arrive or meets the card closed.
func TestRoomViewInboxDropsResolvedCard(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	// Alpha closes its card: the host's next snapshot carries the flag.
	snap := roomCardSnapshot()
	snap.Messages[2].CardResolved = true
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitNoText(t, app, sim, "Which branch?")
	roomWaitText(t, app, sim, "Choose the database")
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); !strings.Contains(got, "n=1 sel=beta") {
		t.Fatalf("inbox after the close = %s", got)
	}
	// Closed before the view ever saw it (a restart replays the log): never
	// pending, and the inbox hides once nothing else waits.
	closed := roomCardSnapshot()
	closed.Messages[2].CardResolved, closed.Messages[3].CardResolved = true, true
	_, app2, sim2, _ := newRoomView(t, closed)
	roomWaitNoText(t, app2, sim2, "待你回复")
}

// (8) A chat reply archives the card (owner ask 2027-01-02): a plain human post
// after the card, then the asker's next post after it - a threaded reply, or
// a new card - removes the card without a formal answer. The asker's post
// before the human's words does not count, another seat's post is not the
// confirmation, the human's words alone keep the card, and the same rows
// replayed from scratch reach the same verdict.
func TestRoomViewInboxArchivesOnChatReply(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	post := func(id int64, from, text string, replyTo int64) RoomRow {
		return RoomRow{ID: id, From: from, Text: text, At: time.Now(), Kind: peers.KindPost, InReplyTo: replyTo}
	}
	// Alpha's own post before the human says anything changes nothing.
	snap := roomCardSnapshot()
	snap.Messages = append(snap.Messages, post(13, "alpha", "still waiting for the branch", 0))
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (2)")
	// The human replies in chat - not threaded, naming nobody: the card stays,
	// the formal answer may still come.
	snap.Messages = append(snap.Messages, post(14, "human", "ship from main please", 0))
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (2)")
	// Another seat's post is not alpha's confirmation.
	snap.Messages = append(snap.Messages, post(15, "gamma", "on it", 0))
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (2)")
	// Alpha's next post - threaded under the human's words - archives its card;
	// beta's stays.
	snap.Messages = append(snap.Messages, post(16, "alpha", "@human main it is", 14))
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitNoText(t, app, sim, "Which branch?")
	roomWaitText(t, app, sim, "Choose the database")
	// Beta's next post after the human's chat is a new card: it archives the
	// old one and waits itself.
	snap.Messages = append(snap.Messages, roomCardRow(17, "beta", "@human choose the port",
		&peers.RoomCard{Kind: peers.CardDecision, Title: "Choose the port", Asks: []peers.CardAsk{{Q: "Port?", Options: []string{"8080", "8443"}}}}))
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitNoText(t, app, sim, "Choose the database")
	roomWaitText(t, app, sim, "Choose the port")
	// The same rows, replayed from scratch: both old cards are archived, the
	// new one waits.
	_, app2, sim2, _ := newRoomView(t, snap)
	roomWaitText(t, app2, sim2, "待你回复 (1)")
	roomWantAll(t, roomStripped(t, app2, sim2), "Choosetheport")
	roomWaitNoText(t, app2, sim2, "Which branch?")
	roomWaitNoText(t, app2, sim2, "Choosethedatabase")
}

// (9) A machine-readable deadline that passed hides the card at the sync, and
// it is re-checked at every refresh: a card that expires while the view is
// open goes without a new row. Free text ("Fri") does not parse and never
// expires.
func TestRoomViewInboxDropsExpiredDeadline(t *testing.T) {
	base := time.Date(2027, 1, 2, 9, 0, 0, 0, time.Local)
	prev := roomInboxNow
	roomInboxNow = func() time.Time { return base }
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		roomCardRow(51, "alpha", "@human past?", &peers.RoomCard{Kind: peers.CardQuestion, Title: "Past due", Deadline: "2020-01-01"}),
		roomCardRow(52, "beta", "@human open?", &peers.RoomCard{Kind: peers.CardQuestion, Title: "Still open", Deadline: "in 1h"}),
		roomCardRow(53, "gamma", "@human free?", roomCardAlpha()), // deadline "Fri"
	}
	// The cards were posted at the pinned clock: "in 1h" counts from then.
	for i := range snap.Messages {
		snap.Messages[i].At = base
	}
	v, app, sim, _ := newRoomView(t, snap)
	t.Cleanup(func() { uiEval(t, app, func() bool { roomInboxNow = prev; return true }) })
	roomWaitText(t, app, sim, "待你回复 (2)")
	roomWaitNoText(t, app, sim, "Past due")
	roomWantAll(t, roomStripped(t, app, sim), "Stillopen", "in1h", "Whichbranch?", "Fri")
	// Two hours later the same rows arrive again: the relative card is gone at
	// the refresh, the free-text card stays.
	uiEval(t, app, func() bool { roomInboxNow = func() time.Time { return base.Add(2 * time.Hour) }; return true })
	roomUpdate(t, v, app, snap)
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitNoText(t, app, sim, "Still open")
	roomWaitText(t, app, sim, "Which branch?")
}

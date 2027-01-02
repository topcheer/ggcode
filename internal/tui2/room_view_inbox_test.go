package tui2

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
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
				return [2]int{inner.X + p.dismissX + 1, inner.Y + p.dismissY}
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
	inbox, inner, composer, body                core.Rect
	h, total, planW, bodyH, askH                int
	cardLines, runBottom, statusY               int
	headH, maxH, moreY, rootH, natural, detailY int
	hasRuns, selShown                           bool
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

// newRoomViewLangAt is newRoomViewAt with the host's translator chosen: nil
// keeps the English strings (the widest title and button).
func newRoomViewLangAt(t *testing.T, snap RoomSnapshot, tr func(string) string, w, h int) (*RoomView, *opentui.App, tcell.SimulationScreen, *roomCallbacks) {
	t.Helper()
	cb := &roomCallbacks{}
	sim := newSim(t, w, h)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:     app,
		Tr:      tr,
		OnSay:   func(text string) { cb.record("say", text) },
		OnReply: func(text string, inReplyTo int64) { cb.recordReply(text, inReplyTo) },
	})
	v.Update(snap)
	NewScreens(app).Show(v.Frame())
	roomRunAtSizeWH(t, app, sim, v.Frame(), w, h)
	return v, app, sim, cb
}

// roomInboxSettled waits until the inbox is laid out at its final plan (the
// first frame re-measures at the real width and height) and returns the plan
// read on the UI thread.
func roomInboxSettled(t *testing.T, app *opentui.App, v *RoomView) *roomInboxPlan {
	t.Helper()
	waitForUI(t, app, "the inbox re-measured at the final size", func() bool {
		return v.inbox.Bounds.H > 0 && v.inbox.Bounds.H == v.planInbox(roomInboxContentW(v.inbox)).total
	})
	return uiEval(t, app, func() *roomInboxPlan { return v.planInbox(roomInboxContentW(v.inbox)) })
}

// roomWaitAll is roomWaitText for several strings at once: the simulation
// screen is blitted in slices, so a capture can hold one wanted line and miss
// its neighbour (even on the same row); it waits until one capture holds
// every want (blank-free) and returns it.
func roomWaitAll(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, wants ...string) string {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	if raceEnabled {
		deadline = time.Now().Add(15 * time.Second)
	}
	var last string
	for time.Now().Before(deadline) {
		last = uiText(t, app, sim)
		stripped := strings.ReplaceAll(last, " ", "")
		ok := true
		for _, want := range wants {
			if !strings.Contains(stripped, strings.ReplaceAll(want, " ", "")) {
				ok = false
				break
			}
		}
		if ok {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; screen:\n%s", wants, last)
	return last
}

// roomInboxCardLines is the number of title lines the plan gives its cards.
func roomInboxCardLines(p *roomInboxPlan) int {
	n := 0
	for _, l := range p.lines {
		n += len(l)
	}
	return n
}

// roomInboxShown reports whether the selected card is among the shown ones.
func roomInboxShown(p *roomInboxPlan, sel int) bool {
	for _, idx := range p.shown {
		if idx == sel {
			return true
		}
	}
	return false
}

// roomInboxTallCard is the height tests' card: a title that wraps at 80 cols,
// a body and three asks (the first with long options).
func roomInboxTallCard() *peers.RoomCard {
	return &peers.RoomCard{Kind: peers.CardQuestion, Title: "Which branch should the release go out from once the fix lands?",
		Body: "The fix is on **dev** but main also has the hotfix.\n\n- dev has the fix\n- main has the hotfix\n\nmore lines here and more and more and more and more",
		Asks: []peers.CardAsk{
			{Q: "Which branch do we release from, given the hotfix and the fix and the review?", Options: []string{"release from dev", "release from main", "wait for both"}, Default: "release from dev"},
			{Q: "Second question?", Options: []string{"a", "b"}},
			{Q: "Third question?", Options: []string{"c", "d"}},
		}}
}

// (10) A card without asks still shows everything it has and always a way
// out (owner report 2027-01-02: the card box showed one title line and no
// Dismiss button): a title-only card renders its wrapped title line(s) plus
// the Dismiss target where the plan says (a click there clears it); a card
// with a body and no asks shows its whole wrapped body up to the cap; a card
// whose ask has no options shows its question lines and no numbers.
func TestRoomViewInboxCardWithoutAsksShowsAllItHasAndDismiss(t *testing.T) {
	only := &peers.RoomCard{Kind: peers.CardDone, Title: "Moneta 1.18.0 scope: two questions to scope the next App Store release (1.18.0)", Ref: "PR 1"}
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{roomCardRow(61, "moneta", "@human done", only)}
	v, app, sim, _ := newRoomViewAt(t, snap, 80, 30)
	roomWaitText(t, app, sim, "待你回复 (1)")
	p := roomInboxSettled(t, app, v)
	roomWantAll(t, roomStripped(t, app, sim), "vmoneta", "Moneta1.18.0scope:twoquestionstoscope", "AppStorerelease(1.18.0)", "[忽略全部]")
	if p.headH != 1 || p.dismissY != 0 || p.dismissX < 0 || p.bodyH != 0 || p.askH != 0 || p.detailY >= 0 || p.total != 1+roomInboxCardLines(p) {
		t.Fatalf("a title-only card = head + its title lines, with the button on the head line: %+v", p)
	}
	if got := uiEval(t, app, func() int { return v.inbox.Bounds.H }); got != p.total {
		t.Fatalf("inbox height %d, want the plan's %d", got, p.total)
	}
	if got := uiEval(t, app, func() bool {
		return v.inboxDismissAt(v.inbox, v.inbox.Bounds.X+1+p.dismissX+1, v.inbox.Bounds.Y+p.dismissY)
	}); !got {
		t.Fatal("the Dismiss target must be where the plan puts it")
	}
	// The target is live: a click there clears the card.
	roomInboxClick(t, app, sim, v, "dismiss")
	waitForUI(t, app, "the Dismiss click cleared the title-only card", func() bool { return len(v.inboxCards) == 0 && !v.inbox.Visible })
	roomWaitNoText(t, app, sim, "待你回复")

	// A body without asks: the whole wrapped body shows (markdown), the
	// height is head + title + body, and the Dismiss button is still there.
	withBody := &peers.RoomCard{Kind: peers.CardReport, Title: "Release notes",
		Body: "**Shipped** 1.18.0 (52) on both platforms.\n\n- iOS review took 11 h\n- macOS followed the same day\n\nThe next scope is yours to set; nothing else waits on me."}
	snap.Messages = []RoomRow{roomCardRow(62, "moneta", "@human shipped", withBody)}
	v2, app2, sim2, _ := newRoomViewAt(t, snap, 80, 30)
	roomWaitText(t, app2, sim2, "待你回复 (1)")
	p2 := roomInboxSettled(t, app2, v2)
	stripped := roomStripped(t, app2, sim2)
	roomWantAll(t, stripped, "Shipped1.18.0(52)onbothplatforms.", "iOSreviewtook11h", "macOSfollowedthesameday", "Thenextscopeisyourstoset;", "[忽略全部]")
	if strings.Contains(stripped, "**") {
		t.Fatalf("the body must render as markdown:\n%s", stripped)
	}
	natural := uiEval(t, app2, func() int { return v2.inboxBody(v2.inboxCards[0]).heightFor(p2.w - 3) })
	if p2.bodyH != min(natural, roomInboxBodyMaxLines) || p2.askH != 0 || len(p2.runs) != 0 || p2.total != p2.headH+roomInboxCardLines(p2)+p2.bodyH {
		t.Fatalf("a card with a body and no asks = head + title + its whole body (up to the cap), no ask lines: natural=%d %+v", natural, p2)
	}
	if got := uiEval(t, app2, func() int { return v2.inbox.Bounds.H }); got != p2.total || got <= 3 {
		t.Fatalf("the inbox must grow with the body: height %d, plan %+v", got, p2)
	}

	// An ask without options: its question lines show, no numbered options,
	// and the height follows.
	askOnly := &peers.RoomCard{Kind: peers.CardQuestion, Title: "Scope check", Asks: []peers.CardAsk{{Q: "Which features go into 1.18.0 and which wait for 1.19?"}}}
	snap.Messages = []RoomRow{roomCardRow(63, "moneta", "@human scope", askOnly)}
	v3, app3, sim3, _ := newRoomViewAt(t, snap, 80, 30)
	roomWaitText(t, app3, sim3, "待你回复 (1)")
	p3 := roomInboxSettled(t, app3, v3)
	roomWantAll(t, roomStripped(t, app3, sim3), "•Whichfeaturesgointo1.18.0and", "whichwaitfor1.19?", "[忽略全部]")
	if p3.askH < 1 || len(p3.runs) != p3.askH || p3.bodyH != 0 || p3.total != p3.headH+roomInboxCardLines(p3)+p3.askH {
		t.Fatalf("an ask without options = its question lines: %+v", p3)
	}
	for _, r := range p3.runs {
		if r.opt >= 0 || p3.detailY+r.y >= p3.total {
			t.Fatalf("no option runs, every run inside the inbox: %+v", p3)
		}
	}
}

// (11) The Dismiss button always fits (owner report 2027-01-02): with the
// English title ("Awaiting your reply (1)") and a long card title at 80 cols
// the button sits on the head line; at a width where title and button do not
// fit side by side the button takes its own line under the title instead of
// being dropped - visible on screen and live (a click clears) - and only a
// width below the title itself truncates the title, never the button.
func TestRoomViewInboxDismissAlwaysFits(t *testing.T) {
	card := &peers.RoomCard{Kind: peers.CardDone, Title: "Moneta 1.18.0 scope: two questions to scope the next App Store release (1.18.0)", Ref: "PR 1"}
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{roomCardRow(64, "moneta", "@human done", card)}
	for _, tc := range []struct {
		w, headH, dismissY int
	}{
		{80, 1, 0}, // 15 + 23 + 2 = 40 cells fit beside the title
		{40, 2, 1}, // content 38: the button goes to its own line
		{30, 2, 1}, // ... right-aligned on it
		{16, 2, 1}, // ... and truncated to the width when wider than it
	} {
		v, app, sim, _ := newRoomViewLangAt(t, snap, nil, tc.w, 30)
		roomWaitText(t, app, sim, "Awaiting")
		p := roomInboxSettled(t, app, v)
		if p.headH != tc.headH || p.dismissY != tc.dismissY || p.dismissX < 0 || p.dismissX+p.dismissW > p.w || p.total != p.headH+roomInboxCardLines(p) {
			t.Fatalf("w=%d: the button must always place inside the content: %+v", tc.w, p)
		}
		// The button is on screen where the plan says: its first cell is "["
		// and, when it fits whole, its last cell is "]" (else the cut mark).
		line := strings.Split(uiText(t, app, sim), "\n")[v.inbox.Bounds.Y+p.dismissY]
		cells := []rune(line)
		at := func(i int) rune {
			if i < 0 || i >= len(cells) {
				return 0
			}
			return cells[i]
		}
		first, last := v.inbox.Bounds.X+1+p.dismissX, v.inbox.Bounds.X+p.dismissX+p.dismissW
		wantLast := rune('…')
		if p.dismissW == textutil.Width("[ Dismiss all ]") {
			wantLast = ']'
		}
		if at(first) != '[' || at(last) != wantLast {
			t.Fatalf("w=%d: the Dismiss button must be drawn at plan x=%d w=%d on line %d: %q", tc.w, p.dismissX, p.dismissW, p.dismissY, line)
		}
		roomInboxClick(t, app, sim, v, "dismiss")
		waitForUI(t, app, fmt.Sprintf("w=%d: the Dismiss click cleared the card", tc.w), func() bool { return len(v.inboxCards) == 0 && !v.inbox.Visible })
		roomWaitNoText(t, app, sim, "Awaiting your reply")
	}
	// The zh title (10 cells) and button (12 cells) fit side by side down to
	// 24 cols; below that the button takes its own line too.
	v, app, sim, _ := newRoomViewAt(t, snap, 20, 30)
	roomWaitText(t, app, sim, "待你回复 (1)")
	p := roomInboxSettled(t, app, v)
	if p.headH != 2 || p.dismissY != 1 || p.dismissX < 0 {
		t.Fatalf("zh at 20 cols: the button must take its own line: %+v", p)
	}
	roomWantAll(t, roomStripped(t, app, sim), "[忽略全部]")
	// A width below the title truncates the title, never the button.
	v2, app2, _, _ := newRoomViewAt(t, snap, 12, 30)
	p2 := roomInboxSettled(t, app2, v2)
	if p2.dismissY != 1 || p2.dismissX != 0 || p2.dismissW != p2.w || !strings.HasSuffix(p2.title, "…") {
		t.Fatalf("at 12 cols the title is cut and the button keeps the width: %+v", p2)
	}
}

// (12) "c" closes the selected card on the human's side: with two cards
// waiting, c removes the selected (newest) one and nothing else - the other
// stays selected, the mode stays on, the keys stay in the composer and
// nothing is posted (no OnSay, no OnReply: the Room hears nothing); c on the
// last card empties the inbox, ends the mode and the head hint goes with it;
// the same snapshot does not bring the closed cards back.
func TestRoomViewInboxCloseKeyRemovesSelectedCard(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomCardSnapshot())
	roomWaitText(t, app, sim, "待你回复 (2)")
	// Outside the inbox mode a "c" is text for the composer, never a close.
	sim.InjectKeyBytes([]byte("c"))
	waitForUI(t, app, "c outside the mode is typed", func() bool { return v.composer.Value() == "c" && len(v.inboxCards) == 2 && cb.catchUps() == 0 })
	uiEval(t, app, func() bool { v.composer.SetValue(""); return true })
	waitForUI(t, app, "the composer is empty again", func() bool { return v.composer.Value() == "" })
	roomInboxEnter(t, v, app, sim)
	roomWaitText(t, app, sim, "↑↓ 卡片")
	roomWantAll(t, roomStripped(t, app, sim), "c关闭卡片")
	sim.InjectKeyBytes([]byte("c"))
	waitForUI(t, app, "c closed the selected card", func() bool { return len(v.inboxCards) == 1 && v.inboxCards[0].from == "alpha" })
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); !strings.Contains(got, "n=1 sel=alpha active=true composerFocused=true") {
		t.Fatalf("after the close: %s", got)
	}
	roomWaitText(t, app, sim, "待你回复 (1)")
	roomWaitText(t, app, sim, "Which branch?")
	roomWaitNoText(t, app, sim, "Choose the database")
	if cb.says() != 0 || len(cb.repliesSoFar()) != 0 || cb.catchUps() != 0 {
		t.Fatalf("a close posts nothing: says=%d replies=%v catchUps=%d", cb.says(), cb.repliesSoFar(), cb.catchUps())
	}
	// c on the last card: the inbox hides, the mode ends, every inbox hint
	// is gone and the stream gets the space back (the hidden node keeps its
	// last bounds; its height goes to 0 and the stream grows at the layout).
	streamWithCard := uiEval(t, app, func() int { return v.stream.Node.Bounds.H })
	sim.InjectKeyBytes([]byte("c"))
	waitForUI(t, app, "the last card closed", func() bool { return len(v.inboxCards) == 0 && !v.inbox.Visible && !v.inboxActive })
	waitForUI(t, app, "the hidden inbox gave its rows back to the stream", func() bool {
		return int(v.inbox.Style.Height.Value) == 0 && v.stream.Node.Bounds.H > streamWithCard
	})
	roomWaitNoText(t, app, sim, "待你回复")
	roomWaitNoText(t, app, sim, "收件箱")
	roomWaitNoText(t, app, sim, "忽略全部")
	if got := uiEval(t, app, func() string { return roomInboxState(v) }); got != "visible=false n=0 sel= active=false composerFocused=true" {
		t.Fatalf("after the last close: %s", got)
	}
	if got := uiEval(t, app, func() int { return int(v.inbox.Style.Height.Value) }); got != 0 {
		t.Fatalf("the hidden inbox takes no space: height %d", got)
	}
	// The same rows again: closed cards stay closed while the view lives.
	roomUpdate(t, v, app, roomCardSnapshot())
	roomWaitNoText(t, app, sim, "待你回复")
	if got := uiEval(t, app, func() int { return len(v.inboxCards) }); got != 0 {
		t.Fatalf("closed cards came back: %d", got)
	}
	if cb.says() != 0 || len(cb.repliesSoFar()) != 0 {
		t.Fatalf("closing must not post: says=%d replies=%v", cb.says(), cb.repliesSoFar())
	}
}

// (13) The inbox's height follows its plan at a narrow and a wide width: the
// node is exactly head + wrapped card lines + the selected card's body rows
// + its ask rows, the body node is as tall as the plan says, and the plan
// fits the height cap at both sizes (a wider width wraps less, so the plan is
// shorter there).
func TestRoomViewInboxHeightFollowsPlanAtWidths(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{roomCardRow(71, "alpha", "@human release decision", roomInboxTallCard())}
	totals := map[int]int{}
	for _, w := range []int{80, 120} {
		v, app, sim, _ := newRoomViewAt(t, snap, w, 30)
		roomWaitText(t, app, sim, "待你回复 (1)")
		p := roomInboxSettled(t, app, v)
		totals[w] = p.total
		g := uiEval(t, app, func() inboxGeom {
			g := inboxGeom{inbox: v.inbox.Bounds, composer: v.composer.Node.Bounds, h: v.inbox.Bounds.H, total: p.total, bodyH: p.bodyH, askH: p.askH,
				planW: p.w, maxH: p.maxH, headH: p.headH, cardLines: roomInboxCardLines(p), runBottom: p.detailY + lastRunY(p) + 1, hasRuns: len(p.runs) > 0}
			if v.inboxShownBody != nil {
				g.body = v.inboxShownBody.node.Bounds
			}
			return g
		})
		t.Logf("w=%d: %+v", w, g)
		if g.planW != w-2 || g.maxH <= 0 || g.total > g.maxH {
			t.Fatalf("w=%d: the plan must be measured at the content width and fit the height cap: %+v", w, g)
		}
		if g.h != g.total || g.total != g.headH+g.cardLines+g.bodyH+g.askH {
			t.Fatalf("w=%d: the inbox must be exactly head + card lines + body + asks: %+v", w, g)
		}
		if (w == 80 && g.cardLines < 2) || (w == 120 && g.cardLines != 1) {
			t.Fatalf("w=%d: the title wraps at 80 and not at 120: %+v", w, g)
		}
		if g.bodyH < 2 || g.bodyH > roomInboxBodyMaxLines || g.askH < 5 || g.askH > roomInboxAsksMaxLines || (g.hasRuns && g.runBottom > g.total) {
			t.Fatalf("w=%d: body and asks must drive the height inside their caps: %+v", w, g)
		}
		if g.body.H != g.bodyH || g.body.W <= 0 || g.inbox.Y+g.total > g.composer.Y {
			t.Fatalf("w=%d: the body node must be the plan's body and the inbox must end above the composer: %+v", w, g)
		}
		// Every planned part is on screen on one capture (the body node and the
		// option rows land in the frame after the question line).
		roomWaitAll(t, app, sim, "Thefixisondevbutmainalsohasthehotfix.", "•Whichbranchdowereleasefrom", "1)releasefromdev*", "•Secondquestion?", "1)a2)b", "3)waitforboth")
	}
	if totals[80] <= totals[120] {
		t.Fatalf("a narrower width wraps more, so its plan is taller: 80=%d 120=%d", totals[80], totals[120])
	}
}

// (14) A short terminal: the inbox never covers the composer and the status
// bar (owner report 2027-01-02 - before, a 12-row terminal pushed both off
// the screen). The plan is cut to inboxMaxH: the asks claim the rows under
// the head and the card lines first and end on "..." rather than a half
// ask, the body gets what is left (here nothing), and with more cards than
// rows the list keeps the selected card and ends on "..." as well.
func TestRoomViewInboxShortTerminalCutsWithEllipsis(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{roomCardRow(71, "alpha", "@human release decision", roomInboxTallCard())}
	v, app, sim, _ := newRoomViewAt(t, snap, 80, 12)
	roomWaitText(t, app, sim, "待你回复 (1)")
	p := roomInboxSettled(t, app, v)
	g := uiEval(t, app, func() inboxGeom {
		natural, _ := v.layoutInboxAsks(v.inboxCards[0], p.w, roomInboxAsksMaxLines)
		g := inboxGeom{inbox: v.inbox.Bounds, composer: v.composer.Node.Bounds, h: v.inbox.Bounds.H, total: p.total, bodyH: p.bodyH, askH: p.askH,
			maxH: p.maxH, headH: p.headH, cardLines: roomInboxCardLines(p), runBottom: p.detailY + lastRunY(p) + 1, natural: len(natural), hasRuns: len(p.runs) > 0}
		g.statusY, g.rootH = v.status.Bounds.Y, v.root.Bounds.H
		if v.inboxShownBody != nil {
			g.body = v.inboxShownBody.node.Bounds
		}
		return g
	})
	t.Logf("short: %+v", g)
	if g.maxH != 12-4-roomInboxStreamMin || g.total > g.maxH || g.h != g.total {
		t.Fatalf("the inbox must be cut to the rows the frame has: %+v", g)
	}
	if g.composer.Y+g.composer.H > g.rootH || g.statusY != g.rootH-1 || g.inbox.Y+g.total > g.composer.Y {
		t.Fatalf("the composer %v and the status bar (y=%d) must stay on a %d-row screen: inbox %v", g.composer, g.statusY, g.rootH, g.inbox)
	}
	if g.askH >= g.natural || g.askH <= 0 || g.bodyH != 0 || g.runBottom > g.total {
		t.Fatalf("the asks must be cut (not the whole list) and sit inside the inbox: %+v", g)
	}
	// The cut shows "...": the asks' last line is the inbox's last line, so
	// nothing is half-shown.
	if last := p.runs[len(p.runs)-1]; last.text != "..." || p.detailY+last.y != p.total-1 {
		t.Fatalf("the cut list must end on ... at the inbox's last line: %+v", p)
	}
	roomWaitAll(t, app, sim, "•Whichbranchdowereleasefrom", "...", "guard▮▮▮▮▯▯4/6")

	// More cards than rows: the list keeps the selected card (the newest)
	// and its neighbour, cuts the rest and says so; the composer stays.
	many := roomTestSnapshot()
	for i := 0; i < 8; i++ {
		many.Messages = append(many.Messages, roomCardRow(int64(80+i), fmt.Sprintf("seat%d", i), "@human pick",
			&peers.RoomCard{Kind: peers.CardDecision, Title: fmt.Sprintf("Decision %d about the next release scope", i)}))
	}
	v2, app2, sim2, _ := newRoomViewAt(t, many, 80, 9)
	roomWaitText(t, app2, sim2, "待你回复 (8)")
	p2 := roomInboxSettled(t, app2, v2)
	g2 := uiEval(t, app2, func() inboxGeom {
		return inboxGeom{inbox: v2.inbox.Bounds, composer: v2.composer.Node.Bounds, h: v2.inbox.Bounds.H, total: p2.total, maxH: p2.maxH, headH: p2.headH,
			cardLines: roomInboxCardLines(p2), statusY: v2.status.Bounds.Y, rootH: v2.root.Bounds.H, moreY: p2.moreY, selShown: roomInboxShown(p2, v2.inboxSel), detailY: p2.detailY}
	})
	t.Logf("many: %+v", g2)
	if g2.moreY < 0 || g2.moreY != g2.total-1 || g2.total != g2.maxH || g2.h != g2.total || !g2.selShown || g2.detailY >= 0 {
		t.Fatalf("a cut card list keeps the selected card and ends on ...: %+v", g2)
	}
	if g2.composer.Y+g2.composer.H > g2.rootH || g2.statusY != g2.rootH-1 {
		t.Fatalf("the composer %v and the status bar (y=%d) must stay on a %d-row screen", g2.composer, g2.statusY, g2.rootH)
	}
	roomWaitAll(t, app2, sim2, "▸!seat7", "Decision7aboutthenext", "...")
	roomWaitNoText(t, app2, sim2, "Decision0")

	// The same tall card on a 10-row screen: two rows go to the asks (the
	// question line, then "..."), the body none, the composer stays.
	v3, app3, sim3, _ := newRoomViewAt(t, snap, 80, 10)
	roomWaitText(t, app3, sim3, "待你回复 (1)")
	p3 := roomInboxSettled(t, app3, v3)
	if p3.total != p3.maxH || p3.bodyH != 0 || p3.askH != 2 || p3.runs[len(p3.runs)-1].text != "..." || p3.runs[0].opt >= 0 {
		t.Fatalf("10 rows: head + title + the question line + ...: %+v", p3)
	}
	if got := uiEval(t, app3, func() bool {
		return v3.composer.Node.Bounds.Y+v3.composer.Node.Bounds.H <= v3.root.Bounds.H && v3.status.Bounds.Y == v3.root.Bounds.H-1
	}); !got {
		t.Fatal("the composer and the status bar must stay on the 10-row screen")
	}
}

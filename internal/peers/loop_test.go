package peers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// The Room coordination loop (Room audit 2027-01-01): the Room host is the
// coordinator, every other agent - home included - is a seat. These pins hold
// the loop closed where it used to wait forever: a seat the host addressed
// that ends its turn without a Room post (P2 / P4), a seat closing while
// another waits on its ask (seat-to-seat), and a tripped conversation guard
// (P6).

// loopFleet is home + dev + the Room host, every runner recording.
func loopFleet(t *testing.T, guard int) (*Fleet, map[string]*fakeRunner) {
	t.Helper()
	f, runners, _ := newTestFleet(t, guard)
	home, err := f.Build(AgentSpec{Name: "home"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Spawn(AgentSpec{Name: "home", Role: "main", Workspace: "/host/ws", Home: true}, home, ""); err != nil {
		t.Fatal(err)
	}
	dev, err := f.Build(AgentSpec{Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/wt/dev"}, dev, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	return f, runners
}

// TestFleetSilentSeatFinishWakesRoomHost pins P2 / P4: the host addresses a
// seat (room_say @dev - the same wake an agent_spawn hand-off or a task
// assignment produces), the seat works and ends its turn WITHOUT a Room post:
// its final text stays in its panel. The human gets the "finished its turn"
// row (once per seat turn), and the host is woken with the seat's last words
// so it relays the outcome instead of waiting for a post that never comes. A
// seat the HUMAN addressed directly gets the row only - the human is in that
// loop already - and a turn that posted wakes nobody.
func TestFleetSilentSeatFinishWakesRoomHost(t *testing.T) {
	f, runners := loopFleet(t, 6)
	timers := useFinishedTimers(f)
	host, dev := runners[NameRoom], runners["dev"]
	hostBefore := len(host.texts())
	if _, err := f.Say(NameRoom, "@dev fix the flaky test"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, dev, 1)
	// The seat works (its stream is in its ring) and goes idle without posting.
	f.SetStatus("dev", true)
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventText, Text: "fixed "})
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventText, Text: "the timer in foo.go"})
	f.SetStatus("dev", false)
	if n := timers.settle(); n != 1 {
		t.Fatalf("one seat turn must open one finished-rows window, got %d", n)
	}
	if n := countNotices(f, "dev finished its turn"); n != 1 {
		t.Fatalf("the human must see the row once, got %d", n)
	}
	got := waitSubmitted(t, host, hostBefore+1)
	prompt := got[len(got)-1]
	if !strings.Contains(prompt, "dev finished its turn without posting") || !strings.Contains(prompt, "fixed the timer in foo.go") {
		t.Fatalf("the host must be woken with the seat's last words, got %q", prompt)
	}
	// Once per seat turn: the flags are spent, a second idle report wakes nobody.
	f.SetStatus("dev", false)
	if len(host.texts()) != hostBefore+1 {
		t.Fatal("one seat turn must wake the host once")
	}
	// A turn that posted in the Room is answered by the post itself: no row,
	// no host wake (the post named nobody).
	nHost, nDev := len(host.texts()), len(dev.texts())
	f.SetStatus("dev", true)
	if _, err := f.Say("dev", "the diff is in my panel, ask me for it"); err != nil {
		t.Fatal(err)
	}
	f.SetStatus("dev", false)
	timers.settle()
	if n := countNotices(f, "dev finished its turn"); n != 1 {
		t.Fatalf("a turn that posted must not be announced, got %d rows", n)
	}
	if len(host.texts()) != nHost {
		t.Fatal("a posted turn must not wake the host")
	}
	// The human addresses the seat directly: the row for the human, but the
	// coordinator is not pulled into a loop it did not start.
	if _, err := f.HumanSay("@dev and the lint?"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, dev, nDev+1)
	f.SetStatus("dev", true)
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventText, Text: "lint is clean"})
	f.SetStatus("dev", false)
	timers.settle()
	if n := countNotices(f, "dev finished its turn"); n != 2 {
		t.Fatalf("the row is the human's either way, got %d", n)
	}
	if len(host.texts()) != nHost {
		t.Fatal("a seat the human addressed must not wake the host")
	}
	// No closing text (the turn ended on a tool call): the host still learns,
	// with the last tool call in place of the words.
	if _, err := f.Say(NameRoom, "@dev now the docs"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, dev, nDev+2)
	f.SetStatus("dev", true)
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "c1", Name: "edit_file", Arguments: []byte(`{"path":"README.md"}`)}})
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "c1", Name: "edit_file"}, Result: "ok"})
	f.SetStatus("dev", false)
	got = waitSubmitted(t, host, nHost+1)
	if p := got[len(got)-1]; !strings.Contains(p, "edit_file") {
		t.Fatalf("without closing words the last tool call stands in, got %q", p)
	}
}

// TestFleetSilentFinishAfterASteerStillReportsToHost: the host dispatched the
// seat and another seat's mention steered it mid-turn - the turn is still the
// host's dispatch, so its silent end is reported to the host.
func TestFleetSilentFinishAfterASteerStillReportsToHost(t *testing.T) {
	f, runners := loopFleet(t, 6)
	host, dev := runners[NameRoom], runners["dev"]
	if _, err := f.Say(NameRoom, "@dev the login bug"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, dev, 1)
	nHost := len(host.texts())
	// reviewer (a seat) mentions dev while it works: a steer, same turn.
	if _, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv"}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Say("reviewer", "@dev seen this before?"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, dev, 2)
	f.SetStatus("dev", true)
	f.SetStatus("dev", false)
	waitSubmitted(t, host, nHost+1)
}

// TestFleetClosingAPeerEndsPendingAsks pins the seat-to-seat path: a seat
// closes while another waits on its peer_ask. The waiter used to sit until
// the timeout (up to 600s) with the peer gone; now the ask fails at once
// with the reason, so the asker re-plans instead of waiting for nobody. A
// reply that was already in flight still reaches the asker as a late reply.
func TestFleetClosingAPeerEndsPendingAsks(t *testing.T) {
	f, runners := loopFleet(t, 6)
	type outcome struct {
		q   AskOutcome
		err error
	}
	asked := make(chan outcome, 1)
	go func() {
		q, err := f.Ask(context.Background(), "home", "dev", "does the build pass?", MaxAskTimeout)
		asked <- outcome{q, err}
	}()
	waitSubmitted(t, runners["dev"], 1)
	if pending, err := f.Close("dev", Human, true); err != nil || pending {
		t.Fatalf("Close = pending %v, %v", pending, err)
	}
	select {
	case out := <-asked:
		if out.err == nil || !strings.Contains(out.err.Error(), "dev left the Room before answering") {
			t.Fatalf("the ask must fail naming the departed peer, got %v", out.err)
		}
		// A reply that was in flight is a late reply: through the Fleet's hook
		// it reaches the asker as a Room post that wakes it (reply.go).
		nHome := len(runners["home"].texts())
		f.room.Append(Message{From: "dev", Kind: KindPost, Text: "@home yes it passed", InReplyTo: out.q.Question.ID})
		if got := waitSubmitted(t, runners["home"], nHome+1); !strings.Contains(got[len(got)-1], "late reply") {
			t.Fatalf("the in-flight reply must reach the asker as a late reply, got %q", got[len(got)-1])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the ask must end when its peer leaves, not at the timeout")
	}
	// No waiter is left behind for the question.
	f.room.mu.Lock()
	n := len(f.room.waiters)
	f.room.mu.Unlock()
	if n != 0 {
		t.Fatalf("waiters = %d, want 0", n)
	}
}

// TestFleetGuardTripAsksTheHumanAndContinueResumes pins P6: when the
// conversation guard trips the human is told in the Room (a system row - IM,
// WebUI and the phone see it too, not only the terminal strip), and
// /continue lifts the guard AND re-wakes the agents whose posts it refused,
// so the stalled conversation resumes instead of everyone waiting for
// everyone. The human's own message lifts the guard too, but wakes nobody
// extra: the message itself is the input.
func TestFleetGuardTripAsksTheHumanAndContinueResumes(t *testing.T) {
	f, runners := loopFleet(t, 2)
	host, home, dev := runners[NameRoom], runners["home"], runners["dev"]
	if _, err := f.Say("dev", "@room one"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Say("dev", "@room two"); err != nil {
		t.Fatal(err) // the post that reaches the limit is allowed
	}
	if n := countNotices(f, "Conversation limit"); n != 1 {
		t.Fatalf("the trip must be announced once in the Room, got %d rows", n)
	}
	// Refused while tripped - and remembered, in order.
	for _, post := range []struct{ agent, text string }{{"home", "@room three"}, {"dev", "@room four"}, {"home", "@room five"}} {
		if _, err := f.Say(post.agent, post.text); err == nil || !strings.Contains(err.Error(), "guard") {
			t.Fatalf("%s must be refused while tripped: %v", post.text, err)
		}
	}
	if _, err := f.Ask(t.Context(), "home", "room", "still there?", DefaultAskTimeout); err == nil || !strings.Contains(err.Error(), "guard") {
		t.Fatalf("an ask must be refused like a post: %v", err)
	}
	nHost, nHome, nDev := len(host.texts()), len(home.texts()), len(dev.texts())
	woken := f.Continue()
	if strings.Join(woken, ",") != "home,dev" {
		t.Fatalf("/continue must re-wake the refused agents once each, got %v", woken)
	}
	if f.Guard().Tripped() {
		t.Fatal("/continue must lift the guard")
	}
	if got := waitSubmitted(t, home, nHome+1); !strings.Contains(got[len(got)-1], "/continue") {
		t.Fatalf("the refused agent must hear why it is woken, got %q", got[len(got)-1])
	}
	waitSubmitted(t, dev, nDev+1)
	if len(host.texts()) != nHost {
		t.Fatal("the host posted nothing refused: it is not re-woken")
	}
	// Nothing refused, nothing to resume.
	if again := f.Continue(); len(again) != 0 || len(home.texts()) != nHome+1 {
		t.Fatalf("a /continue with nothing refused must wake nobody, got %v", again)
	}
	// A human message lifts the guard as well - and clears the memory: their
	// message is the input, the refused agents are not re-woken on top.
	f.Say("dev", "@room six")
	f.Say("dev", "@room seven")
	if _, err := f.Say("home", "@room eight"); err == nil {
		t.Fatal("precondition: the guard must be tripped again")
	}
	if _, err := f.HumanSay("go on"); err != nil {
		t.Fatal(err)
	}
	nHome = len(home.texts())
	if got := f.Continue(); len(got) != 0 || len(home.texts()) != nHome {
		t.Fatalf("a human post must settle the refused agents, got %v", got)
	}
}

// TestFleetSilentFinishWithoutHostWakesNobody pins the degenerate shape: the
// host addressed the seat and left before the seat finished (closed by the
// human meanwhile) - the row is the human's, and nothing is woken or
// announced as unreachable.
func TestFleetSilentFinishWithoutHostWakesNobody(t *testing.T) {
	f, runners := loopFleet(t, 6)
	timers := useFinishedTimers(f)
	if _, err := f.Say(NameRoom, "@dev quick one"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, runners["dev"], 1)
	if pending, err := f.Close(NameRoom, Human, true); err != nil || pending {
		t.Fatalf("Close the host = pending %v, %v", pending, err)
	}
	nHost := len(runners[NameRoom].texts())
	f.SetStatus("dev", true)
	f.SetStatus("dev", false)
	timers.settle()
	if n := countNotices(f, "dev finished its turn"); n != 1 {
		t.Fatalf("row = %d", n)
	}
	if n := countNotices(f, "could not be woken"); n != 0 {
		t.Fatalf("without a host nothing is announced as unreachable, got %d", n)
	}
	if len(runners[NameRoom].texts()) != nHost {
		t.Fatal("a closed host is not woken")
	}
}

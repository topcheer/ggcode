package peers

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

var replyTokenRE = regexp.MustCompile(`\[reply_to=(\d+)\]`)

// wakingRunner is a fakeRunner that hands every wake digest to onWake - a test
// answers the question right there, the way the woken agent's turn would.
type wakingRunner struct {
	fakeRunner
	onWake func(digest string)
}

func (r *wakingRunner) Submit(text string) error {
	_ = r.fakeRunner.Submit(text)
	if r.onWake != nil {
		r.onWake(text)
	}
	return nil
}

// newAskFleet returns a fleet with alice (a plain fakeRunner) and bob (built
// by bobRunner); the fleet is returned with alice's runner.
func newAskFleet(t *testing.T, talkGuard int, bobRunner Runner) (*Fleet, *fakeRunner) {
	t.Helper()
	var alice *fakeRunner
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir(), TalkGuard: talkGuard,
		Build: func(spec AgentSpec) (Runner, error) {
			if spec.Name == "bob" {
				return bobRunner, nil
			}
			alice = &fakeRunner{}
			return alice, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		r, err := f.Build(AgentSpec{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Spawn(AgentSpec{Name: name, Role: "dev", Workspace: "/host/ws"}, r, ""); err != nil {
			t.Fatal(err)
		}
	}
	return f, alice
}

type askDone struct {
	out AskOutcome
	err error
}

// askAsync starts Ask in the background and returns the question once it is
// posted (through OnPost) and the channel the outcome arrives on.
func askAsync(t *testing.T, r *Room, ctx context.Context, from, peer, text string, timeout time.Duration) (Message, <-chan askDone) {
	t.Helper()
	posted := make(chan Message, 1)
	r.mu.Lock()
	prev := r.OnPost
	r.OnPost = func(m Message) {
		if prev != nil {
			prev(m)
		}
		select {
		case posted <- m:
		default:
		}
	}
	r.mu.Unlock()
	done := make(chan askDone, 1)
	go func() {
		out, err := r.Ask(ctx, from, peer, text, timeout)
		done <- askDone{out, err}
	}()
	select {
	case q := <-posted:
		return q, done
	case <-time.After(2 * time.Second):
		t.Fatal("Ask did not post the question")
		return Message{}, nil
	}
}

func waitersLeft(r *Room) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.waiters)
}

// memberPosts returns the Room rows that are not system notices (a Spawn
// announces a join row, which shifts the ids).
func memberPosts(r *Room) []Message {
	var out []Message
	for _, m := range r.Since(0) {
		if !IsSystem(m) {
			out = append(out, m)
		}
	}
	return out
}

// An explicit reply (in_reply_to = the question's id) from the awaited peer
// reaches the waiter; the question carries the mention and the token.
func TestRoomAskReplyRouting(t *testing.T) {
	r, err := OpenRoomAt("")
	if err != nil {
		t.Fatal(err)
	}
	var late []string
	r.SetOnLateReply(func(asker string, m Message) { late = append(late, asker+"|"+m.Text) })

	q, done := askAsync(t, r, context.Background(), "alice", "bob", "does the build pass?", time.Second)
	if q.ID != 1 || q.From != "alice" || q.Kind != KindPost || q.InReplyTo != 0 {
		t.Fatalf("question = %+v", q)
	}
	if want := "@bob does the build pass? [reply_to=1]"; q.Text != want {
		t.Fatalf("question text = %q, want %q", q.Text, want)
	}
	if !Addressed(q, "bob") || len(q.Mentions) != 1 || q.Mentions[0] != "bob" {
		t.Fatalf("question mentions = %v, want [bob]", q.Mentions)
	}
	if waitersLeft(r) != 1 {
		t.Fatalf("waiters = %d, want 1 while the asker waits", waitersLeft(r))
	}
	// A token reply from another agent is not the answer.
	if _, err := r.PostReply("carol", "@alice not me", q.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("a reply from another agent must not end the wait")
	case <-time.After(20 * time.Millisecond):
	}
	reply, err := r.PostReply("bob", "@alice yes, green", q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reply.InReplyTo != q.ID || reply.ID != 3 {
		t.Fatalf("reply = %+v, want in_reply_to %d", reply, q.ID)
	}
	got := <-done
	if got.err != nil || got.out.Reply == nil {
		t.Fatalf("Ask = %+v err %v, want the reply", got.out, got.err)
	}
	if got.out.Reply.ID != reply.ID || got.out.Question.ID != q.ID || got.out.Waited <= 0 {
		t.Fatalf("outcome = %+v", got.out)
	}
	if waitersLeft(r) != 0 {
		t.Fatalf("waiters = %d, want 0 after the reply", waitersLeft(r))
	}
	// carol's token reply found no waiter of its own: the asker was notified.
	if len(late) != 1 || late[0] != "alice|@alice not me" {
		t.Fatalf("late replies = %v, want [alice|@alice not me]", late)
	}
	// A reply to an unknown message is refused.
	if _, err := r.PostReply("bob", "x", 99); err == nil || !strings.Contains(err.Error(), "no message 99") {
		t.Fatalf("unknown reply target err = %v", err)
	}
}

// A peer that has not adopted reply_to is still heard: a plain post of the
// awaited peer that addresses the asker ends the wait; chatter that does not
// address the asker, and a question of its own, do not.
func TestRoomAskFallbackPlainMention(t *testing.T) {
	r, _ := OpenRoomAt("")
	_, done := askAsync(t, r, context.Background(), "alice", "bob", "status?", time.Second)
	r.Post("carol", "@alice I am not bob", KindPost)
	r.Post("bob", "@carol unrelated", KindPost)
	r.Post("bob", "@alice and you? [reply_to=5]", KindPost)
	select {
	case <-done:
		t.Fatal("chatter must not end the wait")
	case <-time.After(20 * time.Millisecond):
	}
	if _, err := r.Post("bob", "@alice green", KindPost); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.out.Reply == nil || got.out.Reply.Text != "@alice green" || got.out.Reply.InReplyTo != 0 {
		t.Fatalf("Ask = %+v err %v, want the plain mention as the reply", got.out, got.err)
	}
	if waitersLeft(r) != 0 {
		t.Fatalf("waiters = %d, want 0", waitersLeft(r))
	}
}

// A timeout leaves the asker empty-handed and drops the waiter; the reply that
// comes later reaches the late hook with the asker's name (the fleet posts the
// notice), except when the asker replies to itself. An unknown token is
// refused by PostReply before any routing.
func TestRoomAskTimeoutThenLateReply(t *testing.T) {
	r, _ := OpenRoomAt("")
	var late []string
	r.SetOnLateReply(func(asker string, m Message) { late = append(late, asker+"|"+m.Text) })

	start := time.Now()
	out, err := r.Ask(context.Background(), "alice", "bob", "status?", 30*time.Millisecond)
	if err != nil || out.Reply != nil || out.Question.ID != 1 {
		t.Fatalf("Ask = %+v err %v, want a timeout with the question", out, err)
	}
	if out.Waited < 30*time.Millisecond || time.Since(start) > 2*time.Second {
		t.Fatalf("Waited = %v, want about 30ms", out.Waited)
	}
	if waitersLeft(r) != 0 {
		t.Fatalf("waiters = %d, want 0 after the timeout", waitersLeft(r))
	}
	if _, err := r.PostReply("bob", "@alice late: green", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PostReply("alice", "talking to myself", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PostReply("bob", "@alice to a ghost", 42); err == nil {
		t.Fatal("an unknown reply target must be refused")
	}
	if len(late) != 1 || late[0] != "alice|@alice late: green" {
		t.Fatalf("late replies = %v, want [alice|@alice late: green]", late)
	}
	// Without the hook a late reply is just a message.
	r.SetOnLateReply(nil)
	if _, err := r.PostReply("bob", "@alice again late", 1); err != nil {
		t.Fatal(err)
	}
	if msgs := r.Messages(); len(msgs) != 4 {
		t.Fatalf("log = %d messages, want 4", len(msgs))
	}
}

// A cancelled context ends the wait with the ctx error and no reply; the
// waiter is gone, so a later reply is a late one.
func TestRoomAskCancel(t *testing.T) {
	r, _ := OpenRoomAt("")
	var late []string
	r.SetOnLateReply(func(asker string, m Message) { late = append(late, asker) })
	ctx, cancel := context.WithCancel(context.Background())
	_, done := askAsync(t, r, ctx, "alice", "bob", "status?", time.Minute)
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || got.out.Reply != nil || got.out.Question.ID != 1 {
			t.Fatalf("Ask = %+v err %v, want context.Canceled", got.out, got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Ask ignored the cancelled context")
	}
	if waitersLeft(r) != 0 {
		t.Fatalf("waiters = %d, want 0 after a cancel", waitersLeft(r))
	}
	if _, err := r.PostReply("bob", "@alice too late", 1); err != nil {
		t.Fatal(err)
	}
	if len(late) != 1 || late[0] != "alice" {
		t.Fatalf("late replies = %v, want [alice]", late)
	}
}

func TestRoomAskValidation(t *testing.T) {
	r, _ := OpenRoomAt("")
	for _, tc := range []struct{ from, peer, text, want string }{
		{"", "bob", "q", "asker and a peer"},
		{"alice", "", "q", "asker and a peer"},
		{"alice", "bob", "  ", "needs a question"},
		{"alice", "alice", "q", "cannot ask itself"},
	} {
		if _, err := r.Ask(nil, tc.from, tc.peer, tc.text, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Ask(%q,%q,%q) err = %v, want %q", tc.from, tc.peer, tc.text, err, tc.want)
		}
	}
	if r.Last() != 0 {
		t.Fatalf("an invalid ask posted message %d", r.Last())
	}
	// A question that already mentions the peer is posted as written (plus the
	// token); a nil context is tolerated.
	q, done := askAsync(t, r, context.Background(), "alice", "bob", "@bob already mentioned", time.Second)
	if q.Text != "@bob already mentioned [reply_to=1]" {
		t.Fatalf("question = %q", q.Text)
	}
	if _, err := r.PostReply("bob", "@alice substantive answer", q.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.out.Reply == nil {
		t.Fatalf("Ask = %+v err %v", got.out, got.err)
	}
}

// The whole path through the Fleet: the woken peer answers with Reply and the
// token it parsed from its digest; the asker's Ask returns that reply, and
// the asker is woken for the Room copy as well (it is mentioned).
func TestFleetAskInTimeThroughFleet(t *testing.T) {
	var f *Fleet
	bob := &wakingRunner{}
	bob.onWake = func(digest string) {
		m := replyTokenRE.FindStringSubmatch(digest)
		if m == nil {
			t.Errorf("digest carries no reply token: %q", digest)
			return
		}
		id, _ := strconv.ParseInt(m[1], 10, 64)
		if _, err := f.Reply("bob", "@alice yes, go test is green", id); err != nil {
			t.Errorf("Reply: %v", err)
		}
	}
	f, alice := newAskFleet(t, 0, bob)
	var _ FleetAPI = f

	out, err := f.Ask(context.Background(), "alice", "bob", "does the build pass?", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if out.Reply == nil || out.Reply.From != "bob" || out.Reply.Text != "@alice yes, go test is green" || out.Reply.InReplyTo != out.Question.ID {
		t.Fatalf("Ask = %+v", out)
	}
	// Bob was woken with a digest that names the asker and carries the token;
	// alice was woken for the reply (mentioned) with the Room copy.
	digests := bob.texts()
	if len(digests) != 1 || !strings.Contains(digests[0], "> alice: @bob does the build pass? [reply_to=") {
		t.Fatalf("bob digests = %q", digests)
	}
	if got := alice.texts(); len(got) != 1 || !strings.Contains(got[0], "> bob: @alice yes, go test is green") {
		t.Fatalf("alice digests = %q", got)
	}
	// The question and the reply are the two member rows of the Room.
	msgs := memberPosts(f.Room())
	if len(msgs) != 2 || msgs[0].From != "alice" || msgs[1].InReplyTo != msgs[0].ID {
		t.Fatalf("room = %+v", msgs)
	}
	if waitersLeft(f.Room()) != 0 {
		t.Fatalf("waiters = %d, want 0", waitersLeft(f.Room()))
	}
}

// Nobody answers in time: Ask returns without a reply; the reply that comes
// later is posted to the asker as a late notice mentioning it, in the
// replying agent's name.
func TestFleetAskLateReplyNotice(t *testing.T) {
	f, alice := newAskFleet(t, 0, &fakeRunner{})
	before := f.Room().Last()
	out, err := f.Ask(context.Background(), "alice", "bob", "status?", 30*time.Millisecond)
	if err != nil || out.Reply != nil || out.Question.ID != before+1 {
		t.Fatalf("Ask = %+v err %v, want a timeout", out, err)
	}
	if _, err := f.Reply("bob", "@alice green, sorry", out.Question.ID); err != nil {
		t.Fatal(err)
	}
	// The reply (with its token) and the notice the asker is mentioned in.
	msgs := memberPosts(f.Room())
	if len(msgs) != 3 || msgs[1].InReplyTo != out.Question.ID ||
		msgs[2].From != "bob" || msgs[2].Text != "@alice late reply: @alice green, sorry" || msgs[2].InReplyTo != 0 {
		t.Fatalf("room = %+v, want the reply and the late notice from bob", msgs)
	}
	// The asker was woken twice: by the reply (it is mentioned) and by the
	// notice; the notice itself is not routed again (no waiter, no token) so
	// nothing loops.
	if got := alice.texts(); len(got) != 2 || !strings.Contains(got[0], "> bob: @alice green, sorry") || !strings.Contains(got[1], "late reply") {
		t.Fatalf("alice digests = %q", got)
	}
	if n := len(memberPosts(f.Room())); n != 3 {
		t.Fatalf("room grew to %d member rows, want 3", n)
	}
}

// The guard stops questions and replies like every agent post; unknown
// agents are refused before anything is posted; a human post lifts it.
func TestFleetAskGuardAndUnknownAgents(t *testing.T) {
	f, _ := newAskFleet(t, 1, &fakeRunner{})
	if _, err := f.Say("alice", "first post trips the guard"); err != nil {
		t.Fatal(err)
	}
	if !f.Guard().Tripped() {
		t.Fatal("guard should be tripped after one agent post with limit 1")
	}
	if _, err := f.Ask(context.Background(), "alice", "bob", "q", time.Second); err == nil || !strings.Contains(err.Error(), "human input needed") {
		t.Fatalf("guarded Ask err = %v", err)
	}
	if _, err := f.Reply("bob", "@alice a", 1); err == nil || !strings.Contains(err.Error(), "human input needed") {
		t.Fatalf("guarded Reply err = %v", err)
	}
	if n := len(memberPosts(f.Room())); n != 1 {
		t.Fatalf("room = %d member rows, want only the first post", n)
	}
	for _, tc := range []struct {
		from, peer string
	}{{"alice", "nobody"}, {"nobody", "bob"}} {
		if _, err := f.Ask(context.Background(), tc.from, tc.peer, "q", time.Second); err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("Ask(%s, %s) err = %v, want not found", tc.from, tc.peer, err)
		}
	}
	if _, err := f.Reply("nobody", "x", 1); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent Reply err = %v", err)
	}
	// A human post resets the guard; the question then goes out and times out
	// quietly (bob never answers).
	if _, err := f.HumanSay("go on"); err != nil {
		t.Fatal(err)
	}
	before := f.Room().Last()
	out, err := f.Ask(context.Background(), "alice", "bob", "q", 20*time.Millisecond)
	if err != nil || out.Reply != nil || out.Question.ID != before+1 {
		t.Fatalf("Ask after the human post = %+v err %v", out, err)
	}
}

// Transcript returns the newest items of the agent's ring in client form and
// AgentInfo a consistent copy of the roster row.
func TestFleetTranscriptAndAgentInfo(t *testing.T) {
	f, _ := newAskFleet(t, 0, &fakeRunner{})
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "looking at the build"})
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "hmm"})
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "c1", Name: "read_file", Arguments: []byte(`{"path":"x"}`)}})
	f.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "c1", Name: "read_file"}, Result: "package main", IsError: true})
	items, err := f.Transcript("alice", 0)
	if err != nil || len(items) != 4 {
		t.Fatalf("Transcript = %+v err %v, want 4 items", items, err)
	}
	if items[0].Kind != TextKindText || items[2].Kind != TextKindToolCall || items[2].Tool != "read_file" || !items[3].IsError || items[3].Seq != 3 {
		t.Fatalf("items = %+v", items)
	}
	tail, err := f.Transcript("alice", 2)
	if err != nil || len(tail) != 2 || tail[0].Kind != TextKindToolCall || tail[1].Seq != 3 {
		t.Fatalf("tail = %+v err %v", tail, err)
	}
	if items, err := f.Transcript("bob", 5); err != nil || len(items) != 0 {
		t.Fatalf("bob without ring events = %+v err %v, want empty", items, err)
	}
	if _, err := f.Transcript("nobody", 5); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent Transcript err = %v", err)
	}
	f.SetStatus("alice", true)
	info, ok := f.AgentInfo("alice")
	if !ok || info.Name != "alice" || info.Role != "dev" || info.Status != StatusWorking || info.Workspace != "/host/ws" {
		t.Fatalf("AgentInfo = %+v ok %v", info, ok)
	}
	if _, ok := f.AgentInfo("nobody"); ok {
		t.Fatal("AgentInfo of an unknown agent must report false")
	}
}

// The human answers a pending question with its token (the IM = Room relay's
// [reply_to=N] path): the ask resolves with the human's message whoever was
// asked. A human token reply to a question nobody waits for reaches the late
// hook; one threaded under a plain post is an ordinary human message (no
// hook), and a human's plain post is never routed.
func TestRoomHumanTokenReplyResolvesAsk(t *testing.T) {
	r, _ := OpenRoomAt("")
	var late []string
	r.SetOnLateReply(func(asker string, m Message) { late = append(late, asker+"|"+m.Text) })

	q, done := askAsync(t, r, context.Background(), "alice", "bob", "status?", time.Second)
	reply, err := r.PostReply(Human, "green, I checked", q.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.out.Reply == nil || got.out.Reply.From != Human ||
		got.out.Reply.Text != "green, I checked" || got.out.Reply.ID != reply.ID || got.out.Reply.InReplyTo != q.ID {
		t.Fatalf("Ask = %+v err %v, want the human's reply", got.out, got.err)
	}
	if waitersLeft(r) != 0 {
		t.Fatalf("waiters = %d, want 0 after the human's reply", waitersLeft(r))
	}
	// Nobody waits any more: the late human reply goes to the hook for alice.
	if _, err := r.PostReply(Human, "and the lint too", q.ID); err != nil {
		t.Fatal(err)
	}
	plain, err := r.Post(Human, "@bob a plain post", KindPost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.PostReply(Human, "threaded under a plain post", plain.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Post(Human, "bare human post", KindPost); err != nil {
		t.Fatal(err)
	}
	if len(late) != 1 || late[0] != "alice|and the lint too" {
		t.Fatalf("late replies = %v, want only the human's late token reply", late)
	}
}

// waitDigests waits until the runner has at least n wake digests and returns them.
func waitDigests(t *testing.T, r *fakeRunner, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.texts(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := r.texts()
	t.Fatalf("runner got %d digests, want %d: %q", len(got), n, got)
	return nil
}

// Through the fleet: the human's token reply ends alice's wait and wakes
// nobody - alice hears it once, through the ask, not as a Room copy or a
// bare post routed to the Room agent - while the guard still counts the human
// post. A late human reply posts the notice that mentions the asker.
func TestFleetHumanReplyResolvesAskWithoutWake(t *testing.T) {
	f, alice := newAskFleet(t, 0, &fakeRunner{})
	question, done := askAsync(t, f.Room(), context.Background(), "alice", "bob", "status?", time.Second)
	// The human talks meanwhile: an ordinary bare post, routed to the Room
	// agent (alice, the first agent without a host) - one wake.
	if _, err := f.HumanSay("the build is green"); err != nil {
		t.Fatal(err)
	}
	if got := waitDigests(t, alice, 1); len(got) != 1 {
		t.Fatalf("alice digests = %q, want the bare human post only", got)
	}
	if _, err := f.Room().PostReply(Human, "green, I checked", question.ID); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.out.Reply == nil || got.out.Reply.From != Human || got.out.Reply.Text != "green, I checked" {
		t.Fatalf("Ask = %+v err %v, want the human's reply", got.out, got.err)
	}
	// The human's token reply woke nobody: the ask delivered it.
	time.Sleep(30 * time.Millisecond)
	if digests := alice.texts(); len(digests) != 1 {
		t.Fatalf("alice digests = %q, want none for the human's token reply", digests[1:])
	}
	if f.guard.Streak() != 0 {
		t.Fatalf("guard streak = %d, want 0: the human's posts count as human input", f.guard.Streak())
	}
	// Late: the human answers a question nobody waits for; the asker gets the
	// notice mentioning it, posted in the human's name.
	out, err := f.Ask(context.Background(), "alice", "bob", "and the lint?", 20*time.Millisecond)
	if err != nil || out.Reply != nil {
		t.Fatalf("Ask = %+v err %v, want a timeout", out, err)
	}
	if _, err := f.Room().PostReply(Human, "lint is clean too", out.Question.ID); err != nil {
		t.Fatal(err)
	}
	digests := waitDigests(t, alice, 2)
	if !strings.Contains(digests[1], "> "+Human+": @alice late reply: lint is clean too") {
		t.Fatalf("alice digests = %q, want the notice naming the human as its sender", digests)
	}
	msgs := memberPosts(f.Room())
	if n := len(msgs); n != 6 || msgs[n-1].From != Human || msgs[n-1].InReplyTo != 0 {
		t.Fatalf("room = %+v, want the notice as a plain human row", msgs)
	}
}

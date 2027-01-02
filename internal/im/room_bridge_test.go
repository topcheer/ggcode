package im

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// IM = Room (peer-agents US9). The four groups the task names: (a) a human
// IM message becomes a Room post and routes like the composer's, (b) agent
// posts relay with name_role prefixes in a batched digest and the human's own
// posts never echo, (c) approvals arrive numbered with the agent's name and
// "1" applies to that agent, (d) without a Room the legacy single-agent relay
// is unchanged. All through the dummy adapter's real inbound (/send) and
// outbound (/events) path.

// roomRecorderSink records what a relay emits (the imTextEmitter shape the
// relay needs); tests read it back.
type roomRecorderSink struct {
	mu       sync.Mutex
	texts    []string
	critical []string
	echoes   []string
}

func (s *roomRecorderSink) EmitText(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts = append(s.texts, text)
	return nil
}

func (s *roomRecorderSink) EmitCriticalText(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.critical = append(s.critical, text)
	return nil
}

func (s *roomRecorderSink) EmitUserTextExcept(text, excludeAdapter string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.echoes = append(s.echoes, text+"|"+excludeAdapter)
}

func (s *roomRecorderSink) snapshot() (texts, critical, echoes []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...), append([]string(nil), s.critical...), append([]string(nil), s.echoes...)
}

// criticalOnlySink fails every non-critical emit (what a full dispatch buffer
// does to EmitText) and records only what went out critically.
type criticalOnlySink struct {
	roomRecorderSink
	dropped []string
}

func (s *criticalOnlySink) EmitText(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropped = append(s.dropped, text)
	return errors.New("dispatch buffer full")
}

// fakeRoomBridge is the host side of the seam for the relay's own tests: it
// records what the relay asks of the Room.
type fakeRoomBridge struct {
	mu       sync.Mutex
	sessions map[string]string // session id -> roster agent running it
	said     []string
	replies  []string // "text|token"
	resolved []string // "agent|id|decision"
	agents   []RoomAgent
	resolve  func(agent, id, decision string) bool
}

func (f *fakeRoomBridge) HumanSay(text string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.said = append(f.said, text)
	return int64(len(f.said)), nil
}

func (f *fakeRoomBridge) HumanReply(text string, replyTo int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, text+"|"+itoa(replyTo))
	return int64(len(f.replies)), nil
}

func (f *fakeRoomBridge) Agents() []RoomAgent { return append([]RoomAgent(nil), f.agents...) }

func (f *fakeRoomBridge) AgentForSession(sessionID string) (string, bool) {
	name, ok := f.sessions[sessionID]
	return name, ok
}

func (f *fakeRoomBridge) ResolveApproval(agent, id, decision string) bool {
	f.mu.Lock()
	f.resolved = append(f.resolved, agent+"|"+id+"|"+decision)
	fn := f.resolve
	f.mu.Unlock()
	if fn != nil {
		return fn(agent, id, decision)
	}
	return true
}

func (f *fakeRoomBridge) record() (said, replies, resolved []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.said...), append([]string(nil), f.replies...), append([]string(nil), f.resolved...)
}

func (f *fakeRoomBridge) setResolve(fn func(agent, id, decision string) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolve = fn
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [24]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// postDummyInbound sends text the way a chat user would: the dummy adapter's
// /send endpoint, which runs the real Manager.HandleInbound path.
func postDummyInbound(t *testing.T, base, text string) {
	t.Helper()
	body := `{"text": ` + jsonString(text) + `}`
	resp, err := http.Post(base+"/send", "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("POST /send %q: %v", text, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /send %q: status %d", text, resp.StatusCode)
	}
}

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		case '\n':
			b.WriteString("\\n")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// textEvents returns the "text" and "round_done" events of the dummy stream.
func textEvents(ev dummyEvent) bool { return ev.Kind == "text" || ev.Kind == "round_done" }

// The dummy stream replays its whole buffer (since=0), so every read is
// cumulative: waitTextEvents blocks until n text events exist in total and
// returns them in order; textEventsSoFar reads live for d and returns
// everything so far - the "nothing else arrived" counterpart.
func waitTextEvents(t *testing.T, base string, n int) []string {
	t.Helper()
	evs := readDummyEventStream(t, base, n, textEvents)
	out := make([]string, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev.Content)
	}
	return out
}

func textEventsSoFar(t *testing.T, base string, d time.Duration) []string {
	t.Helper()
	evs := readDummyEventsFor(t, base, d, textEvents)
	out := make([]string, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev.Content)
	}
	return out
}

// newRoomHarness binds a dummy adapter, installs the relay over bridge on the
// manager (the real emitter is its sink, so what it emits reaches /events)
// and wires the daemon bridge so /send reaches the relay.
func newRoomHarness(t *testing.T, bridge RoomBridge) (base string, relay *RoomRelay) {
	t.Helper()
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	base = startDummyAdapterForTest(t, mgr, "dummy-room")
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	t.Cleanup(emitter.Close)
	relay = NewRoomRelay(bridge, emitter, ToolLangEn)
	mgr.SetRoom(relay)
	mgr.SetBridge(NewDaemonBridge(mgr, nil, emitter, nil, nil))
	return base, relay
}

// waitRecorded polls fn until it returns a non-empty value.
func waitRecorded(t *testing.T, what string, fn func() []string) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := fn(); len(got) > 0 {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
	return nil
}

func TestParseRoomApprovalReply(t *testing.T) {
	tests := []struct {
		text string
		want RoomApprovalReply
		ok   bool
	}{
		{text: "1", want: RoomApprovalReply{Number: 1, Decision: RoomDecisionAllow, BareNumber: true}, ok: true},
		// The live cards decide a number (they keep it for the session), not a count.
		{text: "3", want: RoomApprovalReply{Number: 3, Decision: RoomDecisionAllow, BareNumber: true}, ok: true},
		{text: "y", want: RoomApprovalReply{Decision: RoomDecisionAllow}, ok: true},
		{text: "YES", want: RoomApprovalReply{Decision: RoomDecisionAllow}, ok: true},
		{text: "n", want: RoomApprovalReply{Decision: RoomDecisionDeny}, ok: true},
		{text: "No", want: RoomApprovalReply{Decision: RoomDecisionDeny}, ok: true},
		{text: "a", want: RoomApprovalReply{Decision: RoomDecisionAlways}, ok: true},
		{text: "always", want: RoomApprovalReply{Decision: RoomDecisionAlways}, ok: true},
		{text: "n 2", want: RoomApprovalReply{Number: 2, Decision: RoomDecisionDeny}, ok: true},
		{text: "2 always", want: RoomApprovalReply{Number: 2, Decision: RoomDecisionAlways}, ok: true},
		{text: "y 1", want: RoomApprovalReply{Number: 1, Decision: RoomDecisionAllow}, ok: true},
		{text: "2 hours later", ok: false},
		{text: "n y", ok: false},
		{text: "1 2", ok: false},
		{text: "0", ok: false},
		{text: "-1", ok: false},
		{text: "what is the build status", ok: false},
		// The words of a conversation never answer a card: the docs promise y / n / a.
		{text: "ok", ok: false},
		{text: "allow", ok: false},
		{text: "deny", ok: false},
		{text: "nope", ok: false},
		{text: "好", ok: false},
		{text: "好的", ok: false},
		{text: "允许", ok: false},
		{text: "总是允许", ok: false},
		{text: "拒绝", ok: false},
	}
	for _, tt := range tests {
		got, ok := ParseRoomApprovalReply(tt.text)
		if ok != tt.ok || got != tt.want {
			t.Fatalf("ParseRoomApprovalReply(%q) = %+v, %v; want %+v, %v", tt.text, got, ok, tt.want, tt.ok)
		}
	}
}

func TestFormatRoomApprovalRequestNamesAgent(t *testing.T) {
	pending := []RoomApprovalInfo{{Number: 1, Agent: "alice_dev"}, {Number: 2, Agent: "bob_qa"}}
	got := FormatRoomApprovalRequest(ToolLangEn, RoomApprovalPrompt{Label: "alice_dev · dev", Number: 1, ToolName: "write_file", RawArgs: `{"path":"README.md"}`, Pending: pending})
	for _, want := range []string{"alice_dev · dev · #1", "Write README.md", "Reply 1 allow · a 1 always allow · n 1 deny", "\nPending: #1 alice_dev · #2 bob_qa"} {
		if !strings.Contains(got, want) {
			t.Fatalf("approval request %q lacks %q", got, want)
		}
	}
	if single := FormatRoomApprovalRequest(ToolLangEn, RoomApprovalPrompt{Label: "bob", Number: 1, ToolName: "read_file"}); strings.Contains(single, "Pending") || !strings.Contains(single, "bob · #1\n") {
		t.Fatalf("a single pending approval lists nothing, got %q", single)
	}
	zh := FormatRoomApprovalRequest(ToolLangZhCN, RoomApprovalPrompt{Label: "alice", Number: 2, ToolName: "write_file", Pending: pending})
	if !strings.Contains(zh, "需要审批 · alice · #2") || !strings.Contains(zh, "回复 2 允许") || !strings.HasSuffix(zh, "待审批：#1 alice_dev · #2 bob_qa") {
		t.Fatalf("zh approval request = %q", zh)
	}
	if res := FormatRoomApprovalResult(ToolLangEn, "alice_dev", "write_file", "allow"); !strings.Contains(res, "Allowed") || !strings.HasSuffix(res, "— alice_dev") {
		t.Fatalf("approval result = %q", res)
	}
}

// (a) A human IM message becomes a Room post from the human, through the real
// fleet's wake rules: an @mention wakes that agent, a bare message reaches the
// Room agent, nothing reaches the others; the chat it came from never sees the
// post echoed, another bound adapter does (the prompt echo).
func TestRoomRelayHumanMessageBecomesRoomPostAndRoutes(t *testing.T) {
	f, runners := newIMTestFleet(t)
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	bridge := &fleetRoomBridgeForTest{f: f}
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	base := startDummyAdapterForTest(t, mgr, "dummy-room")
	other := startDummyAdapterForTest(t, mgr, "dummy-other")
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	t.Cleanup(emitter.Close)
	relay := NewRoomRelay(bridge, emitter, ToolLangEn)
	mgr.SetRoom(relay)
	mgr.SetBridge(NewDaemonBridge(mgr, nil, emitter, nil, nil))

	postDummyInbound(t, base, "@reviewer check the lock order in agent_tool.go")
	got := waitSubmittedIM(t, runners["reviewer"], 1)
	if !strings.Contains(got[0], "check the lock order") {
		t.Fatalf("the mentioned agent must be woken with the message, got %q", got[0])
	}
	human := humanPosts(f)
	if len(human) != 1 || human[0].Kind != peers.KindPost || !strings.Contains(human[0].Text, "check the lock order") {
		t.Fatalf("the IM message must be the human's Room post (join rows aside), got %+v", human)
	}
	if len(human[0].Mentions) != 1 || human[0].Mentions[0] != "reviewer" {
		t.Fatalf("the post's mentions = %v, want [reviewer]", human[0].Mentions)
	}

	postDummyInbound(t, base, "what is everyone doing?")
	room := waitSubmittedIM(t, runners[peers.NameRoom], 1)
	if !strings.Contains(room[0], "what is everyone doing?") {
		t.Fatalf("a bare message must reach the Room agent, got %q", room[0])
	}
	if n := len(runners["dev"].list()); n != 0 {
		t.Fatalf("a bare message must not wake the home agent, got %v", runners["dev"].list())
	}
	if n := len(runners["reviewer"].list()); n != 1 {
		t.Fatalf("the bare message must not wake the other agent, got %v", runners["reviewer"].list())
	}

	// The Room log holds both posts as the human's; the relay never posts.
	if human := humanPosts(f); len(human) != 2 {
		t.Fatalf("room log holds %d human posts, want 2", len(human))
	}
	// The originating chat gets no echo of the human's own words (nor any
	// relayed post: no agent spoke); the other bound adapter gets the prompt
	// echo for both.
	if leak := textEventsSoFar(t, base, 300*time.Millisecond); len(leak) != 0 {
		t.Fatalf("the originating chat must not see the human's posts echoed, got %q", leak)
	}
	echoes := readDummyEventStream(t, other, 2, func(ev dummyEvent) bool { return strings.HasPrefix(ev.Content, "[User] ") })
	if !strings.Contains(echoes[0].Content, "check the lock order") || !strings.Contains(echoes[1].Content, "what is everyone doing?") {
		t.Fatalf("other adapters must see the prompt echo, got %+v", echoes)
	}
}

// (b) Agent posts relay with name_role prefixes, batched into one digest like
// the round summaries; a question flushes at once; the human's own posts and
// nothing else is echoed back.
func TestRoomRelayBatchesAgentPostsWithNameRolePrefix(t *testing.T) {
	prev := roomRelayFlushWindow
	roomRelayFlushWindow = 400 * time.Millisecond
	t.Cleanup(func() { roomRelayFlushWindow = prev })
	bridge := &fakeRoomBridge{}
	base, relay := newRoomHarness(t, bridge)

	relay.Post(RoomPost{ID: 1, From: "reviewer", Role: "reviewer", Kind: "post", Text: "looks good to me"})
	relay.Post(RoomPost{ID: 2, From: "human", Role: "", Kind: "post", Text: "thanks"})
	relay.Post(RoomPost{ID: 3, From: "dev", Role: "main", Kind: "post", Text: "landing the fix now"})
	relay.Post(RoomPost{ID: 4, From: "system", Kind: "join", Text: "qa joined · qa · /wt/qa"})

	want := "reviewer_reviewer: looks good to me\n\ndev_main: landing the fix now\n\n[room] qa joined · qa · /wt/qa"
	if got := waitTextEvents(t, base, 1); len(got) != 1 || got[0] != want {
		t.Fatalf("batched digest = %q, want exactly one message %q (a blank line between speakers)", got, want)
	}
	if extra := textEventsSoFar(t, base, 600*time.Millisecond); len(extra) != 1 {
		t.Fatalf("the batch must stay one message and the human's post must not echo, got %q", extra)
	}

	// A question (peer_ask with its reply token) is marked and goes out at
	// once; the next post starts a new batch.
	relay.Post(RoomPost{ID: 5, From: "dev", Role: "main", Kind: "post", Text: "@reviewer does the build pass? [reply_to=5]"})
	relay.Post(RoomPost{ID: 6, From: "qa", Role: "qa", Kind: "post", Text: "running the suite"})
	got := waitTextEvents(t, base, 3)
	if got[1] != "❓ dev_main: @reviewer does the build pass? [reply_to=5]" || got[2] != "qa_qa: running the suite" {
		t.Fatalf("question / following post = %q", got[1:])
	}
	if extra := textEventsSoFar(t, base, 600*time.Millisecond); len(extra) != 3 {
		t.Fatalf("nothing else may arrive, got %q", extra)
	}
}

// (c) Approvals arrive numbered with the agent's name and "1" applies to that
// agent - not to another agent's pending approval, even with the same request
// id - and a bare y / n keeps answering the oldest one.
func TestRoomRelayNumberedApprovalAppliesToThatAgent(t *testing.T) {
	bridge := &fakeRoomBridge{agents: []RoomAgent{{Name: "alice_dev", Role: "dev", Status: "idle"}, {Name: "bob_qa", Role: "qa", Status: "idle"}}}
	base, relay := newRoomHarness(t, bridge)

	relay.ApprovalRequested("alice_dev", "approval-1", "write_file", `{"path":"README.md"}`)
	relay.ApprovalRequested("bob_qa", "approval-1", "run_command", `{"command":"go test ./..."}`)
	prompts := waitTextEvents(t, base, 2)
	if !strings.Contains(prompts[0], "alice_dev · dev · #1") || !strings.Contains(prompts[0], "Write README.md") || !strings.Contains(prompts[0], "Reply 1 allow") {
		t.Fatalf("first approval prompt = %q", prompts[0])
	}
	if !strings.Contains(prompts[1], "bob_qa · qa · #2") || !strings.Contains(prompts[1], "go test ./...") || !strings.HasSuffix(prompts[1], "Pending: #1 alice_dev · #2 bob_qa") {
		t.Fatalf("second approval prompt = %q", prompts[1])
	}
	if got := relay.PendingApprovals(); len(got) != 2 || got[0].Agent != "alice_dev" || got[1].Number != 2 {
		t.Fatalf("pending = %+v", got)
	}

	postDummyInbound(t, base, "1")
	resolved := waitRecorded(t, "the first approval to be resolved", func() []string { _, _, r := bridge.record(); return r })
	if len(resolved) != 1 || resolved[0] != "alice_dev|approval-1|allow" {
		t.Fatalf("reply 1 must allow alice_dev's approval only, got %v", resolved)
	}
	got := waitTextEvents(t, base, 3)
	if !strings.Contains(got[2], "Allowed") || !strings.HasSuffix(got[2], "— alice_dev") {
		t.Fatalf("result = %q, want the allowed result naming alice_dev", got[2])
	}

	// The oldest pending one is now bob's: a bare "n" denies it.
	postDummyInbound(t, base, "n")
	resolved = waitRecorded(t, "the second approval to be resolved", func() []string {
		_, _, r := bridge.record()
		if len(r) < 2 {
			return nil
		}
		return r
	})
	if resolved[1] != "bob_qa|approval-1|deny" {
		t.Fatalf("reply n must deny bob_qa's approval, got %v", resolved)
	}
	got = waitTextEvents(t, base, 4)
	if !strings.Contains(got[3], "Denied") || !strings.HasSuffix(got[3], "— bob_qa") {
		t.Fatalf("result = %q, want the denied result naming bob_qa", got[3])
	}
	if got := relay.PendingApprovals(); len(got) != 0 {
		t.Fatalf("nothing may stay pending, got %+v", got)
	}

	// A number without a pending approval is a plain message again, and a
	// plain post never shows up on the chat it came from.
	postDummyInbound(t, base, "1")
	said := waitRecorded(t, "the bare number to become a post", func() []string { s, _, _ := bridge.record(); return s })
	if said[0] != "1" {
		t.Fatalf("with nothing pending a number is a plain post, got %v", said)
	}
	if got := textEventsSoFar(t, base, 300*time.Millisecond); len(got) != 4 {
		t.Fatalf("a plain post must not emit to the originating chat, got %q", got)
	}
}

// The host's ApprovalResolved callback (the shell resolves on its UI thread)
// removes the entry and reports the outcome itself; a reply for an entry that
// is gone tells the human so instead of touching another agent's approval.
func TestRoomRelayApprovalResolvedCallbackAndExpiredReply(t *testing.T) {
	var relayRef *RoomRelay
	bridge := &fakeRoomBridge{}
	bridge.setResolve(func(agent, id, decision string) bool {
		// A real host reports the resolution from inside the resolve call.
		relayRef.ApprovalResolved(agent, id, "write_file", decision)
		return true
	})
	base, relay := newRoomHarness(t, bridge)
	relayRef = relay

	relay.ApprovalRequested("alice_dev", "approval-7", "write_file", `{"path":"a.go"}`)
	waitTextEvents(t, base, 1)
	postDummyInbound(t, base, "a")
	resolved := waitRecorded(t, "the approval to be resolved", func() []string { _, _, r := bridge.record(); return r })
	if resolved[0] != "alice_dev|approval-7|always" {
		t.Fatalf("a = always allow for the oldest, got %v", resolved)
	}
	got := waitTextEvents(t, base, 2)
	if !strings.Contains(got[1], "Always allowed") || !strings.HasSuffix(got[1], "— alice_dev") {
		t.Fatalf("the host's callback must report the result, got %q", got[1])
	}
	if extra := textEventsSoFar(t, base, 300*time.Millisecond); len(extra) != 2 {
		t.Fatalf("the result must not be reported twice, got %q", extra)
	}

	// A host that cannot resolve (the request expired) makes the relay drop the
	// entry and say so. Card numbers are stable: bob's is still #2 after
	// alice's #1 went away.
	relay.ApprovalRequested("bob_qa", "approval-9", "read_file", `{"path":"b.go"}`)
	waitTextEvents(t, base, 3)
	bridge.setResolve(func(string, string, string) bool { return false })
	postDummyInbound(t, base, "2")
	got = waitTextEvents(t, base, 4)
	if !strings.Contains(got[3], "no longer waiting") || !strings.Contains(got[3], "bob_qa") {
		t.Fatalf("expired reply notice = %q", got[3])
	}
	if got := relay.PendingApprovals(); len(got) != 0 {
		t.Fatalf("the expired entry must be dropped, got %+v", got)
	}
}

// A reply that carries a question's token is routed as the answer (in_reply_to
// set, the asker mentioned); the same words without the token are a plain post.
func TestRoomRelayReplyTokenRoutesAsAnswer(t *testing.T) {
	bridge := &fakeRoomBridge{agents: []RoomAgent{{Name: "dev", Role: "main", Status: "idle"}, {Name: "reviewer", Role: "reviewer", Status: "idle"}}}
	base, relay := newRoomHarness(t, bridge)
	relay.Post(RoomPost{ID: 5, From: "dev", Role: "main", Kind: "post", Text: "@reviewer does the build pass? [reply_to=5]"})
	waitTextEvents(t, base, 1)

	postDummyInbound(t, base, "@dev yes, go test is green [reply_to=5]")
	replies := waitRecorded(t, "the token reply", func() []string { _, r, _ := bridge.record(); return r })
	if replies[0] != "@dev yes, go test is green|5" {
		t.Fatalf("token reply = %v, want the text (token stripped) threaded to question 5", replies)
	}

	// Without a mention the relay names the asker so the answer wakes it.
	postDummyInbound(t, base, "it passes on linux [reply_to=5]")
	replies = waitRecorded(t, "the second token reply", func() []string {
		_, r, _ := bridge.record()
		if len(r) < 2 {
			return nil
		}
		return r
	})
	if replies[1] != "@dev it passes on linux|5" {
		t.Fatalf("token reply without a mention must name the asker, got %v", replies)
	}

	postDummyInbound(t, base, "@reviewer same question, no token")
	said := waitRecorded(t, "the plain post", func() []string { s, _, _ := bridge.record(); return s })
	if said[0] != "@reviewer same question, no token" {
		t.Fatalf("without the token the text is a plain post, got %v", said)
	}
	if _, replies, _ := bridge.record(); len(replies) != 2 {
		t.Fatalf("a plain post must not be threaded, replies = %v", replies)
	}
}

// /agents lists the roster; /all mentions every agent but the Room host -
// whichever way the roster spells it - and never echoes into the chat the
// command came from.
func TestRoomRelaySlashAgentsAndAll(t *testing.T) {
	bridge := &fakeRoomBridge{agents: []RoomAgent{
		{Name: "home", Role: "main", Status: "working"},
		{Name: "reviewer", Role: "reviewer", Status: "idle"},
		{Name: "room", Role: "host", Status: "idle"}, // the fleet lists the Room host as "host"
	}}
	base, _ := newRoomHarness(t, bridge)
	postDummyInbound(t, base, "/agents")
	got := waitTextEvents(t, base, 1)
	want := "Agents (3):\n- home · main · working\n- reviewer · reviewer · idle\n- room · host · idle"
	if got[0] != want {
		t.Fatalf("/agents = %q, want %q", got[0], want)
	}
	postDummyInbound(t, base, "/all status please")
	said := waitRecorded(t, "/all to post", func() []string { s, _, _ := bridge.record(); return s })
	if said[0] != "@home @reviewer status please" {
		t.Fatalf("/all post = %q, want the agents and not the Room host", said[0])
	}
	// The chat it came from sees nothing of the post (no "[User]" echo).
	if extra := textEventsSoFar(t, base, 300*time.Millisecond); len(extra) != 1 {
		t.Fatalf("/all must not echo into the source chat, got %q", extra)
	}
	// A caller that knows the source chat gets the echo on the other adapters
	// only, like any human post; a roster that spells the host "room" skips
	// it too.
	rec := &roomRecorderSink{}
	NewRoomRelay(bridge, rec, ToolLangEn).HandleSlashFrom("/all hi", "tg")
	if _, _, echoes := rec.snapshot(); len(echoes) != 1 || echoes[0] != "@home @reviewer hi|tg" {
		t.Fatalf("/all echo must go to the other adapters only, got %v", echoes)
	}
	if got := mentionAllText([]RoomAgent{{Name: "room", Role: "room"}, {Name: "dev", Role: "main"}}, "x"); got != "@dev x" {
		t.Fatalf("the host spelled room must be skipped too, got %q", got)
	}
	// Other slash commands are not the relay's.
	if NewRoomRelay(bridge, &roomRecorderSink{}, ToolLangEn).HandleSlash("/status") {
		t.Fatal("/status must stay with the IM registry")
	}
}

// Through the production path (/send -> DaemonBridge.SubmitInboundMessage ->
// HandleSlashFrom with the source adapter) /all's post is echoed to the other
// bound adapters only: the chat it came from never sees "[User] @a @b …".
func TestRoomRelayAllEchoesToOtherAdaptersOnlyViaDaemonPath(t *testing.T) {
	bridge := &fakeRoomBridge{agents: []RoomAgent{{Name: "home", Role: "main", Status: "idle"}, {Name: "reviewer", Role: "reviewer", Status: "idle"}}}
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	base := startDummyAdapterForTest(t, mgr, "dummy-room")
	other := startDummyAdapterForTest(t, mgr, "dummy-other")
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	t.Cleanup(emitter.Close)
	mgr.SetRoom(NewRoomRelay(bridge, emitter, ToolLangEn))
	mgr.SetBridge(NewDaemonBridge(mgr, nil, emitter, nil, nil))

	postDummyInbound(t, base, "/all status please")
	said := waitRecorded(t, "/all to post", func() []string { s, _, _ := bridge.record(); return s })
	if said[0] != "@home @reviewer status please" {
		t.Fatalf("/all post = %q", said[0])
	}
	echoes := readDummyEventStream(t, other, 1, func(ev dummyEvent) bool { return strings.HasPrefix(ev.Content, "[User] ") })
	if !strings.Contains(echoes[0].Content, "[User] @home @reviewer status please") {
		t.Fatalf("the other adapter must see the /all echo, got %+v", echoes)
	}
	if leak := textEventsSoFar(t, base, 300*time.Millisecond); len(leak) != 0 {
		t.Fatalf("the source chat must not see the /all echo, got %q", leak)
	}
}

// A conversational word never answers a card: "好的", "ok" and the other
// former synonyms are the human's Room post while the approval keeps waiting;
// a bare number answers only within roomApprovalNumberWindow of the card, a
// reply that names its decision ("n 2") never expires.
func TestRoomRelayApprovalWordsAreYNAOnlyAndBareNumbersExpire(t *testing.T) {
	bridge := &fakeRoomBridge{agents: []RoomAgent{{Name: "alice_dev", Role: "dev", Status: "working"}}}
	base, relay := newRoomHarness(t, bridge)
	relay.ApprovalRequested("alice_dev", "approval-1", "write_file", `{"path":"README.md"}`)
	waitTextEvents(t, base, 1)

	words := []string{"好的", "ok", "允许", "yes please"}
	for _, word := range words {
		postDummyInbound(t, base, word)
	}
	said := waitRecorded(t, "the conversational words to become Room posts", func() []string {
		s, _, _ := bridge.record()
		if len(s) >= len(words) {
			return s
		}
		return nil
	})
	if strings.Join(said, "|") != strings.Join(words, "|") {
		t.Fatalf("conversational words must be posted to the Room as is, got %v", said)
	}
	if _, _, resolved := bridge.record(); len(resolved) != 0 {
		t.Fatalf("no conversational word may touch the approval, resolved %v", resolved)
	}
	if got := relay.PendingApprovals(); len(got) != 1 || got[0].Number != 1 {
		t.Fatalf("the approval must keep waiting, got %+v", got)
	}

	// "1" right after the card went out is its answer.
	postDummyInbound(t, base, "1")
	resolved := waitRecorded(t, "the numbered reply", func() []string { _, _, r := bridge.record(); return r })
	if resolved[0] != "alice_dev|approval-1|allow" {
		t.Fatalf("reply 1 must allow alice_dev's approval, got %v", resolved)
	}

	// The next card: 120 s later a bare "1" is the human's message again.
	relay.ApprovalRequested("alice_dev", "approval-2", "run_command", `{"command":"go test ./..."}`)
	waitTextEvents(t, base, 3)
	relay.mu.Lock()
	relay.lastApprovalPromptAt = time.Now().Add(-roomApprovalNumberWindow - time.Second)
	relay.mu.Unlock()
	postDummyInbound(t, base, "1")
	said = waitRecorded(t, "the stale number to become a post", func() []string {
		s, _, _ := bridge.record()
		if len(s) >= len(words)+1 {
			return s
		}
		return nil
	})
	if said[len(words)] != "1" {
		t.Fatalf("a number after the window must be posted as is, got %v", said)
	}
	if _, _, resolved := bridge.record(); len(resolved) != 1 {
		t.Fatalf("a stale number must not resolve anything, resolved %v", resolved)
	}
	if got := relay.PendingApprovals(); len(got) != 1 || got[0].Number != 2 {
		t.Fatalf("the second approval must keep waiting as #2, got %+v", got)
	}
	// A reply that names its decision is unambiguous: after the window it
	// still answers the card it names.
	postDummyInbound(t, base, "n 2")
	resolved = waitRecorded(t, "the decision reply after the window", func() []string {
		_, _, r := bridge.record()
		if len(r) >= 2 {
			return r
		}
		return nil
	})
	if resolved[1] != "alice_dev|approval-2|deny" {
		t.Fatalf("n 2 must deny card #2 after the window, got %v", resolved)
	}
}

// Numbers are the cards' for the whole session: after #1 is answered, "n 2"
// still means bob's card; a number that names no live card gets the "no
// approval" line with the pending list instead of becoming a Room post.
func TestRoomRelayStaleApprovalNumberGetsFeedbackNotAPost(t *testing.T) {
	bridge := &fakeRoomBridge{agents: []RoomAgent{{Name: "alice_dev", Role: "dev", Status: "working"}, {Name: "bob_qa", Role: "qa", Status: "working"}}}
	base, relay := newRoomHarness(t, bridge)
	relay.ApprovalRequested("alice_dev", "approval-1", "write_file", `{"path":"README.md"}`)
	relay.ApprovalRequested("bob_qa", "approval-2", "run_command", `{"command":"go test ./..."}`)
	waitTextEvents(t, base, 2)
	postDummyInbound(t, base, "1")
	waitTextEvents(t, base, 3)
	if got := relay.PendingApprovals(); len(got) != 1 || got[0].Number != 2 || got[0].Agent != "bob_qa" {
		t.Fatalf("bob's card must keep its number 2 after #1 went away, got %+v", got)
	}

	postDummyInbound(t, base, "n 3")
	got := waitTextEvents(t, base, 4)
	if want := "⚠ There is no approval #3 (1 pending)\nPending: #2 bob_qa"; got[3] != want {
		t.Fatalf("out-of-range feedback = %q, want %q", got[3], want)
	}
	if said, _, _ := bridge.record(); len(said) != 0 {
		t.Fatalf("an out-of-range number must not become a Room post, got %v", said)
	}
	if pending := relay.PendingApprovals(); len(pending) != 1 || pending[0].Number != 2 {
		t.Fatalf("the approval must keep waiting, got %+v", pending)
	}
	// The reply the human meant still works: #2 is bob's card.
	postDummyInbound(t, base, "n 2")
	resolved := waitRecorded(t, "the reply to #2", func() []string {
		_, _, r := bridge.record()
		if len(r) >= 2 {
			return r
		}
		return nil
	})
	if resolved[1] != "bob_qa|approval-2|deny" {
		t.Fatalf("n 2 must deny bob's card, got %v", resolved)
	}
}

// An agent asks the human with room_say ("@human Postgres?"), which carries
// no reply token; the bare answer within roomQuestionReplyWindow is posted to
// the asker - not to the Room host a bare post would reach - and the chat is
// told where it went. After the window a bare message is the host's again.
func TestRoomRelayBareAnswerReachesTheAskerNotTheHost(t *testing.T) {
	f, runners := newIMTestFleet(t)
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	base := startDummyAdapterForTest(t, mgr, "dummy-room")
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	t.Cleanup(emitter.Close)
	relay := NewRoomRelay(&fleetRoomBridgeForTest{f: f}, emitter, ToolLangZhCN)
	mgr.SetRoom(relay)
	mgr.SetBridge(NewDaemonBridge(mgr, nil, emitter, nil, nil))

	relay.Post(RoomPost{ID: 21, From: "dev", Role: "main", Kind: "post", Text: "@human Postgres or MySQL?"})
	if got := waitTextEvents(t, base, 1); got[0] != "dev_main: @human Postgres or MySQL?" {
		t.Fatalf("question digest = %q", got)
	}

	postDummyInbound(t, base, "Postgres")
	woken := waitSubmittedIM(t, runners["dev"], 1)
	if !strings.Contains(woken[0], "@dev Postgres") {
		t.Fatalf("the asker must be woken with the answer, got %q", woken[0])
	}
	if n := len(runners[peers.NameRoom].list()); n != 0 {
		t.Fatalf("the Room host must not be woken by the answer, got %v", runners[peers.NameRoom].list())
	}
	human := humanPosts(f)
	if len(human) != 1 || human[0].Text != "@dev Postgres" || len(human[0].Mentions) != 1 || human[0].Mentions[0] != "dev" {
		t.Fatalf("the answer must be the human's post naming the asker, got %+v", human)
	}
	got := waitTextEvents(t, base, 2)
	if got[1] != "↳ 已转给 dev" {
		t.Fatalf("the chat must be told where the answer went, got %q", got[1])
	}
	if extra := textEventsSoFar(t, base, 300*time.Millisecond); len(extra) != 2 {
		t.Fatalf("the answer must not echo into the chat it came from, got %q", extra)
	}

	// Three minutes later the question has expired: a bare message is the
	// Room host's again, and the asker is not woken a second time.
	relay.mu.Lock()
	relay.lastAsk.at = time.Now().Add(-roomQuestionReplyWindow - time.Second)
	relay.mu.Unlock()
	postDummyInbound(t, base, "MySQL then")
	room := waitSubmittedIM(t, runners[peers.NameRoom], 1)
	if !strings.Contains(room[0], "MySQL then") {
		t.Fatalf("after the window a bare message must reach the Room host, got %q", room[0])
	}
	if n := len(runners["dev"].list()); n != 1 {
		t.Fatalf("the asker must not be woken again, got %v", runners["dev"].list())
	}
	if extra := textEventsSoFar(t, base, 300*time.Millisecond); len(extra) != 2 {
		t.Fatalf("nothing more may reach the chat, got %q", extra)
	}
}

// A question or an urgent post is a message the human must see: it goes out
// through EmitCriticalText (which waits for buffer room) like an approval,
// while the ordinary digest keeps using EmitText.
func TestRoomRelayQuestionsAndUrgentPostsGoOutCritical(t *testing.T) {
	sink := &criticalOnlySink{}
	relay := NewRoomRelay(&fakeRoomBridge{}, sink, ToolLangEn)
	relay.Post(RoomPost{ID: 5, From: "dev", Role: "main", Kind: "post", Text: "@human which config? [reply_to=5]"})
	relay.Post(RoomPost{ID: 6, From: "qa", Role: "qa", Kind: "post", Text: "prod is down", Urgent: true})
	texts, critical, _ := sink.snapshot()
	if len(texts) != 0 || len(critical) != 2 || critical[0] != "❓ dev_main: @human which config? [reply_to=5]" || critical[1] != "qa_qa: prod is down" {
		t.Fatalf("question and urgent post must go out critical: texts=%q critical=%q", texts, critical)
	}
	// An ordinary digest is not critical - this sink drops it, as a full
	// buffer would.
	relay.Post(RoomPost{ID: 7, From: "reviewer", Role: "reviewer", Kind: "post", Text: "looks good"})
	relay.Close()
	texts, critical, _ = sink.snapshot()
	if len(texts) != 0 || len(critical) != 2 {
		t.Fatalf("nothing more may go out critical, texts=%q critical=%q", texts, critical)
	}
	if len(sink.dropped) != 1 || sink.dropped[0] != "reviewer_reviewer: looks good" {
		t.Fatalf("the ordinary digest keeps the EmitText path, dropped %q", sink.dropped)
	}
}

// Flushes are serialized under emitMu: concurrent urgent posts and timer
// flushes go out in the order they collected their batches and every line is
// emitted exactly once.
func TestRoomRelayConcurrentFlushesEmitEveryLineOnce(t *testing.T) {
	prev := roomRelayFlushWindow
	roomRelayFlushWindow = 5 * time.Millisecond
	t.Cleanup(func() { roomRelayFlushWindow = prev })
	sink := &roomRecorderSink{}
	relay := NewRoomRelay(&fakeRoomBridge{}, sink, ToolLangEn)
	const n = 60
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			relay.Post(RoomPost{ID: int64(i + 1), From: "dev", Role: "main", Kind: "post", Text: fmt.Sprintf("line %02d", i), Urgent: i%3 == 0})
		}(i)
	}
	wg.Wait()
	relay.Close()
	texts, critical, _ := sink.snapshot()
	total := 0
	for _, m := range texts {
		total += strings.Count(m, "dev_main: line ")
	}
	for _, m := range critical {
		total += strings.Count(m, "dev_main: line ")
	}
	if total != n {
		t.Fatalf("%d lines posted, %d emitted across %d texts and %d critical digests", n, total, len(texts), len(critical))
	}
}

// A status row (Notice) is a "[room] …" line in the next digest: a change of
// speaker gets a blank line, consecutive lines of one speaker stay together.
func TestRoomRelayNoticeBatchesAsARoomRow(t *testing.T) {
	sink := &roomRecorderSink{}
	relay := NewRoomRelay(&fakeRoomBridge{}, sink, ToolLangEn)
	relay.Post(RoomPost{ID: 1, From: "dev", Role: "main", Kind: "post", Text: "landing it"})
	relay.Post(RoomPost{ID: 2, From: "dev", Role: "main", Kind: "post", Text: "tests pass"})
	relay.Notice("dev finished")
	relay.Notice("reviewer failed: boom")
	relay.Close()
	texts, critical, echoes := sink.snapshot()
	want := "dev_main: landing it\ndev_main: tests pass\n\n[room] dev finished\n[room] reviewer failed: boom"
	if len(texts) != 1 || texts[0] != want {
		t.Fatalf("digest = %q, want exactly one message %q", texts, want)
	}
	if len(critical) != 0 || len(echoes) != 0 {
		t.Fatalf("a status row is neither critical nor an echo: critical=%q echoes=%q", critical, echoes)
	}
}

// (d) Without a Room the legacy single-agent relay is byte-identical: the
// human's message runs the agent and the round text goes out verbatim, with
// no prefix and no echo; the approval prompt and result are the legacy texts.
func TestRoomRelayLegacySingleAgentRelayUnchangedWithoutRoom(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	base := startDummyAdapterForTest(t, mgr, "dummy-legacy")
	prov := &daemonBridgeMetricsProvider{events: []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "pong"},
		{Type: provider.StreamEventDone},
	}}
	ag := agent.NewAgent(prov, toolpkg.NewRegistry(), "", 3)
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	t.Cleanup(emitter.Close)
	bridge := NewDaemonBridge(mgr, ag, emitter, nil, nil)
	mgr.SetBridge(bridge)
	if mgr.Room() != nil {
		t.Fatal("no Room must be installed")
	}

	postDummyInbound(t, base, "ping")
	got := waitTextEvents(t, base, 1)
	if got[0] != "pong" {
		t.Fatalf("legacy round text = %q, want %q", got[0], "pong")
	}
	if extra := readDummyEventsFor(t, base, 400*time.Millisecond, func(dummyEvent) bool { return true }); len(extra) != 1 {
		t.Fatalf("nothing else may reach the channel (no prefix, no echo), got %+v", extra)
	}

	decisions := make(chan string, 1)
	go func() {
		decisions <- bridge.handleApproval(context.Background(), "write_file", `{"path":"README.md"}`).String()
	}()
	prompt := waitTextEvents(t, base, 2)
	if prompt[1] != FormatApprovalRequest(ToolLangEn, "write_file", `{"path":"README.md"}`) {
		t.Fatalf("legacy approval prompt = %q", prompt[1])
	}
	postDummyInbound(t, base, "y")
	select {
	case d := <-decisions:
		if d != "allow" {
			t.Fatalf("legacy y resolved to %q", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("legacy approval reply did not resolve")
	}
	result := waitTextEvents(t, base, 3)
	if result[2] != FormatApprovalResult(ToolLangEn, "write_file", "allow") {
		t.Fatalf("legacy approval result = %q", result[2])
	}
	if extra := readDummyEventsFor(t, base, 300*time.Millisecond, func(dummyEvent) bool { return true }); len(extra) != 3 {
		t.Fatalf("the legacy relay emits exactly these three, got %+v", extra)
	}
}

// The fleet side of the seam for the routing test: a *peers.Fleet behind
// RoomBridge exactly the way cmd/ggcode adapts it.
type fleetRoomBridgeForTest struct{ f *peers.Fleet }

func (b *fleetRoomBridgeForTest) HumanSay(text string) (int64, error) {
	m, err := b.f.HumanSay(text)
	return m.ID, err
}

func (b *fleetRoomBridgeForTest) HumanReply(text string, replyTo int64) (int64, error) {
	m, err := b.f.Room().PostReply(peers.Human, text, replyTo)
	return m.ID, err
}

func (b *fleetRoomBridgeForTest) Agents() []RoomAgent {
	var out []RoomAgent
	for _, a := range b.f.Agents() {
		role := a.Role
		if a.IsRoom() {
			role = "host"
		}
		out = append(out, RoomAgent{Name: a.Name, Role: role, Status: a.Status})
	}
	return out
}

func (b *fleetRoomBridgeForTest) ResolveApproval(string, string, string) bool { return false }

func (b *fleetRoomBridgeForTest) AgentForSession(sessionID string) (string, bool) {
	for _, a := range b.f.Agents() {
		if a.SessionID == sessionID {
			return a.Name, true
		}
	}
	return "", false
}

// humanPosts returns the Room's human posts in order.
func humanPosts(f *peers.Fleet) []peers.Message {
	var out []peers.Message
	for _, m := range f.Room().Messages() {
		if m.From == peers.Human {
			out = append(out, m)
		}
	}
	return out
}

// roomTestRunner records what a fleet agent is woken with.
type roomTestRunner struct {
	mu     sync.Mutex
	texts  []string
	images [][]string // per SubmitImages: the image paths of that turn
	busy   bool
	closed bool
}

func (r *roomTestRunner) Submit(text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.texts = append(r.texts, text)
	r.busy = false
	return nil
}
func (r *roomTestRunner) Busy() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.busy }
func (r *roomTestRunner) Cancel() error {
	return nil
}
func (r *roomTestRunner) Close() error { r.mu.Lock(); r.closed = true; r.mu.Unlock(); return nil }
func (r *roomTestRunner) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

// newIMTestFleet builds home "dev" + "reviewer" with the Room host, through
// the real fleet (its wake rules are what the IM message must hit).
func newIMTestFleet(t *testing.T) (*peers.Fleet, map[string]*roomTestRunner) {
	t.Helper()
	runners := map[string]*roomTestRunner{}
	build := func(spec peers.AgentSpec) (peers.Runner, error) {
		r := &roomTestRunner{}
		runners[spec.Name] = r
		return r, nil
	}
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: t.TempDir(), RoomDir: t.TempDir(), Build: build, TalkGuard: 6})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Room().Close() })
	devRunner, _ := build(peers.AgentSpec{Name: "dev"})
	if _, err := f.Spawn(peers.AgentSpec{Name: "dev", Role: "main", Workspace: "/host/ws", Home: true}, devRunner, ""); err != nil {
		t.Fatal(err)
	}
	rvRunner, _ := build(peers.AgentSpec{Name: "reviewer"})
	if _, err := f.Spawn(peers.AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv", SpawnedBy: "dev"}, rvRunner, ""); err != nil {
		t.Fatal(err)
	}
	return f, runners
}

func waitSubmittedIM(t *testing.T, r *roomTestRunner, n int) []string {
	t.Helper()
	return waitRecorded(t, "a fleet agent to be woken", func() []string {
		got := r.list()
		if len(got) >= n {
			return got
		}
		return nil
	})
}

// A chat bound to an old session reaches the agent running that session in
// the Room (owner report 2026-12-29: "原来 session 中绑定的 IM 好像都失效
// 了" - every message went to the Room host). The human's explicit mention
// wins; a chat bound to a session nobody runs is the human's plain post.
func TestRoomRelayAChatBoundToAnOldSessionReachesItsAgent(t *testing.T) {
	f, runners := newIMTestFleet(t)
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	// "reviewer" is the seat that loaded the old session s-old.
	reviewer, _ := f.Agent("reviewer")
	reviewer.SessionID = "s-old"
	bridge := &fleetRoomBridgeForTest{f: f}
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s-old"})
	base := startDummyAdapterForTest(t, mgr, "dummy-bound")
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	t.Cleanup(emitter.Close)
	relay := NewRoomRelay(bridge, emitter, ToolLangEn)
	mgr.SetRoom(relay)
	mgr.SetBridge(NewDaemonBridge(mgr, nil, emitter, nil, nil))

	postDummyInbound(t, base, "status?")
	got := waitSubmittedIM(t, runners["reviewer"], 1)
	if !strings.Contains(got[0], "status?") {
		t.Fatalf("the chat's session agent must be woken with the message, got %q", got[0])
	}
	posts := humanPosts(f)
	if len(posts) == 0 || posts[len(posts)-1].Text != "@reviewer status?" {
		t.Fatalf("the relay must add the session agent's mention, got %+v", posts)
	}
	if n := len(runners[peers.NameRoom].list()); n != 0 {
		t.Fatalf("the Room host must not be woken when the chat has its own agent, got %v", runners[peers.NameRoom].list())
	}

	// An explicit mention is the human's choice.
	postDummyInbound(t, base, "@dev what about you?")
	waitSubmittedIM(t, runners["dev"], 1)
	posts = humanPosts(f)
	if posts[len(posts)-1].Text != "@dev what about you?" {
		t.Fatalf("an explicit mention must not gain a second one, got %+v", posts[len(posts)-1])
	}
}

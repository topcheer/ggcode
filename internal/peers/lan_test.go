package peers

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLAN records the relay's outbound items.
type fakeLAN struct {
	mu    sync.Mutex
	items []string // "<agent> text" for agent posts, text for human posts
	agent []bool
}

func (l *fakeLAN) send(_ context.Context, content string, agent bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, content)
	l.agent = append(l.agent, agent)
	return nil
}

func (l *fakeLAN) last() (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.items) == 0 {
		return "", false
	}
	return l.items[len(l.items)-1], l.agent[len(l.agent)-1]
}

func (l *fakeLAN) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

// lanFleet is a fleet with two agents, a Room host and a relay wired to a
// fake hub. self is this process's LAN nick.
func lanFleet(t *testing.T, self string) (*Fleet, map[string]*fakeRunner, *fakeLAN, *LANRelay) {
	t.Helper()
	f, runners, _ := newTestFleet(t, 20)
	for _, name := range []string{"alice", "bob"} {
		home, _ := f.Build(AgentSpec{Name: name})
		if _, err := f.Spawn(AgentSpec{Name: name, Role: "developer", Workspace: "/host/ws", Home: name == "alice"}, home, "glm-5.3"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	lan := &fakeLAN{}
	r := f.LAN()
	r.SetSender(nil, "")
	r.Send = lan.send
	r.mu.Lock()
	r.self = self
	r.mu.Unlock()
	return f, runners, lan, r
}

// TestLANRelayInboundHumanRoutesLikeTheHuman: a bare remote human post reaches
// the Room agent, an @mention wakes that agent, and nothing is relayed back.
func TestLANRelayInboundHumanRoutesLikeTheHuman(t *testing.T) {
	f, runners, lan, _ := lanFleet(t, "me")
	if _, err := f.LAN().Inbound(context.Background(), "zoe", "human", "please refactor the login"); err != nil {
		t.Fatal(err)
	}
	if got := waitSubmitted(t, runners[NameRoom], 1); !strings.Contains(got[0], "please refactor the login") {
		t.Fatalf("Room agent must get the bare remote post, got %q", got[0])
	}
	if _, err := f.LAN().Inbound(context.Background(), "zoe", "human", "@alice check the login form"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, runners["alice"], 1)
	if n := waitSubmitted(t, runners["alice"], 1); !strings.Contains(n[0], "check the login form") {
		t.Fatalf("alice must get the mention, got %q", n[0])
	}
	// The remote posts are in the Room under the remote name and are not
	// relayed back out.
	if lan.count() != 0 {
		t.Fatalf("inbound posts must not be relayed back: %v", lan.items)
	}
	hist := f.room.Since(0)
	if len(hist) < 2 || hist[len(hist)-2].From != "zoe/human" {
		t.Fatalf("remote posts must be in the Room under nick/role: %+v", hist)
	}
	// The roster shows the remote member after the local agents.
	if got := f.Summary("alice"); !strings.Contains(got, "Remote members (LAN): zoe/human") {
		t.Fatalf("fleet_summary must list the remote member:\n%s", got)
	}
	if members := f.RemoteMembers(); len(members) != 1 || members[0] != "zoe/human" {
		t.Fatalf("RemoteMembers = %v", members)
	}
}

// TestLANRelayInboundAgentPost: another process's agent posts as
// "nick/agent"; our alias "@me-alice" is routed to our alice.
func TestLANRelayInboundAgentPost(t *testing.T) {
	_, runners, _, r := lanFleet(t, "me")
	if _, err := r.Inbound(context.Background(), "box", "agent", "<builder> the API is up"); err != nil {
		t.Fatal(err)
	}
	if !r.IsRemote("box/builder") || !r.IsRemote("box-builder") || r.AddressOf("box-builder") != "box/builder" {
		t.Fatalf("remote agent must be a member and addressable: members=%v", r.Members())
	}
	// A human post that addresses our alice by her LAN alias wakes alice.
	if _, err := r.Inbound(context.Background(), "zoe", "human", "@me-bob ship it"); err != nil {
		t.Fatal(err)
	}
	got := waitSubmitted(t, runners["bob"], 1)
	if !strings.Contains(got[0], "ship it") {
		t.Fatalf("bob must get the aliased mention, got %q", got[0])
	}
	// Our own process's posts echoed back are dropped (no loop).
	if m, err := r.Inbound(context.Background(), "me", "human", "<bob> echo"); err != nil || m.ID != 0 {
		t.Fatalf("own echo must be dropped: %v %v", m, err)
	}
}

// TestLANRelayOutbound: the human's post goes out verbatim, an agent's post
// with "<agent> ", and the relay's own injected posts never.
func TestLANRelayOutbound(t *testing.T) {
	f, _, lan, _ := lanFleet(t, "me")
	if _, err := f.HumanSay("alice, status?"); err != nil {
		t.Fatal(err)
	}
	if got, agent := lan.last(); got != "alice, status?" || agent {
		t.Fatalf("human post must go out verbatim as the human: %q %v", got, agent)
	}
	if _, err := f.Say("alice", "60% done"); err != nil {
		t.Fatal(err)
	}
	if got, agent := lan.last(); got != "<alice> 60% done" || !agent {
		t.Fatalf("agent post must go out as \"<agent> text\": %q %v", got, agent)
	}
	before := lan.count()
	if _, err := f.LAN().Inbound(context.Background(), "zoe", "human", "hi all"); err != nil {
		t.Fatal(err)
	}
	if lan.count() != before {
		t.Fatalf("inbound posts must not be relayed: %v", lan.items)
	}
}

// TestLANCrossProcessAskReply: our agent's question goes out with our token,
// the remote answer comes back with it and reaches the waiting Ask; and the
// other way round our agent's answer carries the asker's token back.
func TestLANCrossProcessAskReply(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")

	// Asking side: alice asks the remote builder.
	asked := make(chan AskOutcome, 1)
	go func() {
		out, err := f.room.Ask(context.Background(), "alice", "box/builder", "is the API up?", 5*time.Second)
		if err != nil {
			t.Errorf("Ask: %v", err)
		}
		asked <- out
	}()
	deadline := time.Now().Add(3 * time.Second)
	var outbound string
	for time.Now().Before(deadline) {
		lan.mu.Lock()
		for _, it := range lan.items {
			if strings.Contains(it, "[reply_to=me#") {
				outbound = it
			}
		}
		lan.mu.Unlock()
		if outbound != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if outbound == "" {
		t.Fatalf("the question must go out with our token: %v", lan.items)
	}
	token := outbound[strings.Index(outbound, "[reply_to=me#"):]
	token = token[:strings.Index(token, "]")+1]
	// The remote builder answers with the token: the waiting Ask receives it.
	if _, err := r.Inbound(context.Background(), "box", "agent", "<builder> yes, since noon "+token); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-asked:
		if out.Reply == nil || out.Reply.Text != "yes, since noon" || out.Reply.From != "box/builder" {
			t.Fatalf("Ask outcome = %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Ask did not return")
	}

	// Answering side: a remote question for bob carries the asker's token;
	// bob's reply goes out with that token.
	q, err := r.Inbound(context.Background(), "box", "agent", "<builder> @me-bob is the form ready? [reply_to=box#7]")
	if err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, runners["bob"], 1)
	if _, err := f.Reply("bob", "yes, shipped", q.ID); err != nil {
		t.Fatal(err)
	}
	got, agent := lan.last()
	if !strings.Contains(got, "yes, shipped") || !strings.Contains(got, "[reply_to=box#7]") || !agent {
		t.Fatalf("bob's reply must carry the asker's token: %q %v", got, agent)
	}
}

// TestLANRelayRemoteHumanResetsGuard: a remote human's post counts as human
// input for the conversation guard.
func TestLANRelayRemoteHumanResetsGuard(t *testing.T) {
	f, _, _, r := lanFleet(t, "me")
	for i := 0; i < 20; i++ {
		if _, err := f.room.Post("alice", "ping @bob", KindPost); err != nil {
			t.Fatal(err)
		}
		if _, err := f.room.Post("bob", "pong @alice", KindPost); err != nil {
			t.Fatal(err)
		}
	}
	if !f.guard.Tripped() {
		t.Fatal("the guard must trip after the ping-pong")
	}
	if _, err := r.Inbound(context.Background(), "zoe", "human", "/continue working"); err != nil {
		t.Fatal(err)
	}
	if f.guard.Tripped() {
		t.Fatal("a remote human's post must reset the guard")
	}
}

// lanFleetNamed is lanFleet with the agents named (for the second process).
func lanFleetNamed(t *testing.T, self string, names ...string) (*Fleet, map[string]*fakeRunner, *LANRelay) {
	t.Helper()
	f, runners, _ := newTestFleet(t, 20)
	for i, name := range names {
		home, _ := f.Build(AgentSpec{Name: name})
		if _, err := f.Spawn(AgentSpec{Name: name, Role: "developer", Workspace: "/host/ws", Home: i == 0}, home, "glm-5.3"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	r := f.LAN()
	r.mu.Lock()
	r.self = self
	r.mu.Unlock()
	return f, runners, r
}

// connect wires two processes' relays like the LAN would: what one side
// sends, the other receives under the sender's nick (an agent's post arrives
// with the agent role).
func connect(a, b *LANRelay, aNick, bNick string) {
	a.Send = func(ctx context.Context, content string, agent bool) error {
		role := "human"
		if agent {
			role = "agent"
		}
		_, err := b.Inbound(ctx, aNick, role, content)
		return err
	}
	b.Send = func(ctx context.Context, content string, agent bool) error {
		role := "human"
		if agent {
			role = "agent"
		}
		_, err := a.Inbound(ctx, bNick, role, content)
		return err
	}
}

// TestLANTwoProcesses is the two-process e2e of tasks.md #22 (in-process):
// a remote bare post is routed by the other process's Room agent, a remote
// @agent post wakes that agent, and a cross-machine ask is answered through
// the reply token.
func TestLANTwoProcesses(t *testing.T) {
	// Process "me": alice (home) and bob; process "box": builder and tester.
	_, meRunners, me := lanFleetNamed(t, "me", "alice", "bob")
	_, boxRunners, box := lanFleetNamed(t, "box", "builder", "tester")
	connect(me, box, "me", "box")

	// A bare post of our human reaches box's Room agent.
	if _, err := me.fleet.HumanSay("please build the login API"); err != nil {
		t.Fatal(err)
	}
	if got := waitSubmitted(t, boxRunners[NameRoom], 1); !strings.Contains(got[0], "please build the login API") {
		t.Fatalf("box's Room agent must route the remote bare post, got %q", got[0])
	}
	// A remote agent's post shows in our Room under nick/agent and reaches
	// our human as a mention of "me-alice".
	if _, err := box.fleet.Say("builder", "@me-alice the API is up"); err != nil {
		t.Fatal(err)
	}
	got := waitSubmitted(t, meRunners["alice"], 1)
	if !strings.Contains(got[0], "the API is up") {
		t.Fatalf("alice must be woken by the remote mention, got %q", got[0])
	}
	if hist := me.fleet.room.Since(0); hist[len(hist)-1].From != "box/builder" {
		t.Fatalf("remote agent post must be in the Room as nick/agent: %+v", hist[len(hist)-1])
	}

	// Cross-machine ask: our bob asks box's builder through the Room and the
	// answer comes back through the token.
	asked := make(chan AskOutcome, 1)
	go func() {
		out, err := me.fleet.room.Ask(context.Background(), "bob", "box/builder", "is the form ready?", 5*time.Second)
		if err != nil {
			t.Errorf("Ask: %v", err)
		}
		asked <- out
	}()
	// box's builder was woken by the question (as @builder) and replies.
	q := waitSubmitted(t, boxRunners["builder"], 1)
	if !strings.Contains(q[0], "is the form ready?") {
		t.Fatalf("builder must get the question, got %q", q[0])
	}
	var question Message
	for _, m := range box.fleet.room.Since(0) {
		if strings.Contains(m.Text, "is the form ready?") {
			question = m
		}
	}
	if _, err := box.fleet.Reply("builder", "yes, shipped", question.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-asked:
		if out.Reply == nil || out.Reply.Text != "yes, shipped" || out.Reply.From != "box/builder" {
			t.Fatalf("cross-machine ask outcome = %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the cross-machine ask did not return")
	}
}

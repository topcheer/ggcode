package peers

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// lanDM is one relayed item as the fake hub received it: nothing else leaves
// the process any more (the relay has no broadcast).
type lanDM struct {
	target  LANTarget
	content string
	asAgent bool
}

// fakeLAN records the relay's outbound items.
type fakeLAN struct {
	mu    sync.Mutex
	items []lanDM
}

func (l *fakeLAN) send(_ context.Context, target LANTarget, content string, asAgent bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, lanDM{target: target, content: content, asAgent: asAgent})
	return nil
}

func (l *fakeLAN) last() lanDM {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.items) == 0 {
		return lanDM{}
	}
	return l.items[len(l.items)-1]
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

// in is one LAN message the hub delivered to this process's agent.
func in(t *testing.T, r *LANRelay, nick, node, role, content, toAgent string) Message {
	t.Helper()
	m, err := r.Inbound(context.Background(), LANInbound{Nick: nick, NodeID: node, Role: role, Content: content, ToAgent: toAgent})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestLANRelayInboundHumanRoutesLikeTheHuman: an approved remote human post
// reaches the Room agent, an @mention wakes that agent, and nothing is
// relayed back for the inbound posts themselves.
func TestLANRelayInboundHumanRoutesLikeTheHuman(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	in(t, r, "zoe", "n-zoe", RoleHuman, "please refactor the login", "")
	if got := waitSubmitted(t, runners[NameRoom], 1); !strings.Contains(got[0], "please refactor the login") {
		t.Fatalf("Room agent must get the bare remote post, got %q", got[0])
	}
	in(t, r, "zoe", "n-zoe", RoleHuman, "@alice check the login form", "")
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

// TestLANRelayToAgentRoutesToTheNamedAgent: the agent the sender named
// (Message.ToAgent) receives the post without a text mention.
func TestLANRelayToAgentRoutesToTheNamedAgent(t *testing.T) {
	f, runners, _, r := lanFleet(t, "me")
	in(t, r, "zoe", "n-zoe", RoleHuman, "status?", "bob")
	if got := waitSubmitted(t, runners["bob"], 1); !strings.Contains(got[0], "status?") {
		t.Fatalf("bob must get the post named for him, got %q", got[0])
	}
	hist := f.room.Since(0)
	last := hist[len(hist)-1]
	if len(last.Mentions) != 1 || last.Mentions[0] != "bob" {
		t.Fatalf("the post must mention bob only: %+v", last)
	}
}

// TestLANRelayInboundAgentPost: another process's agent posts as
// "nick/agent"; our alias "@me-alice" is routed to our alice, but a bare
// "@alice" in a remote agent's words names ITS alice and wakes nobody here.
func TestLANRelayInboundAgentPost(t *testing.T) {
	_, runners, _, r := lanFleet(t, "me")
	in(t, r, "box", "n-box", RoleAgent, "<builder> the API is up", "")
	if !r.IsRemote("box/builder") || !r.IsRemote("box-builder") || r.AddressOf("box-builder") != "box/builder" {
		t.Fatalf("remote agent must be a member and addressable: members=%v", r.Members())
	}
	// A human post that addresses our alice by her LAN alias wakes alice.
	in(t, r, "zoe", "n-zoe", RoleHuman, "@me-bob ship it", "")
	got := waitSubmitted(t, runners["bob"], 1)
	if !strings.Contains(got[0], "ship it") {
		t.Fatalf("bob must get the aliased mention, got %q", got[0])
	}
	// Our own process's posts echoed back are dropped (no loop).
	if m := in(t, r, "me", "n-me", RoleHuman, "<bob> echo", ""); m.ID != 0 {
		t.Fatalf("own echo must be dropped: %+v", m)
	}
	// A remote agent's bare "@alice" is its own agent's name: the Room post
	// carries no mention, so alice is not addressed by it - but the DM named
	// nobody of ours, so the home agent (alice, the identity's owner) gets it
	// and bob is not woken again.
	before := len(runners["bob"].texts())
	m := in(t, r, "box", "n-box", RoleAgent, "<builder> @alice fyi, the API is up", "")
	if len(m.Mentions) != 0 {
		t.Fatalf("a remote agent's bare @name must not address our agent: %+v", m)
	}
	if got := waitSubmitted(t, runners["alice"], 1); !strings.Contains(got[0], "the API is up") {
		t.Fatalf("the home agent must get a DM that named nobody, got %q", got[0])
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(runners["bob"].texts()); n != before {
		t.Fatalf("bob must not be woken by a remote agent's bare @alice, got %v", runners["bob"].texts())
	}
}

// TestLANRelayAnswersOnlyTheRemoteMember: nothing is broadcast. The human's
// Room words never leave; an agent's Room words leave only as the answer to
// the remote member whose post woke it - a DM to that member's node (the
// human's inbox for a human, the agent role named with ToAgent for an agent).
func TestLANRelayAnswersOnlyTheRemoteMember(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	if _, err := f.HumanSay("alice, status?"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Say("alice", "60% done"); err != nil {
		t.Fatal(err)
	}
	if lan.count() != 0 {
		t.Fatalf("a human's post and an agent's unprompted words must stay in the Room: %v", lan.items)
	}
	// Zoe (a remote human, approved by our human) asks; the Room agent
	// answers her - and only her.
	in(t, r, "zoe", "n-zoe", RoleHuman, "what is the status?", "")
	waitSubmitted(t, runners[NameRoom], 1)
	if lan.count() != 0 {
		t.Fatalf("the inbound post itself must not be relayed: %v", lan.items)
	}
	if _, err := f.Say(NameRoom, "alice is 60% done"); err != nil {
		t.Fatal(err)
	}
	got := lan.last()
	if got.target != (LANTarget{Node: "n-zoe", Role: RoleHuman, FromAgent: NameRoom}) || got.content != "<room> alice is 60% done" || !got.asAgent {
		t.Fatalf("the Room agent's answer must be a DM to zoe's inbox as our agent: %+v", got)
	}
	if lan.count() != 1 {
		t.Fatalf("exactly one DM expected: %v", lan.items)
	}
	// An agent that was not woken by zoe still says nothing to her.
	if _, err := f.Say("alice", "also 60%"); err != nil {
		t.Fatal(err)
	}
	if lan.count() != 1 {
		t.Fatalf("an agent the remote member did not wake must not reach the LAN: %v", lan.items)
	}
	// The agent zoe addressed by name answers her too (the named agent is
	// the one woken).
	in(t, r, "zoe", "n-zoe", RoleHuman, "bob, the login form?", "bob")
	waitSubmitted(t, runners["bob"], 1)
	if _, err := f.Say("bob", "the form is ready"); err != nil {
		t.Fatal(err)
	}
	if got := lan.last(); got.target.Node != "n-zoe" || got.target.Role != RoleHuman || got.content != "<bob> the form is ready" {
		t.Fatalf("bob's answer must go to zoe only: %+v", got)
	}
	// A remote agent's post wakes our agent through its alias; the answer is
	// a DM to that process's agent role, naming the agent.
	in(t, r, "box", "n-box", RoleAgent, "<builder> @me-bob is the form ready?", "")
	waitSubmitted(t, runners["bob"], 2)
	if _, err := f.Say("bob", "yes, shipped"); err != nil {
		t.Fatal(err)
	}
	if got := lan.last(); got.target != (LANTarget{Node: "n-box", Role: RoleAgent, Agent: "builder", FromAgent: "bob"}) || got.content != "<bob> yes, shipped" || !got.asAgent {
		t.Fatalf("bob's answer to box's builder must be a DM to its agent role: %+v", got)
	}
}

// TestLANCrossProcessAskReply: our agent's question is DM'd to the asked
// member with our token, the remote answer comes back with it and reaches the
// waiting Ask; and the other way round our agent's answer carries the asker's
// token back to the asker's node.
func TestLANCrossProcessAskReply(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	// The asked member must be known (its node from a message or presence).
	in(t, r, "box", "n-box", RoleAgent, "<builder> ready for work", "")
	if n := len(runners[NameRoom].texts()); n != 0 {
		t.Fatalf("a remote agent post without an alias wakes nobody, got %v", runners[NameRoom].texts())
	}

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
	var outbound lanDM
	for time.Now().Before(deadline) {
		if last := lan.last(); strings.Contains(last.content, "[reply_to=me#") {
			outbound = last
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if outbound.content == "" {
		t.Fatalf("the question must go out with our token: %v", lan.items)
	}
	if outbound.target != (LANTarget{Node: "n-box", Role: RoleAgent, Agent: "builder", FromAgent: "alice"}) || !outbound.asAgent {
		t.Fatalf("the question must be a DM to box's builder: %+v", outbound)
	}
	if !strings.Contains(outbound.content, "@box-builder is the API up?") {
		t.Fatalf("the question must address the alias on the wire: %q", outbound.content)
	}
	token := outbound.content[strings.Index(outbound.content, "[reply_to=me#"):]
	token = token[:strings.Index(token, "]")+1]
	// The remote builder answers with the token: the waiting Ask receives it.
	in(t, r, "box", "n-box", RoleAgent, "<builder> yes, since noon "+token, "")
	select {
	case out := <-asked:
		if out.Reply == nil || out.Reply.Text != "yes, since noon" || out.Reply.From != "box/builder" {
			t.Fatalf("Ask outcome = %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Ask did not return")
	}

	// Answering side: a remote question for bob carries the asker's token;
	// bob's reply goes back with that token, to the asker's node.
	q := in(t, r, "box", "n-box", RoleAgent, "<builder> @me-bob is the form ready? [reply_to=box#7]", "")
	waitSubmitted(t, runners["bob"], 1)
	if _, err := f.Reply("bob", "yes, shipped", q.ID); err != nil {
		t.Fatal(err)
	}
	got := lan.last()
	if got.target != (LANTarget{Node: "n-box", Role: RoleAgent, Agent: "builder", FromAgent: "bob"}) ||
		!strings.Contains(got.content, "yes, shipped") || !strings.Contains(got.content, "[reply_to=box#7]") || !got.asAgent {
		t.Fatalf("bob's reply must carry the asker's token back to its node: %+v", got)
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
	in(t, r, "zoe", "n-zoe", RoleHuman, "/continue working", "")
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
// sends, the other receives from the sender's nick and node (an agent's post
// arrives with the agent role). As on the real hub, only a DM to the agent
// role enters the peer's Room; one to its human role lands in that human's
// inbox (dropped here).
func connect(a, b *LANRelay, aNick, aNode, bNick, bNode string) {
	// wire(from, nick, selfNode, to, toNode): what from sends to toNode is
	// received by to as a post of nick, answerable at selfNode.
	wire := func(from *LANRelay, nick, selfNode string, to *LANRelay, toNode string) {
		from.Send = func(ctx context.Context, target LANTarget, content string, asAgent bool) error {
			if target.Node != toNode {
				return nil // not this peer
			}
			if target.Role == RoleHuman {
				return nil // the human's inbox, not the Room
			}
			_, err := to.Inbound(ctx, LANInbound{Nick: nick, NodeID: selfNode, Role: RoleAgent, Content: content, ToAgent: target.Agent})
			return err
		}
	}
	wire(a, aNick, aNode, b, bNode)
	wire(b, bNick, bNode, a, aNode)
}

// TestLANTwoProcesses is the two-process e2e of tasks.md #22 (in-process,
// addressed only): box's human asks me's Room (an approved DM) and gets the
// Room agent's answer back in his inbox; a remote agent's post shows in our
// Room under nick/agent and reaches our agent as a mention of "me-alice";
// and a cross-machine ask is answered through the reply token, both hops DMs.
func TestLANTwoProcesses(t *testing.T) {
	// Process "me": alice (home) and bob; process "box": builder and tester.
	meFleet, meRunners, me := lanFleetNamed(t, "me", "alice", "bob")
	boxFleet, boxRunners, box := lanFleetNamed(t, "box", "builder", "tester")
	connect(me, box, "me", "n-me", "box", "n-box")

	// Box's human asks me's Room (approved on my side): the Room agent
	// routes it and its answer goes back to box's human inbox only.
	in(t, me, "box", "n-box", RoleHuman, "please build the login API", "")
	if got := waitSubmitted(t, meRunners[NameRoom], 1); !strings.Contains(got[0], "please build the login API") {
		t.Fatalf("me's Room agent must route the remote human's post, got %q", got[0])
	}
	if _, err := meFleet.Say(NameRoom, "builder is on it"); err != nil {
		t.Fatal(err)
	}
	if n := len(roomPosts(boxFleet)); n != 0 {
		t.Fatalf("an answer to box's human must not enter box's Room: %+v", boxFleet.room.Since(0))
	}
	// Me's human's own Room words never reach box.
	if _, err := meFleet.HumanSay("please build the login API"); err != nil {
		t.Fatal(err)
	}
	if n := len(roomPosts(boxFleet)); n != 0 {
		t.Fatalf("a human's Room post must not leave the process: %+v", boxFleet.room.Since(0))
	}

	// Box's builder addresses me's alice by her LAN alias; alice answers,
	// and the answer is a DM to box's builder (not a Room post there).
	in(t, me, "box", "n-box", RoleAgent, "<builder> @me-alice the API is up", "")
	got := waitSubmitted(t, meRunners["alice"], 1)
	if !strings.Contains(got[0], "the API is up") {
		t.Fatalf("alice must be woken by the remote mention, got %q", got[0])
	}
	if hist := meFleet.room.Since(0); hist[len(hist)-1].From != "box/builder" {
		t.Fatalf("remote agent post must be in the Room as nick/agent: %+v", hist[len(hist)-1])
	}
	if _, err := meFleet.Say("alice", "thanks, wiring the client now"); err != nil {
		t.Fatal(err)
	}
	if n := len(boxRunners[NameRoom].texts()); n != 0 {
		t.Fatalf("an agent's answer to box's builder must not wake box's Room agent: %v", boxRunners[NameRoom].texts())
	}
	if got := waitSubmitted(t, boxRunners["builder"], 1); !strings.Contains(got[0], "thanks, wiring the client now") {
		t.Fatalf("box's builder must receive alice's answer, got %q", got[0])
	}

	// Cross-machine ask: me's bob asks box's builder through the Room and
	// the answer comes back through the token - both hops DMs.
	asked := make(chan AskOutcome, 1)
	go func() {
		out, err := meFleet.room.Ask(context.Background(), "bob", "box/builder", "is the form ready?", 5*time.Second)
		if err != nil {
			t.Errorf("Ask: %v", err)
		}
		asked <- out
	}()
	// box's builder was woken by the question (@builder, named with ToAgent).
	q := waitSubmitted(t, boxRunners["builder"], 2)
	if !strings.Contains(q[1], "is the form ready?") {
		t.Fatalf("builder must get the question, got %q", q[1])
	}
	var question Message
	for _, m := range boxFleet.room.Since(0) {
		if strings.Contains(m.Text, "is the form ready?") {
			question = m
		}
	}
	if question.From != "me/bob" {
		t.Fatalf("the question must be in box's Room as me/bob: %+v", question)
	}
	if _, err := boxFleet.Reply("builder", "yes, shipped", question.ID); err != nil {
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

// roomPosts is the Room's non-system messages (join notices excluded).
func roomPosts(f *Fleet) []Message {
	var out []Message
	for _, m := range f.room.Since(0) {
		if !IsSystem(m) {
			out = append(out, m)
		}
	}
	return out
}

// TestLANRelayFlattensACard (cards to the human, 2027-01-01): a seat's card
// post that goes out to a remote member is flattened to its one text line
// after the post - the DM never drops the post, and the Room keeps the
// structured card for the local view.
func TestLANRelayFlattensACard(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	in(t, r, "zoe", "n-zoe", RoleHuman, "@alice which branch do we ship?", "")
	waitSubmitted(t, runners["alice"], 1)
	card := &RoomCard{Kind: CardQuestion, Title: "Which branch?", Body: "**main** is green\nor dev",
		Asks: []CardAsk{{Q: "Branch?", Options: []string{"main", "dev"}, Default: "main"}}, Ref: "PR 42", Deadline: "Fri"}
	if _, err := f.SayCard("alice", "@zoe please pick", card, 0); err != nil {
		t.Fatal(err)
	}
	dm := lan.last()
	if dm.target.Node != "n-zoe" || !dm.asAgent {
		t.Fatalf("the card post must reach zoe's node as alice's DM: %+v", dm)
	}
	want := "<alice> @zoe please pick\n[card] Which branch? - **main** is green or dev - asks: Branch? [main | dev] - due Fri - PR 42"
	if dm.content != want {
		t.Fatalf("relayed text = %q, want %q", dm.content, want)
	}
	// The Room keeps the structured card; a post without one is relayed as before.
	posts := roomPosts(f)
	last := posts[len(posts)-1]
	if last.Card == nil || last.Card.Title != "Which branch?" {
		t.Fatalf("the Room post must keep the card: %+v", last)
	}
	if _, err := f.Say("alice", "plain words for zoe"); err != nil {
		t.Fatal(err)
	}
	if got := lan.last().content; got != "<alice> plain words for zoe" {
		t.Fatalf("a post without a card is unchanged: %q", got)
	}
}

// TestLANRosterListsTheAgents pins what the host publishes in the process's
// presence: every agent in roster order with its announced fields.
func TestLANRosterListsTheAgents(t *testing.T) {
	f, _, _, _ := lanFleet(t, "me")
	var names []string
	for _, a := range f.Roster() {
		names = append(names, a.Name+":"+a.Role)
	}
	// The Room host is created after the spawns, so it is the last row.
	want := "alice:developer,bob:developer,room:" + string(RoleRoom)
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("Roster = %q, want %q", got, want)
	}
}

// TestLANRelayNACKsADMForAnUnknownAgent (owner ruling 2027-01-01: a DM that
// names a departed seat must not end in silence): a DM whose to_agent is no
// agent of this process wakes nobody and is answered with ONE NACK to the
// sender's node and role - naming the sending seat as ToAgent (#6382), so
// the NACK lands in that seat's panel, not the process home's - carrying the
// DM's id, the unknown agent, our nick and roster, and the sentence in the
// host's language. A present agent gets no NACK.
func TestLANRelayNACKsADMForAnUnknownAgent(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	f.Translate = func(text string) string { return "«zh» " + text }
	m, err := r.Inbound(context.Background(), LANInbound{MsgID: "dm-7", Nick: "creator", NodeID: "n-creator", Role: RoleAgent, Agent: "creator_dev_agent",
		Content: "builder, is the API up?", ToAgent: "builder"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	for name, runner := range runners {
		if got := runner.texts(); len(got) != 0 {
			t.Fatalf("%s must not be woken by a DM for an unknown agent, got %v", name, got)
		}
	}
	// The post stays in the Room log as the record of what arrived.
	if len(m.Mentions) != 1 || m.Mentions[0] != "builder" {
		t.Fatalf("the post must mention the agent the sender named: %+v", m)
	}
	if lan.count() != 1 {
		t.Fatalf("exactly one NACK must go out, got %v", lan.items)
	}
	dm := lan.last()
	if want := (LANTarget{Node: "n-creator", Role: RoleAgent, Agent: "creator_dev_agent"}); dm.target != want || !dm.asAgent {
		t.Fatalf("the NACK goes to the sending seat's identity at its node, got %+v (asAgent=%v)", dm.target, dm.asAgent)
	}
	n, sentence, ok := lanchat.ParseNACK(dm.content)
	if !ok {
		t.Fatalf("the NACK content must carry the machine head: %q", dm.content)
	}
	if n.ID != "dm-7" || n.Agent != "builder" || n.At != "me" || strings.Join(n.Roster, ",") != "alice,bob,room" {
		t.Fatalf("NACK head = %+v", n)
	}
	if want := "«zh» not delivered: no agent builder at me (agents here: alice, bob, room)"; sentence != want {
		t.Fatalf("the sentence must follow the host's language, got %q, want %q", sentence, want)
	}
	// A human's DM naming an unknown agent is answered at the human's inbox.
	in(t, r, "zoe", "n-zoe", RoleHuman, "status?", "ghost")
	if lan.count() != 2 {
		t.Fatalf("the human's DM must be answered too, got %v", lan.items)
	}
	if dm := lan.last(); dm.target != (LANTarget{Node: "n-zoe", Role: RoleHuman}) {
		t.Fatalf("a human is answered at the human role: %+v", dm.target)
	}
	// A present agent is routed, not refused.
	in(t, r, "zoe", "n-zoe", RoleHuman, "status?", "bob")
	waitSubmitted(t, runners["bob"], 1)
	if lan.count() != 2 {
		t.Fatalf("a DM for a present agent gets no NACK: %v", lan.items)
	}
	// Case-insensitive like the routing: "BOB" is bob.
	in(t, r, "zoe", "n-zoe", RoleHuman, "again?", "BOB")
	waitSubmitted(t, runners["bob"], 2)
	if lan.count() != 2 {
		t.Fatalf("a DM naming a present agent in another case gets no NACK: %v", lan.items)
	}
}

// TestLANRelayNACKNeedsAnOutboundSide: without a sender, or without the
// sender's node, nothing can be answered - the DM stays a Room record and
// nobody is woken, as before.
func TestLANRelayNACKNeedsAnOutboundSide(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	r.mu.Lock()
	r.Send = nil
	r.mu.Unlock()
	if _, err := r.Inbound(context.Background(), LANInbound{Nick: "creator", NodeID: "n-creator", Role: RoleAgent, Agent: "creator_dev_agent",
		Content: "builder?", ToAgent: "builder"}); err != nil {
		t.Fatal(err)
	}
	if lan.count() != 0 {
		t.Fatalf("no outbound side, no NACK: %v", lan.items)
	}
	r.mu.Lock()
	r.Send = lan.send
	r.mu.Unlock()
	if _, err := r.Inbound(context.Background(), LANInbound{Nick: "creator", Role: RoleAgent, Agent: "creator_dev_agent",
		Content: "builder?", ToAgent: "builder"}); err != nil {
		t.Fatal(err)
	}
	if lan.count() != 0 {
		t.Fatalf("no sender node, no NACK: %v", lan.items)
	}
	time.Sleep(20 * time.Millisecond)
	for name, runner := range runners {
		if len(runner.texts()) != 0 {
			t.Fatalf("%s must not be woken, got %v", name, runner.texts())
		}
	}
	if n := len(roomPosts(f)); n != 2 {
		t.Fatalf("both DMs stay in the Room log, got %d rows", n)
	}
}

// nickResolver is a LANSender whose hub also resolves LAN nicks to seats
// (LocalSeatNameByNick), the way the real hub does.
type nickResolver struct {
	lan   *fakeLAN
	nicks map[string]string
}

func (s nickResolver) SendTo(ctx context.Context, target LANTarget, content string, asAgent bool) error {
	return s.lan.send(ctx, target, content, asAgent)
}

func (s nickResolver) LocalSeatNameByNick(nick string) string {
	return s.nicks[strings.ToLower(strings.TrimSpace(nick))]
}

// TestLANRelayToAgentAcceptsASeatLANNick: a sender may name a seat by its LAN
// nick (the nick_role the roster announces); the hub resolves it to the seat
// and the post routes there without a NACK. A name that is neither a roster
// name nor a nick is still NACKed, under the name the sender used (owner
// 2027-01-01: seat id and lanchat id converge - either must address a seat).
func TestLANRelayToAgentAcceptsASeatLANNick(t *testing.T) {
	_, runners, lan, r := lanFleet(t, "me")
	r.SetSender(nickResolver{lan: lan, nicks: map[string]string{"bob_dev": "bob"}}, "me")
	in(t, r, "zoe", "n-zoe", RoleHuman, "status?", "bob_dev")
	if got := waitSubmitted(t, runners["bob"], 1); !strings.Contains(got[0], "status?") {
		t.Fatalf("bob must get the post named by his LAN nick, got %q", got[0])
	}
	if lan.count() != 0 {
		t.Fatalf("a to_agent that names a seat by its nick must not be NACKed: %v", lan.items)
	}
	// Case-insensitive like the routing: "BOB_DEV" is bob_dev.
	in(t, r, "zoe", "n-zoe", RoleHuman, "again?", "BOB_DEV")
	waitSubmitted(t, runners["bob"], 2)
	if lan.count() != 0 {
		t.Fatalf("a nick in another case must route too, not NACK: %v", lan.items)
	}
	// Neither a roster name nor a nick: NACKed under the given name.
	in(t, r, "zoe", "n-zoe", RoleHuman, "status?", "ghost_dev")
	if lan.count() != 1 {
		t.Fatalf("an unknown to_agent must still be NACKed once, got %v", lan.items)
	}
	if n, _, ok := lanchat.ParseNACK(lan.last().content); !ok || n.Agent != "ghost_dev" {
		t.Fatalf("the NACK must name the agent the sender wrote: %+v ok=%v", n, ok)
	}
}

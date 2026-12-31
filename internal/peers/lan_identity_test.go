package peers

import (
	"context"
	"strings"
	"testing"
)

// Seat identities on the LAN: every agent of the Room is addressable by its
// name and answers under it; a DM that named nobody reaches the owner of the
// process identity (the home agent); a seat's DM to a local seat is a Room
// post; an agent that answered the LAN itself is not relayed a second time.

// TestLANRelayUnprefixedAgentDMIsAnAgentPost: a standalone agent's DM (LAN
// role agent, no "<agent> " prefix) is another agent's post - not a remote
// human's - so the Room wakes the home agent (the identity it addressed) and
// the answer goes back to the AGENT role of that node, never to its human
// inbox (the 12:34 DM that was never answered).
func TestLANRelayUnprefixedAgentDMIsAnAgentPost(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	m := in(t, r, "burrow_ios", "n-bios", RoleAgent, "asc_dev_agent: build (3) status?", "")
	if m.From != "burrow_ios/agent" {
		t.Fatalf("an agent's DM must be the agent's post, got %q", m.From)
	}
	if r.humanLike(m.From) {
		t.Fatalf("an agent's DM must not route like a human's post")
	}
	// It named nobody of ours: the home agent (alice) owns the identity.
	got := waitSubmitted(t, runners["alice"], 1)
	if !strings.Contains(got[0], "build (3) status?") {
		t.Fatalf("the home agent must get the DM, got %q", got[0])
	}
	if n := len(runners[NameRoom].texts()); n != 0 {
		t.Fatalf("the Room agent must not be woken by a DM that named nobody, got %v", runners[NameRoom].texts())
	}
	if _, err := f.Say("alice", "processing, 10 min"); err != nil {
		t.Fatal(err)
	}
	dm := lan.last()
	if dm.target.Node != "n-bios" || dm.target.Role != RoleAgent || dm.target.Agent != "agent" {
		t.Fatalf("the answer must go back to the sender's AGENT role: %+v", dm.target)
	}
	if dm.target.FromAgent != "alice" {
		t.Fatalf("the relay names the answering agent so the host picks its identity: %+v", dm.target)
	}
	if !strings.HasPrefix(dm.content, "<alice> ") {
		t.Fatalf("agent words carry their name: %q", dm.content)
	}
}

// TestLANRelayNamedSeatDMAnswersUnderTheSeatsIdentity: a seat of another
// process answers under its own name (the roster name the host resolved);
// our reply names that seat (ToAgent) so it - not its process's home agent -
// receives it, and our answering seat's words carry its Room name for the
// host to send under its own identity (a home agent's stay the process's).
func TestLANRelayNamedSeatDMAnswersUnderTheSeatsIdentity(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	if _, err := r.Inbound(context.Background(), LANInbound{Nick: "creator", NodeID: "n-creator", Role: RoleAgent, Agent: "creator_dev_agent",
		Content: "bob, is the API up?", ToAgent: "bob"}); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, runners["bob"], 1)
	if !r.IsRemote("creator/creator_dev_agent") {
		t.Fatalf("the seat must be a remote member: %v", r.Members())
	}
	if _, err := f.Say("bob", "yes, since 9:00"); err != nil {
		t.Fatal(err)
	}
	dm := lan.last()
	if dm.target.Node != "n-creator" || dm.target.Role != RoleAgent || dm.target.Agent != "creator_dev_agent" {
		t.Fatalf("the reply must name the asking seat: %+v", dm.target)
	}
	if dm.target.FromAgent != "bob" || f.LANIdentityOf("bob") != "bob" {
		t.Fatalf("bob answers under his own identity: %+v / %q", dm.target, f.LANIdentityOf("bob"))
	}
	if f.LANIdentityOf("alice") != "" || f.LANIdentityOf(NameRoom) != "" {
		t.Fatalf("the home agent and the Room host answer as the process: %q %q", f.LANIdentityOf("alice"), f.LANIdentityOf(NameRoom))
	}
	if f.HomeAgentName() != "alice" {
		t.Fatalf("HomeAgentName = %q", f.HomeAgentName())
	}
}

// TestLANRelayExplicitDMSuppressesAutoRelay: once the woken agent answered
// the member itself (a DM under its identity), its Room words are not
// repeated to it; the next LAN message starts a fresh wake.
func TestLANRelayExplicitDMSuppressesAutoRelay(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	in(t, r, "zoe", "n-zoe", RoleHuman, "bob, status?", "bob")
	waitSubmitted(t, runners["bob"], 1)
	r.NoteExplicitReply("bob", "n-zoe")
	if _, err := f.Say("bob", "answered you directly"); err != nil {
		t.Fatal(err)
	}
	if lan.count() != 0 {
		t.Fatalf("an agent that DM'ed the member itself must not be relayed again: %v", lan.items)
	}
	in(t, r, "zoe", "n-zoe", RoleHuman, "and the tests?", "bob")
	waitSubmitted(t, runners["bob"], 2)
	if _, err := f.Say("bob", "all green"); err != nil {
		t.Fatal(err)
	}
	if lan.count() != 1 || !strings.Contains(lan.last().content, "green") {
		t.Fatalf("the next wake relays again: %v", lan.items)
	}
}

// TestLANRelayInboundLocalIsARoomPostOnly: a seat's DM to a local seat is a
// post from the sender's Room name that wakes the target (mention), and
// nothing is relayed - even when the sender was woken by a remote member.
func TestLANRelayInboundLocalIsARoomPostOnly(t *testing.T) {
	f, runners, lan, r := lanFleet(t, "me")
	// alice was woken by a remote human: her words would normally go back.
	in(t, r, "zoe", "n-zoe", RoleHuman, "@alice please have bob check", "")
	waitSubmitted(t, runners["alice"], 1)
	m, err := r.InboundLocal("alice", "bob", "check the login form")
	if err != nil {
		t.Fatal(err)
	}
	if m.From != "alice" || len(m.Mentions) != 1 || m.Mentions[0] != "bob" {
		t.Fatalf("the local DM must be alice's post to bob: %+v", m)
	}
	if got := waitSubmitted(t, runners["bob"], 1); !strings.Contains(got[0], "check the login form") {
		t.Fatalf("bob must get the local DM, got %q", got[0])
	}
	if lan.count() != 0 {
		t.Fatalf("a local DM must not leave the process: %v", lan.items)
	}
	if !r.IsRemote("zoe/human") || r.IsRemote("alice") {
		t.Fatalf("a local sender must not become a remote member: %v", r.Members())
	}
	_ = f
	if _, err := r.InboundLocal("alice", "", "x"); err == nil {
		t.Fatal("a local DM without a target must be refused")
	}
}

package tui2

import (
	"strings"
	"testing"
)

// fakeLanChatAgentSink is a LANChatAgentSink over the chat-mode fake: it also
// records the DMs that name an agent of the recipient's process.
type fakeLanChatAgentSink struct {
	fakeLanChatSink
	to []string
}

func (f *fakeLanChatAgentSink) SendDirectTo(nodeID, role, agent, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.to = append(f.to, nodeID+"|"+role+"|"+agent+"|"+text)
	return nil
}

func (f *fakeLanChatAgentSink) sent() (directs, to []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.directs...), append([]string(nil), f.to...)
}

// roomParticipant is a peer running a Room with one seat, "worker", on the
// LAN under its default identity worker_main_agent.
func roomParticipant() LANChatParticipant {
	return LANChatParticipant{
		NodeID: "node-a", HumanNick: "alice", AgentNick: "alice_agent", Role: "developer", Online: true,
		Agents: []LANChatAgent{{Name: "worker", Nick: "worker_main_agent"}, {Name: "room", Nick: ""}},
	}
}

// Owner ruling 2027-01-01: a "#" reply to a seat's LAN nick (the nick a
// seat's DM carries, the one the reply prefill inserts) names the seat with
// to_agent so the reply reaches that seat's panel and not the peer's human
// inbox. Before this the nick resolved to nobody ("Unknown LAN chat user") -
// a human could not answer a seat's question from the "#" chat at all.
func TestSubmitChatMessageAddressesASeatByItsLANNick(t *testing.T) {
	sink := &fakeLanChatAgentSink{fakeLanChatSink: fakeLanChatSink{available: true, participants: []LANChatParticipant{roomParticipant()}}}
	sh, app, _, stop := newModeTestShell(t, sink)
	defer stop()

	for _, tc := range []struct{ text, want string }{
		{"@worker_main_agent yes", "node-a|human|worker|yes"},
		{"@WORKER_MAIN_AGENT yes", "node-a|human|worker|yes"},
		{"@worker yes", "node-a|human|worker|yes"},
	} {
		sh.ui(func() { sh.submitChatMessage(tc.text) })
		waitForUI(t, app, "the seat DM "+tc.text, func() bool {
			_, to := sink.sent()
			return len(to) > 0 && to[len(to)-1] == tc.want
		})
	}

	// The process's own nicks are addressed as before: no to_agent, and the
	// role follows the nick typed.
	sh.ui(func() { sh.submitChatMessage("@alice hello") })
	waitForUI(t, app, "the human DM", func() bool {
		directs, _ := sink.sent()
		return len(directs) == 1 && directs[0] == "node-a|human|hello"
	})
	sh.ui(func() { sh.submitChatMessage("@alice_agent run the tests") })
	waitForUI(t, app, "the agent DM", func() bool {
		directs, _ := sink.sent()
		return len(directs) == 2 && directs[1] == "node-a|agent|run the tests"
	})
	// A seat's roster name that is also a participant's nick never shadows
	// the process identity: the nicks win.
	sh.ui(func() { sh.submitChatMessage("@nobody hi") })
	waitForUI(t, app, "unknown user", func() bool {
		return strings.Contains(sh.TranscriptMarkdown(), "Unknown LAN chat user: @nobody")
	})
}

// A sink that cannot name an agent (no LANChatAgentSink) still sends the DM
// to the process's human inbox instead of refusing the seat's nick.
func TestSubmitChatMessageToASeatWithoutAnAgentSink(t *testing.T) {
	sink := &fakeLanChatSink{available: true, participants: []LANChatParticipant{roomParticipant()}}
	sh, app, _, stop := newModeTestShell(t, sink)
	defer stop()
	sh.ui(func() { sh.submitChatMessage("@worker_main_agent yes") })
	waitForUI(t, app, "the plain DM", func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return len(sink.directs) == 1
	})
	sink.mu.Lock()
	got := append([]string(nil), sink.directs...)
	sink.mu.Unlock()
	if got[0] != "node-a|human|yes" {
		t.Fatalf("direct = %q, want the plain human DM", got[0])
	}
}

// The mention picker offers a Room's seats under the process, labelled by
// their LAN nick with the agent and the process named.
func TestLanChatAgentLabel(t *testing.T) {
	p := roomParticipant()
	if label, desc := lanChatAgentLabel(p, LANChatAgent{Name: "worker", Nick: "worker_main_agent"}); label != "worker_main_agent" || desc != "worker · alice" {
		t.Fatalf("label = %q %q, want worker_main_agent / worker · alice", label, desc)
	}
	if label, desc := lanChatAgentLabel(p, LANChatAgent{Name: "worker"}); label != "worker" || desc != "alice" {
		t.Fatalf("label without a nick = %q %q, want worker / alice", label, desc)
	}
}

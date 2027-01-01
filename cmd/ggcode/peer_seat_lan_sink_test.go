package main

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
)

// The http:// hub addresses are presence placeholders (OWASP A02 does not apply
// to a test-only loopback transport).

// seatLanSink builds a seat over the process hub with a Room host and relay,
// then wires the seat's shell options exactly as buildPeerSeat does. The sink
// is what /lanchat approvals and "#" chat use.
func seatLanSink(t *testing.T) (*peerSeat, *lanchat.Hub, *peers.Fleet, tui2.LANChatInboxSink) {
	t.Helper()
	s, _ := newWiringTestSeat(t)
	hub := lanchat.NewHub("node-seat", "tui", "http://node-seat", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHomeAgentName(homeAgentName)
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "worker", Role: "main"}})
	s.host.deps.lanchat = hub

	fleet := newTestFleet(t, t.TempDir())
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: fleet.HostWorkspace(), Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if err := fleet.Add(&peers.Agent{Name: "worker", Role: "main", Workspace: fleet.HostWorkspace(), Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	s.host.fleet = fleet
	s.host.deps.fleetLAN = newFleetLAN(hub, fleet)

	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	sink, ok := opts.LANChat.(tui2.LANChatInboxSink)
	if !ok {
		t.Fatalf("seat LANChat = %T, want a LANChatInboxSink", opts.LANChat)
	}
	return s, hub, fleet, sink
}

// injectPendingApproval queues one peer human DM on the hub the way a real
// inbound message does: addressed to this process's agent, so the hub asks for
// approval.
func injectPendingApproval(hub *lanchat.Hub, id, content string) {
	hub.HandleIncomingMessage(lanchat.Message{
		ID: id, FromNodeID: "node-peer", FromRole: lanchat.RoleHuman, FromNick: "alice_dev",
		ToNodeID: hub.NodeID(), ToRole: lanchat.RoleAgent, Content: content, Timestamp: time.Now().UnixMilli(),
	})
}

// G3: a pending approval is visible from the seat and approving it there takes
// the same Room relay the home shell uses.
func TestPeerSeatLanChatSinkApprovalsDispatchToRoom(t *testing.T) {
	_, hub, fleet, sink := seatLanSink(t)
	injectPendingApproval(hub, "msg-1", "run the tests")
	pending := sink.PendingAgentMessages()
	if len(pending) != 1 || pending[0].ID != "msg-1" || pending[0].Content != "run the tests" {
		t.Fatalf("pending from the seat = %+v, want the hub's one request", pending)
	}
	if err := sink.ApproveAgentMessage("msg-1"); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hist := fleet.Room().Since(0)
		if len(hist) > 0 && hist[len(hist)-1].From == "alice/human" && strings.Contains(hist[len(hist)-1].Text, "run the tests") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("approving from the seat never reached the Room: %+v", fleet.Room().Since(0))
}

// G3: a seat's "#" broadcast goes out through the process hub exactly once and
// carries the process human identity, as the home shell's does.
func TestPeerSeatLanChatSinkBroadcastGoesOutOnce(t *testing.T) {
	_, hub, _, sink := seatLanSink(t)
	if err := sink.SendBroadcast("hello"); err != nil {
		t.Fatalf("SendBroadcast: %v", err)
	}
	msgs := hub.Messages()
	if len(msgs) != 1 || msgs[0].Content != "hello" {
		t.Fatalf("hub messages = %+v, want one broadcast", msgs)
	}
	if msgs[0].FromNick != hub.HumanNick() || msgs[0].FromRole != lanchat.RoleHuman {
		t.Fatalf("broadcast identity = %q/%q, want the process human %q", msgs[0].FromNick, msgs[0].FromRole, hub.HumanNick())
	}
}

// G10: the seat's /lanchat report leads with its own LAN identity, then shows
// the process section.
func TestPeerSeatLanChatReportLeadsWithSeatIdentity(t *testing.T) {
	s, _ := newWiringTestSeat(t)
	hub := lanchat.NewHub("node-seat", "tui", "http://node-seat", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHomeAgentName(homeAgentName)
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "worker", Role: "main"}})
	s.host.deps.lanchat = hub
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	// The seat line names the seat by its id only (its LAN identity - the
	// roster name never shows next to it, seat ids): the default identity
	// the roster publish gave it, then the one set_identity set.
	report := opts.OnLanChatReport()
	if !strings.HasPrefix(report, "seat: worker_main_agent @") || strings.Contains(report, "worker \u00b7") {
		t.Fatalf("default seat report does not lead with its identity:\n%s", report)
	}
	if _, err := hub.SetSeatIdentity("worker", "boss", "reviewer", "reviewers"); err != nil {
		t.Fatalf("SetSeatIdentity: %v", err)
	}
	report = opts.OnLanChatReport()
	want := "seat: boss_reviewer_agent @reviewers\n"
	if !strings.HasPrefix(report, want) {
		t.Fatalf("seat report does not lead with its identity:\n%s\nwant prefix %q", report, want)
	}
	if strings.Contains(report, "seat: worker") {
		t.Fatalf("the roster name must not show as the seat's id:\n%s", report)
	}
	if !strings.Contains(report, "LAN chat node: "+hub.NodeID()) {
		t.Fatalf("seat report lost the process section:\n%s", report)
	}
}

// G11: a process command forwarded from a seat panel mirrors home's answer into
// that seat's transcript, not only into the Room console.
func TestFleetUISeatProcessCommandAnswerReachesIssuingSeat(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	if err := fleet.Add(&peers.Agent{Name: "alice", Role: "developer", Workspace: fleet.HostWorkspace(),
		Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	frame := core.NewNode("tui2.frame.peer.alice")
	var alice *tui2.Shell
	ui.callOnUI(func() {
		alice = tui2.New(tui2.Options{App: ui.app, FrameHost: frame, NoFocus: true, OnSubmit: func(string) {},
			IsVisible:       func() bool { return ui.screens.Current() == frame },
			ActiveSessionID: "s-alice", Sessions: []tui2.SessionSummary{{ID: "s-alice", Title: "ALICE"}}})
		ui.RegisterAgent("alice", frame, alice)
	})
	if !ui.runOnHome("alice", "/unshare") {
		t.Fatal("runOnHome takes the command")
	}
	deadline := time.Now().Add(3 * time.Second)
	var md string
	for time.Now().Before(deadline) {
		md = postString(t, ui.app, func() string { return alice.TranscriptMarkdown() })
		if strings.Contains(md, "当前会话不支持共享。") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the issuing seat never saw home's answer; transcript:\n%s", md)
}

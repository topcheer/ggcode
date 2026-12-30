package main

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// IM = Room (peer-agents US9), the cmd/ggcode seam: the RoomBridge over the
// fleet, the event feed, the per-agent approval bridges and the home bridge's
// routing through the relay. The relay's own behaviour is tested in
// internal/im (room_bridge_test.go) through the dummy adapter.

// fleetIMSink records what a relay emits in these tests.
type fleetIMSink struct {
	mu       sync.Mutex
	texts    []string
	critical []string
	echoes   []string
}

func (s *fleetIMSink) EmitText(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts = append(s.texts, text)
	return nil
}

func (s *fleetIMSink) EmitCriticalText(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.critical = append(s.critical, text)
	return nil
}

func (s *fleetIMSink) EmitUserTextExcept(text, excludeAdapter string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.echoes = append(s.echoes, text+"|"+excludeAdapter)
}

func (s *fleetIMSink) list() (texts, critical, echoes []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...), append([]string(nil), s.critical...), append([]string(nil), s.echoes...)
}

// newIMTestFleet is home "dev" plus "reviewer" and the Room host, with the
// fake runners the other fleet tests use.
func newIMTestFleet(t *testing.T) (*peers.Fleet, map[string]*fakeRunner) {
	t.Helper()
	hostWs := t.TempDir()
	runners := map[string]*fakeRunner{}
	build := func(spec peers.AgentSpec) (peers.Runner, error) {
		r := &fakeRunner{}
		runners[spec.Name] = r
		return r, nil
	}
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: hostWs, RoomDir: filepath.Join(hostWs, "room"), Build: build, TalkGuard: 6})
	if err != nil {
		t.Fatalf("NewFleet: %v", err)
	}
	t.Cleanup(func() { _ = f.Room().Close() })
	devRunner, _ := build(peers.AgentSpec{Name: "dev"})
	if _, err := f.Spawn(peers.AgentSpec{Name: "dev", Role: "main", Workspace: hostWs, Home: true}, devRunner, ""); err != nil {
		t.Fatal(err)
	}
	rvRunner, _ := build(peers.AgentSpec{Name: "reviewer"})
	if _, err := f.Spawn(peers.AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: hostWs, SpawnedBy: "dev"}, rvRunner, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	return f, runners
}

// The seam pins: the member name IM never echoes is the fleet's human, and
// installing the relay on the manager is what every IM surface feature-detects.
func TestFleetIMInstallsRelayOnTheManager(t *testing.T) {
	f, _ := newIMTestFleet(t)
	mgr := im.NewManager()
	if mgr.Room() != nil || im.RoomHuman != peers.Human {
		t.Fatalf("no relay before the hook; RoomHuman=%q peers.Human=%q", im.RoomHuman, peers.Human)
	}
	fim := newFleetIM(mgr, f, &peerHost{}, nil)
	if mgr.Room() != fim.relay || !(&peerHost{deps: tui2RuntimeDeps{imMgr: mgr}}).imBound() {
		t.Fatal("newFleetIM must install the relay on the manager")
	}
	if (&peerHost{}).imBound() {
		t.Fatal("without an IM manager nothing is bound over IM")
	}
	// Without any remote surface the seat's bridge is a no-op (it exists so
	// every seat behaves the same; fleet_tunnel_hooks.go adds the phone and
	// browser mirrors when one is live).
	if b := (&peerHost{}).approvalBridgeFor("dev", nil); b == nil {
		t.Fatal("every seat has an approval bridge")
	} else {
		b.ApprovalRequested("x-1", "write_file", "{}")
		b.ApprovalResolved("x-1", "write_file", "allow")
	}
	var bridge im.RoomBridge = fim // the fleet side of the seam
	if _, err := bridge.HumanSay("@reviewer please look"); err != nil {
		t.Fatal(err)
	}
	human := humanRoomPosts(f)
	if len(human) != 1 || human[0].From != peers.Human || len(human[0].Mentions) != 1 || human[0].Mentions[0] != "reviewer" {
		t.Fatalf("HumanSay must be the human's Room post, got %+v", human)
	}
	q, err := f.Room().Post(peers.NameRoom, "@dev which branch?", peers.KindPost)
	if err != nil {
		t.Fatal(err)
	}
	id, err := bridge.HumanReply("@dev main", q.ID)
	if err != nil {
		t.Fatal(err)
	}
	msgs := f.Room().Messages()
	if last := msgs[len(msgs)-1]; last.ID != id || last.InReplyTo != q.ID || last.From != peers.Human {
		t.Fatalf("HumanReply must thread the answer under the question, got %+v", last)
	}
	agents := bridge.Agents()
	if len(agents) != 3 || agents[0].Name != "dev" || agents[0].Role != "main" {
		t.Fatalf("Agents = %+v", agents)
	}
	var roomRow *im.RoomAgent
	for i := range agents {
		if agents[i].Name == peers.NameRoom {
			roomRow = &agents[i]
		}
	}
	if roomRow == nil || roomRow.Role != "host" {
		t.Fatalf("the Room agent is listed as host, got %+v", agents)
	}
	if bridge.ResolveApproval("nobody", "approval-1", im.RoomDecisionAllow) {
		t.Fatal("an agent without a shell cannot resolve")
	}
}

// room_post events reach the relay as RoomPosts with the speaker's roster role
// (the Room agent as host); the other event kinds are not the relay's.
func TestFleetIMForwardsRoomEventsWithRoles(t *testing.T) {
	f, _ := newIMTestFleet(t)
	sink := &fleetIMSink{}
	fim := &fleetIM{fleet: f, relay: im.NewRoomRelay(&fleetRoomBridgeForCmd{f}, sink, im.ToolLangEn)}

	post := peers.RoomPostData{From: "reviewer", Kind: peers.KindPost, Text: "@dev does the build pass? [reply_to=9]", Mentions: []string{"dev"}, Urgent: true}
	got := imRoomPost(f, 9, post)
	if got.ID != 9 || got.From != "reviewer" || got.Role != "reviewer" || got.Kind != "post" || got.InReplyTo != 0 || !got.Urgent || len(got.Mentions) != 1 {
		t.Fatalf("imRoomPost = %+v", got)
	}
	if room := imRoomPost(f, 10, peers.RoomPostData{From: peers.NameRoom, Kind: peers.KindPost, Text: "routing"}); room.Role != "host" {
		t.Fatalf("the Room agent's role for the prefix = %q, want host", room.Role)
	}
	if unknown := imRoomPost(f, 11, peers.RoomPostData{From: "stranger", Kind: peers.KindNotice, Text: "hi"}); unknown.Role != "" || unknown.Kind != "notice" {
		t.Fatalf("a speaker outside the roster has no role: %+v", unknown)
	}

	fim.onFleetEvent(peers.FleetEvent{Kind: peers.EventAgentStatus, Agent: "dev", Data: peers.AgentStatusData{Status: peers.StatusWorking}})
	fim.onFleetEvent(peers.FleetEvent{Kind: peers.EventRoomPost, Agent: "reviewer", Cursor: 9, Data: post})
	fim.onFleetEvent(peers.FleetEvent{Kind: peers.EventRoomPost, Agent: peers.NameRoom, Cursor: 10, Data: &peers.RoomPostData{From: peers.NameRoom, Kind: peers.KindPost, Text: "routing"}})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if texts, critical, _ := sink.list(); len(texts) >= 1 && len(critical) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	texts, critical, _ := sink.list()
	if len(texts) != 1 || texts[0] != "room_host: routing" {
		t.Fatalf("relayed digests = %q", texts)
	}
	// A question is a message the human must answer: it goes out critical
	// (never dropped on a full buffer), not with the ordinary digest.
	if len(critical) != 1 || critical[0] != "❓ reviewer_reviewer: @dev does the build pass? [reply_to=9]" {
		t.Fatalf("the question must go out critical, got %q", critical)
	}
}

// An agent that stops working is not silent over IM: working -> idle relays as
// "[room] x finished" and working -> failed as "[room] x failed: <reason>",
// batched into the digests like Room rows (never an echo, never critical);
// idle -> working, the first status seen and a departure are noise.
func TestFleetIMRelaysFinishedAndFailedStatusRows(t *testing.T) {
	f, _ := newIMTestFleet(t)
	sink := &fleetIMSink{}
	fim := &fleetIM{fleet: f, relay: im.NewRoomRelay(&fleetRoomBridgeForCmd{f}, sink, im.ToolLangEn)}
	status := func(name string, d any) {
		fim.onFleetEvent(peers.FleetEvent{Kind: peers.EventAgentStatus, Agent: name, Data: d})
	}
	status("dev", peers.AgentStatusData{Status: peers.StatusIdle})    // the first status seen
	status("dev", peers.AgentStatusData{Status: peers.StatusWorking}) // noise
	status("dev", peers.AgentStatusData{Status: peers.StatusWorking, Inflight: "read_file"})
	status("dev", peers.AgentStatusData{Status: peers.StatusIdle}) // working -> idle
	status("reviewer", peers.AgentStatusData{Status: peers.StatusWorking})
	status("reviewer", &peers.AgentStatusData{Status: peers.StatusFailed, Reason: "runner closed:\nexit 1"})
	status("reviewer", peers.AgentStatusData{Status: peers.StatusIdle}) // failed -> idle: nothing
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if texts, _, _ := sink.list(); len(texts) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	texts, critical, echoes := sink.list()
	want := "[room] dev finished\n[room] reviewer failed: runner closed: exit 1"
	if len(texts) != 1 || texts[0] != want {
		t.Fatalf("status digest = %q, want exactly one message %q", texts, want)
	}
	if len(critical) != 0 || len(echoes) != 0 {
		t.Fatalf("a status row is neither critical nor an echo: critical=%q echoes=%q", critical, echoes)
	}
}

// /all from IM names every agent but the Room host - the production roster
// lists it as "host", so it is the name that skips it - and the post is not
// echoed back into the chat it came from.
func TestFleetIMAllSkipsTheRoomHostWithoutEcho(t *testing.T) {
	f, _ := newIMTestFleet(t)
	mgr := im.NewManager()
	fim := newFleetIM(mgr, f, &peerHost{}, nil)
	if !fim.relay.HandleSlash("/all status please") {
		t.Fatal("/all is the relay's")
	}
	human := humanRoomPosts(f)
	if len(human) != 1 || human[0].Text != "@dev @reviewer status please" || len(human[0].Mentions) != 2 {
		t.Fatalf("/all must name the agents and not the Room host, got %+v", human)
	}
	for _, m := range f.Room().Messages() {
		if strings.Contains(m.Text, "@room") {
			t.Fatalf("the Room host must not be mentioned by /all, got %+v", m)
		}
	}
}

// fleetRoomBridgeForCmd is the fleet side of the seam for a relay without a
// manager (the production one is *fleetIM itself).
type fleetRoomBridgeForCmd struct{ f *peers.Fleet }

func (b *fleetRoomBridgeForCmd) HumanSay(text string) (int64, error) {
	m, err := b.f.HumanSay(text)
	return m.ID, err
}
func (b *fleetRoomBridgeForCmd) HumanReply(text string, replyTo int64) (int64, error) {
	m, err := b.f.Room().PostReply(peers.Human, text, replyTo)
	return m.ID, err
}
func (b *fleetRoomBridgeForCmd) Agents() []im.RoomAgent                      { return nil }
func (b *fleetRoomBridgeForCmd) ResolveApproval(string, string, string) bool { return false }

func (b *fleetRoomBridgeForCmd) AgentForSession(sessionID string) (string, bool) {
	for _, a := range b.f.Agents() {
		if a.SessionID == sessionID {
			return a.Name, true
		}
	}
	return "", false
}

func humanRoomPosts(f *peers.Fleet) []peers.Message {
	var out []peers.Message
	for _, m := range f.Room().Messages() {
		if m.From == peers.Human {
			out = append(out, m)
		}
	}
	return out
}

// A seat's approval bridge numbers the request under the agent's name on the
// process's relay; the home bridge does the same for home - and both fall
// back to nothing / the legacy prompt when no relay is installed.
func TestPeerHostApprovalBridgesFeedTheRelay(t *testing.T) {
	f, _ := newIMTestFleet(t)
	mgr := im.NewManager()
	sink := &fleetIMSink{}
	mgr.SetRoom(im.NewRoomRelay(&fleetRoomBridgeForCmd{f}, sink, im.ToolLangEn))
	h := &peerHost{deps: tui2RuntimeDeps{imMgr: mgr}}

	seatBridge := h.approvalBridgeFor("reviewer", nil)
	if seatBridge == nil {
		t.Fatal("with a relay every seat gets an approval bridge")
	}
	seatBridge.ApprovalRequested("approval-1", "write_file", `{"path":"a.go"}`)
	homeEmitter := im.NewIMEmitter(mgr, "en", t.TempDir())
	homeBridge := &tui2ApprovalBridge{emitter: homeEmitter, lang: "en", broker: func() *tunnel.Broker { return nil }}
	homeBridge.ApprovalRequested("approval-1", "run_command", `{"command":"go test ./..."}`)
	_, critical, _ := sink.list()
	if len(critical) != 2 || !strings.Contains(critical[0], "reviewer · #1") || !strings.Contains(critical[1], "home · #2") {
		t.Fatalf("approval prompts = %q, want reviewer then home", critical)
	}
	seatBridge.ApprovalResolved("approval-1", "write_file", "deny")
	homeBridge.ApprovalResolved("approval-1", "run_command", "allow")
	texts, _, _ := sink.list()
	if len(texts) != 2 || !strings.HasSuffix(texts[0], "— reviewer") || !strings.HasSuffix(texts[1], "— home") {
		t.Fatalf("approval results = %q", texts)
	}

	// Without a relay the home bridge has none to feed (legacy prompt path).
	plain := &tui2ApprovalBridge{emitter: im.NewIMEmitter(im.NewManager(), "en", t.TempDir()), lang: "en"}
	if plain.roomRelay() != nil {
		t.Fatal("no relay installed means no relay")
	}
}

// waitPending polls the relay until n approvals are pending and returns them.
func waitPending(t *testing.T, relay *im.RoomRelay, n int) []im.RoomApprovalInfo {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var pending []im.RoomApprovalInfo
	for time.Now().Before(deadline) {
		if pending = relay.PendingApprovals(); len(pending) >= n {
			return pending
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d pending approvals (got %+v)", n, pending)
	return nil
}

// End to end over the TUI seam: a hidden panel's approval request is numbered
// by the relay; the IM reply "1" travels tui2IMBridge -> relay -> fleetIM ->
// that panel's shell and resolves it there, and home's own request resolves
// on the home shell.
func TestTUI2IMBridgeNumberedReplyResolvesTheAgentsShell(t *testing.T) {
	f, _ := newIMTestFleet(t)
	sim := newCmdSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	mgr := im.NewManager()
	host := &peerHost{fleet: f, deps: tui2RuntimeDeps{imMgr: mgr}}
	ui := &fleetUI{panels: map[string]*tui2.Shell{}, frames: map[string]*core.Node{}}
	fim := newFleetIM(mgr, f, host, ui)

	// The seat's bridge is the shell's ApprovalBridge (peer_seat.go wires it
	// exactly so); home's is the home bridge every home shell already has.
	alice := tui2.New(tui2.Options{App: app, SessionName: "im-room-alice", OnSubmit: func(string) {}, OnUserPrompt: func(string, string) {},
		ApprovalBridge: host.approvalBridgeFor("alice", nil)})
	submitted := make(chan string, 1)
	home := tui2.New(tui2.Options{App: app, SessionName: "im-room-home", OnSubmit: func(text string) { submitted <- text }, OnUserPrompt: func(string, string) {},
		ApprovalBridge: &tui2ApprovalBridge{emitter: im.NewIMEmitter(mgr, "en", t.TempDir()), lang: "en", broker: func() *tunnel.Broker { return nil }}})
	startTUI2App(t, app)
	ui.mu.Lock()
	ui.panels["alice"] = alice
	ui.mu.Unlock()
	host.homeShell = func() *tui2.Shell { return home }

	aliceDecisions := make(chan permission.Decision, 1)
	go func() {
		aliceDecisions <- alice.RequestApproval(context.Background(), "write_file", `{"path":"src/a.go"}`)
	}()
	pending := waitPending(t, fim.relay, 1)
	if len(pending) != 1 || pending[0].Agent != "alice" || pending[0].ToolName != "write_file" {
		t.Fatalf("the hidden panel's approval must be numbered under alice, got %+v", pending)
	}

	bridge := &tui2IMBridge{shell: func() *tui2.Shell { return home }, emitter: im.NewIMEmitter(mgr, "en", t.TempDir()), lang: "en"}
	inbound := func(text string) im.InboundMessage {
		return im.InboundMessage{Text: text, Envelope: im.Envelope{Adapter: "tg", ReceivedAt: time.Now()}}
	}
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("1")); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-aliceDecisions:
		if d != permission.Allow {
			t.Fatalf("reply 1 resolved alice's approval to %v, want allow", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the numbered reply did not resolve alice's approval")
	}
	if got := fim.relay.PendingApprovals(); len(got) != 0 {
		t.Fatalf("nothing may stay pending, got %+v", got)
	}

	homeDecisions := make(chan permission.Decision, 1)
	go func() {
		homeDecisions <- home.RequestApproval(context.Background(), "run_command", `{"command":"go test ./..."}`)
	}()
	if pending = waitPending(t, fim.relay, 1); pending[0].Agent != homeAgentName {
		t.Fatalf("home's approval must be numbered under home, got %+v", pending)
	}
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("n")); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-homeDecisions:
		if d != permission.Deny {
			t.Fatalf("reply n resolved home's approval to %v, want deny", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the reply did not resolve home's approval")
	}
	if got := fim.relay.PendingApprovals(); len(got) != 0 {
		t.Fatalf("nothing may stay pending, got %+v", got)
	}

	// A plain message from IM is the human's Room post, never a home prompt:
	// the home shell's composer sees nothing.
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("@reviewer please look")); err != nil {
		t.Fatal(err)
	}
	if human := humanRoomPosts(f); len(human) != 1 || !strings.Contains(human[0].Text, "@reviewer please look") {
		t.Fatalf("the IM message must become the human's Room post, got %+v", human)
	}
	select {
	case p := <-submitted:
		t.Fatalf("the home shell must not receive the Room post as a prompt: %q", p)
	case <-time.After(300 * time.Millisecond):
	}
}

// IM = Room only while the Room is on. /room close used to leave the relay
// installed, posting into a reset Room nobody read: the chats stayed dead
// until restart (owner report 2026-12-29). detach hands them back to the
// legacy single-agent relay; /room again installs a fresh relay.
func TestFleetIMRelayFollowsRoomMode(t *testing.T) {
	f, _ := newIMTestFleet(t)
	mgr := im.NewManager()
	fim := newFleetIM(mgr, f, &peerHost{}, nil)
	first := mgr.Room()
	if first == nil {
		t.Fatal("the relay must be installed")
	}
	fim.detach()
	if mgr.Room() != nil {
		t.Fatal("detach must hand the chats back to the single-agent relay")
	}
	fim.attach()
	if mgr.Room() == nil || mgr.Room() == first {
		t.Fatal("attach must install a fresh relay")
	}
	// A chat bound to a session names the roster agent running it.
	agent, _ := f.Agent("dev")
	agent.SessionID = "s-old"
	if name, ok := fim.AgentForSession("s-old"); !ok || name != "dev" {
		t.Fatalf("AgentForSession(s-old) = %q, %v; want dev", name, ok)
	}
	if _, ok := fim.AgentForSession("s-nobody"); ok {
		t.Fatal("a session nobody runs names no agent")
	}
}

// /room close from the Room detaches the relay through the UI, and /room
// again re-attaches it.
func TestRoomCloseDetachesTheIMRelay(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	mgr := im.NewManager()
	ui.im = newFleetIM(mgr, fleet, ui.host, ui)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	if mgr.Room() == nil {
		t.Fatal("the relay must be installed while the Room is on")
	}
	uiCommand(ui, "/room close")
	waitScreen(t, ui.app, sim, "AI CODING CLI TOOL") // back on the home panel
	if mgr.Room() != nil {
		t.Fatal("/room close must detach the relay from the manager")
	}
}

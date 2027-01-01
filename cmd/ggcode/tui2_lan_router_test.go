package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// The hub endpoints here are httptest servers on loopback, or presence
// placeholders for a peer nobody posts to (test-only transports; OWASP A02
// does not apply).

// Seat reply routing (owner ruling 2027-01-01): the home shell registers the
// hub's callbacks once and routes by seat - a reply to a seat's DM starts a
// turn on that seat's agent and a receipt for a seat's message shows in that
// seat's panel; home's human inbox sees neither. Everything else (a human DM
// between humans, a broadcast) is home's, as before.

// lanRoom is the routing fixture: one app with the seat "worker"'s shell
// (focused, carrying its "#" sink exactly as wireSeatHostOptions builds it)
// and the home shell, one process hub running the Room (home + worker) over
// a fleet of fake runners, and the home callbacks routed by seat over the
// real peerHost.lanSeatShell - the wiring of runOpenTUI.
type lanRoom struct {
	sim       tcell.SimulationScreen
	app       *opentui.App
	hub       *lanchat.Hub
	host      *peerHost
	seat      *peerSeat
	fleet     *peers.Fleet
	runners   map[string]*fakeRunner
	seatShell *tui2.Shell
	seatSink  *peerSeatLanChatSink
	home      *tui2.Shell
	homeSink  *tui2LanChatSink

	mu                       sync.Mutex
	homePrompts, seatPrompts []string
}

func (r *lanRoom) note(home bool, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if home {
		r.homePrompts = append(r.homePrompts, text)
		return
	}
	r.seatPrompts = append(r.seatPrompts, text)
}

func (r *lanRoom) prompts(home bool) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if home {
		return append([]string(nil), r.homePrompts...)
	}
	return append([]string(nil), r.seatPrompts...)
}

// newLanRoom builds the fixture; withRoomHost adds the Room host so the
// fleet's LAN relay takes the approval paths' messages (without it they fall
// back to a local turn).
func newLanRoom(t *testing.T, withRoomHost bool) *lanRoom {
	t.Helper()
	s, _ := newWiringTestSeat(t)
	hub := lanchat.NewHub("node-a", "tui", "http://node-a", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHomeAgentName(homeAgentName)
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: homeAgentName, Role: "main"}, {Name: "worker", Role: "main"}})
	s.host.deps.lanchat = hub
	r := &lanRoom{hub: hub, host: s.host, seat: s, fleet: s.host.fleet, runners: map[string]*fakeRunner{}}
	s.host.fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	add := func(name string, home bool) *fakeRunner {
		runner := &fakeRunner{}
		agent := &peers.Agent{Name: name, Role: "main", Workspace: s.host.fleet.HostWorkspace(), Home: home, Status: peers.StatusIdle, Ring: peers.NewRing(10)}
		if err := s.host.fleet.Add(agent, runner); err != nil {
			t.Fatal(err)
		}
		r.runners[name] = runner
		return runner
	}
	add(homeAgentName, true)
	add("worker", false)
	if withRoomHost {
		if _, err := s.host.fleet.EnsureHost(); err != nil {
			t.Fatal(err)
		}
	}
	s.host.deps.fleetLAN = newFleetLAN(hub, s.host.fleet)
	s.host.homeShell = func() *tui2.Shell { return r.home }
	s.host.rememberSeat("worker", s)
	r.homeSink = newTUI2LanChatSink(hub)
	r.homeSink.submit = func(text string) string { return r.home.SubmitExternalFromResult("", text) }
	s.host.deps.lanChatSink = r.homeSink

	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	sink, ok := opts.LANChat.(*peerSeatLanChatSink)
	if !ok {
		t.Fatalf("seat LANChat = %T, want *peerSeatLanChatSink", opts.LANChat)
	}
	r.seatSink = sink
	r.sim = newCmdSim(t, 100, 30)
	r.app = opentui.New(opentui.Options{Screen: r.sim, Mouse: true})
	// The seat's shell carries its sink; the sink's submit resolves the shell
	// lazily, so it is the one on s.shell from here on. No backend, so the
	// turn a reply starts is observed through OnSubmit (the e2e wiring of
	// TestWireOpenTUILanChatInboxEndToEnd).
	r.seatShell = tui2.New(tui2.Options{
		App: r.app, SessionName: "worker",
		ActiveSessionID: "s-worker", Sessions: []tui2.SessionSummary{{ID: "s-worker", Title: "WORKER"}},
		OnSubmit: func(text string) { r.note(false, text) },
		LANChat:  sink,
	})
	s.shell = r.seatShell
	r.home = tui2.New(tui2.Options{
		App: r.app, FrameHost: core.NewNode("tui2.frame.home"), NoFocus: true, SessionName: "home",
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "HOME"}},
		IsVisible: func() bool { return false },
		OnSubmit:  func(text string) { r.note(true, text) },
	})
	seatShell := s.host.lanSeatShell
	seatSubmit := func(seat string) func(string) string {
		if sh := seatShell(seat); sh != nil {
			return func(text string) string { return sh.SubmitExternalFromResult("", text) }
		}
		return nil
	}
	room := s.host.deps.fleetLAN.remoteHook()
	wireOpenTUILanChatDispatch(hub, lanChatDispatcher{
		room: room, approved: r.homeSink.noteApproved,
		submit:     r.homeSink.submit,
		seatOf:     hub.SeatAddressed,
		seatSubmit: seatSubmit,
	})
	wireOpenTUILanChatInboxRouted(hub, r.home, seatShell)
	r.homeSink.room = room
	r.homeSink.seatOf = hub.SeatAddressed
	r.homeSink.seatSubmit = seatSubmit
	startTUI2App(t, r.app)
	return r
}

// waitPrompts polls until the shell's OnSubmit saw want prompts.
func (r *lanRoom) waitPrompts(t *testing.T, home bool, want int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.prompts(home); len(got) >= want {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("prompts (home=%v) = %#v, want %d", home, r.prompts(home), want)
	return nil
}

// runnerTexts is what a fake runner was submitted so far.
func (r *lanRoom) runnerTexts(name string) []string {
	r.runners[name].mu.Lock()
	defer r.runners[name].mu.Unlock()
	return append([]string(nil), r.runners[name].texts...)
}

// waitRunner polls until the fleet woke the agent.
func (r *lanRoom) waitRunner(t *testing.T, name, needle string) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.runnerTexts(name); len(got) > 0 && strings.Contains(strings.Join(got, "\n"), needle) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was never woken with %q: %#v", name, needle, r.runnerTexts(name))
	return nil
}

// shellText reads a shell's transcript and LAN chat events on the UI thread.
func shellText(t *testing.T, app *opentui.App, sh *tui2.Shell) string {
	t.Helper()
	return postString(t, app, func() string { return sh.TranscriptMarkdown() + "\n" + sh.LanChatEventsText() })
}

// waitText polls until the shell's transcript or events contain text.
func waitText(t *testing.T, app *opentui.App, sh *tui2.Shell, text string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(shellText(t, app, sh), text) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the shell never showed %q:\n%s", text, shellText(t, app, sh))
}

// requireQuiet gives the hub's callback goroutines a grace window and fails
// when the shell shows any of the needles afterwards.
func requireQuiet(t *testing.T, app *opentui.App, sh *tui2.Shell, needles ...string) {
	t.Helper()
	for i := 0; i < 4; i++ {
		time.Sleep(100 * time.Millisecond)
		text := shellText(t, app, sh)
		for _, n := range needles {
			if strings.Contains(text, n) {
				t.Fatalf("the shell showed %q:\n%s", n, text)
			}
		}
	}
}

// waitComposer polls until the shell's composer holds want.
func waitComposer(t *testing.T, app *opentui.App, sh *tui2.Shell, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if postBool(t, app, func() bool { return sh.ComposerText() == want }) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("composer = %q, want %q", postString(t, app, sh.ComposerText), want)
}

// inboxTitles lists the shell's inbox item titles on the UI thread.
func inboxTitles(t *testing.T, app *opentui.App, sh *tui2.Shell) string {
	t.Helper()
	return postString(t, app, func() string {
		var b strings.Builder
		for _, it := range sh.InboxItems() {
			b.WriteString(it.Title)
			b.WriteByte('|')
		}
		return b.String()
	})
}

// peerHuman is the remote human "alice_developer" on node-b, as a presence.
const peerNode = "node-b"

func peerPresence(endpoint string, agents ...lanchat.AgentInfo) lanchat.Participant {
	return lanchat.Participant{NodeID: peerNode, HumanNick: "alice_developer", AgentNick: "alice_developer_agent",
		Role: "developer", Endpoint: endpoint, Online: true, LastSeen: time.Now().Unix(), Agents: agents}
}

// peerReply is an inbound human DM from the peer to this process's human
// inbox role, naming no agent.
func peerReply(id, content string) lanchat.Message {
	return lanchat.Message{ID: id, FromNodeID: peerNode, FromRole: lanchat.RoleHuman, FromNick: "alice_developer",
		ToNodeID: "node-a", ToRole: lanchat.RoleHuman, Content: content, Timestamp: time.Now().UnixMilli()}
}

// seatDM is the seat "worker" asking the peer, the way its lanchat send and
// its "#" DM do. The placeholder endpoint refuses the post (no transport
// here); the hub records the seat as the sender before it tries.
func seatDM(t *testing.T, r *lanRoom, content string) lanchat.Message {
	t.Helper()
	msg, _ := r.hub.SendAsAgentIdentityMsg(context.Background(), "worker", lanchat.DirectTarget{NodeID: peerNode, Role: lanchat.RoleHuman}, content)
	if msg.ID == "" {
		t.Fatal("the seat's DM was not built")
	}
	return msg
}

// lanChatMux mounts the hub's HTTP handlers without a UDP transport.
func lanChatMux(hub *lanchat.Hub) http.Handler {
	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, hub, 0)
	return mux
}

// (a) A seat's "#" DM goes out under the seat's LAN identity - not the
// process human's - so the peer sees which agent asked and the hub
// attributes the reply and the receipts to the seat.
func TestPeerSeatLanChatSinkDirectGoesOutAsTheSeat(t *testing.T) {
	r := newLanRoom(t, true)
	r.hub.HandlePresence(peerPresence("http://" + peerNode))
	if err := r.seatSink.SendDirect(peerNode, lanchat.RoleHuman, "is CI green?"); err == nil {
		t.Fatal("SendDirect to a peer without transport must report the delivery failure")
	}
	msgs := r.hub.Messages()
	if len(msgs) != 1 {
		t.Fatalf("hub messages = %d, want the seat's DM", len(msgs))
	}
	if msgs[0].FromNick != "worker_main_agent" || msgs[0].FromRole != lanchat.RoleAgent || msgs[0].FromNodeID != "node-a" {
		t.Fatalf("the seat's DM goes out as %q/%q from %s, want worker_main_agent/agent from this node", msgs[0].FromNick, msgs[0].FromRole, msgs[0].FromNodeID)
	}
	if seat := r.hub.SeatForInbound(peerReply("r", "yes")); seat != "worker" {
		t.Fatalf("the peer's reply is attributed to %q, want worker", seat)
	}
	if seat := r.hub.SeatForReceipt(lanchat.Receipt{MessageID: msgs[0].ID}); seat != "worker" {
		t.Fatalf("the DM's receipt is attributed to %q, want worker", seat)
	}
	// Naming an agent of the peer's process (a seat of its Room) rides as
	// to_agent under the same identity.
	_ = r.seatSink.SendDirectTo(peerNode, lanchat.RoleHuman, "reviewer", "please review")
	msgs = r.hub.Messages()
	if len(msgs) != 2 || msgs[1].ToAgent != "reviewer" || msgs[1].FromNick != "worker_main_agent" {
		t.Fatalf("SendDirectTo = %+v, want the seat's DM naming reviewer", msgs)
	}
	// A broadcast keeps the process human identity, as the home shell's does.
	if err := r.seatSink.SendBroadcast("hello"); err != nil {
		t.Fatalf("SendBroadcast: %v", err)
	}
	msgs = r.hub.Messages()
	if msgs[2].FromNick != r.hub.HumanNick() || msgs[2].FromRole != lanchat.RoleHuman {
		t.Fatalf("broadcast identity = %q/%q, want the process human", msgs[2].FromNick, msgs[2].FromRole)
	}
}

// (a) A reply to a seat's DM starts a turn on the seat's agent with the
// approved message's wording, and home's human inbox never sees it: no
// transcript row, no unread item, no turn.
func TestLanChatRouterSeatReplyReachesTheSeatNotHome(t *testing.T) {
	r := newLanRoom(t, true)
	seatDM(t, r, "is CI green?")
	r.hub.HandleIncomingMessage(peerReply("reply-1", "yes, it is green"))
	got := r.waitPrompts(t, false, 1)
	if got[0] != "[LAN Chat from alice_developer]: yes, it is green" {
		t.Fatalf("the seat's turn = %q, want the reply as the prompt", got[0])
	}
	waitText(t, r.app, r.seatShell, "[LAN Chat from alice_developer]")
	requireQuiet(t, r.app, r.home, "[LAN Chat", "alice_developer")
	if n := r.prompts(true); len(n) != 0 {
		t.Fatalf("home started turns %#v for the seat's reply", n)
	}
	if titles := inboxTitles(t, r.app, r.home); strings.Contains(titles, "alice_developer") {
		t.Fatalf("home's inbox filed the seat's reply: %q", titles)
	}
}

// (a) A receipt for a seat's message shows in the seat's LAN chat panel, not
// in home's; a receipt for home's own message still shows in home's.
func TestLanChatRouterSeatReceiptShowsInTheSeatsPanel(t *testing.T) {
	r := newLanRoom(t, true)
	msg := seatDM(t, r, "is CI green?")
	r.hub.HandleReceipt(lanchat.Receipt{MessageID: msg.ID, FromNodeID: peerNode, FromNick: "alice_developer", FromRole: lanchat.RoleHuman, Status: lanchat.StatusDelivered})
	waitText(t, r.app, r.seatShell, "[delivered] "+shortReceiptID(msg.ID)+" from alice_developer")
	requireQuiet(t, r.app, r.home, "[delivered]")

	homeMsg, _ := r.hub.SendDirectMsg(context.Background(), peerNode, lanchat.RoleHuman, "lunch?", nil)
	r.hub.HandleReceipt(lanchat.Receipt{MessageID: homeMsg.ID, FromNodeID: peerNode, FromNick: "alice_developer", FromRole: lanchat.RoleHuman, Status: lanchat.StatusDelivered})
	waitText(t, r.app, r.home, "[delivered] "+shortReceiptID(homeMsg.ID)+" from alice_developer")
	requireQuiet(t, r.app, r.seatShell, shortReceiptID(homeMsg.ID))
}

// A human DM between humans - home's "#" to a peer, the peer's answer - is
// home's inbox item with the "#" reply prefill, as before; the seat sees
// nothing of it. A seat that asked the same peer before does not capture it:
// home's own DM makes the peer's next un-addressed answer home's.
func TestLanChatRouterHumanDMLandsInHomesInbox(t *testing.T) {
	r := newLanRoom(t, true)
	r.hub.HandlePresence(peerPresence("http://" + peerNode))
	seatDM(t, r, "an earlier question")
	if _, err := r.hub.SendDirectMsg(context.Background(), peerNode, lanchat.RoleHuman, "lunch?", nil); err == nil {
		t.Fatal("SendDirectMsg to a peer without transport must report the delivery failure")
	}
	r.hub.HandleIncomingMessage(peerReply("h-1", "yes, twelve?"))
	waitText(t, r.app, r.home, "[LAN Chat] alice_developer: yes, twelve?")
	waitText(t, r.app, r.home, "# to reply")
	if titles := inboxTitles(t, r.app, r.home); !strings.Contains(titles, "alice_developer") {
		t.Fatalf("home's inbox has no item for the human DM: %q", titles)
	}
	requireQuiet(t, r.app, r.seatShell, "twelve?", "[LAN Chat")
	if n := r.prompts(false); len(n) != 0 {
		t.Fatalf("the seat started turns %#v for a human-to-human DM", n)
	}
	if n := r.prompts(true); len(n) != 0 {
		t.Fatalf("home started a turn %#v for a human DM (it is an inbox item, not a turn)", n)
	}
}

// A peer's broadcast is home's transcript row, as before; the seat is not
// involved.
func TestLanChatRouterBroadcastStaysHome(t *testing.T) {
	r := newLanRoom(t, true)
	seatDM(t, r, "is CI green?")
	r.hub.HandleIncomingMessage(lanchat.Message{ID: "bc-1", FromNodeID: peerNode, FromRole: lanchat.RoleHuman, FromNick: "alice_developer",
		ToNodeID: "", ToRole: "", Content: "CI is green everywhere", Timestamp: time.Now().UnixMilli()})
	waitText(t, r.app, r.home, "[LAN Chat] alice_developer: CI is green everywhere")
	requireQuiet(t, r.app, r.seatShell, "everywhere", "[LAN Chat")
	if n := r.prompts(false); len(n) != 0 {
		t.Fatalf("the seat started turns %#v for a broadcast", n)
	}
}

// (b) A DM from a remote process addressed to one of this instance's seats
// by name (to_agent: a "#" to the seat's LAN nick on a current build, or an
// explicit to_agent) reaches that seat - with no seat having written first.
// The home agent's name is home's inbox; a stranger's name is home's too
// (nobody else's to take).
func TestLanChatRouterInboundDMAddressedToASeatReachesTheSeat(t *testing.T) {
	r := newLanRoom(t, true)
	for i, to := range []string{"worker", "WORKER_MAIN_AGENT", "worker_main_agent"} {
		named := peerReply("addr-"+strings.Repeat("x", i+1), "review PR 7 please")
		named.ToAgent = to
		r.hub.HandleIncomingMessage(named)
	}
	got := r.waitPrompts(t, false, 3)
	for _, g := range got {
		if g != "[LAN Chat from alice_developer]: review PR 7 please" {
			t.Fatalf("the seat's turns = %#v, want the addressed DMs as prompts", got)
		}
	}
	for _, to := range []string{homeAgentName, "room", "ghost"} {
		named := peerReply("home-"+to, "for "+to)
		named.ToAgent = to
		r.hub.HandleIncomingMessage(named)
	}
	// The home agent's name is home's; a name no seat carries (the Room
	// host's, a stranger's) is home's too - nobody else's to take.
	for _, to := range []string{homeAgentName, "room", "ghost"} {
		waitText(t, r.app, r.home, "[LAN Chat] alice_developer: for "+to)
	}
	if n := r.prompts(true); len(n) != 0 {
		t.Fatalf("home started turns %#v for inbox DMs", n)
	}
	requireQuiet(t, r.app, r.seatShell, "for home", "for room", "for ghost")
}

// (b) The approval path: a remote AGENT's DM addressed to a seat (agent
// role, to_agent) enters the Room as that seat's post once approved - the
// seat is woken, home's agent is not - and without a Room host the local
// turn it falls back to is the seat's, never home's.
func TestLanChatRouterAgentDMAddressedToASeatReachesTheSeat(t *testing.T) {
	// With the Room host: the relay routes the post to the seat.
	r := newLanRoom(t, true)
	r.hub.HandlePresence(peerPresence("http://"+peerNode, lanchat.AgentInfo{Name: "reviewer", Role: "main", Nick: "reviewer_main_agent"}))
	r.hub.HandleIncomingMessage(lanchat.Message{ID: "agent-1", FromNodeID: peerNode, FromRole: lanchat.RoleAgent, FromNick: "reviewer_main_agent",
		ToNodeID: "node-a", ToRole: lanchat.RoleAgent, ToAgent: "worker", Content: "PR 7 is reviewed: two nits", Timestamp: time.Now().UnixMilli()})
	pending := r.hub.PendingApprovals()
	if len(pending) != 1 || pending[0].Message.ID != "agent-1" {
		t.Fatalf("pending = %+v, want the seat-addressed agent DM", pending)
	}
	if err := r.seatSink.ApproveAgentMessage("agent-1"); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	r.waitRunner(t, "worker", "PR 7 is reviewed")
	time.Sleep(200 * time.Millisecond)
	if got := r.runnerTexts(homeAgentName); len(got) != 0 {
		t.Fatalf("home's agent was woken %#v by a DM addressed to worker", got)
	}
	if n := r.prompts(true); len(n) != 0 {
		t.Fatalf("home started turns %#v for a DM addressed to worker", n)
	}

	// Without the Room host the relay takes nothing: the local turn is the
	// seat's, not home's.
	r2 := newLanRoom(t, false)
	r2.hub.HandleIncomingMessage(lanchat.Message{ID: "agent-2", FromNodeID: peerNode, FromRole: lanchat.RoleAgent, FromNick: "reviewer_main_agent",
		ToNodeID: "node-a", ToRole: lanchat.RoleAgent, ToAgent: "worker", Content: "PR 8 is reviewed too", Timestamp: time.Now().UnixMilli()})
	if err := r2.seatSink.ApproveAgentMessage("agent-2"); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	if got := r2.waitPrompts(t, false, 1); got[0] != "[LAN Chat from reviewer_main_agent]: PR 8 is reviewed too" {
		t.Fatalf("the seat's turn = %q, want the addressed DM as the prompt", got[0])
	}
	requireQuiet(t, r2.app, r2.home, "PR 8")
	if n := r2.prompts(true); len(n) != 0 {
		t.Fatalf("home started turns %#v for a DM addressed to worker", n)
	}
}

// (a) End to end over the hub's HTTP transport, both processes on loopback
// httptest servers with real shells: the seat's "#" DM (typed at its panel)
// reaches the peer under the seat's LAN nick; the peer's human hits "#" -
// the prefill addresses the seat's nick - types the answer, and the seat's
// panel starts the turn with it while home's inbox stays empty; the peer's
// "delivered" receipt lands in the seat's LAN chat events.
func TestLanChatSeatReplyEndToEnd(t *testing.T) {
	r := newLanRoom(t, true)
	ourSrv := httptest.NewServer(lanChatMux(r.hub))
	t.Cleanup(ourSrv.Close)

	// The peer: a standalone instance with its own shell and the legacy
	// home-only inbox wiring.
	peer := lanchat.NewHub(peerNode, "tui", "http://"+peerNode, "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(peer.Close)
	if err := peer.SetNickRoleTeam("alice", "developer", "ggcode"); err != nil {
		t.Fatalf("SetNickRoleTeam: %v", err)
	}
	peerSrv := httptest.NewServer(lanChatMux(peer))
	t.Cleanup(peerSrv.Close)
	peerSim := newCmdSim(t, 100, 30)
	peerApp := opentui.New(opentui.Options{Screen: peerSim, Mouse: true})
	peerSink := newTUI2LanChatSink(peer)
	peerShell := tui2.New(tui2.Options{App: peerApp, SessionName: "peer", OnSubmit: func(string) {}, OnUserPrompt: func(string, string) {}, LANChat: peerSink})
	startTUI2App(t, peerApp)
	wireOpenTUILanChatInbox(peer, peerShell)

	// Each knows the other's real endpoint; ours announces the Room's roster
	// so the peer's "#" can address the seat by its LAN nick.
	r.hub.HandlePresence(peerPresence(peerSrv.URL))
	peer.HandlePresence(lanchat.Participant{NodeID: "node-a", HumanNick: r.hub.HumanNick(), AgentNick: r.hub.AgentNick(), Endpoint: ourSrv.URL, Online: true, LastSeen: time.Now().Unix(),
		Agents: []lanchat.AgentInfo{{Name: homeAgentName, Role: "main"}, {Name: "worker", Role: "main", Nick: "worker_main_agent"}}})

	// The seat's panel, as the human drives it: "#" enters the chat, "@"
	// opens the LAN mention picker, the pick addresses alice, the words and
	// Enter send the DM. The keys queue in order on the UI thread, so the
	// picker is up by the time the filter letters arrive.
	r.sim.InjectKey(tcell.KeyRune, '#', 0)
	r.sim.InjectKey(tcell.KeyRune, '@', 0)
	r.sim.InjectKeyBytes([]byte("alice_developer"))
	r.sim.InjectKey(tcell.KeyEnter, 0, 0)
	r.sim.InjectKeyBytes([]byte("is CI green?"))
	r.sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, peerApp, peerShell, "[LAN Chat] worker_main_agent: is CI green?")
	waitText(t, peerApp, peerShell, "# to reply")

	// The peer's human: "#" prefills the seat's nick, the answer goes back.
	peerSim.InjectKey(tcell.KeyRune, '#', 0)
	waitComposer(t, peerApp, peerShell, "@worker_main_agent ")
	peerSim.InjectKeyBytes([]byte("yes"))
	peerSim.InjectKey(tcell.KeyEnter, 0, 0)

	got := r.waitPrompts(t, false, 1)
	if got[0] != "[LAN Chat from alice_developer]: yes" {
		t.Fatalf("the seat's turn = %q, want the peer's answer", got[0])
	}
	var sent lanchat.Message
	for _, m := range r.hub.Messages() {
		if m.FromNodeID == "node-a" && m.FromRole == lanchat.RoleAgent {
			sent = m
		}
	}
	if sent.ID == "" || sent.FromNick != "worker_main_agent" {
		t.Fatalf("the seat's DM = %+v, want one DM under worker_main_agent", sent)
	}
	// The reply that came back names the seat (to_agent), as the peer's "#"
	// composes it on a current build.
	var reply lanchat.Message
	for _, m := range r.hub.Messages() {
		if m.FromNodeID == peerNode {
			reply = m
		}
	}
	if reply.ToAgent != "worker" || reply.ToRole != lanchat.RoleHuman {
		t.Fatalf("the peer's reply = %+v, want a human-role DM naming worker", reply)
	}
	waitText(t, r.app, r.seatShell, "[delivered] "+shortReceiptID(sent.ID)+" from alice_developer")
	requireQuiet(t, r.app, r.home, "[LAN Chat", "alice_developer", "[delivered]")
	if titles := inboxTitles(t, r.app, r.home); titles != "" {
		t.Fatalf("home's inbox has items for the seat's conversation: %q", titles)
	}
}

// (c) Seat -> remote -> seat between two Room processes, end to end over the
// hub's HTTP transport: our seat's DM goes to the remote Room under its LAN
// nick (receipts come back to the seat's panel); the remote SEAT answers
// with its own lanchat send addressed to our seat by name (to=<seat>, which
// resolves to our node with to_agent) - that DM waits for approval here, and
// approving it from the seat's panel makes it the seat's turn through the
// Room relay, with home's agent and human inbox left out of it.
func TestLanChatSeatRoundTripBetweenTwoRoomProcesses(t *testing.T) {
	r := newLanRoom(t, true)
	// A remote agent's DM waits for this process's human, as the config can
	// require; the human approves it from the seat's panel.
	r.hub.SetRequireAgentApproval(true)
	ourSrv := httptest.NewServer(lanChatMux(r.hub))
	t.Cleanup(ourSrv.Close)

	// The remote Room: a home agent and the seat "reviewer".
	remote := lanchat.NewHub(peerNode, "tui", "http://"+peerNode, "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(remote.Close)
	if err := remote.SetNickRoleTeam("alice", "developer", "ggcode"); err != nil {
		t.Fatalf("SetNickRoleTeam: %v", err)
	}
	remote.SetHomeAgentName("boss")
	remote.SetFleetRoster([]lanchat.AgentInfo{{Name: "boss", Role: "main"}, {Name: "reviewer", Role: "main"}})
	remoteSrv := httptest.NewServer(lanChatMux(remote))
	t.Cleanup(remoteSrv.Close)
	remoteGot := make(chan lanchat.Message, 8)
	remote.SetCallbacks(func(m lanchat.Message) { remoteGot <- m }, func(lanchat.Receipt) {}, func(lanchat.Participant) {}, func(string, string) {}, func(lanchat.PendingAgentMsg) {}, func(string, string, string) {})
	r.hub.HandlePresence(peerPresence(remoteSrv.URL, lanchat.AgentInfo{Name: "reviewer", Role: "main", Nick: "reviewer_main_agent"}))
	remote.HandlePresence(lanchat.Participant{NodeID: "node-a", HumanNick: r.hub.HumanNick(), AgentNick: r.hub.AgentNick(), Endpoint: ourSrv.URL, Online: true, LastSeen: time.Now().Unix(),
		Agents: []lanchat.AgentInfo{{Name: homeAgentName, Role: "main"}, {Name: "worker", Role: "main", Nick: "worker_main_agent"}}})

	// Our seat asks the remote human.
	if err := r.seatSink.SendDirect(peerNode, lanchat.RoleHuman, "is PR 7 reviewed?"); err != nil {
		t.Fatalf("the seat's DM: %v", err)
	}
	select {
	case m := <-remoteGot:
		if m.FromNick != "worker_main_agent" || m.FromRole != lanchat.RoleAgent {
			t.Fatalf("the remote saw %q/%q, want our seat's identity", m.FromNick, m.FromRole)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the remote never got the seat's DM")
	}
	msgs := r.hub.Messages()
	waitText(t, r.app, r.seatShell, "[delivered] "+shortReceiptID(msgs[0].ID)+" from alice_developer")

	// The remote seat answers through its own lanchat tool, addressing our
	// seat by name the way a cross-process peer_ask does.
	remoteTool := toolpkg.NewLanChatTool(remote, config.LanChatConfig{}).WithIdentity("reviewer")
	res, err := remoteTool.Execute(context.Background(), json.RawMessage(`{"action":"send","to":"worker","message":"PR 7 is reviewed: two nits"}`))
	if err != nil || res.IsError {
		t.Fatalf("the remote seat's send: %v %s", err, res.Content)
	}
	pending := r.hub.PendingApprovals()
	if len(pending) != 1 || pending[0].Message.ToAgent != "worker" || pending[0].Message.FromNick != "reviewer_main_agent" {
		t.Fatalf("pending = %+v, want the remote seat's DM addressed to worker", pending)
	}
	// The human approves it from the seat's panel.
	if err := r.seatSink.ApproveAgentMessage(pending[0].Message.ID); err != nil {
		t.Fatalf("ApproveAgentMessage: %v", err)
	}
	r.waitRunner(t, "worker", "PR 7 is reviewed")
	time.Sleep(200 * time.Millisecond)
	if got := r.runnerTexts(homeAgentName); len(got) != 0 {
		t.Fatalf("home's agent was woken %#v by the remote seat's answer", got)
	}
	requireQuiet(t, r.app, r.home, "PR 7", "[LAN Chat]")
}

// nackDM is a NACK from the peer's agent role to our seat "worker".
func nackDM(id string, n lanchat.NACK, sentence string) lanchat.Message {
	return lanchat.Message{ID: id, FromNodeID: peerNode, FromRole: lanchat.RoleAgent, FromNick: "alice_developer_agent",
		ToNodeID: "node-a", ToRole: lanchat.RoleAgent, ToAgent: "worker", Content: n.Content(sentence), Timestamp: time.Now().UnixMilli()}
}

// seatDMNaming is the seat's DM to the peer's agent role naming to, recorded
// by the hub (the placeholder endpoint refuses the post).
func seatDMNaming(t *testing.T, r *lanRoom, to, content string) lanchat.Message {
	t.Helper()
	r.hub.HandlePresence(peerPresence("http://" + peerNode))
	_ = r.seatSink.SendDirectTo(peerNode, lanchat.RoleAgent, to, content)
	for _, m := range r.hub.Messages() {
		if m.FromNodeID == "node-a" && m.FromRole == lanchat.RoleAgent && m.ToAgent == to {
			return m
		}
	}
	t.Fatalf("the seat's DM naming %q was not recorded", to)
	return lanchat.Message{}
}

// (d) A NACK - the answer of a process that has none of the agents our
// seat's DM named (hub_nack.go) - is a system row in the seat's panel through
// the catalog, never a turn on either shell and never a wake; the seat's
// agent learns it from the delivery receipt the hub recorded for its DM
// (lanchat receipt), which a later ACK cannot undo. A head that does not
// parse shows the content as is.
func TestLanChatRouterNACKIsARowInTheSeatsPanelNotATurn(t *testing.T) {
	r := newLanRoom(t, true)
	sent := seatDMNaming(t, r, "departed", "departed, is the API up?")
	n := lanchat.NACK{ID: sent.ID, Agent: "departed", At: "box", Roster: []string{"home", "builder", "room"}}
	r.hub.HandleIncomingMessage(nackDM("nack-1", n, "not delivered (the remote's sentence)"))
	waitText(t, r.app, r.seatShell, "not delivered: no agent departed at box (agents here: home, builder, room)")
	requireQuiet(t, r.app, r.home, "not delivered")
	if n := r.prompts(false); len(n) != 0 {
		t.Fatalf("the seat must not start a turn for a NACK, got %#v", n)
	}
	if n := r.prompts(true); len(n) != 0 {
		t.Fatalf("home must not start a turn for a NACK, got %#v", n)
	}
	for _, name := range []string{homeAgentName, "worker"} {
		if got := r.runnerTexts(name); len(got) != 0 {
			t.Fatalf("%s must not be woken by a NACK, got %#v", name, got)
		}
	}
	if rs := r.hub.DeliveryReceipts(sent.ID); len(rs) != 1 || rs[0].Status != lanchat.StatusFailed || rs[0].Reason != "no agent departed at box" {
		t.Fatalf("the NACK must settle the seat's DM as failed with the reason, got %+v", rs)
	}
	// The seat's agent reads it back without a wake: the receipt action.
	res, err := toolpkg.NewLanChatTool(r.hub, config.LanChatConfig{}).Execute(context.Background(), json.RawMessage(`{"action":"receipt","message_id":"`+sent.ID+`"}`))
	if err != nil || res.IsError || !strings.Contains(res.Content, "failed - no agent departed at box") {
		t.Fatalf("the receipt action must show the refusal: %v %s", err, res.Content)
	}
	// The hub attributes the NACK to the seat by name (#6382).
	if seat := r.hub.SeatForInbound(nackDM("nack-x", n, "")); seat != "worker" {
		t.Fatalf("the NACK belongs to the seat it names, got %q", seat)
	}
	// A head that does not parse shows the content as is - still no turn.
	garbled := nackDM("nack-2", n, "")
	garbled.Content = lanchat.NACKPrefix + "garbled head"
	r.hub.HandleIncomingMessage(garbled)
	waitText(t, r.app, r.seatShell, "garbled head")
	if n := r.prompts(false); len(n) != 0 {
		t.Fatalf("a garbled NACK must not start a turn either, got %#v", n)
	}
}

// (d) End to end over the hub's HTTP transport: our seat's DM names a seat
// that left the REMOTE Room - the remote process answers with the NACK
// (peers.LANRelay), our hub files it in the seat's panel as the catalogued
// row and records the DM as failed; nobody turns on either side, and the
// remote Room keeps the post as its record with nobody woken for it.
func TestLanChatNACKEndToEnd(t *testing.T) {
	r := newLanRoom(t, true)
	ourSrv := httptest.NewServer(lanChatMux(r.hub))
	t.Cleanup(ourSrv.Close)
	orig := lanchat.PeerRetryDelayFn
	lanchat.PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { lanchat.PeerRetryDelayFn = orig })

	// The remote Room: home and the seat "builder"; its relay answers a DM
	// that names none of them with a NACK.
	remote, remoteSrv := lanProcess(t, peerNode, "test-key")
	if err := remote.SetNickRoleTeam("alice", "developer", ""); err != nil {
		t.Fatalf("SetNickRoleTeam: %v", err)
	}
	remoteFleet := newTestFleet(t, t.TempDir())
	remoteRunners := map[string]*fakeRunner{}
	remoteFleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) {
		runner := &fakeRunner{}
		remoteRunners[spec.Name] = runner
		return runner, nil
	}
	homeRunner := &fakeRunner{}
	if err := remoteFleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: remoteFleet.HostWorkspace(), Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, homeRunner); err != nil {
		t.Fatal(err)
	}
	remoteRunners[homeAgentName] = homeRunner
	builder := &fakeRunner{}
	if err := remoteFleet.Add(&peers.Agent{Name: "builder", Role: "builder", Workspace: remoteFleet.HostWorkspace(), Status: peers.StatusIdle, Ring: peers.NewRing(10)}, builder); err != nil {
		t.Fatal(err)
	}
	remoteRunners["builder"] = builder
	if _, err := remoteFleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	remoteLAN := newFleetLAN(remote, remoteFleet)
	remoteLAN.publishRoster()
	remote.SetOnAutoApprove(func(m lanchat.Message) { remoteLAN.room(m) })

	// Each knows the other's real endpoint; ours announces the roster so the
	// remote resolves our seat's identity to "worker".
	r.hub.HandlePresence(peerPresence(remoteSrv.URL, lanchat.AgentInfo{Name: "builder", Role: "builder", Nick: "builder_builder_agent"}))
	remote.HandlePresence(lanchat.Participant{NodeID: "node-a", HumanNick: r.hub.HumanNick(), AgentNick: r.hub.AgentNick(), Endpoint: ourSrv.URL, Online: true, LastSeen: time.Now().Unix(),
		Agents: []lanchat.AgentInfo{{Name: homeAgentName, Role: "main"}, {Name: "worker", Role: "main", Nick: "worker_main_agent"}}})

	// The seat's DM names a seat that left the remote Room.
	_ = r.seatSink.SendDirectTo(peerNode, lanchat.RoleAgent, "departed", "is the API up?")
	var sent lanchat.Message
	for _, m := range r.hub.Messages() {
		if m.FromNodeID == "node-a" && m.FromRole == lanchat.RoleAgent && m.ToAgent == "departed" {
			sent = m
		}
	}
	if sent.ID == "" {
		t.Fatal("the seat's DM was not recorded")
	}
	at := procNick(remote.AgentNick())
	want := "not delivered: no agent departed at " + at + " (agents here: " + strings.Join(remoteLAN.relay.Roster(), ", ") + ")"
	waitText(t, r.app, r.seatShell, want)
	requireQuiet(t, r.app, r.home, "not delivered")
	if n := r.prompts(false); len(n) != 0 || len(r.prompts(true)) != 0 {
		t.Fatalf("no turn may start for a NACK: seat %#v home %#v", r.prompts(false), r.prompts(true))
	}
	for name, got := range map[string][]string{
		"home": r.runnerTexts(homeAgentName), "worker": r.runnerTexts("worker"),
		"remote home": runnerTexts(homeRunner), "remote builder": runnerTexts(builder),
	} {
		if len(got) != 0 {
			t.Fatalf("%s must not be woken by the refused DM, got %#v", name, got)
		}
	}
	if rs := r.hub.DeliveryReceipts(sent.ID); len(rs) != 1 || rs[0].Status != lanchat.StatusFailed || rs[0].Reason != "no agent departed at "+at {
		t.Fatalf("the sender's receipt must record the refusal, got %+v", rs)
	}
	// The remote Room keeps the post as its record: our seat's post (its LAN
	// nick over its roster name) naming the agent it asked for.
	var record peers.Message
	for _, m := range roomRows(remoteFleet) {
		if m.From == procNick(sent.FromNick)+"/worker" {
			record = m
		}
	}
	if record.ID == 0 || len(record.Mentions) != 1 || record.Mentions[0] != "departed" {
		t.Fatalf("the remote Room must hold the refused DM as our seat's post naming the agent: %+v", record)
	}
}

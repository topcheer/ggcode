package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Mobile share of the fleet (tasks.md #19), the host side (fleet_tunnel_hooks.go):
// wiring gives the broker the fleet faces (once per broker, also when it appears
// later), a seat's approval becomes that agent's card on the phone, the phone's
// answer resolves the request on that seat's own shell, and the broker answers
// a Room post from the phone through the wired fleet.
func TestFleetTunnelHooksWireTheBrokerOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f, _ := newIMTestFleet(t)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &recordingPhoneTransport{}
	online.SetP2PTransport(phone)
	host := &peerHost{fleet: f, deps: tui2RuntimeDeps{shareBroker: func() *tunnel.Broker { return online }}}

	if (&peerHost{}).tunnelBroker() != nil || (&peerHost{}).remoteBound() {
		t.Fatal("nothing is remote-bound on a bare host")
	}
	host.wireFleetTunnel(online)
	host.wireFleetTunnel(online) // idempotent
	if host.tunnelBroker() != online || host.wiredTunnel != online {
		t.Fatal("tunnelBroker must return the wired share broker")
	}
	if !host.remoteBound() {
		t.Fatal("an active mobile share remote-binds the seats (hidden panels open their approval dialog)")
	}
	// The broker serves the phone's fleet actions against the fleet: a Room
	// post from the phone is the human's post and reaches the Room.
	raw, _ := json.Marshal(tunnel.RoomPostActionData{Text: "@reviewer phone here"})
	online.HandleP2PMessage(mustMarshalGateway(t, tunnel.CmdRoomPost, raw))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(humanRoomPosts(f)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if posts := humanRoomPosts(f); len(posts) != 1 || posts[0].Text != "@reviewer phone here" {
		t.Fatalf("room = %+v, want the phone's post as the human", posts)
	}
	// A second broker (a share restarted) is wired the same way.
	second := tunnel.NewBroker(nil)
	t.Cleanup(second.Stop)
	host.deps.shareBroker = func() *tunnel.Broker { return second }
	if host.tunnelBroker() != second || host.wiredTunnel != second {
		t.Fatal("a new share broker must be wired in place of the old one")
	}
}

func TestFleetTunnelHooksMirrorAndResolveSeatApprovals(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f, _ := newIMTestFleet(t)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &recordingPhoneTransport{}
	online.SetP2PTransport(phone)
	sim := newCmdSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{fleet: f, deps: tui2RuntimeDeps{shareBroker: func() *tunnel.Broker { return online }}}
	ui := &fleetUI{panels: map[string]*tui2.Shell{}, frames: map[string]*core.Node{}}
	host.ui = ui

	// The seat's shell carries the per-agent bridge (peer_seat.go wires it so).
	// Built before the app's render loop starts, like the IM e2e test does:
	// the loop reads the nodes tui2.New creates.
	reviewer := tui2.New(tui2.Options{App: app, SessionName: "tunnel-hooks-reviewer", OnSubmit: func(string) {}, OnUserPrompt: func(string, string) {},
		ApprovalBridge: host.approvalBridgeFor("reviewer", nil)})
	ui.mu.Lock()
	ui.panels["reviewer"] = reviewer
	ui.mu.Unlock()
	host.wireFleetTunnel(online)
	startTUI2App(t, app)

	// The Room is opt-in from the phone (fleetWanted): a fleet-aware app
	// sends fleet_resume after "connected"; frames (approval cards included)
	// flow only afterwards.
	online.HandleP2PMessage(mustMarshalGateway(t, tunnel.CmdFleetResume, json.RawMessage(`{"cursor":""}`)))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !online.FleetWanted() {
		time.Sleep(10 * time.Millisecond)
	}
	if !online.FleetWanted() {
		t.Fatal("fleet_resume must open the fleet stream")
	}

	decisions := make(chan permission.Decision, 1)
	go func() {
		decisions <- reviewer.RequestApproval(context.Background(), "write_file", `{"path":"src/a.go"}`)
	}()
	// The replay that the opt-in triggered arrives first; the card is the
	// frame this test is about, so wait for it by type.
	var cards []tunnel.GatewayMessage
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if cards = phoneFramesOfType(phone.frames(), tunnel.EventAgentApproval); len(cards) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(cards) != 1 {
		t.Fatalf("phone frames = %v, want the agent's approval card", typesOf(phone.frames()))
	}
	var card tunnel.AgentApprovalData
	if err := json.Unmarshal(cards[0].Data, &card); err != nil || card.Agent != "reviewer" || card.ToolName != "write_file" {
		t.Fatalf("card = %+v err %v", card, err)
	}
	// The phone's answer for another agent does not apply; the right one
	// resolves the request on the reviewer's shell and mirrors the result.
	resolver := seatApprovalResolver{h: host}
	if resolver.ResolveApproval("dev", card.ID, tunnel.DecisionAllow) {
		t.Fatal("an approval of another agent must not be resolved by this card")
	}
	if !resolver.ResolveApproval("reviewer", card.ID, tunnel.DecisionAllow) {
		t.Fatal("the phone's allow must resolve the reviewer's request")
	}
	if got := <-decisions; got != permission.Allow {
		t.Fatalf("reviewer's shell decided %v, want allow", got)
	}
	if resolver.ResolveApproval("reviewer", card.ID, tunnel.DecisionDeny) {
		t.Fatal("a resolved request is no longer pending")
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) &&
		len(phoneFramesOfType(phone.frames(), tunnel.EventAgentApproval)) < 2; {
		time.Sleep(20 * time.Millisecond)
	}
	frames := phone.frames()
	if resolved := phoneFramesOfType(frames, tunnel.EventAgentApproval); len(resolved) != 2 ||
		!strings.Contains(string(resolved[1].Data), `"resolved":true`) {
		t.Fatalf("phone frames = %v, want the resolved card", typesOf(frames))
	}
}

// mustMarshalGateway wraps data into a GatewayMessage envelope as the relay
// does.
func mustMarshalGateway(t *testing.T, typ string, data []byte) []byte {
	t.Helper()
	raw, err := json.Marshal(tunnel.GatewayMessage{Type: typ, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

package main

// IM = Room, commands (room view audit 2026-12-28): with a Room up, a slash
// the IM registry does not know runs on the host - the fleet's commands
// (/room, /agent, /continue) and the process commands (/webui, /share...)
// as in the TUI - instead of the "Unknown command" receipt; a refusal is the
// receipt; the registry's own set keeps its receipts; /help lists the Room
// commands while a Room is up.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
)

// sinkWithManager is a recording sink the bridge can ask for the manager (the
// Room relay lives on it), as the real *im.IMEmitter can.
type sinkWithManager struct {
	*recordingSink
	mgr *im.Manager
}

func (s *sinkWithManager) Manager() *im.Manager { return s.mgr }

func TestTUI2IMBridgeSlashRunsOnTheHost(t *testing.T) {
	f, _ := newIMTestFleet(t)
	mgr := im.NewManager()
	host := &peerHost{fleet: f, deps: tui2RuntimeDeps{imMgr: mgr}}
	ui := &fleetUI{panels: map[string]*tui2.Shell{}, frames: map[string]*core.Node{}}
	newFleetIM(mgr, f, host, ui) // installs the Room relay on the manager
	if mgr.Room() == nil {
		t.Fatal("precondition: the Room relay is installed")
	}
	sink := &sinkWithManager{recordingSink: &recordingSink{}, mgr: mgr}
	var mu sync.Mutex
	var ran []string
	bridge := &tui2IMBridge{
		shell: func() *tui2.Shell { return nil }, emitter: sink, lang: "en",
		fleetCommand: func(adapter, text string) string {
			mu.Lock()
			ran = append(ran, adapter+":"+text)
			mu.Unlock()
			if text == "/agent spawn dev" {
				return "❌ spawn from IM needs --new or --session"
			}
			return ""
		},
		remote: newTUI2RemoteSlash(tui2RemoteSlashOptions{Manager: mgr, RoomUp: func() bool { return true }}),
	}
	inbound := func(text string) im.InboundMessage {
		return im.InboundMessage{Text: text, Envelope: im.Envelope{Adapter: "tg", ReceivedAt: time.Now()}}
	}
	for _, text := range []string{"/room", "/room close", "/agent list", "/webui", "/continue"} {
		if err := bridge.SubmitInboundMessage(context.Background(), inbound(text)); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	want := "tg:/room,tg:/room close,tg:/agent list,tg:/webui,tg:/continue"
	if strings.Join(got, ",") != want {
		t.Fatalf("the host got %v, want %s", got, want)
	}
	// Nothing of that reached the Room as a human post, and no receipt was
	// needed (the answers are Room rows the relay carries).
	for _, m := range f.Room().Messages() {
		if m.From == peers.Human && strings.HasPrefix(m.Text, "/") {
			t.Fatalf("a slash was posted to the Room: %+v", m)
		}
	}
	if len(sink.texts) != 0 {
		t.Fatalf("a command that ran answers with Room rows, not receipts: %q", sink.texts)
	}
	// A refusal is the receipt.
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("/agent spawn dev")); err != nil {
		t.Fatal(err)
	}
	if len(sink.texts) != 1 || !strings.Contains(sink.texts[0], "--new") {
		t.Fatalf("refusal receipt = %q", sink.texts)
	}
	// The registry's own set keeps its path: /model is not routed to the host.
	before := len(sink.texts)
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("/model")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	n := len(ran)
	mu.Unlock()
	if n != 6 || len(sink.texts) != before+1 {
		t.Fatalf("/model stays with the registry: ran=%d receipts=%q", n, sink.texts[before:])
	}
	// /help names the Room commands while a Room is up.
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("/help")); err != nil {
		t.Fatal(err)
	}
	last := sink.texts[len(sink.texts)-1]
	for _, want := range []string{"/room [close", "/agents", "/all <text>", "/continue", "/model [name]"} {
		if !strings.Contains(last, want) {
			t.Fatalf("/help must list %q:\n%s", want, last)
		}
	}
	// /agents and /all stay the relay's (they answer before the host step).
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("/agents")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	n = len(ran)
	mu.Unlock()
	if n != 6 {
		t.Fatalf("/agents is the relay's, the host got %d commands", n)
	}
}

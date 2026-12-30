package im

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// recSink records every event it receives, per adapter name.
type recSink struct {
	mu     sync.Mutex
	name   string
	events []OutboundEvent
}

func (s *recSink) Name() string { return s.name }

func (s *recSink) Send(_ context.Context, _ ChannelBinding, ev OutboundEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

func (s *recSink) received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.events))
	for _, ev := range s.events {
		out = append(out, ev.Text)
	}
	return out
}

// recBridge records the messages delivered to it (the agent's or the home's).
type recBridge struct {
	mu   sync.Mutex
	got  []InboundMessage
	dead bool
}

func (b *recBridge) SubmitInboundMessage(_ context.Context, msg InboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dead {
		return errors.New("closed")
	}
	b.got = append(b.got, msg)
	return nil
}

func (b *recBridge) texts() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.got))
	for _, m := range b.got {
		out = append(out, m.Text)
	}
	return out
}

func inbound(adapter, channel, text string) InboundMessage {
	return InboundMessage{Text: text, Envelope: Envelope{Adapter: adapter, ChannelID: channel, MessageID: "m-" + adapter + "-" + text, Platform: PlatformQQ}}
}

// A Room agent's chat is the agent's: with the agent session bound to the
// process, its binding loads with the home's (unmuted, owned), its adapter
// starts, its messages reach its bridge and never the home's, mute/unmute are
// this process's to do without stealing the session, its events reach only its
// chat, and when the agent leaves the binding is released (owner report
// 2026-12-29: in a Room every loaded agent's chat was dead, and "owned by
// another live session" on unmute).
func TestAgentSessionBindsItsChatIntoTheProcess(t *testing.T) {
	homeWS, agentWS, otherWS := "/room/home", "/room/agent", "/room/other"
	store := &memBindingStore{bindings: []ChannelBinding{
		{Workspace: homeWS, Platform: PlatformQQ, Adapter: "home-qq", ChannelID: "ch-home", LastSessionID: "home-s"},
		{Workspace: agentWS, Platform: PlatformQQ, Adapter: "agent-qq", ChannelID: "ch-agent", LastSessionID: "agent-s"},
		{Workspace: otherWS, Platform: PlatformQQ, Adapter: "other-qq", ChannelID: "ch-other", LastSessionID: "dead-s"},
	}}
	mgr := NewManager()
	mgr.SetBindingStore(store)
	homeBridge := &recBridge{}
	mgr.SetBridge(homeBridge)
	mgr.BindSession(SessionBinding{SessionID: "home-s", Workspace: homeWS})

	if got := len(mgr.CurrentBindings()); got != 1 {
		t.Fatalf("before the agent joins only the home chat loads, got %d", got)
	}
	if mgr.SessionRunHere("agent-s") {
		t.Fatal("agent-s must not count as run here before BindAgentSession")
	}

	var mu sync.Mutex
	var restarted []string
	mgr.SetOnRestart(func(name string) error {
		mu.Lock()
		defer mu.Unlock()
		restarted = append(restarted, name)
		return nil
	})
	agentCfg := config.IMConfig{Adapters: map[string]config.IMAdapterConfig{"agent-qq": {Enabled: true, Platform: "qq"}}}
	mgr.SetAdapterConfig(agentWS, agentCfg)
	agentBridge := &recBridge{}
	if err := mgr.BindAgentSession(agentWS, "agent-s", agentBridge); err != nil {
		t.Fatalf("BindAgentSession: %v", err)
	}

	// Loaded with the home's, owned and unmuted; the dead session's chat in a
	// workspace nobody runs here stays out.
	bindings := mgr.CurrentBindings()
	if len(bindings) != 2 {
		t.Fatalf("home + agent chats load, got %d: %+v", len(bindings), bindings)
	}
	for _, b := range bindings {
		if b.Adapter == "agent-qq" && (b.Muted || b.LastSessionID != "agent-s") {
			t.Fatalf("the agent's chat must load owned and unmuted, got %+v", b)
		}
	}
	if !mgr.SessionRunHere("agent-s") || !mgr.SessionHasActiveBinding("agent-s") {
		t.Fatal("agent-s runs here and has an active chat")
	}
	mu.Lock()
	slices.Sort(restarted)
	hasAgent := slices.Contains(restarted, "agent-qq")
	mu.Unlock()
	if !hasAgent {
		t.Fatalf("the agent's adapter must start with the binding, restarted %v", restarted)
	}

	// Inbound: the agent's chat reaches the agent's bridge only; the home's
	// chat the home's; the dead session's chat is not loaded at all.
	if err := mgr.HandleInbound(context.Background(), inbound("agent-qq", "ch-agent", "for the agent")); err != nil {
		t.Fatalf("agent inbound: %v", err)
	}
	if err := mgr.HandleInbound(context.Background(), inbound("home-qq", "ch-home", "for home")); err != nil {
		t.Fatalf("home inbound: %v", err)
	}
	if err := mgr.HandleInbound(context.Background(), inbound("other-qq", "ch-other", "nobody")); !errors.Is(err, ErrNoChannelBound) {
		t.Fatalf("a dead session's chat must not be loaded here, got %v", err)
	}
	if got := agentBridge.texts(); !slices.Equal(got, []string{"for the agent"}) {
		t.Fatalf("the agent's bridge got %v", got)
	}
	if got := homeBridge.texts(); !slices.Equal(got, []string{"for home"}) {
		t.Fatalf("the home bridge got %v", got)
	}

	// Mute and unmute are this process's to do, and unmute keeps the agent
	// as the owner (the events still find its chat).
	if err := mgr.MuteBinding("agent-qq"); err != nil {
		t.Fatalf("mute the agent's chat: %v", err)
	}
	if err := mgr.HandleInbound(context.Background(), inbound("agent-qq", "ch-agent", "muted")); err != nil {
		t.Fatalf("muted inbound: %v", err)
	}
	if got := agentBridge.texts(); len(got) != 1 {
		t.Fatalf("a muted chat drops its messages, got %v", got)
	}
	if err := mgr.UnmuteBinding("agent-qq"); err != nil {
		t.Fatalf("unmute the agent's chat from the Room: %v", err)
	}
	for _, b := range mgr.CurrentBindings() {
		if b.Adapter == "agent-qq" && b.LastSessionID != "agent-s" {
			t.Fatalf("unmute must not steal the agent's chat, owner is now %q", b.LastSessionID)
		}
	}
	// The adapter restarts with its own workspace's config.
	if got := mgr.AdapterConfigFor("agent-qq", config.IMConfig{}); len(got.Adapters) != 1 || got.Adapters["agent-qq"].Platform != "qq" {
		t.Fatalf("the agent's adapter must start with its workspace's config, got %+v", got)
	}
	if got := mgr.AdapterConfigFor("home-qq", config.IMConfig{OutputMode: "verbose"}); got.OutputMode != "verbose" {
		t.Fatalf("a chat without a workspace config keeps the fallback, got %+v", got)
	}

	// Outbound: an agent's events reach its chat only; process-level traffic
	// (relay digests) reaches the Room's chats, never an agent's private chat.
	homeSink, agentSink := &recSink{name: "home-qq"}, &recSink{name: "agent-qq"}
	mgr.RegisterSink(homeSink)
	mgr.RegisterSink(agentSink)
	_ = mgr.Emit(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "agent says", SessionID: "agent-s"})
	_ = mgr.Emit(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "home says", SessionID: "home-s"})
	_ = mgr.Emit(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "room digest"})
	if got := agentSink.received(); !slices.Equal(got, []string{"agent says"}) {
		t.Fatalf("the agent's chat got %v, want only its own events", got)
	}
	if got := homeSink.received(); !slices.Equal(got, []string{"home says", "room digest"}) {
		t.Fatalf("the home chat got %v, want its events and the Room traffic", got)
	}

	// The agent leaves: its binding is no longer this process's, its adapter
	// stops, and the chat is another session's again - free to take over
	// when nobody holds that session, denied while somebody does.
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	mgr.RegisterAdapterCancel("agent-qq", cancelAgent)
	mgr.UnbindAgentSession("agent-s")
	if mgr.SessionRunHere("agent-s") || mgr.SessionHasActiveBinding("agent-s") {
		t.Fatal("after UnbindAgentSession the agent's session no longer runs here")
	}
	select {
	case <-agentCtx.Done():
	default:
		t.Fatal("the agent's adapter must stop with its session")
	}
	// Its workspace is no longer loaded here: the chat is that workspace's
	// again, not this process's to unmute.
	if err := mgr.UnmuteBinding("agent-qq"); !errors.Is(err, ErrNoChannelBound) {
		t.Fatalf("after the agent leaves its chat is not loaded here, got %v", err)
	}
	// Run standalone in that workspace (a new session): the chat is another
	// session's - free to take over when nobody holds that session, denied
	// while somebody does.
	mgr.BindSession(SessionBinding{SessionID: "new-s", Workspace: agentWS})
	mgr.mu.RLock()
	agentCopy := *mgr.currentBindings["agent-qq"]
	mgr.mu.RUnlock()
	if !agentCopy.Muted || agentCopy.LastSessionID != "agent-s" {
		t.Fatalf("a chat of another session loads muted with its owner, got %+v", agentCopy)
	}
	mgr.SetOwnerProbe(func(ws, sid string) int {
		if sid == "agent-s" && ws == agentWS {
			return 4242 // another instance holds that session
		}
		return 0
	})
	if err := mgr.UnmuteBinding("agent-qq"); err == nil || !strings.Contains(err.Error(), "another live session") {
		t.Fatalf("unmute must be denied while another process holds the session, got %v", err)
	}
	mgr.SetOwnerProbe(func(string, string) int { return 0 })
	if err := mgr.UnmuteBinding("agent-qq"); err != nil {
		t.Fatalf("unmute takes over a chat nobody holds: %v", err)
	}
	mgr.mu.RLock()
	claimed := mgr.currentBindings["agent-qq"].LastSessionID
	mgr.mu.RUnlock()
	if claimed != "new-s" {
		t.Fatalf("a dead owner's chat is claimed for the session that unmuted it, got %q", claimed)
	}
}

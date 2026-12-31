package im

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
)

type stubBridge struct {
	last InboundMessage
	err  error
}

func (s *stubBridge) SubmitInboundMessage(_ context.Context, msg InboundMessage) error {
	s.last = msg
	return s.err
}

type stubSink struct {
	name     string
	bindings []ChannelBinding
	events   []OutboundEvent
	err      error
}

func (s *stubSink) Name() string { return s.name }

func (s *stubSink) Send(_ context.Context, binding ChannelBinding, event OutboundEvent) error {
	s.bindings = append(s.bindings, binding)
	s.events = append(s.events, event)
	return s.err
}

func TestNotifyPreviousBindingReplacedSendsSharedMessage(t *testing.T) {
	mgr := NewManager()
	sink := &stubSink{name: "qq"}
	mgr.RegisterSink(sink)

	err := mgr.NotifyPreviousBindingReplaced(context.Background(), PairingResult{
		Bound: true,
		PreviousBinding: &ChannelBinding{
			Workspace: "/tmp/project",
			Adapter:   "qq",
			Platform:  PlatformQQ,
			ChannelID: "group-old",
		},
		NewBinding: &ChannelBinding{
			Workspace: "/tmp/project",
			Adapter:   "telegram",
			Platform:  PlatformTelegram,
			ChannelID: "chat-new",
		},
	})
	if err != nil {
		t.Fatalf("NotifyPreviousBindingReplaced returned error: %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("expected one direct notification, got %d", len(sink.events))
	}
	if got := sink.events[0].Text; got != "This workspace was switched to another Telegram channel. Start pairing again to rebind.\n当前目录已切换到其他 Telegram 渠道，如需重新绑定请再次发起配对。" {
		t.Fatalf("unexpected notification text: %q", got)
	}
}

func TestNotifyPreviousBindingReplacedSkipsSameBinding(t *testing.T) {
	mgr := NewManager()
	sink := &stubSink{name: "qq"}
	mgr.RegisterSink(sink)

	err := mgr.NotifyPreviousBindingReplaced(context.Background(), PairingResult{
		Bound: true,
		PreviousBinding: &ChannelBinding{
			Workspace: "/tmp/project",
			Adapter:   "qq",
			Platform:  PlatformQQ,
			ChannelID: "group-same",
			ThreadID:  "thread-1",
		},
		NewBinding: &ChannelBinding{
			Workspace: "/tmp/project",
			Adapter:   "qq",
			Platform:  PlatformQQ,
			ChannelID: "group-same",
			ThreadID:  "thread-1",
		},
	})
	if err != nil {
		t.Fatalf("NotifyPreviousBindingReplaced returned error: %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("expected no notification for same binding, got %d", len(sink.events))
	}
}

func TestResolveApprovalFirstWriterWins(t *testing.T) {
	mgr := NewManager()
	req, respCh := mgr.RegisterApproval(ApprovalRequest{ToolName: "run_command", Input: `{"command":"ls"}`})

	result, accepted, err := mgr.ResolveApproval(ApprovalResponse{
		ApprovalID:  req.ID,
		Decision:    permission.Allow,
		RespondedBy: "qq:user-1",
	})
	if err != nil {
		t.Fatalf("ResolveApproval returned error: %v", err)
	}
	if !accepted {
		t.Fatalf("expected first response to be accepted")
	}
	if result.Decision != permission.Allow {
		t.Fatalf("expected allow decision, got %v", result.Decision)
	}
	select {
	case decision := <-respCh:
		if decision != permission.Allow {
			t.Fatalf("expected allow on channel, got %v", decision)
		}
	default:
		t.Fatalf("expected approval decision on channel")
	}

	_, accepted, err = mgr.ResolveApproval(ApprovalResponse{
		ApprovalID:  req.ID,
		Decision:    permission.Deny,
		RespondedBy: "local:tui",
	})
	if err != nil {
		t.Fatalf("ResolveApproval second call returned error: %v", err)
	}
	if accepted {
		t.Fatalf("expected second response to be rejected as stale")
	}
}

func TestManager_SetOnUpdate_Callback(t *testing.T) {
	m := NewManager()
	var received StatusSnapshot
	m.SetOnUpdate(func(s StatusSnapshot) {
		received = s
	})
	m.BindSession(SessionBinding{Workspace: "/ws1"})
	if received.ActiveSession == nil || received.ActiveSession.Workspace != "/ws1" {
		t.Error("expected callback to receive snapshot with session")
	}
}

func TestManager_UnbindSession_ClearsState(t *testing.T) {
	m := NewManager()
	m.BindSession(SessionBinding{Workspace: "/ws1"})
	m.UnbindSession()
	if m.ActiveSession() != nil {
		t.Error("expected nil session")
	}
	if m.CurrentBinding() != nil {
		t.Error("expected nil binding")
	}
}

func TestManager_ActiveSession_Copy(t *testing.T) {
	m := NewManager()
	m.BindSession(SessionBinding{Workspace: "/ws1"})
	s := m.ActiveSession()
	if s == nil || s.Workspace != "/ws1" {
		t.Fatal("expected session with /ws1")
	}
}

func TestManager_RegisterUnregisterSink(t *testing.T) {
	m := NewManager()
	sink := &stubSink{name: "test-sink"}
	m.RegisterSink(sink)

	_, err := m.GenerateShareLink(context.Background(), "test-sink", "data")
	if err == nil {
		t.Error("expected error (not ShareLinkProvider)")
	}

	m.UnregisterSink("test-sink")
	_, err = m.GenerateShareLink(context.Background(), "test-sink", "data")
	if err == nil {
		t.Error("expected error after unregister")
	}
}

func TestManager_RegisterSink_Nil(t *testing.T) {
	m := NewManager()
	m.RegisterSink(nil)
	if len(m.sinks) != 0 {
		t.Fatalf("nil sink must be ignored, got sinks %v", m.sinks)
	}
}

func TestManager_SendDirect_WithSink(t *testing.T) {
	m := NewManager()
	sink := &stubSink{name: "qq"}
	m.RegisterSink(sink)

	binding := ChannelBinding{Workspace: "/ws1", Adapter: "qq", ChannelID: "ch1"}
	err := m.SendDirect(context.Background(), binding, OutboundEvent{Kind: OutboundEventText, Text: "direct-msg"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].Text != "direct-msg" {
		t.Errorf("unexpected sink state: %v", sink.events)
	}
}

func TestManager_SendDirect_NoSink(t *testing.T) {
	m := NewManager()
	binding := ChannelBinding{Workspace: "/ws1", Adapter: "qq", ChannelID: "ch1"}
	err := m.SendDirect(context.Background(), binding, OutboundEvent{Kind: OutboundEventText})

	if err == nil {
		t.Fatal("expected error for missing sink, got nil")
	}
	if !strings.Contains(err.Error(), "not running") {
		t.Errorf("expected not-running error, got %v", err)
	}
}

func TestManager_SendDirect_EmptyChannelID(t *testing.T) {
	m := NewManager()
	binding := ChannelBinding{Workspace: "/ws1", Adapter: "qq"}
	err := m.SendDirect(context.Background(), binding, OutboundEvent{Kind: OutboundEventText})
	if err != ErrNoChannelBound {
		t.Errorf("expected ErrNoChannelBound, got %v", err)
	}
}

func TestManager_RegisterApproval_AutoFields(t *testing.T) {
	m := NewManager()
	req := ApprovalRequest{ToolName: "bash"}
	registered, ch := m.RegisterApproval(req)
	if registered.ID == "" {
		t.Error("expected auto-generated ID")
	}
	if registered.RequestedAt.IsZero() {
		t.Error("expected auto-set RequestedAt")
	}

	result, ok, err := m.ResolveApproval(ApprovalResponse{
		ApprovalID:  registered.ID,
		Decision:    permission.Allow,
		RespondedBy: "user",
	})
	if err != nil || !ok {
		t.Fatalf("ResolveApproval: ok=%v err=%v", ok, err)
	}
	if result.Decision != permission.Allow {
		t.Errorf("expected Allow, got %v", result.Decision)
	}

	select {
	case d := <-ch:
		if d != permission.Allow {
			t.Errorf("channel got %v, want Allow", d)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
}

func TestManager_ResolveApproval_DoubleResolve(t *testing.T) {
	m := NewManager()
	req := ApprovalRequest{ToolName: "bash"}
	registered, _ := m.RegisterApproval(req)

	m.ResolveApproval(ApprovalResponse{ApprovalID: registered.ID, Decision: permission.Allow})
	_, ok, _ := m.ResolveApproval(ApprovalResponse{ApprovalID: registered.ID, Decision: permission.Deny})
	if ok {
		t.Error("expected ok=false for double resolve")
	}
}

func TestManager_Snapshot_Empty(t *testing.T) {
	m := NewManager()
	snap := m.Snapshot()
	if snap.ActiveSession != nil || len(snap.CurrentBindings) != 0 {
		t.Error("expected empty snapshot")
	}
	if len(snap.Adapters) != 0 || len(snap.PendingApprovals) != 0 {
		t.Error("expected empty snapshot")
	}
}

func TestManager_Snapshot_WithData(t *testing.T) {
	m := NewManager()
	m.BindSession(SessionBinding{Workspace: "/ws1"})
	m.PublishAdapterState(AdapterState{Name: "qq", Status: "running"})
	m.RegisterApproval(ApprovalRequest{ToolName: "bash"})

	snap := m.Snapshot()
	if snap.ActiveSession == nil {
		t.Error("expected session")
	}
	if len(snap.Adapters) != 1 {
		t.Errorf("expected 1 adapter, got %d", len(snap.Adapters))
	}
	if len(snap.PendingApprovals) != 1 {
		t.Errorf("expected 1 approval, got %d", len(snap.PendingApprovals))
	}
}

func TestManager_PublishAdapterState(t *testing.T) {
	m := NewManager()
	m.PublishAdapterState(AdapterState{Name: "qq", Status: "running"})
	m.PublishAdapterState(AdapterState{Name: "tg", Status: "running"})

	snap := m.Snapshot()
	if len(snap.Adapters) != 2 {
		t.Errorf("expected 2 adapters, got %d", len(snap.Adapters))
	}
}

func TestManager_SetBridge(t *testing.T) {
	m := NewManager()
	bridge := &stubBridge{}
	m.SetBridge(bridge)
	m.BindSession(SessionBinding{Workspace: "/ws1"})
	err := m.HandleInbound(context.Background(), InboundMessage{Text: "hello", Envelope: Envelope{Adapter: "qq", ChannelID: "ch1"}})
	if err == ErrNoBridge {
		t.Error("expected bridge to be set")
	}
}

func TestManager_Emit_NoChannel(t *testing.T) {
	m := NewManager()
	m.BindSession(SessionBinding{Workspace: "/ws1"})
	err := m.Emit(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "hi"})
	if err != ErrNoChannelBound {
		t.Errorf("expected ErrNoChannelBound, got %v", err)
	}
}

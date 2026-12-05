package im

import (
	"context"
	"testing"
)

type extraSink struct {
	nameVal string
	sent    []OutboundEvent
	err     error
}

func (s *extraSink) Name() string { return s.nameVal }

func (s *extraSink) Send(_ context.Context, _ ChannelBinding, event OutboundEvent) error {
	s.sent = append(s.sent, event)
	return s.err
}

func (s *extraSink) count() int { return len(s.sent) }
func (s *extraSink) reset()     { s.sent = nil }

var _ Sink = (*extraSink)(nil)

func TestDisableAll(t *testing.T) {
	mgr := NewManager()
	mgr.RegisterSink(&extraSink{nameVal: "qq"})
	mgr.RegisterSink(&extraSink{nameVal: "tg"})
	mgr.currentBindings["qq"] = &ChannelBinding{Workspace: "/ws", Adapter: "qq", ChannelID: "ch1"}
	mgr.currentBindings["tg"] = &ChannelBinding{Workspace: "/ws", Adapter: "tg", ChannelID: "ch2"}

	count, err := mgr.DisableAll()
	if err != nil {
		t.Fatalf("DisableAll: %v", err)
	}
	if count != 2 {
		t.Errorf("DisableAll count = %d, want 2", count)
	}
	if len(mgr.currentBindings) != 0 {
		t.Error("all bindings should be disabled (removed from current)")
	}
	if len(mgr.disabledBindings) != 2 {
		t.Errorf("disabledBindings = %d, want 2", len(mgr.disabledBindings))
	}
}

func TestEnableAll(t *testing.T) {
	mgr := NewManager()
	mgr.RegisterSink(&extraSink{nameVal: "qq"})
	mgr.disabledBindings["qq"] = &ChannelBinding{Workspace: "/ws", Adapter: "qq", ChannelID: "ch1"}
	mgr.disabledBindings["tg"] = &ChannelBinding{Workspace: "/ws", Adapter: "tg", ChannelID: "ch2"}

	count, err := mgr.EnableAll()
	if err != nil {
		t.Fatalf("EnableAll: %v", err)
	}
	if count != 2 {
		t.Errorf("EnableAll count = %d, want 2", count)
	}
	if len(mgr.disabledBindings) != 0 {
		t.Error("disabledBindings should be empty")
	}
	if len(mgr.currentBindings) != 2 {
		t.Errorf("currentBindings = %d, want 2", len(mgr.currentBindings))
	}
}

func TestEnableAllWithRestart(t *testing.T) {
	mgr := NewManager()
	mgr.RegisterSink(&extraSink{nameVal: "qq"})
	mgr.disabledBindings["qq"] = &ChannelBinding{Workspace: "/ws", Adapter: "qq", ChannelID: "ch1"}

	restarted := false
	mgr.SetOnRestart(func(name string) error {
		restarted = true
		return nil
	})

	count, _ := mgr.EnableAll()
	if count != 1 {
		t.Errorf("count = %d, want 1", count)
	}
	if !restarted {
		t.Error("onRestart should have been called")
	}
}

func TestHasActiveBindings(t *testing.T) {
	mgr := NewManager()
	if mgr.HasActiveBindings() {
		t.Error("new manager should have no active bindings")
	}
	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}
	if !mgr.HasActiveBindings() {
		t.Error("should have active binding")
	}
}

func TestHasNonInteractiveBindings(t *testing.T) {
	mgr := NewManager()
	if mgr.HasNonInteractiveBindings(nil) {
		t.Error("empty manager should have no non-interactive bindings")
	}

	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}
	mgr.currentBindings["tg"] = &ChannelBinding{Adapter: "tg", ChannelID: "ch2"}

	if !mgr.HasNonInteractiveBindings(nil) {
		t.Error("should have non-interactive when nothing was sent")
	}

	sent := map[string]string{"qq": "msg1", "tg": "msg2"}
	if mgr.HasNonInteractiveBindings(sent) {
		t.Error("should not have non-interactive when all sent")
	}

	sent2 := map[string]string{"qq": "msg1"}
	if !mgr.HasNonInteractiveBindings(sent2) {
		t.Error("should have non-interactive for tg")
	}
}

func TestBindingByAdapter(t *testing.T) {
	snap := StatusSnapshot{
		CurrentBindings: []ChannelBinding{
			{Adapter: "qq", ChannelID: "ch1"},
			{Adapter: "tg", ChannelID: "ch2"},
		},
	}
	if b := snap.BindingByAdapter("qq"); b == nil || b.ChannelID != "ch1" {
		t.Error("should find qq binding")
	}
	if b := snap.BindingByAdapter("nonexistent"); b != nil {
		t.Error("should return nil for nonexistent")
	}
}

func TestResolveOutputMode(t *testing.T) {

	if mode := (*Manager)(nil).ResolveOutputMode("qq", "verbose"); mode != "verbose" {
		t.Errorf("nil manager: %q", mode)
	}

	mgr := NewManager()

	if mode := mgr.ResolveOutputMode("qq", "verbose"); mode != "verbose" {
		t.Errorf("unknown adapter: %q", mode)
	}

	mgr.adapters["wechat"] = AdapterState{Platform: PlatformWechat}
	if mode := mgr.ResolveOutputMode("wechat", "verbose"); mode != WechatDefaultOutputMode {
		t.Errorf("wechat verbose: %q, want %q", mode, WechatDefaultOutputMode)
	}
	if mode := mgr.ResolveOutputMode("wechat", ""); mode != WechatDefaultOutputMode {
		t.Errorf("wechat empty: %q, want %q", mode, WechatDefaultOutputMode)
	}

	if mode := mgr.ResolveOutputMode("wechat", "quiet"); mode != "quiet" {
		t.Errorf("wechat quiet: %q", mode)
	}

	mgr.adapters["qq"] = AdapterState{Platform: PlatformQQ}
	if mode := mgr.ResolveOutputMode("qq", "verbose"); mode != "verbose" {
		t.Errorf("qq verbose: %q", mode)
	}
}

func TestEmitExcept(t *testing.T) {
	mgr := NewManager()
	sink1 := &extraSink{nameVal: "qq"}
	sink2 := &extraSink{nameVal: "tg"}
	mgr.RegisterSink(sink1)
	mgr.RegisterSink(sink2)
	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}
	mgr.currentBindings["tg"] = &ChannelBinding{Adapter: "tg", ChannelID: "ch2"}

	err := mgr.EmitExcept(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "hello"}, "")
	if err != nil {
		t.Fatalf("EmitExcept empty exclude: %v", err)
	}
	if sink1.count() != 1 || sink2.count() != 1 {
		t.Errorf("both sinks should receive: qq=%d tg=%d", sink1.count(), sink2.count())
	}

	sink1.reset()
	sink2.reset()
	err = mgr.EmitExcept(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "hello"}, "qq")
	if err != nil {
		t.Fatalf("EmitExcept qq: %v", err)
	}
	if sink1.count() != 0 {
		t.Errorf("qq should be excluded: %d", sink1.count())
	}
	if sink2.count() != 1 {
		t.Errorf("tg should receive: %d", sink2.count())
	}
}

func TestEmitExceptAdapters(t *testing.T) {
	mgr := NewManager()
	sink1 := &extraSink{nameVal: "qq"}
	sink2 := &extraSink{nameVal: "tg"}
	sink3 := &extraSink{nameVal: "discord"}
	mgr.RegisterSink(sink1)
	mgr.RegisterSink(sink2)
	mgr.RegisterSink(sink3)
	mgr.currentBindings["qq"] = &ChannelBinding{Adapter: "qq", ChannelID: "ch1"}
	mgr.currentBindings["tg"] = &ChannelBinding{Adapter: "tg", ChannelID: "ch2"}
	mgr.currentBindings["discord"] = &ChannelBinding{Adapter: "discord", ChannelID: "ch3"}

	exclude := map[string]bool{"qq": true, "discord": true}
	err := mgr.EmitExceptAdapters(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "hello"}, exclude)
	if err != nil {
		t.Fatalf("EmitExceptAdapters: %v", err)
	}
	if sink1.count() != 0 {
		t.Errorf("qq excluded: %d", sink1.count())
	}
	if sink2.count() != 1 {
		t.Errorf("tg should receive: %d", sink2.count())
	}
	if sink3.count() != 0 {
		t.Errorf("discord excluded: %d", sink3.count())
	}

	excludeAll := map[string]bool{"qq": true, "tg": true, "discord": true}
	err = mgr.EmitExceptAdapters(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "hello"}, excludeAll)
	if err != ErrNoChannelBound {
		t.Errorf("exclude all: %v", err)
	}
}

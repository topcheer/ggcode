package im

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// Three dummy adapters are bound to one round - verbose, summary and quiet -
// and each channel receives exactly what its mode promises from the same
// events: verbose every tool result and the final text but no compact
// summary; summary only the compact summary and the final text; quiet the
// failed result, the summary of the successes and the final text
// (tui2-retirement S4#18). This is the "fake adapter records what it would
// send under each mode" check, through the real bridge gating, emitter and
// delivery filter.
func TestOutputModeDeliveryFiltersPerAdapter(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	bases := map[string]string{}
	for _, name := range []string{"dummy-verbose", "dummy-summary", "dummy-quiet"} {
		bases[name] = startDummyAdapterForTest(t, mgr, name)
	}
	mgr.ApplyAdapterOutputModes(map[string]string{"dummy-summary": "summary", "dummy-quiet": "quiet"})
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	defer emitter.Close()
	bridge := NewDaemonBridge(mgr, nil, emitter, nil, nil)
	round := &daemonRoundState{}

	bridge.handleStreamEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "read_file"}}, round, nil)
	bridge.handleStreamEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "read_file"}, Result: "ok"}, round, nil)
	bridge.handleStreamEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "run_command"}}, round, nil)
	bridge.handleStreamEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "run_command"}, Result: "boom", IsError: true}, round, nil)
	bridge.handleStreamEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "final answer"}, round, nil)
	bridge.handleStreamEvent(provider.StreamEvent{Type: provider.StreamEventDone}, round, nil)

	all := func(dummyEvent) bool { return true }
	summaries := func(ev dummyEvent) bool {
		return (ev.Kind == "text" || ev.Kind == "round_done") && strings.Contains(ev.Content, "tool calls")
	}
	toolResults := func(evs []dummyEvent) []string {
		out := make([]string, 0, len(evs))
		for _, ev := range evs {
			if ev.Kind == "tool_result" {
				out = append(out, ev.Tool+":"+ev.Result+":"+map[bool]string{true: "error", false: "ok"}[ev.IsError])
			}
		}
		return out
	}
	texts := func(evs []dummyEvent) []string {
		out := make([]string, 0, len(evs))
		for _, ev := range evs {
			if ev.Kind == "text" || ev.Kind == "round_done" {
				out = append(out, ev.Content)
			}
		}
		return out
	}

	// verbose: both results, the final text, and no summary before it (the
	// emitter dispatches in order, so the text marks the end of the round).
	verbose := readDummyEventStream(t, bases["dummy-verbose"], 3, all)
	if got := strings.Join(toolResults(verbose), ", "); got != "read_file:ok:ok, run_command:boom:error" {
		t.Fatalf("verbose tool results = %q", got)
	}
	if got := texts(verbose); len(got) != 1 || got[0] != "final answer" {
		t.Fatalf("verbose texts = %q, want only the final text (no compact summary)", got)
	}
	// The summary was emitted before the final text and must not arrive late
	// either: anything else on the channel would be a leak.
	if leak := readDummyEventsFor(t, bases["dummy-verbose"], 300*time.Millisecond, summaries); len(leak) != 0 {
		t.Fatalf("verbose channel received a compact summary: %+v", leak)
	}

	// summary: the compact summary of every tool, then the final text.
	summary := readDummyEventStream(t, bases["dummy-summary"], 2, all)
	if got := toolResults(summary); len(got) != 0 {
		t.Fatalf("summary channel received per-tool results: %q", got)
	}
	got := texts(summary)
	// formatToolSummary lists display names (Read / Run) with a per-tool mark.
	if len(got) != 2 || !strings.Contains(got[0], "2 tool calls (1 ok, 1 failed)") || !strings.Contains(got[0], "✓ Read") || !strings.Contains(got[0], "✗ Run") || got[1] != "final answer" {
		t.Fatalf("summary texts = %q, want the full compact summary then the final text", got)
	}

	// quiet: the failed result, the summary of the successes, the final text.
	quiet := readDummyEventStream(t, bases["dummy-quiet"], 3, all)
	if got := strings.Join(toolResults(quiet), ", "); got != "run_command:boom:error" {
		t.Fatalf("quiet tool results = %q, want only the failure", got)
	}
	got = texts(quiet)
	if len(got) != 2 || !strings.Contains(got[0], "2 tool calls (1 ok, 1 failed)") || !strings.Contains(got[0], "✓ Read") || strings.Contains(got[0], "Run") || got[1] != "final answer" {
		t.Fatalf("quiet texts = %q, want the success-only summary (the failure was already delivered) then the final text", got)
	}
}

// ResolveOutputMode honours the adapter's own mode first, then the WeChat
// default for adapters without one, then the global. ApplyAdapterOutputModes
// ignores unknown values (inherit) and SetOutputMode feeds the delivery filter.
func TestResolveOutputModeAdapterOverride(t *testing.T) {
	mgr := NewManager()
	mgr.adapters["wechat"] = AdapterState{Platform: PlatformWechat}
	mgr.adapters["qq"] = AdapterState{Platform: PlatformQQ}
	mgr.ApplyAdapterOutputModes(map[string]string{
		"qq": "summary",
		"tg": "compact", // not a mode: inherit
	})
	cases := []struct {
		adapter, global, want string
	}{
		{"wechat", "verbose", WechatDefaultOutputMode}, // no override: the WeChat default
		{"wechat", "quiet", "quiet"},
		{"wechat", "", WechatDefaultOutputMode},
		{"qq", "verbose", "summary"}, // explicit override
		{"tg", "quiet", "quiet"},     // unknown override ignored
		{"tg", "verbose", "verbose"},
		{"not-started", "verbose", "verbose"}, // no adapter state: only override and global
	}
	for _, tc := range cases {
		if got := mgr.ResolveOutputMode(tc.adapter, tc.global); got != tc.want {
			t.Fatalf("ResolveOutputMode(%q, %q) = %q, want %q", tc.adapter, tc.global, got, tc.want)
		}
	}
	// An explicit mode beats the WeChat default.
	mgr.ApplyAdapterOutputModes(map[string]string{"wechat": "verbose"})
	if got := mgr.ResolveOutputMode("wechat", "verbose"); got != "verbose" {
		t.Fatalf("explicit wechat override = %q, want verbose", got)
	}

	mgr.SetOutputMode("quiet")
	if got := mgr.OutputMode(); got != "quiet" {
		t.Fatalf("stored global = %q, want quiet", got)
	}
	if got := mgr.ResolveOutputMode("not-started", mgr.OutputMode()); got != "quiet" {
		t.Fatalf("an adapter without an override must follow the stored global: %q", got)
	}

	// The emitter forwards its mode to the manager, so the delivery filter
	// runs under the same global as the gating.
	e := NewIMEmitter(mgr, "en", "")
	e.SetOutputMode("summary")
	if got := mgr.OutputMode(); got != "summary" {
		t.Fatalf("after emitter.SetOutputMode the manager global = %q, want summary", got)
	}
}

// Emit drops a masked event for every adapter whose mode is not in the mask
// and reports no error for it (nobody wanted it is not a failure), while an
// unbound manager still reports ErrNoChannelBound.
func TestEmitMaskFilterReportsNoErrorWhenFiltered(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	base := startDummyAdapterForTest(t, mgr, "dummy-summary")
	mgr.ApplyAdapterOutputModes(map[string]string{"dummy-summary": "summary"})
	ev := OutboundEvent{Kind: OutboundEventText, Text: "verbose only", ModeMask: ModeVerbose}
	if err := mgr.Emit(context.Background(), ev); err != nil {
		t.Fatalf("a masked-out event must not be an error: %v", err)
	}
	if leak := readDummyEventsFor(t, base, 300*time.Millisecond, func(e dummyEvent) bool { return e.Content == "verbose only" }); len(leak) != 0 {
		t.Fatalf("summary adapter received a verbose-only event: %+v", leak)
	}
	if err := mgr.Emit(context.Background(), OutboundEvent{Kind: OutboundEventText, Text: "for everyone"}); err != nil {
		t.Fatalf("unmasked event: %v", err)
	}
	if got := readDummyEventStream(t, base, 1, func(e dummyEvent) bool { return e.Content == "for everyone" }); len(got) != 1 {
		t.Fatalf("unmasked event not delivered: %+v", got)
	}
	if err := NewManager().Emit(context.Background(), ev); err != ErrNoChannelBound {
		t.Fatalf("unbound manager: %v, want ErrNoChannelBound", err)
	}
}

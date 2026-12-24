package tui2

import (
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// recordingAgentSink is a fake fan-out target for the agent event tests: it
// records every StreamEvent handed to it so tests can assert the exact
// subagent_delta/subagent_done frames the shell emitted.
type recordingAgentSink struct {
	mu     sync.Mutex
	events []provider.StreamEvent
}

func (r *recordingAgentSink) fn(ev provider.StreamEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recordingAgentSink) snapshot() []provider.StreamEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]provider.StreamEvent(nil), r.events...)
}

func TestSubagentEventMapping(t *testing.T) {
	cases := []struct {
		name     string
		ev       provider.StreamEvent
		wantType provider.StreamEventType
		want     provider.SubagentEvent
	}{
		{
			name:     "text delta",
			ev:       SubagentDeltaEvent("sa-1", "text", "chunk"),
			wantType: provider.StreamEventSubagentDelta,
			want:     provider.SubagentEvent{ID: "sa-1", Kind: "text", Text: "chunk"},
		},
		{
			name:     "reasoning delta",
			ev:       SubagentDeltaEvent("sa-2", "reasoning", "thinking"),
			wantType: provider.StreamEventSubagentDelta,
			want:     provider.SubagentEvent{ID: "sa-2", Kind: "reasoning", Text: "thinking"},
		},
		{
			name:     "done ok",
			ev:       SubagentDoneEvent("sa-3", "final report", false),
			wantType: provider.StreamEventSubagentDone,
			want:     provider.SubagentEvent{ID: "sa-3", Result: "final report"},
		},
		{
			name:     "done error",
			ev:       SubagentDoneEvent("sa-4", "boom", true),
			wantType: provider.StreamEventSubagentDone,
			want:     provider.SubagentEvent{ID: "sa-4", Result: "boom", IsError: true},
		},
	}
	for _, tc := range cases {
		if tc.ev.Type != tc.wantType {
			t.Errorf("%s: type = %v, want %v", tc.name, tc.ev.Type, tc.wantType)
		}
		if tc.ev.Subagent == nil {
			t.Errorf("%s: subagent payload missing", tc.name)
			continue
		}
		if got := *tc.ev.Subagent; got != tc.want {
			t.Errorf("%s: subagent = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestEmitAgentDeltaFansOutEveryChunk(t *testing.T) {
	sink := &recordingAgentSink{}
	sh := &Shell{}
	sh.SetAgentEventSink(sink.fn)

	sh.EmitAgentDelta("sa-1", "text", "first ")
	sh.EmitAgentDelta("sa-1", "text", "second")
	sh.EmitAgentDelta("sa-1", "reasoning", "quiet thoughts")

	got := sink.snapshot()
	want := []provider.SubagentEvent{
		{ID: "sa-1", Kind: "text", Text: "first "},
		{ID: "sa-1", Kind: "text", Text: "second"},
		{ID: "sa-1", Kind: "reasoning", Text: "quiet thoughts"},
	}
	if len(got) != len(want) {
		t.Fatalf("emitted %d events, want %d", len(got), len(want))
	}
	for i, ev := range got {
		if ev.Type != provider.StreamEventSubagentDelta {
			t.Errorf("event %d type = %v, want subagent_delta", i, ev.Type)
			continue
		}
		if ev.Subagent == nil || *ev.Subagent != want[i] {
			t.Errorf("event %d subagent = %+v, want %+v", i, ev.Subagent, want[i])
		}
	}
}

// The manager can report one completion twice (cancel then backfill): the
// browser must receive a single subagent_done per agent ID, while a different
// agent still completes independently.
func TestEmitAgentDoneExactlyOncePerID(t *testing.T) {
	sink := &recordingAgentSink{}
	sh := &Shell{}
	sh.SetAgentEventSink(sink.fn)

	sh.EmitAgentDone("sa-1", "ok", false)
	sh.EmitAgentDone("sa-1", "ok", false)
	sh.EmitAgentDone("sa-2", "boom", true)

	got := sink.snapshot()
	want := []provider.SubagentEvent{
		{ID: "sa-1", Result: "ok"},
		{ID: "sa-2", Result: "boom", IsError: true},
	}
	if len(got) != len(want) {
		t.Fatalf("emitted %d done events, want %d", len(got), len(want))
	}
	for i, ev := range got {
		if ev.Type != provider.StreamEventSubagentDone {
			t.Errorf("event %d type = %v, want subagent_done", i, ev.Type)
			continue
		}
		if ev.Subagent == nil || *ev.Subagent != want[i] {
			t.Errorf("event %d subagent = %+v, want %+v", i, ev.Subagent, want[i])
		}
	}
}

// D9-3: ResetAgentDone re-arms the per-ID dedupe so a teammate that starts a
// second task can complete again at the sink, while the replay of the first
// task stays collapsed. The reset is inert for an unknown or blank ID and
// must not panic on a nil shell or a shell without a sink.
func TestResetAgentDoneRearmsDedupe(t *testing.T) {
	sink := &recordingAgentSink{}
	sh := &Shell{}
	sh.SetAgentEventSink(sink.fn)

	sh.EmitAgentDone("tm-1", "task 1", false)
	sh.EmitAgentDone("tm-1", "task 1 replay", false) // cancel + backfill: dropped
	sh.ResetAgentDone("tm-1")
	sh.EmitAgentDone("tm-1", "task 2", false)
	sh.ResetAgentDone("tm-never-recorded") // no-op
	sh.ResetAgentDone("")                  // no-op
	sh.ResetAgentDone("  ")                // no-op

	got := sink.snapshot()
	want := []provider.SubagentEvent{
		{ID: "tm-1", Result: "task 1"},
		{ID: "tm-1", Result: "task 2"},
	}
	if len(got) != len(want) {
		t.Fatalf("emitted %d done events, want %d", len(got), len(want))
	}
	for i, ev := range got {
		if ev.Type != provider.StreamEventSubagentDone {
			t.Errorf("event %d type = %v, want subagent_done", i, ev.Type)
			continue
		}
		if ev.Subagent == nil || *ev.Subagent != want[i] {
			t.Errorf("event %d subagent = %+v, want %+v", i, ev.Subagent, want[i])
		}
	}

	// A nil shell and a shell without a sink must not panic.
	var nilShell *Shell
	nilShell.ResetAgentDone("tm-1")
	(&Shell{}).ResetAgentDone("tm-1")
}

func TestEmitAgentDoneConcurrentExactlyOnce(t *testing.T) {
	sink := &recordingAgentSink{}
	sh := &Shell{}
	sh.SetAgentEventSink(sink.fn)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sh.EmitAgentDone("sa-race", "done", false)
		}()
	}
	wg.Wait()
	if got := len(sink.snapshot()); got != 1 {
		t.Fatalf("concurrent completions emitted %d done events, want 1", got)
	}
}

// Without a WebUI the sink is nil: emitting must be a no-op that neither
// panics nor consumes dedupe state (a sink installed later still gets the
// next completion).
func TestEmitAgentEventNilSinkNoOp(t *testing.T) {
	sh := &Shell{}
	sh.EmitAgentDelta("sa-1", "text", "chunk")
	sh.EmitAgentDone("sa-1", "done", false)

	sink := &recordingAgentSink{}
	sh.SetAgentEventSink(sink.fn)
	sh.EmitAgentDone("sa-1", "done", false)
	if got := len(sink.snapshot()); got != 1 {
		t.Fatalf("done after late sink install emitted %d events, want 1", got)
	}

	sh.SetAgentEventSink(nil)
	sh.EmitAgentDelta("sa-1", "text", "ignored")
	if got := len(sink.snapshot()); got != 1 {
		t.Fatalf("cleared sink still received events: %d", got)
	}

	var nilShell *Shell
	nilShell.SetAgentEventSink(sink.fn)
	nilShell.EmitAgentDelta("sa-1", "text", "ignored")
	nilShell.EmitAgentDone("sa-1", "ignored", false)
}

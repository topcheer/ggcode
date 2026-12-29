package tui2

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// emit paces the fake backend the way a real stream is paced: every event
// is on its own UI tick, so each delta flushes before the next one arrives.
func emit(req TurnRequest, ev provider.StreamEvent) {
	req.OnEvent(ev)
	time.Sleep(15 * time.Millisecond)
}

func reasoningRows(sh *Shell) []*Entry {
	var rows []*Entry
	for _, e := range sh.entries {
		if e.Kind == EntryReasoning {
			rows = append(rows, e)
		}
	}
	return rows
}

// Owner report (2026-12-29): consecutive "Thinking 36s / 21s / 4.7s" rows
// whose clocks never stop. A hidden agent tool (spawn_agent) dropped the open
// thinking block instead of freezing it, so it kept ticking for the rest of
// the turn and every later reasoning stretch opened another row.
func TestHiddenAgentToolFreezesTheThinkingBlock(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	calls := 0
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if calls == 0 {
			emit(req, provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "part one"})
			emit(req, provider.StreamEvent{Type: provider.StreamEventToolCallChunk, Tool: provider.ToolCallDelta{ID: "t1", Name: "spawn_agent"}})
			emit(req, provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "t1", Name: "spawn_agent"}})
			emit(req, provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "t1", Name: "spawn_agent"}, Result: "ok"})
			emit(req, provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "part two"})
			emit(req, provider.StreamEvent{Type: provider.StreamEventText, Text: "ANSWER"})
		} else {
			emit(req, provider.StreamEvent{Type: provider.StreamEventText, Text: "SECOND"})
		}
		calls++
		emit(req, provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "thinking-freeze", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitText(t, app, sim, "ANSWER")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })

	rows := reasoningRows(sh)
	if len(rows) != 2 {
		t.Fatalf("two thinking rows (one per stretch), got %d", len(rows))
	}
	now := time.Now()
	for i, e := range rows {
		if e.ReasoningDuration == 0 {
			t.Fatalf("row %d must be frozen when the next stretch starts", i)
		}
		if got := sh.reasoningElapsed(e, now.Add(time.Hour)); got != e.ReasoningDuration {
			t.Fatalf("row %d must not tick again: %v != %v", i, got, e.ReasoningDuration)
		}
	}
	// A later run must not wake the old rows either.
	typeAndEnter(sim, "go")
	waitText(t, app, sim, "SECOND")
	for i, e := range rows {
		if got := sh.reasoningElapsed(e, time.Now().Add(time.Hour)); got != e.ReasoningDuration {
			t.Fatalf("row %d must stay frozen across turns: %v != %v", i, got, e.ReasoningDuration)
		}
	}
}

// A turn that ends while the model is still thinking closes its block: the
// row freezes instead of resuming its clock on the next run.
func TestThinkingBlockFreezesAtTurnEnd(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		emit(req, provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "only a thought"})
		emit(req, provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "thinking-end", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitForUI(t, app, "thinking row appears", func() bool { return len(reasoningRows(sh)) == 1 })
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	rows := reasoningRows(sh)
	if rows[0].ReasoningDuration == 0 {
		t.Fatalf("the open thinking block must be frozen when the turn ends")
	}
	if sh.currentReasoning != nil {
		t.Fatalf("the thinking block must be closed at turn end")
	}
}

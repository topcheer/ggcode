package main

import (
	"errors"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/webui"
)

// Teammate streaming mirrors the TUI merge onto the WebUI fan-out: text
// becomes subagent_delta, an idle carrying a task result becomes exactly one
// subagent_done (duplicate manager reports are dropped by the shell), a
// failure carries IsError, and a teammate that only parks keeps streaming.
func TestEmitSwarmAgentEventFansOutTeammateStream(t *testing.T) {
	sh := &tui2.Shell{}
	var got []provider.StreamEvent
	sh.SetAgentEventSink(func(ev provider.StreamEvent) { got = append(got, ev) })

	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_working", TeammateID: "tm-1"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_text", TeammateID: "tm-1", Result: "hello "})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_text", TeammateID: "tm-1", Result: "world"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "task done"})
	// The manager can replay the same idle; the browser must not see it twice.
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "task done"})
	// An idle without a result only parks the teammate in the TUI, so it must
	// not close a stream remotely either.
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-3"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-2", Result: "boom", Error: errors.New("task failed")})

	want := []provider.StreamEvent{
		{Type: provider.StreamEventSubagentDelta, Subagent: &provider.SubagentEvent{ID: "tm-1", Kind: "text", Text: "hello "}},
		{Type: provider.StreamEventSubagentDelta, Subagent: &provider.SubagentEvent{ID: "tm-1", Kind: "text", Text: "world"}},
		{Type: provider.StreamEventSubagentDone, Subagent: &provider.SubagentEvent{ID: "tm-1", Result: "task done"}},
		{Type: provider.StreamEventSubagentDone, Subagent: &provider.SubagentEvent{ID: "tm-2", Result: "boom", IsError: true}},
	}
	if len(got) != len(want) {
		t.Fatalf("emitted %d events, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Type != want[i].Type {
			t.Errorf("event %d type = %v, want %v", i, got[i].Type, want[i].Type)
			continue
		}
		if got[i].Subagent == nil || *got[i].Subagent != *want[i].Subagent {
			t.Errorf("event %d subagent = %+v, want %+v", i, got[i].Subagent, want[i].Subagent)
		}
	}
}

// D9-3: a teammate's ID is stable across tasks, so the shell's done dedupe
// must re-arm when the teammate starts working again. The manager emits
// teammate_working before every task (internal/swarm/idle_runner.go); before
// this reset the second task's completion was swallowed as a "replay" of the
// first and a hosted WebUI never saw it. The same idle replayed for ONE task
// (cancel then backfill) must still collapse to a single frame.
func TestAgentDoneSentResetsOnTeammateWorking(t *testing.T) {
	sh := &tui2.Shell{}
	var got []provider.StreamEvent
	sh.SetAgentEventSink(func(ev provider.StreamEvent) { got = append(got, ev) })

	// Task 1: working -> done, then the manager replays the same idle.
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_working", TeammateID: "tm-1"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_text", TeammateID: "tm-1", Result: "working on 1"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "task 1 done"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "task 1 done"})
	// Task 2: the SAME teammate starts working again and completes.
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_working", TeammateID: "tm-1"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_text", TeammateID: "tm-1", Result: "working on 2"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "task 2 done"})
	// Replaying task 2's idle is still a replay of ONE task: no third frame.
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "task 2 done"})

	var done []provider.SubagentEvent
	for _, ev := range got {
		if ev.Type != provider.StreamEventSubagentDone {
			continue
		}
		if ev.Subagent == nil {
			t.Fatalf("subagent_done frame without payload: %+v", ev)
		}
		done = append(done, *ev.Subagent)
	}
	want := []provider.SubagentEvent{
		{ID: "tm-1", Result: "task 1 done"},
		{ID: "tm-1", Result: "task 2 done"},
	}
	if len(done) != len(want) {
		t.Fatalf("sink received %d done frames for two tasks of one teammate, want %d: %+v", len(done), len(want), done)
	}
	for i := range want {
		if done[i] != want[i] {
			t.Errorf("done frame %d = %+v, want %+v", i, done[i], want[i])
		}
	}
}

// Without a WebUI (nil sink) or without a shell, teammate fan-out is inert.
func TestEmitSwarmAgentEventNilSinkNoOp(t *testing.T) {
	sh := &tui2.Shell{}
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_text", TeammateID: "tm-1", Result: "ignored"})
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "ignored"})
	emitSwarmAgentEvent(nil, swarm.Event{Type: "teammate_text", TeammateID: "tm-1", Result: "ignored"})

	// A sink installed afterwards still receives the next completion: the
	// nil-sink path consumed no dedupe state.
	var got []provider.StreamEvent
	sh.SetAgentEventSink(func(ev provider.StreamEvent) { got = append(got, ev) })
	emitSwarmAgentEvent(sh, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "late"})
	if len(got) != 1 {
		t.Fatalf("late sink received %d events, want 1", len(got))
	}
}

// sameAgentEvent compares the fields the WebUI contract carries.
func sameAgentEvent(a, b provider.StreamEvent) bool {
	if a.Type != b.Type || a.Text != b.Text || a.IsError != b.IsError {
		return false
	}
	if (a.Subagent == nil) != (b.Subagent == nil) {
		return false
	}
	return a.Subagent == nil || *a.Subagent == *b.Subagent
}

// Wiring contract (workstream 5b1): wireOpenTUIWebUI subscribes the shell's
// agent event fan-out to the bridge, so the production path
// Shell.Emit* -> bridge.BroadcastEvent -> browser subscriber carries subagent
// deltas and exactly one done, while main agent events keep flowing.
func TestWireOpenTUIWebUIInstallsAgentEventSink(t *testing.T) {
	sh := &tui2.Shell{}
	srv := webui.NewServer(&config.Config{})
	bridge := wireOpenTUIWebUI(srv, sh, fakeWebUIAgent{}, tui2RuntimeDeps{}, &config.Config{}, nil, nil)
	if bridge == nil {
		t.Fatal("WebUI chat bridge was not installed")
	}
	got := make(chan provider.StreamEvent, 8)
	unsub := bridge.Subscribe(func(ev provider.StreamEvent) { got <- ev })
	defer unsub()

	sh.EmitAgentDelta("sa-1", "text", "hello ")
	sh.EmitAgentDelta("sa-1", "reasoning", "thinking")
	sh.EmitAgentDone("sa-1", "report", false)
	sh.EmitAgentDone("sa-1", "report", false) // cancel + backfill replay
	// The main agent stream must still reach the same subscribers.
	bridge.BroadcastEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "main"})

	want := []provider.StreamEvent{
		tui2.SubagentDeltaEvent("sa-1", "text", "hello "),
		tui2.SubagentDeltaEvent("sa-1", "reasoning", "thinking"),
		tui2.SubagentDoneEvent("sa-1", "report", false),
		{Type: provider.StreamEventText, Text: "main"},
	}
	for i := range want {
		select {
		case ev := <-got:
			if !sameAgentEvent(ev, want[i]) {
				t.Errorf("event %d = %+v, want %+v", i, ev, want[i])
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for event %d (%v)", i, want[i].Type)
		}
	}
	select {
	case ev := <-got:
		t.Fatalf("unexpected extra event (done not exactly-once?): %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

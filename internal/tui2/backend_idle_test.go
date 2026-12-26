package tui2

import (
	"context"
	"testing"
	"time"
)

// IdleFor is the memreclaim idle predicate: a turn in flight is never
// idle, a turn that just finished honours the grace, and a backend that
// never ran a turn counts as idle.
func TestBackendIdleForTracksTurns(t *testing.T) {
	b := &AgentBackend{}
	if !b.IdleFor(time.Hour) {
		t.Fatal("a backend that never ran a turn must read as idle")
	}

	end := b.beginTurn()
	if b.turns.Load() != 1 {
		t.Fatalf("turns in flight = %d, want 1", b.turns.Load())
	}
	if b.IdleFor(0) {
		t.Fatal("a turn in flight read as idle")
	}
	end()
	if b.turns.Load() != 0 {
		t.Fatalf("turns in flight = %d after end, want 0", b.turns.Load())
	}
	if b.lastTurnEnd.Load() == 0 {
		t.Fatal("end did not stamp lastTurnEnd")
	}
	if b.IdleFor(time.Hour) {
		t.Fatal("a turn that just finished read as idle for an hour")
	}
	if !b.IdleFor(0) {
		t.Fatal("no grace: a finished turn must read as idle")
	}

	// The real entry points carry the tracking even on their error paths: a
	// failed call registers, balances and stamps like a finished turn.
	before := b.lastTurnEnd.Load()
	if err := b.RunTurn(context.Background(), "x", TurnRequest{}); err == nil {
		t.Fatal("RunTurn without an agent must fail")
	}
	if b.turns.Load() != 0 {
		t.Fatalf("turns in flight = %d after a failed RunTurn, want 0", b.turns.Load())
	}
	if b.lastTurnEnd.Load() == before {
		t.Fatal("RunTurn did not register as a turn (lastTurnEnd unstamped)")
	}
	if _, err := b.UndoCheckpointRun(); err == nil {
		t.Fatal("UndoCheckpointRun without an agent must fail")
	}
	if b.turns.Load() != 0 {
		t.Fatalf("turns in flight = %d after a failed UndoCheckpointRun, want 0", b.turns.Load())
	}
	if b.RunChangeSummary() != "" {
		t.Fatal("RunChangeSummary without an agent must return an empty summary")
	}
	if b.turns.Load() != 0 {
		t.Fatalf("turns in flight = %d after RunChangeSummary, want 0", b.turns.Load())
	}
}

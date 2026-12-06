package agent

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
)

// Per-turn observations (turn-impact report, env drift warning) change on every
// turn. Shipped as system-role messages they would be folded into messages[0] by
// provider.MergeSystemMessages, so the cached head - and therefore the whole
// conversation prefix - would be rewritten at every turn boundary. They must
// ride the user turn's volatile tail instead.
func TestQueuedTurnContextRidesUserTurnNotSystemHead(t *testing.T) {
	cm := context.NewManager(128000)
	a := &Agent{contextManager: cm, baseSystemPrompt: "BASE PROMPT"}
	a.maybeInjectStableSystemHead()
	headBefore := systemTextOf(cm.Messages()[0])

	a.queueTurnContext("## Turn Impact (previous run, informational only)\nRisk tier: high")

	volatile := a.renderVolatileTurnContext("do the thing")
	if !strings.Contains(volatile, "Turn Impact") {
		t.Fatalf("queued context missing from volatile tail: %q", volatile)
	}
	// Drained: the same turn's next assembly must not repeat it.
	if again := a.renderVolatileTurnContext("do the thing"); strings.Contains(again, "Turn Impact") {
		t.Fatalf("queued context replayed: %q", again)
	}

	userTurn := provider.Message{Role: "user"}
	cm.AppendUserTurnWithVolatileTail(userTurn, []provider.ContentBlock{{Type: "text", Text: "do the thing"}}, volatile)

	msgs := cm.Messages()
	for _, m := range msgs {
		if m.Role == "system" && strings.Contains(systemTextOf(m), "Turn Impact") {
			t.Fatal("per-turn context must not be a system message")
		}
	}
	merged := provider.MergeSystemMessages(msgs)
	if got := systemTextOf(merged[0]); got != headBefore {
		t.Fatalf("system head drifted:\nbefore=%q\nafter=%q", headBefore, got)
	}
}

// #5339: the shared-workspace roster carries live state (peers joining, a
// busy/idle flip). While it sat in the rebuilt system head, every flip
// rewrote the cached prefix. It must ride the volatile tail, and only when its
// text changes - an unchanged roster is not re-sent, so history does not
// accumulate one copy per turn.
func TestChangingTurnSectionRidesTailOnlyOnChange(t *testing.T) {
	cm := context.NewManager(128000)
	a := &Agent{contextManager: cm, baseSystemPrompt: "BASE PROMPT"}
	roster := "## Shared workspace agents\n\n- alpha (ggcode): idle\n"
	a.AddTurnContextSection("shared-workspace-agents", func() string { return roster })
	a.maybeInjectStableSystemHead()
	headBefore := systemTextOf(cm.Messages()[0])

	first := a.renderVolatileTurnContext("do the thing")
	if !strings.Contains(first, "- alpha (ggcode): idle") {
		t.Fatalf("first turn must carry the roster: %q", first)
	}

	// Unchanged roster: nothing re-sent.
	if again := a.renderVolatileTurnContext("do the thing"); strings.Contains(again, "Shared workspace agents") {
		t.Fatalf("unchanged roster re-sent: %q", again)
	}

	// A peer flips busy: the new roster rides the next turn's tail.
	roster = "## Shared workspace agents\n\n- alpha (ggcode): busy\n"
	changed := a.renderVolatileTurnContext("do the thing")
	if !strings.Contains(changed, "- alpha (ggcode): busy") {
		t.Fatalf("changed roster missing from tail: %q", changed)
	}
	if strings.Contains(changed, ": idle") {
		t.Fatalf("stale roster line leaked: %q", changed)
	}

	// The roster going empty must not attach anything.
	roster = ""
	if emptied := a.renderVolatileTurnContext("do the thing"); strings.Contains(emptied, "Shared workspace agents") {
		t.Fatalf("empty roster attached: %q", emptied)
	}

	// None of this may reach the cached head.
	a.maybeInjectStableSystemHead()
	for _, m := range cm.Messages() {
		if m.Role == "system" && strings.Contains(systemTextOf(m), "Shared workspace agents") {
			t.Fatal("live roster must not be a system message")
		}
	}
	if got := systemTextOf(cm.Messages()[0]); got != headBefore {
		t.Fatalf("system head drifted:\nbefore=%q\nafter=%q", headBefore, got)
	}
}

// Re-registering a section keeps its last-attached text, so a provider swap
// (not a roster change) does not re-send the block.
func TestTurnContextSectionReregisterKeepsLastAttached(t *testing.T) {
	a := &Agent{contextManager: context.NewManager(128000), baseSystemPrompt: "BASE PROMPT"}
	roster := "## Shared workspace agents\n\n- alpha (ggcode): idle\n"
	a.AddTurnContextSection("shared-workspace-agents", func() string { return roster })
	if first := a.renderVolatileTurnContext("go"); !strings.Contains(first, "alpha") {
		t.Fatalf("first turn must carry the roster: %q", first)
	}
	a.AddTurnContextSection("shared-workspace-agents", func() string { return roster + "\n" })
	if again := a.renderVolatileTurnContext("go"); strings.Contains(again, "alpha") {
		t.Fatalf("provider swap re-sent an unchanged block: %q", again)
	}
}

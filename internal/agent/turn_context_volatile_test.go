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

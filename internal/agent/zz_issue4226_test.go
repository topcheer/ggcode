package agent

import (
	"testing"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
)

func TestInjectedInterruptionBlankRecordsNothing(t *testing.T) {
	a := &Agent{
		contextManager:    ctxpkg.NewManager(200000),
		constraintAmnesia: new(constraintAmnesiaState),
	}
	a.mu.Lock()
	a.onInterrupt = func() []provider.ContentBlock {
		return []provider.ContentBlock{{Type: "text", Text: "   "}}
	}
	a.mu.Unlock()

	if injected, _ := a.injectPendingInterruptions(5); injected {
		t.Fatal("blank block should not inject")
	}
	if n := len(a.constraintAmnesia.constraints); n != 0 {
		t.Fatalf("recorded %d constraints from blank payload", n)
	}
}

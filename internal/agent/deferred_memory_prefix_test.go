package agent

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
)

// Regression for the prefix-cache collapse (#5807 family): the deferred
// path-scoped project memory was injected as a system-role message before every
// model call of a turn - the deferred state was never drained, so one path was
// re-injected 93 times in a single turn. provider.MergeSystemMessages folds all
// system messages into messages[0], so each injection rewrote the cached head
// and invalidated the WHOLE prefix (observed cache hit rate: 17%).
//
// The injection must (a) happen once, (b) ride a user turn, and (c) leave the
// shipped messages append-only so the provider prefix stays reusable.
func TestDeferredProjectMemoryAppendsOnceAndKeepsPrefix(t *testing.T) {
	cm := context.NewManager(128000)
	a := &Agent{contextManager: cm, baseSystemPrompt: "BASE PROMPT"}
	a.projectMemory = map[string]struct{}{}

	a.maybeInjectStableSystemHead()
	headBefore := systemTextOf(cm.Messages()[0])

	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "do the thing"}}})
	prefix := cm.Messages()

	st := &loopState{
		deferredMemoryContent: "NESTED MEMORY BODY",
		deferredMemoryFiles:   []string{"/w/pkg/AGENTS.md"},
		deferredMemoryTarget:  "/w/pkg/x.go",
	}
	a.injectDeferredProjectMemory(st)
	// Same turn, next iteration: nothing left to inject.
	a.injectDeferredProjectMemory(st)

	msgs := cm.Messages()
	var memoryMsgs int
	for _, m := range msgs {
		if strings.Contains(systemTextOf(m), "NESTED MEMORY BODY") {
			memoryMsgs++
			if m.Role != "user" {
				t.Fatalf("memory block must ride a user turn, got role %q", m.Role)
			}
		}
	}
	if memoryMsgs != 1 {
		t.Fatalf("expected exactly one memory message per turn, got %d", memoryMsgs)
	}

	merged := provider.MergeSystemMessages(msgs)
	if got := systemTextOf(merged[0]); got != headBefore {
		t.Fatalf("system head drifted after injection:\nbefore=%q\nafter=%q", headBefore, got)
	}
	if len(merged) < len(prefix) {
		t.Fatalf("merged prompt shrank: %d < %d", len(merged), len(prefix))
	}
	for i := range prefix {
		if systemTextOf(merged[i]) != systemTextOf(prefix[i]) {
			t.Fatalf("provider prefix broken at message %d", i)
		}
	}
}

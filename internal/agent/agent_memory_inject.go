package agent

import (
	"fmt"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

// injectDeferredProjectMemory appends the deferred path-scoped project memory to
// the conversation tail, then drains it.
//
// Two properties matter for the provider prefix cache (#5807):
//
//  1. It rides ONE user message. A system-role message here is folded into
//     messages[0] by provider.MergeSystemMessages (openai-compatible adapters do
//     this because those APIs expect a single leading system turn), which rewrites
//     the cached head and invalidates the ENTIRE prefix - the whole conversation
//     re-bills as fresh input on that call. An appended user turn keeps the old
//     prefix byte-identical.
//  2. It is drained after injection. The deferred state outlives the iteration
//     that produced it, so leaving it set re-injected the same block before every
//     single model call (observed: 93 identical injections for one path in one
//     turn), bloating the context and rewriting the head each time.
func (a *Agent) injectDeferredProjectMemory(st *loopState) {
	if st == nil || st.deferredMemoryContent == "" {
		return
	}
	targetLabel := st.deferredMemoryTarget
	if targetLabel == "" {
		targetLabel = "the pending path"
	}

	text := fmt.Sprintf("## Project Memory\n%s\n\nAdditional project memory now applies to %s. "+
		"Review that guidance first, then continue the task with the updated constraints.",
		st.deferredMemoryContent, targetLabel)

	a.contextManager.Add(provider.Message{
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: text}},
	})
	a.SetProjectMemoryFiles(st.deferredMemoryFiles)
	debug.Log("agent", "injected deferred path-scoped project memory for %s (%d files)", targetLabel, len(st.deferredMemoryFiles))

	st.deferredMemoryContent = ""
	st.deferredMemoryFiles = nil
	st.deferredMemoryTarget = ""
}

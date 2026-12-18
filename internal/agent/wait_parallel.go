package agent

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tool"
)

var parallelWaitTools = map[string]bool{
	"wait_agent":       true,
	"teammate_results": true,
}

const parallelWaitMaxConcurrent = 8

// orderWaitToolsLast returns toolCalls with the wait-family calls
// (wait_agent / teammate_results) moved after every other call of the
// batch, plus perm where perm[newIndex] = oldIndex. The relative order
// inside each group is preserved, so a batch like [wait a1, spawn a1, read x,
// wait a2] executes as [spawn a1, read x, wait a1, wait a2]: every
// spawn_agent of the batch has run before any wait_agent of the same batch,
// so the waits observe agents spawned in this very batch instead of the
// previous turn's (or a nonexistent) agent. When no reordering is needed the
// input slice and a nil permutation are returned.
func orderWaitToolsLast(toolCalls []provider.ToolCallDelta) ([]provider.ToolCallDelta, []int) {
	firstWait := -1
	for i, tc := range toolCalls {
		if parallelWaitTools[tc.Name] {
			firstWait = i
			break
		}
	}
	if firstWait < 0 {
		return toolCalls, nil
	}
	reordered := false
	for _, tc := range toolCalls[firstWait:] {
		if !parallelWaitTools[tc.Name] {
			reordered = true
			break
		}
	}
	if !reordered {
		return toolCalls, nil
	}
	out := make([]provider.ToolCallDelta, 0, len(toolCalls))
	perm := make([]int, 0, len(toolCalls))
	for i, tc := range toolCalls {
		if !parallelWaitTools[tc.Name] {
			out = append(out, tc)
			perm = append(perm, i)
		}
	}
	for i, tc := range toolCalls {
		if parallelWaitTools[tc.Name] {
			out = append(out, tc)
			perm = append(perm, i)
		}
	}
	return out, perm
}

// remapPreExecuted re-keys a pre-executed result map after a batch
// reorder (perm[newIndex] = oldIndex); pre-executed results stay attached
// to their tool call.
func remapPreExecuted(results map[int]preExecutedResult, perm []int) map[int]preExecutedResult {
	if len(results) == 0 {
		return nil
	}
	out := make(map[int]preExecutedResult, len(results))
	for newIdx, oldIdx := range perm {
		if res, ok := results[oldIdx]; ok {
			out[newIdx] = res
		}
	}
	return out
}

func (a *Agent) preExecuteWaitTools(ctx context.Context, toolCalls []provider.ToolCallDelta) map[int]preExecutedResult {
	// A wait_agent in a batch that also spawns agents must not run ahead of
	// the batch: its target may be one of the spawn_agent calls of this very
	// batch (executed later in runToolBatch). Pre-executing it here would
	// wait on a previous-turn or nonexistent agent. Such batches fall back
	// to in-loop execution (spawns first, waits last).
	for _, tc := range toolCalls {
		if tc.Name == "spawn_agent" {
			return nil
		}
	}
	type pending struct {
		index int
		name  string
		args  json.RawMessage
	}
	var batch []pending
	for i, tc := range toolCalls {
		if parallelWaitTools[tc.Name] {
			batch = append(batch, pending{i, tc.Name, tc.Arguments})
		}
	}
	if len(batch) < 2 {
		return nil
	}
	if len(batch) > parallelWaitMaxConcurrent {
		batch = batch[:parallelWaitMaxConcurrent]
	}
	debug.Log("parallel", "pre-executing %d wait-family tools concurrently", len(batch))

	results := make(map[int]preExecutedResult)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, p := range batch {
		wg.Add(1)
		go func(p pending, tc provider.ToolCallDelta) {
			defer wg.Done()
			defer safego.Recover("agent.parallel.waitPreExec")

			if ctx.Err() != nil {
				return
			}
			t, ok := a.tools.Get(p.name)
			if !ok {
				return
			}

			execCtx := ctx
			if a.onToolProgress != nil {
				fn := a.onToolProgress
				toolID := tc.ID
				execCtx = context.WithValue(execCtx, tool.ToolProgressKey{}, tool.ToolProgressFunc(
					func(_, toolName, output string) {
						a.midToolInterruptCheckpoint(toolName)
						fn(toolID, toolName, output)
					},
				))
			}

			start := time.Now()
			result, err := t.Execute(execCtx, p.args)
			dur := time.Since(start)
			if err != nil {
				debug.Log("parallel", "parallel wait pre-exec %s failed: %v (after %v)", p.name, err, dur)
				return
			}

			mu.Lock()
			results[p.index] = preExecutedResult{result, dur}
			mu.Unlock()
			debug.Log("parallel", "wait pre-exec %s done in %v (index=%d)", p.name, dur, p.index)
		}(p, toolCalls[p.index])
	}

	wg.Wait()
	if len(results) == 0 {
		return nil
	}
	debug.Log("parallel", "wait pre-executed %d/%d concurrently", len(results), len(batch))
	return results
}

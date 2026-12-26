package agent

import (
	"context"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tool"
)

// Concurrent tool-call batches (owner decision 2026-12-26): the calls of one
// LLM turn run concurrently and unconditionally - strong models emit several
// tool calls per turn and they rarely conflict - but every result is
// collected and handed back in call order, so the transcript the next LLM
// turn sees is exactly what the serial loop produced. runToolBatch therefore
// has three stages: plan (loop goroutine, call order), execute (every call
// of a wave on its own goroutine), finalize (loop goroutine, call order).

// batchStop says why the rest of a batch did not run.
type batchStop int

const (
	batchNone    batchStop = iota
	batchHalt              // a result carried HaltAgent (#5520): the run ends after this batch
	batchRetract           // the user retracted the task mid-tool
	batchCtx               // the run was cancelled
)

// batchCallKind is how one call of a batch gets its result.
type batchCallKind int

const (
	// callExecute runs the full permission gate and the tool on a batch goroutine.
	callExecute batchCallKind = iota
	// callGatePre only re-runs the permission gate over a pre-executed result
	// (streaming pre-execution / wait pre-execution).
	callGatePre
	// callResolved already holds its result from a precheck (ask_user quality
	// gate, redacted-write block): finalize emits it as is, no common block -
	// exactly the pre-PR short-circuit.
	callResolved
	// callCacheHit holds a cached result (memo, speculative or command cache):
	// finalize runs the common post-result block on it - redaction, prompt guard,
	// compression - minus the executed-only bookkeeping (storeCommandResult,
	// advisory, effect record), exactly where the serial loop fell through.
	callCacheHit
	// callDedupCopy reuses the result of an identical earlier read-only call
	// of the batch and only executes itself if that twin failed.
	callDedupCopy
	// callCancelled never ran (the batch stopped before its wave).
	callCancelled
)

// batchCall is one tool call of the batch on its way through the stages.
type batchCall struct {
	tc          provider.ToolCallDelta
	kind        batchCallKind
	result      tool.Result
	dur         time.Duration // gate + tool wall time (wait-class accounting)
	memoHit     bool
	askAdvisory string
	pre         preExecutedResult
	twin        int       // callDedupCopy: index of the executed twin
	stop        batchStop // callCancelled: why it never ran
	ran         bool      // the gate + tool were actually started (not bailed on a cancelled ctx)
}

// hasResult reports whether the call already holds the result it will hand
// back - it ran, was resolved during planning, or is a dedup copy with a
// reusable twin - as opposed to never having run when the batch was stopped.
// The finalize stage keeps the real results of the former and cancel-fills
// only the latter.
func (c *batchCall) hasResult(reusable map[int]string) bool {
	switch c.kind {
	case callResolved, callCacheHit:
		return true
	case callDedupCopy:
		_, ok := reusable[c.twin]
		return ok
	case callExecute, callGatePre:
		return c.ran
	}
	return false
}

// run executes the call on a batch goroutine and records its result. With notify
// set (a batch of several calls) it announces the moment the call returned so
// a frontend marks the row finished in completion order; the processed
// content still follows with the ToolResult event in call order.
func (c *batchCall) run(ctx context.Context, a *Agent, onEvent func(provider.StreamEvent), notify bool) {
	defer safego.Recover("agent.toolBatch")
	if err := ctx.Err(); err != nil {
		c.result = tool.Result{Content: err.Error(), IsError: true}
		return
	}
	c.ran = true
	if c.kind == callGatePre {
		c.result = a.usePreExecutedWithPermission(ctx, c.tc, c.pre)
		c.dur = c.pre.duration
		c.announceFinished(onEvent, notify)
		return
	}
	start := time.Now()
	c.result = a.executeToolWithPermissionGate(ctx, c.tc, onEvent)
	c.dur = time.Since(start)
	c.announceFinished(onEvent, notify)
}

// announceFinished emits the id-only completion notice for the call. The
// result content is deliberately left out: redaction and the output guard run
// in the finalize stage, and the frontend already has the arguments.
func (c *batchCall) announceFinished(onEvent func(provider.StreamEvent), notify bool) {
	if !notify || onEvent == nil {
		return
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolFinished, Tool: c.tc, IsError: c.result.IsError})
}

// executeToolBatch runs every call that still needs the gate or the tool.
// The wait family (wait_agent / teammate_results) forms a second wave so a
// spawn_agent earlier in the batch has run before the waits observe it (the
// orderWaitToolsLast contract). When the batch has to stop after the first
// wave (HaltAgent, retraction, cancellation) the second wave is marked
// cancelled instead of launched; calls that already ran keep their results.
func (a *Agent) executeToolBatch(ctx context.Context, calls []batchCall, onEvent func(provider.StreamEvent)) batchStop {
	var wave1, wave2 []int
	for i := range calls {
		switch calls[i].kind {
		case callExecute, callGatePre:
			if parallelWaitTools[calls[i].tc.Name] {
				wave2 = append(wave2, i)
			} else {
				wave1 = append(wave1, i)
			}
		}
	}
	if len(wave1)+len(wave2) == 0 {
		return batchNone
	}
	// The gate emits approval notices and heartbeats from the batch
	// goroutines: the run's stream callback is invoked under one lock so the
	// frontend never sees two events at once.
	var evMu sync.Mutex
	safeEvent := onEvent
	if onEvent != nil {
		safeEvent = func(e provider.StreamEvent) {
			evMu.Lock()
			onEvent(e)
			evMu.Unlock()
		}
	}
	// Only a batch of several calls announces completions: a single call keeps
	// its exact historical event sequence.
	notify := len(wave1)+len(wave2) > 1
	run := func(idxs []int) {
		if len(idxs) == 1 {
			calls[idxs[0]].run(ctx, a, safeEvent, notify)
			return
		}
		var wg sync.WaitGroup
		for _, i := range idxs {
			wg.Add(1)
			safego.Go("agent.toolBatch", func() {
				defer wg.Done()
				calls[i].run(ctx, a, safeEvent, notify)
			})
		}
		wg.Wait()
	}
	if len(wave2) > 0 {
		debug.Log("parallel", "tool batch: %d call(s) concurrent, %d wait-family call(s) deferred to the second wave", len(wave1), len(wave2))
	} else if len(wave1) > 1 {
		debug.Log("parallel", "tool batch: %d call(s) concurrent", len(wave1))
	}
	run(wave1)

	stop := batchStopAfter(ctx, a, wave1, calls)
	if stop == batchNone {
		if len(wave2) == 0 {
			return batchNone
		}
		run(wave2)
		return batchStopAfter(ctx, a, nil, calls)
	}
	for _, i := range wave2 {
		calls[i].kind = callCancelled
		calls[i].stop = stop
	}
	return stop
}

// batchStopAfter reports whether the batch must stop once the given wave has
// run: cancellation, a mid-tool retraction, or a successful HaltAgent result
// in the wave.
func batchStopAfter(ctx context.Context, a *Agent, wave []int, calls []batchCall) batchStop {
	if ctx.Err() != nil {
		return batchCtx
	}
	for _, i := range wave {
		if r := calls[i].result; r.HaltAgent && !r.IsError {
			debug.Log("agent", "halt-agent: %s requested immediate loop stop; the wait wave of the batch is cancelled", calls[i].tc.Name)
			return batchHalt
		}
	}
	if a.takeMidToolStop() {
		debug.Log("agent", "mid-tool retraction-stop after a tool wave")
		return batchRetract
	}
	return batchNone
}

// toolExecYield lets the goroutine that holds toolExecMu drop it around the
// tool's own I/O and take it back for the bookkeeping afterwards. A holder
// that gave up on the call (tool timeout) closes the yield, so a tool
// goroutine that ignored cancellation never re-locks the mutex after the
// holder moved on.
type toolExecYield struct {
	mu     sync.Mutex
	target *sync.Mutex
	held   bool
	closed bool
}

func newToolExecYield(target *sync.Mutex) *toolExecYield {
	return &toolExecYield{target: target}
}

func (y *toolExecYield) acquire() {
	y.mu.Lock()
	y.held = true
	y.mu.Unlock()
	y.target.Lock()
}

// release drops the lock if this yield still holds it (no-op otherwise).
func (y *toolExecYield) release() {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.held {
		y.held = false
		y.target.Unlock()
	}
}

// reacquire takes the lock back unless the holder closed the yield.
func (y *toolExecYield) reacquire() {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.closed {
		return
	}
	y.held = true
	y.target.Lock()
}

// close releases the lock for good and stops a late reacquire.
func (y *toolExecYield) close() {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.closed = true
	if y.held {
		y.held = false
		y.target.Unlock()
	}
}

type toolExecYieldKey struct{}

func withToolExecYield(ctx context.Context, y *toolExecYield) context.Context {
	return context.WithValue(ctx, toolExecYieldKey{}, y)
}

// toolExecYieldFromContext returns the yield of the call being executed, or
// a nil-safe no-op when the call does not hold toolExecMu (serial callers,
// the pre-execution paths).
func toolExecYieldFromContext(ctx context.Context) *toolExecYield {
	if y, ok := ctx.Value(toolExecYieldKey{}).(*toolExecYield); ok && y != nil {
		return y
	}
	return &toolExecYield{target: &sync.Mutex{}, closed: true}
}

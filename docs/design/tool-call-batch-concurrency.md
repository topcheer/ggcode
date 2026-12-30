# Concurrent tool-call batches

`internal/agent/batch_concurrency.go`, `chat_tool_loop.go` (`runToolBatch`), the gate in `agent_tool.go`

## Decision

Every tool call of one LLM turn runs **concurrently and unconditionally** - no concurrency cap, no read-only / mutating classification. What does not change is the contract with the model: results are handed back **in call order**, one `tool_result` per `tool_use`.

## How it works

| Stage | Goroutine | What |
|---|---|---|
| plan | loop goroutine, call order | prechecks (ask_user quality gate, redacted-write block), memo / speculative / command-cache hits, in-turn dedup twins, pre-executed results from streaming |
| execute | one goroutine per call | permission gate and the tool; the wait family (`wait_agent`, `teammate_results`) runs as a second wave so an earlier `spawn_agent` has started before the waits observe it |
| finalize | loop goroutine, call order | post-result hooks (caches, trackers, guard-zone watchers, output guard), the result block, the `ToolResult` stream event |

Two locks keep the concurrent stage safe:

- `Agent.toolExecMu` serializes the Agent-side bookkeeping around a call (crash-replay guard, hooks, checkpoints, latency tracker, caches). The tool's own I/O runs outside the lock: `safeExecute` and the file-write confirmation carry a `toolExecYield` in the context and release / reacquire the mutex around `t.Execute` and the diff prompt; a holder that gave up on the call closes the yield so a goroutine that ignored cancellation never re-locks, and `close` is idempotent through a `defer` so a panic cannot leave the mutex held.
- `Agent.approvalMu` serializes user-facing prompts (permission approvals, `ask_user`), so a batch never stacks dialogs and the approval-boundary interruption drain runs once at a time.

The stream callback runs under one lock (`executeToolBatch`); result events are emitted by finalize in order.

### Completion-order notices

A batch of several calls emits `StreamEventToolFinished` (id + raw error flag, no content - redaction and the output guard run in finalize) the moment each call returns; a single-call turn emits nothing. tui2 parks the row as finished-with-result-pending (spinner stops, duration freezes, the later `ToolResult` attaches in place). Consumers that ignore the event (plain, pipe, WebUI, IM) keep marking rows from the result events.

### Stopping a batch

On cancel, retraction or halt, finalize classifies every call on its own: a call that already holds a result (ran, resolved during planning, or a dedup copy with a reusable twin) is processed and delivered; only calls that never started get `operation cancelled by user`. Filling "from the current index" would report an executed call as never run.

Cache hits are their own kind (`callCacheHit`): the common post-result block runs on them (redaction, prompt-injection guard, compression, dedup registry) minus the executed-only bookkeeping (`storeCommandResult`, checkout advisory, effect record). The command cache stores raw output, so this is what keeps a hit from replaying a secret.

## Semantics that differ from a serial loop

| Situation | Concurrent batch |
|---|---|
| a result carries `HaltAgent` (restart handover) | started calls finish and are collected, the wait wave is cancel-filled, the run still stops with the system note |
| mid-tool retraction | executing calls are cancelled through their contexts; started siblings may finish once; the run stops |
| run cancellation | started calls observe the context; the transcript stays balanced |
| two edits of one file in a batch | both run from the same disk state - the batch-conflict warning applies |

Identical read-only calls in one batch dedup: the twin reuses the first result and executes only if the first failed.

## Trade-offs

Tools sharing one session (the browser) may interleave when a model issues two actions on one tab in a turn; pre/post hooks and the shell checkpoint snapshot run under `toolExecMu` and serialize; the streaming speculative pre-execution (`parallel_tools.go`, max 3 read-only calls) is unchanged - it only decides how early a result is ready.

## Pins

`internal/agent/batch_concurrency_test.go`: overlap with ordered collection, serialized approvals, wait family after spawns, balanced transcript on cancellation, a completed call keeps its real result, dedup twin executes once, completion-order notices, a redacted non-executing command-cache hit, the yield closes exactly once. `internal/tui2/tool_finished_test.go`: parked row, finish notice without a start event renders nothing, result attaches in place, failed call reads "failed" at once. The serial "remaining calls never execute" expectations in `agent_test.go`, `halt_workdir_regression_test.go`, `zz_issue5520_test.go`, `zz_issue5842_midtool_test.go` are "at most once".

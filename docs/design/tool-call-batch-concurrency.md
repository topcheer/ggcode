# Concurrent tool-call batches

Status: implemented (2026-12-26, owner decision). Code: `internal/agent/batch_concurrency.go`,
`internal/agent/chat_tool_loop.go` (`runToolBatch`), the gate in `internal/agent/agent_tool.go`.

## Decision

Every tool call of one LLM turn runs **concurrently and unconditionally**. Strong models emit
several tool calls per turn and those calls rarely conflict, so the serial batch loop spent the
turn's wall clock on the sum of the calls. There is no concurrency cap and no read-only /
mutating classification any more - a batch of `read_file` x3, `run_command` (tests),
`web_fetch` and two `edit_file` calls all start together.

What does **not** change is the contract with the model: every result is collected and handed
back **in call order**, one `tool_result` per `tool_use`, so the transcript the next LLM turn
sees is byte-for-byte what the serial loop produced.

## How it works

`runToolBatch` has three stages:

| Stage | Goroutine | What |
|-------|-----------|------|
| plan | loop goroutine, call order | prechecks (ask_user quality gate, redacted-write block), memo / speculative / command-cache hits, in-turn dedup twins, the pre-executed results from streaming |
| execute | one goroutine per call | the permission gate and the tool; the wait family (`wait_agent`, `teammate_results`) forms a second wave so a `spawn_agent` earlier in the batch has run before the waits observe it |
| finalize | loop goroutine, call order | every post-result hook (caches, trackers, guard-zone watchers, output guard), the result block and the `ToolResult` stream event |

Two locks make the concurrent stage safe without touching the 2000-line tool seam:

- `Agent.toolExecMu` serializes the Agent-side bookkeeping around a call (crash-replay guard,
  hooks, checkpoints, latency tracker, caches). The tool's **own I/O runs outside the lock**:
  `safeExecute` and the file-write confirmation carry a `toolExecYield` in the context and
  release / reacquire the mutex around `t.Execute` and the diff prompt. A holder that gave up
  on the call (tool timeout) closes the yield so a tool goroutine that ignored cancellation
  never re-locks the mutex after the holder moved on.
- `Agent.approvalMu` serializes user-facing prompts: permission approvals and `ask_user`
  questionnaires take their turn, so a concurrent batch never stacks dialogs, and the
  approval-boundary interruption drain never runs twice at once.

The run's stream callback is invoked under one lock (`executeToolBatch`): the frontend never
sees two events at once, and the result events are emitted by the finalize stage in order.

### Completion-order marking for the UI

The processed results travel in call order, but a frontend should not keep a 50 ms `read_file`
spinning until a 2-minute `run_command` sibling ends. A batch of **several** calls therefore
emits a `StreamEventToolFinished` notice (id + raw error flag, **no content** - redaction and the
output guard run in finalize) the moment each call returns, i.e. in completion order; a
single-call turn emits nothing and keeps its historical event sequence. The TUI (`tui2`) parks
the row as *finished, result pending*: the spinner stops, the duration freezes, the body says
"waiting for result…", and the later `ToolResult` attaches to that row in place (the duration
measured at the return is kept). Consumers that do not know the event ignore it (plain, pipe,
WebUI, IM mirror): they keep marking rows with the result events in call order.

### Stopping a batch: per call, not per index

When the run is cancelled, retracted or halted, the finalize stage classifies **every call on its
own**: a call that already holds a result (it ran, was resolved during planning, or is a dedup
copy with a reusable twin) is processed and delivered like any other result; only calls that
never started get the balanced `operation cancelled by user` fill. The serial loop could fill
"from the current index" because nothing after it had run - under concurrency that would report
an executed call as never run (reviewer repro on #6336).

Cache hits are their own kind (`callCacheHit`): the common post-result block runs on them - redaction,
prompt-injection guard, compression, the dedup registry - minus the executed-only bookkeeping
(`storeCommandResult`, checkout advisory, effect record), exactly where the serial loop fell through.
Only the precheck short-circuits (ask_user quality gate, redacted write) skip the block. The
command cache stores the raw output, so this is what keeps a hit from replaying a secret.

The gate's `toolExecYield` is closed through a `defer` as well: `close` is idempotent, and a panic
in the tool seam (recovered upstream) must not leave `toolExecMu` locked for the session.

## Semantics that deliberately changed

| Situation | Serial loop | Concurrent batch |
|-----------|-------------|------------------|
| a result carries `HaltAgent` (restart handover, #5520) | the remaining calls never execute | the calls that already started finish and are collected; the wait wave is cancel-filled; the run still stops with the system note |
| mid-tool retraction (#5842) | the remaining calls never execute | the executing calls are cancelled through their contexts; started siblings may finish once; the run stops |
| run cancellation | the remaining calls never execute | started calls observe the context; the transcript stays balanced (one `tool_result` per `tool_use`) |
| two edits of the same file in one batch | second edit sees the first | both run from the same disk state - the existing batch-conflict warning still applies |

Identical read-only calls in one batch still dedup: the twin reuses the first result and only
executes itself if the first one failed.

## Known trade-offs

- Tools that share a single session (the browser tool) may interleave when a model issues two
  actions on the same tab in one turn; the model is told by the results.
- Pre/post hooks and the shell checkpoint snapshot run under `toolExecMu`, so they serialize
  across the batch (they are user-configured and short).
- The streaming speculative pre-execution (`parallel_tools.go`, max 3 read-only calls) is
  unchanged: it only decides how early a result is ready, the batch itself runs everything
  concurrently.

## Pins

`internal/agent/batch_concurrency_test.go`: overlap + ordered collection (3 probes, shared
concurrency counter, events and next-turn `tool_result` ids in call order), serialized approvals
(max one prompt in flight, three approved executions), wait family after the spawns (timing and
order), cancellation keeps the transcript balanced, a call that completed before the cancel
keeps its real result, dedup twin executes once, completion-order finish notices (three probes
finish fast/mid/slow: the notices come in that order, all before the first result; a single-call
turn emits none), a command-cache hit is redacted and does not execute, the yield close releases
exactly once. The serial
"remaining calls never execute" expectations in `agent_test.go`, `halt_workdir_regression_test.go`,
`regressions_tool_3_test.go` (section `from zz_issue5520_test.go`) and `regressions_tool_2_test.go` (section `regressions_tool_2_test.go` (section `regressions_tool_2_test.go` (section `from zz_issue5842_midtool_test.go`))) became "at most once", and the #5520
pin now checks that the sibling which ran with the halt keeps its real result.
`internal/tui2/tool_finished_test.go`: a parked row stops spinning with a frozen duration and
the pending placeholder, a finish notice without a start event renders nothing, the result
attaches in place (no second row, duration kept), a failed call reads "failed" at once.

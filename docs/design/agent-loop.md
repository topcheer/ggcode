# Agent Loop

`internal/agent`: the tool-calling loop and its deterministic layers.

```
user message -> build system prompt -> LLM call -> parse tool calls ->
execute tools (permission checks) -> feed results back -> repeat
```

- `agent.go` - `Agent`, `RunStream` / `RunStreamWithContent`, provider orchestration, rate-limit retry (`provider/rate_limit.go`: remaining quota <=10% emits `[rate limit] Quota nearly exhausted...` once until a healthy reading re-arms).
- `agent_tool.go` - tool execution (`executeToolWithTimeout`, `toolsWithoutTimeout`), diff confirmation, pre/post hooks.
- `agent_autopilot.go` + `autopilot_strategist.go` - cruise mode. When the model ends a turn with an open goal, the strategist (an auxiliary LLM call, at most `maxAutopilotStrategistCalls` = 100 per run) injects the next instruction, declares completion (`<GOAL_ACHIEVED/>`: clears the goal, ends the run, books the async post-run verification when code changed) or an external wait (`<WAITING_FOR_EXTERNAL/>` + one-line reason: ends the run, keeps the goal, emits `[Strategist: waiting for external state - <reason>]` and a resume hint; completion wins when both markers appear; a marker counts only at the start of a line). The model can end the run itself with `complete_goal` (clears the goal) or `wait_for_external` (parks it), registered next to `set_goal` (`agentruntime.RegisterSetGoalTool`); both are refused outside cruise mode, and both end a cruise-mode run that has no open goal (a scheduled run without `set_goal`, or a second call): nothing is cleared or parked, the reply says so, and the announcement reads `[Run ended (declared with complete_goal; no autopilot goal was open). ...]`. The tool call does not stop the loop; the run ends at the model's next turn without tool calls, where `handleNoToolResponse` consumes the pending end before the strategist runs; a mode switch drops the pending end with the goal. No deterministic "no progress" termination (`no_progress_streak` is a statistic). Long waits leave the session: `sleep` is for polls (<=60 s, cap 3 min); `cron_create(one_shot=true, after="3m", ...)` (`Scheduler.CreateOneShotAt`) re-checks later.
- `agent_compact.go`, `agent_precompact.go` - compaction (`context-management.md`, `background-precompact-design.md`); `agent_prompt_inject.go` - prompt assembly and turn-context routes (`prompt-prefix-cache.md`).

## Deterministic optimization layers (no LLM calls)

| Layer | File | Purpose |
|---|---|---|
| Speculative execution | `speculate.go` | bigram prediction and pre-execution of likely next read-only tools |
| Tool memoization | `memoize.go` | LRU cache of read-only results with mtime/TTL invalidation |
| Parallel pre-execution | `parallel_tools.go` | a batch's read-only calls pre-executed concurrently (`parallelMaxConcurrent` = 3) |
| Concurrent batches | `batch_concurrency.go` | every call of a batch concurrently, results in call order (`tool-call-batch-concurrency.md`) |
| Tool output guard | `tool_output_guard.go` | fill-level truncation (`context-management.md`) |
| Exit code intelligence | `internal/tool/exit_code_intel.go` | signal exit codes (137 OOM, 139 segfault, 134 abort) become hints on command failures |
| Pre-compaction flush | `agent_preflush.go` + `internal/memory/preflush.go` | constraint-line facts to the `compaction-facts` memory key before a summary folds them |
| Command caching | `command_cache.go` | deterministic build/test result caching |

Reasoning effort is the user's (`high` default, `/effort` or `reasoning_effort`); no per-turn adapter.

## Trajectory statistics and bounded advisories

`overseer.go` (every 12 iterations: spam 6, read-only stall 15, stuck file 4, drift 20; research mode 40 / 15 / 50); `repetition_tracker.go` (failed-edit clusters per file, 3 / 5 / 7); `confidence.go` (success and failure counts, edit success, tool and file diversity, error clusters, last-turn logprob); `error_budget.go` (SLO 0.85 over a 20-call window, statistic only - `docs/guide/agent-quality.md`); `chat_response_processing.go` empty-turn guard (no text, tool call or non-thinking block -> nudge, 3 in a row abort; "empty" ignores `OutputTokens`, truncated turns keep the continuation, policy-blocked ones are fatal); `tool_latency.go` (20-sample baseline per tool, outlier warning, feeds the adaptive timeout); `tool_call_budget.go` (opt-in cap via `tool_call_budget` config or `max_tool_calls` spawn; no default, nothing injected). Mid-run reminders go through `appendGuidance` / `injectGuidance` under a per-turn budget (`guidance-injection-trim.md`).

## Tool reliability and learning

`tool/arg_coercion.go` (string->int/bool fixes, missing-required detection); `tool/enum_correction.go` (near-miss enum values); `tool/schema_validation.go` (enum, bounds, length, unknown parameters stripped - `schema-validation.md`); `transient_retry.go` (idempotent read-only tools: 2 retries, 200 ms / 400 ms, 8 per run); `adaptive_timeout.go` (`adaptive-timeout.md`); `export_guard.go` (breaking changes to exported Go symbols vs git HEAD, once per file per run); `internal/provider/jsonrepair.go` (`tool-argument-json-repair.md`). Learning: `ratchet.go` (unmatched errors from a failed verification are generalized into rules and matched against later verify results, `verify.go`), `verify_hint.go` (which edits and build runs happened this run), `reflection.go` (run-level self-assessment).

## Pre-completion gates

`todo_check.go` (unfinished todos get reminders); `fulfillment_gate.go` (zero-LLM check that the work matches the request; once per run); `verify.go` (build/test command chosen from the build system or by an LLM call when ambiguous, auto-repair on failure, `asyncVerify` lints after a pass); `goal_finish_gate.go` (fresh (<=7 d) `in_progress` goal-graph leaves must be closed); `diff_summary_gate.go` (`diff-summary-gate.md`); `reverify_escalation.go` (`reverify-escalation.md`).

## Budgets and sampling

`message_validation.go` repairs message lists before a request; `context/budget.go` breaks token usage down by category; `metrics/summary.go` computes per-call TPS. Per-session budgets `session_token_budget`, `session_time_budget`, `session_cost_limit_usd` (`session_token_budget.go`, `session_time_budget.go`, `session_cost_limit.go`) arm the `sessionBudgetStop` gate at 100% and end the run with a summary; the 80% / 95% rungs are bookkeeping only. `SamplingConfigProvider` (`internal/provider/provider.go`) exposes `SetTemperature` / `SetTopP`; the values come from the user's config or slash command.

# Agent Loop Design

This document describes the core agent loop and its deterministic optimization layers.

## Core Loop

The agent loop lives in `internal/agent/agent.go` and follows the standard tool-calling agent pattern:

```
user message → build system prompt → LLM call → parse tool calls →
execute tools (with permission checks) → inject guidance → feed results back → repeat
```

Key files:

- `agent.go` — `Agent` struct, `RunStream`/`RunStreamWithContent`, provider orchestration, rate-limit awareness.
- `agent_tool.go` — tool execution, diff confirmation, pre/post hooks.
- `agent_autopilot.go` — autopilot continuation and goal-directed execution. When the model ends its turn with a goal still active, the strategist (`autopilot_strategist.go`, an auxiliary LLM call) either injects the next instruction, declares the goal achieved (`<GOAL_ACHIEVED/>`), or declares an external wait (`<WAITING_FOR_EXTERNAL/>` plus a one-line reason; the marker counts only when it starts a line - a guidance that quotes or negates it mid-sentence is guidance). Completion clears the goal and ends the run; an external wait ends the run cleanly while keeping the goal open, emits the short `[Strategist: waiting for external state - <reason>]` system message followed by a resume hint (the goal resumes on the next user message or a scheduled cron), and injects no guidance — the next cron/user-triggered run resumes the same goal. Completion wins when both markers appear. The agent can end the session itself, deterministically, with two tools registered next to `set_goal` (`agentruntime.RegisterSetGoalTool`): `complete_goal` clears the goal and `wait_for_external` parks it. Both also end a cruise-mode run that has no open goal - a scheduled cron run that never called `set_goal`, or a second call after the first one cleared the goal: nothing is cleared or parked, the reply says so, and the announcement reads `[Run ended (declared with complete_goal; no autopilot goal was open). ...]` rather than claiming a goal was achieved (a cron-driven loop used to show a red `complete_goal: no autopilot goal is open` on every quiet run). The tool call itself does not stop the loop (its result must reach the model); the run ends at the model's next turn without tool calls, where `handleNoToolResponse` consumes the pending end before the strategist is consulted - so neither path spends a strategist call - and a mode switch drops the pending end with the goal. `complete_goal` books the same async post-run verification the strategist's completion gets when code changed. There is no deterministic termination on "no progress": the former "3 consecutive no-progress rounds -> terminate" gate was removed — the AI decides when to stop (strategist completion or wait, the model's own end of turn, or the user cancelling). The no-progress streak is still surfaced as a status statistic (`no_progress_streak`). The only remaining bound is the per-run strategist call budget (`maxAutopilotStrategistCalls` = 100): once reached, the model gets one continuation and its next end of turn ends the run. Long external waits are routed out of the session: `sleep` is only for short polls (≤60s; its result text carries the hint), while `cron_create` accepts `after`/`after_seconds` for a durable one-shot (`Scheduler.CreateOneShotAt`) that fires once and self-deletes — `cron_create(one_shot=true, after="3m", prompt="...")` is the intended way to re-check CI/review/tests later.
- `agent_compact.go` — reactive compaction, context budget analysis, fallback checkpoints.
- `agent_precompact.go` — background precompact: an LLM summary started near the context limit and applied when it has finished.
- `agent_prompt_inject.go` — dynamic system prompt injection (lanchat peers, playbook hints).

## Performance Optimization Stack

All optimization layers are deterministic and run in-process without extra LLM calls:

| Layer | File | Purpose |
|-------|------|---------|
| Speculative execution | `speculate.go` | Bigram-based prediction and pre-execution of likely next read-only tools (PASTE-inspired) |
| Tool memoization | `memoize.go` | LRU cache for read-only tool results with mtime/TTL invalidation (ToolCaching-inspired) |
| Parallel pre-execution | `parallel_tools.go` | Pre-execute read-only tools from a batch concurrently (`parallelMaxConcurrent` = 3) |
| Concurrent batches | `batch_concurrency.go` | Execute every tool call of a batch concurrently (plan / execute / finalize; results in call order, user prompts serialized) - `docs/design/tool-call-batch-concurrency.md` |
| Tool output guard | `tool_output_guard.go` | Progressive output truncation by context fill level |
| Exit code intelligence | `internal/tool/exit_code_intel.go` | Translates signal-based exit codes (137=OOM, 139=segfault, 134=abort, etc.) into diagnostic hints appended to `run_command` / background job failures |
| Pre-compaction memory flush | `agent_preflush.go` + `internal/memory/preflush.go` | Persist constraint-line facts to the `compaction-facts` project memory key BEFORE summarization folds the slice (idempotent, deterministic; survives compaction chains) |
| Reasoning effort | (no module — the adaptive effort switcher was removed) | The effort is the user's: `high` by default, changed only by `/effort` or `reasoning_effort`; a per-turn adapter cost a cold full-prefix request per silent switch |
| Command caching | `command_cache.go` | Deterministic build/test command result caching |

## Trajectory Monitoring

The loop tracks its own trajectory as statistics and a few bounded advisories; the broad guidance-injector layer was removed (the AI decides when to stop retrying or re-planning):

| Monitor | File | Purpose |
|---------|------|---------|
| Overseer | `overseer.go` | Every 12 iterations checks spam (6), read-only stall (15), stuck file (4) and drift (20); research mode relaxes to stall 40 / spam 15 / drift 50 |
| Repetition tracker | `repetition_tracker.go` | Failed-edit clusters on the same file (soft 3 / hard 5 / escalation 7) feed the other gates' statistics |
| Confidence | `confidence.go` | Trajectory confidence state (success/failure counts, edit success, tool/file diversity, error clusters, last-turn logprob) exposed as a statistic |
| Error budget | `error_budget.go` | SLO success-rate statistic (SLO 0.85) over a 20-call sliding window; burn-rate steering injections were removed, see `docs/guide/agent-quality.md` |
| Empty-turn guard | `chat_response_processing.go` | A turn that produced nothing visible (no text, no tool call, no non-thinking block) is retried with an explicit nudge - 3 in a row abort the run with a visible error. "Empty" is deliberately not tied to `OutputTokens == 0`: reasoning models bill their thinking as output tokens, and a reasoning-only turn used to slip past the guard and end the run silently right after a tool result. Truncated empty turns keep the truncation continuation; policy-blocked ones stay fatal. |
| Latency tracker | `tool_latency.go` | Per-tool latency baseline (20 samples) and slow-tool outlier detection, consumed by the adaptive timeout |
| Tool call budget | `tool_call_budget.go` | Opt-in per-run cap on actual tool invocations, armed only by an explicit `tool_call_budget` (config) or `max_tool_calls` (spawn). No default cap and nothing injected into the conversation; session budgets (below) are separate. |

## Tool Reliability

| Layer | File | Purpose |
|-------|------|---------|
| Argument coercion | `tool/arg_coercion.go` | Schema-aware type coercion: fixes string→int/bool mismatches from weak models before unmarshalling fails; also catches missing required fields |
| Enum value correction | `tool/enum_correction.go` | Auto-corrects near-miss enum values before validation |
| Schema constraint validation | `tool/schema_validation.go` | Validates enum values, numeric bounds and string length constraints; strips parameters not declared in the tool's JSON schema |
| Transient retry | `transient_retry.go` | Automatic retry of idempotent read-only tools on transient errors (LSP timeout, network blips). Max 2 retries with 200ms/400ms backoff, 8 retries per run. |
| Adaptive timeout | `adaptive_timeout.go` | Per-tool-category default (edit 30s; file I/O / search / LSP / git 60s; web / MCP 120s; browser 3m; unknown tools 2m; `llm_call` 10m), replaced by 5x the tool's mean latency once 3 samples exist, clamped to [10s, 5m] and never below the category default - `docs/design/adaptive-timeout.md` |
| Export guard | `export_guard.go` | Detects breaking changes to exported Go symbols (removed functions, changed signatures) by comparing against git HEAD. Fires once per file per run. |

## Failure Learning

| Layer | File | Purpose |
|-------|------|---------|
| Ratchet | `ratchet.go` | Rule store of learned verify-error patterns: unmatched build/test errors from a failed verification are generalized into rules (`verify.go`), and later verify results are matched against them so only new error shapes reach the model |
| Post-edit verify state | `verify_hint.go` | Tracks source edits and build/test runs of the current run to decide when the verification prompt is due |
| Reflection | `reflection.go` | Run-level self-assessment and insight recording |

## Pre-Completion Verification

Before the agent returns (no more tool calls), several gates check that the work is actually done:

| Gate | File | Purpose |
|------|------|---------|
| Incomplete todo check | `todo_check.go` | Detects unfinished todo items and injects reminders |
| Fulfillment gate | `fulfillment_gate.go` | Zero-LLM-cost heuristic that verifies the agent's actual work matches the user's request (action-but-no-changes, wrong-file detection, multi-part coverage gaps). Fires at most once per run. |
| Verify | `verify.go` | Build/test verification (command chosen from the detected build system, or by an LLM call when ambiguous) with auto-repair on failure; `asyncVerify` runs the lint check after a successful build |
| Goal finish gate | `goal_finish_gate.go` | Fire-once check of the agent's own goal-graph tree before completion is declared: fresh (≤7d) `in_progress` leaves get an advisory demanding done/dropped closure - long-horizon premature-completion guard |

## Reliability

- `message_validation.go` — validates and repairs LLM message lists before sending to the provider.
- `context/budget.go` — context budget analyzer: breaks down token usage by category (system, history, tools) for diagnostics.
- `metrics/summary.go` — per-LLM-call TPS calculation with simple averaging across calls.
- `provider/rate_limit.go` — captures rate-limit headers from Anthropic/OpenAI responses. When the tracker reports critical remaining quota (≤10%), the stream-done branch emits an edge-triggered `StreamEventSystem` warning (`[rate limit] Quota nearly exhausted...`, `stream_chat.go`) so TUI/desktop/IM users are informed before a 429 interrupts the run; the latch re-arms once a healthy reading arrives.
- `session_token_budget.go` / `session_time_budget.go` / `session_cost_limit.go` — per-session budgets (`session_token_budget`, `session_time_budget`, `session_cost_limit_usd` in config), armed only when configured: each arms the `sessionBudgetStop` hard gate at 100% and the run ends with a user-facing summary. The 80%/95% guidance messages are no longer injected into the conversation; the ladder bookkeeping stays for the stop gate and the usage stats.

See also `docs/design/context-management.md` for context management details.

## Provider Sampling Control

The `SamplingConfigProvider` interface (`internal/provider/provider.go`) exposes `SetTemperature`/`SetTopP` to the providers that support these inference parameters (Anthropic, Gemini, OpenAI-compatible). The values come from the user's config or slash command; there is no per-turn adaptive sampling controller any more.

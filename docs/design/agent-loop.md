# Agent Loop Design

This document describes the core agent loop and its deterministic optimization layers.

## Core Loop

The agent loop lives in `internal/agent/agent.go` and follows the standard tool-calling agent pattern:

```
user message → build system prompt → LLM call → parse tool calls →
execute tools (with permission checks) → inject guidance → feed results back → repeat
```

Key files:

- `agent.go` — `Agent` struct, `Run`/`RunStream`, provider orchestration, rate-limit awareness.
- `agent_tool.go` — tool execution, diff confirmation, pre/post hooks.
- `agent_autopilot.go` — autopilot continuation and goal-directed execution. When the model ends its turn with a goal still active, the strategist (`autopilot_strategist.go`, an auxiliary LLM call) either injects the next instruction, declares the goal achieved (`<GOAL_ACHIEVED/>`), or declares an external wait (`<WAITING_FOR_EXTERNAL/>` plus a one-line reason; the marker counts only when it starts a line - a guidance that quotes or negates it mid-sentence is guidance). Completion clears the goal and ends the run; an external wait ends the run cleanly while keeping the goal open, emits the short `[Strategist: waiting for external state - <reason>]` system message followed by a resume hint (the goal resumes on the next user message or a scheduled cron), and injects no guidance — the next cron/user-triggered run resumes the same goal. Completion wins when both markers appear. The agent can end the session itself, deterministically, with two tools registered next to `set_goal` (`agentruntime.RegisterSetGoalTool`): `complete_goal` clears the goal and `wait_for_external` parks it. Both also end a cruise-mode run that has no open goal - a scheduled cron run that never called `set_goal`, or a second call after the first one cleared the goal: nothing is cleared or parked, the reply says so, and the announcement reads `[Run ended (declared with complete_goal; no autopilot goal was open). ...]` rather than claiming a goal was achieved (a cron-driven loop used to show a red `complete_goal: no autopilot goal is open` on every quiet run). The tool call itself does not stop the loop (its result must reach the model); the run ends at the model's next turn without tool calls, where `handleNoToolResponse` consumes the pending end before the strategist is consulted - so neither path spends a strategist call - and a mode switch drops the pending end with the goal. `complete_goal` books the same async post-run verification the strategist's completion gets when code changed. There is no deterministic termination on "no progress": the former "3 consecutive no-progress rounds -> terminate" gate was removed — the AI decides when to stop (strategist completion or wait, the model's own end of turn, or the user cancelling). The no-progress streak is still surfaced as a status statistic (`no_progress_streak`). The only remaining bound is the per-run strategist call budget (100): once reached, the model gets one continuation and its next end of turn ends the run. Long external waits are routed out of the session: `sleep` is only for short polls (≤60s; its ≥60s result carries a hint), while `cron_create` accepts `after`/`after_seconds` for a durable one-shot (`Scheduler.CreateOneShotAt`) that fires once and self-deletes — `cron_create(one_shot=true, after="3m", prompt="...")` is the intended way to re-check CI/review/tests later.
- `agent_compact.go` — reactive compaction, context budget analysis, fallback checkpoints.
- `agent_precompact.go` — background precompact: an LLM summary started near the context limit and applied when it has finished.
- `agent_prompt_inject.go` — dynamic system prompt injection (lanchat peers, playbook hints).

## Performance Optimization Stack

All optimization layers are deterministic and run in-process without extra LLM calls:

| Layer | File | Purpose |
|-------|------|---------|
| Speculative execution | `speculate.go` | Bigram-based prediction and pre-execution of likely next read-only tools (PASTE-inspired) |
| Tool memoization | `memoize.go` | LRU cache for read-only tool results with mtime/TTL invalidation (ToolCaching-inspired) |
| Parallel pre-execution | `parallel_tools.go` | Execute read-only tools from a batch concurrently (max 3) |
| Concurrent batches | `batch_concurrency.go` | Execute every tool call of a batch concurrently (plan / execute / finalize; results in call order, user prompts serialized) - `docs/design/tool-call-batch-concurrency.md` |
| Dynamic tool pruning | `tool/relevance.go` | Filter low-relevance MCP tools when total tool count >30, using BM25 relevance scoring (RAG-MCP-inspired) |
| Tool output guard | `tool_output_guard.go` | Progressive output truncation by context fill level |
| Exit code intelligence | `exit_code_intel.go` | Translates signal-based exit codes (137=OOM, 139=segfault, 134=abort, etc.) into actionable diagnostic hints appended to command failure messages |
| Pre-compaction memory flush | `agent_preflush.go` + `internal/memory/preflush.go` | Persist constraint-line facts to the `compaction-facts` project memory key BEFORE summarization folds the slice (idempotent, deterministic; survives compaction chains) |
| Reasoning effort | (no module — `adaptive_effort.go` removed) | The effort is the user's: `high` by default, changed only by `/effort` or `reasoning_effort`; the former per-turn adapter cost a cold full-prefix request per silent switch |
| Adaptive sampling | `adaptive_sampling.go` | Per-turn temperature adaptation based on task phase: low for edits/errors, higher for exploration/creative |
| Command caching | `command_cache.go` | Deterministic build/test command result caching |
| Prompt cache keepalive | `cache_keepalive.go` | Anthropic prompt-cache warming pings during idle (saves ~83K tokens on resume) |

## Trajectory Monitoring

The loop monitors its own trajectory and injects guidance when patterns look pathological:

| Monitor | File | Purpose |
|---------|------|---------|
| Loop detector | `loop_detect.go` | Exact duplicate calls and progressive error streak (4/7/10) |
| Overseer | `overseer.go` | Spam, read-only stall, stuck file, error escalation, drift (20/40/60 iterations) |
| Repetition tracker | `repetition_tracker.go` | Semantic-level failed-edit clusters on the same file |
| Confidence scorer | `confidence.go` | Holistic 6-signal trajectory confidence score (HTC-inspired) |
| Error budget | `error_budget.go` | SLO success-rate statistic over a 20-call sliding window (burn rate only; the fast-burn / "BUDGET EXHAUSTED" steering injections and the counter-driven confidence / cross-detector-consensus interventions were removed - the AI decides when to stop retrying, see `docs/guide/error-budget.md`) |
| Budget guard | `budget_guard.go` | Per-step token cost trend monitoring (BAGEN-inspired) |
| Error classifier | `error_classifier.go` | Type-specific guidance on first error (10 categories, AgentDebug-inspired) |
| Scope drift | `scope_drift.go` | Semantic scope creep detection via file-diversity tracking |
| Empty search spiral | `empty_search.go` | Detects futile search patterns and injects alternative strategies |
| Recurring error | `recurring_error.go` | Recurring build/test error fingerprint detection across edit cycles |
| Empty-turn guard | `chat_response_processing.go` | A turn that produced nothing visible (no text, no tool call, no non-thinking block) is retried with an explicit nudge - 3 in a row abort the run with a visible error. "Empty" is deliberately not tied to `OutputTokens == 0`: reasoning models bill their thinking as output tokens, and a reasoning-only turn (1.1K chars of thought, then `finish_reason=stop` with empty content) used to slip past the guard and end the run silently right after a tool result (2026-11-30). Truncated empty turns keep the truncation continuation; policy-blocked ones stay fatal. |
| Unread edit guard | `unread_edit.go` | Warns when editing files that haven't been read first |
| Edit fail recovery | `edit_fail_recovery.go` | Consecutive edit failure recovery guidance |
| Todo staleness | `todo_staleness.go` | Mid-run stale todo detection (plan abandonment awareness) |
| Latency tracker | `latency_tracker.go` | Per-tool latency baseline and slow-tool outlier detection |
| Tool call budget | `tool_call_budget.go` | Opt-in per-run cap on actual tool invocations, armed only by an explicit `tool_call_budget` (config) or `max_tool_calls` (spawn). No default cap and nothing injected into the conversation: the former derived default (500 calls / maxIter×8) and the 80%/95% "[tool budget]" steering messages were removed because they made the model wind down productive work early. Session cost budgets (token / cost / wall-clock) are separate. |

## Tool Reliability

| Layer | File | Purpose |
|-------|------|---------|
| Argument coercion | `tool/arg_coercion.go` | Schema-aware type coercion: fixes string→int/bool mismatches from weak models before unmarshalling fails |
| Enum value correction | `tool/enum_correction.go` | Auto-corrects near-miss enum values (case mismatch, typos within edit distance 2) before validation. Unambiguous fixes are applied silently; ambiguous cases get "Did you mean?" suggestions in the error message. |
| Required param validation | `tool/arg_coercion.go` | Catches missing required fields before tool execution, giving the model a precise error message |
| Schema constraint validation | `tool/schema_validation.go` | Validates enum values, numeric bounds (min/max/exclusive), and string length constraints before execution |
| Unknown param stripping | `tool/schema_validation.go` | Removes hallucinated parameters not declared in the tool's JSON schema |
| Transient retry | `transient_retry.go` | Automatic retry of idempotent read-only tools on transient errors (LSP timeout, network blips). Max 2 retries with 200ms/400ms backoff, 8 total per run. |
| Adaptive timeout | `adaptive_timeout.go` | Per-tool category-based timeout that adapts to observed latency. Replaces flat 5-min default with sensible bounds (30-180s per category) and latency-derived computation. |
| Export guard | `export_guard.go` | Detects breaking changes to exported Go symbols (removed functions, changed signatures) by comparing against git HEAD. Fires once per file per run. |

## Failure Learning

| Layer | File | Purpose |
|-------|------|---------|
| Ratchet | `ratchet.go` | Learned error rules matched proactively before execution (the reactive result-injection channel, `ratchet_reactive.go`, was removed with the advisory-gate sweep; the RuleStore data layer remains) |
| Verify hint | `verify_hint.go` | Post-edit build reminders with smart reset on verify commands |
| Playbook | `playbook.go` | Strategy pattern learning from successful runs (ACE-inspired) |
| Reflection | `reflection.go` | Run-level self-assessment and insight recording |

## Pre-Completion Verification

Before the agent returns (no more tool calls), multiple gates check that the work is actually done:

| Gate | File | Purpose |
|------|------|---------|
| Incomplete todo check | `todo_check.go` | Detects unfinished todo items and injects reminders; the staleness companion (`todo_staleness.go`) caps reminders per continuous ignore-window and resets the budget on every todo_write (#4855) |
| Fulfillment gate | `fulfillment_gate.go` | Zero-LLM-cost heuristic that verifies the agent's actual work matches the user's request. Detects: action-but-no-changes, wrong-file detection, multi-part coverage gaps. Fires at most once per run. |
| Complexity gate | `complexity_gate.go` | Post-completion code quality check: runs codehealth.Analyze on edited Go files after build passes, flags functions with complexity >= 15, length > 80, or nesting > 5. Advisory only. |
| Sync verify | `verify.go` | Build/test verification with auto-repair on failure |
| Goal finish gate | `goal_finish_gate.go` | Fire-once check of the agent's own goal-graph tree before completion is declared: fresh (≤7d) `in_progress` leaves get an advisory demanding done/dropped closure - long-horizon premature-completion guard (Anthropic failure mode 2). |
| Async verify | `verify.go` | Background lint check after successful build |

## Reliability

- `message_validation.go` — validates and repairs LLM message lists before sending to the provider.
- `context/budget.go` — context budget analyzer: breaks down token usage by category (system, history, tools) for diagnostics.
- `metrics/summary.go` — per-LLM-call TPS calculation with simple averaging across calls.
- `provider/rate_limit.go` — captures rate-limit headers from Anthropic/OpenAI responses for proactive quota awareness. When the tracker reports critical remaining quota (≤10%), the agent loop's streamDone branch emits an edge-triggered `StreamEventSystem` warning (`[rate limit] Quota nearly exhausted...`) so TUI/desktop/IM users are informed *before* a 429 interrupts the run (#3965); the latch re-arms once a healthy reading arrives.
- `session_token_limit.go` / `session_time_limit.go` / `session_cost_limit.go` — per-session budget triple (tokens / wall-clock / USD), armed only when configured: each arms the `sessionBudgetStop` hard gate at 100% (#3945 semantics, cost wired in #3959) and the run ends with a user-facing summary. The former 80%/95% guidance messages are no longer injected into the conversation (they made the model wind down productive work early); the ladder bookkeeping stays for the stop gate and the usage stats.

See also `docs/design/context-management.md` for context management details.

## Provider Sampling Control

The `SamplingConfigProvider` interface (`internal/provider/provider.go`) exposes `SetTemperature`/`SetTopP` to all providers that support these inference parameters. The adaptive sampling controller (`adaptive_sampling.go`) uses this interface to dynamically adjust temperature per LLM turn based on the agent's current task phase:

| Phase | Temperature | Trigger |
|-------|------------|----------|
| Exploration | 0.4 | >50% read-only tools in window |
| Code editing | 0.1 | File edits in recent history |
| Error recovery | 0.0 | 2+ consecutive tool errors |
| Creative | 0.5 | git_commit / docs writing |

The controller is dormant when the user explicitly sets temperature via config or slash command. It applies temperature for exactly one LLM turn then restores the previous value (the ephemeral pattern the removed adaptive effort switcher used as well). See `docs/design/adaptive-sampling.md` for full design details.

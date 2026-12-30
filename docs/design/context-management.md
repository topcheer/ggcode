# Context Management

`internal/context/manager.go` (`ContextManager`, imported as `ctxpkg`): stores `provider.Message` records, estimates tokens, compacts with an LLM summary.

## Manager API

`Add(msg)`, `TokenCount()`, `MessagesAndTokenCount()`, `RecordUsage(usage)` (calibrates the estimate against provider usage), `Summarize(ctx, prov)`, `CheckAndSummarize(ctx, prov)`, `ReconcileToolCalls()` (every `tool_use` gets its `tool_result`), `buildPostCompactState(msgs)`, `CompactGain()`, `ApplyCompactResult(snapshot, result)`. Token estimation: `tokenizer.go` `EstimateTokens` (`len/4` for ASCII, adjusted for CJK and code), self-calibrated per session by `TokenCalibrator`.

## Compaction pipeline

1. **Background precompact** (`agent_precompact.go`, see `background-precompact-design.md`): scheduled when `TokenCount() >= AutoCompactThreshold()`; 6 s start delay, 180 s timeout; the result is applied at the top of the next loop iteration (`consumeReadyPreCompact`) or first in the prompt-too-long retry.
2. **Reactive compact, prompt-too-long only** (`agent_compact.go`, `tryReactiveCompact`): applies a finished precompact result if there is one, else runs a synchronous summary, and only if that is unavailable or leaves the context over the prompt budget drops the oldest conversation groups (`compactLocallyForSendBudget`, the last resort) before retrying.

Nothing else shrinks the context: no pre-send truncation, no mechanical fold. Anything that rewrites mid-history invalidates the provider prompt cache for the whole history (`prompt-prefix-cache.md`); the LLM summary is the only thing that shrinks a near-limit context.

### What stays verbatim (`buildSummaryPlan`)

The newest whole interaction groups (a user turn plus everything up to the next user turn) that fit in `maxRecentGroupTokenRatio` (15%) of the window, never more than half of the conversation; the newest group always survives. When that group alone exceeds the budget it is cut inside: the opening user turn and the newest part that fits stay, the middle goes to the summary, and the cut lands only on an assistant message with no tool call awaiting a result. `CompactGain()` is the summarized part minus the summary budget; `maybeAutoCompact` skips while it is `<= 0`.

### Summary generation (`Summarize`)

All paths (`/compact`, reactive, background) use `Agent.SummarizationProvider()` (the `aux_model` when configured). Payload caps (`buildSummaryPayload`): tool results 500 chars, tool inputs 300, text 4K (user) / 3K (assistant) / 2K (other); the head (500 chars) of every user message is kept verbatim as a preamble. Payloads over ~12K tokens are cut at message boundaries into up to 4 equal blocks summarized concurrently (`summarize_pcc.go`); requests are streamed (`chatTextStream`) because some gateways reject long non-streamed requests. Phase timings land in the `[ctx]` debug log.

## Thresholds

- `AutoCompactThreshold()` = `contextWindow - outputReserve`; the reserve defaults to 10% of the window (capped at 25%); for swarm teammates `teammate_early_compact_ratio` (default 0.70) lowers the trigger.
- `PromptBudget()` = `contextWindow - outputReserve - safetyMargin` (5%): the line the prompt-too-long retry cuts down to; nothing acts on it before a request.

## Output guard (`internal/agent/tool_output_guard.go`)

Non-error tool outputs are truncated by fill ratio `TokenCount() / AutoCompactThreshold()`: <50% none; 50-65% 40 KB; 65-75% 20 KB; 75%+ 10 KB, head + tail preserved. Error results are never truncated (`chat_tool_loop.go`).

## Post-compaction state

`buildPostCompactState` keeps the 5 most recent file paths and the todo summary; user constraint sentences survive only through the summary text (constraint-line facts are flushed to the `compaction-facts` memory key beforehand, `agent_preflush.go`). The `[Session State Note - refreshed after compaction]` system message is injected after every compaction; `Agent.renderPostCompactNote` renders the open autopilot goal, then the task-board digest.

## System prompt sections (`internal/agentruntime/section_collector.go`)

| Section | Source | Policy |
|---|---|---|
| Project layout | directory walk (depth 2, 60 entries; tracked paths only in a git work tree) | frozen for the process (6 h) |
| Project profile, project commands, toolchain, package symbols, dependencies | marker files / source tree | frozen for the process |
| Repo state (HEAD, uncommitted files) | `git rev-parse`, `git status --short` (20 lines) | live, change-gated tail section (`agentruntime.RepoStateTurnSection`) |

The collector refreshes every 10 s (30 s idle; the first refresh has an 800 ms budget); the git pass runs under `repoStateTimeout` (2 s HEAD + the modified-files pass) and fails silently. One-shot prompts (sub-agents, pipe) embed `## Modified files` and `## Repo HEAD` as built.

### Harness state never reaches a review surface

`.ggcode/` state (`util.IsHarnessStatePath`) is dropped from the modified-files window, the self-review diff summary (`diff_summary_gate.go`), the adversarial evaluator diff (`evaluator.go`) and `review_changes` (pathspec `util.HarnessStateExcludePathspec`); explicit `git_status` / `git_diff` are untouched.

## Storage

Messages persist as JSONL under `~/.ggcode/sessions/`; the manager is in-memory and is restored from the session store on resume.

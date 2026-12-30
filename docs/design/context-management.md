# Context Management Design

This document describes how ggcode manages conversation context, token budgets, and compaction.

## Context Manager

`internal/context/manager.go` implements `ContextManager` (imported as `ctxpkg` to avoid shadowing the standard `context` package). It stores `provider.Message` records, tracks estimated token usage, and performs LLM-based compaction.

Key responsibilities:

- `Add(msg)` — append a message to the conversation.
- `TokenCount()` / `MessagesAndTokenCount()` — return current token estimate and messages.
- `RecordUsage(usage)` — calibrate token estimates against real provider usage.
- `Summarize(ctx, prov)` — LLM-based summarization of older conversation turns.
- `CheckAndSummarize(ctx, prov)` — check threshold and summarize if needed.
- `ReconcileToolCalls()` — ensure every `tool_use` has a matching `tool_result`.
- `buildPostCompactState(msgs)` — build a short post-compact state string (recent files + todo summary).

## Token Estimation

`internal/context/tokenizer.go` provides `EstimateTokens(text string)` using a heuristic `len(text)/4` for ASCII, adjusted for CJK and code. `TokenCalibrator` (if present) uses `RecordUsage` feedback to self-calibrate the ratio per session.

## Compaction Pipeline

When context fills up, this is the whole pipeline:

1. **Background precompact** — `agent_precompact.go` starts an LLM summarization in a background goroutine with a 6-second delay and 180-second timeout. It triggers when the token count reaches the precompact threshold (see [Compaction Threshold](#compaction-threshold)). The result is applied at the next run boundary, or before the next request of a long run once it has finished — `conversation_loop.go` calls `consumeReadyPreCompact` at the top of every iteration.
2. **Reactive compact — prompt-too-long only** — when the provider rejects a request, `agent_compact.go` (`tryReactiveCompact`) applies a finished precompact result if there is one, otherwise runs a synchronous summarization, and only if that is unavailable or leaves the context over the prompt budget drops the oldest conversation groups (`compactLocallyForSendBudget`, the last resort) before retrying.

Nothing else shrinks or rewrites the context. There is no pre-send truncation and no mechanical fold (reasoning-block placeholders, superseded reads/commands, tiered tool-result clearing): a request goes out with the conversation as it stands, and the local group-drop is reached only through the prompt-too-long retry. The invariant behind this: anything that rewrites mid-history invalidates the provider prompt cache for the whole history, so a per-turn mechanical fold or a pre-send guard that fired in the band between the prompt budget and the auto-compact threshold cost a 0%-cached request on every turn while freeing little (a measured ~275K-token session: ~15 KB freed per fold, 87% cached input inside an unchanged window vs 0% after a fold). The LLM summary is the only thing that shrinks a near-limit context; it invalidates the prefix too, but once per compaction instead of once per turn (see [`prompt-prefix-cache.md`](prompt-prefix-cache.md)).

### What stays verbatim (`buildSummaryPlan`)

A compaction replaces everything before a verbatim tail with the summary. The tail is the newest whole interaction groups (a user turn plus everything up to the next user turn) that fit in `maxRecentGroupTokenRatio` (15%) of the window, and never more than half of the conversation - a compaction that kept most of what it was asked to shrink would not be one. The newest group always survives (issue #324: the live request is never summarized away).

When that newest group is itself bigger than the budget - one long turn, a request plus hundreds of tool calls - it is cut inside: the opening user turn stays, the newest part of the turn that fits the budget stays, and everything in between goes to the summary. The cut only lands on an assistant message with no tool call still awaiting a result on the summarized side, so neither side ends up with half of a tool exchange. With no valid cut the group is kept whole. (Keeping the group whole whatever its size made a long turn unshrinkable: the only thing outside it was the previous summary, so every pass re-summarized that at full price with a 0% cache hit.)

`Manager.CompactGain()` is the size of that summarized part minus the summary budget. `maybeAutoCompact` skips the background pass while it is `<= 0`, so a context that cannot shrink no longer re-runs the summarization on every cooldown expiry.

### Summary generation (`summarizeMessages`)

All three LLM summarization paths (manual `/compact`, reactive, background precompact) go through `context.Manager.Summarize` on `Agent.SummarizationProvider()` — the `aux_model` when one is configured, else the main model.

- **Payload** (`buildSummaryPayload`): tool results are capped at 500 chars, tool inputs at 300, and text blocks at 4K (user) / 3K (assistant) / 2K (other); the verbatim user-requests preamble keeps the head of every user message.
- **Blocks** (`splitPayloadBlocks`): payloads over ~12K tokens are cut at message boundaries into at most 4 blocks of roughly equal size, summarized concurrently (`summarizeParallel`); the per-block budget is the summary budget divided by the block count. Blocks are balanced on purpose — an earlier greedy split produced one block holding the whole remainder, which exceeded the gateway's non-streaming limit and burned the entire retry budget before the compaction failed.
- **Transport**: summary requests are streamed (`chatTextStream`) and the text events concatenated. bigmodel and similar gateways reject long non-streamed requests ("streaming is required for operations that may take longer than 10 minutes"); retrying such a request can never succeed.
- **Observability**: the `[ctx]` debug log carries per-phase timings (`Summarize: plan_built_in / summary generated in / post-compact state built in / total / apply`) and per-block timings (`summarizeParallel: block i/n done in …`), so a slow compaction can be attributed to prefill, generation or retries.

## Context-Fill-Aware Output Guard

`internal/agent/tool_output_guard.go` truncates non-error tool outputs before they enter context, based on the fill ratio `TokenCount() / AutoCompactThreshold()`:

| Fill level | Limit | Strategy |
|------------|-------|----------|
| < 50% | none | no truncation |
| 50–65% | 40 KB | head + tail preservation |
| 65–75% | 20 KB | head + tail preservation |
| 75%+ | 10 KB | head + tail preservation |

Error results are never truncated (`chat_tool_loop.go` skips the guard for `IsError`).

## Compaction Threshold

The precompact trigger is `AutoCompactThreshold()` = `contextWindow - outputReserve`. The default output reserve is 10% of the context window (capped at 25% when configured), and a configured early-compact ratio can cap the trigger further. For a 128k window with the default reserve that is 115,200 tokens — 90% of the window.

`PromptBudget()` = `contextWindow - outputReserve - safetyMargin` (5% safety margin) is the line the last-resort truncation of the prompt-too-long retry cuts down to. It is deliberately *below* the trigger, and nothing acts on it before a request.

## Post-Compact State

`buildPostCompactState()` currently preserves the most recent file paths (up to 5) and a todo summary, if any. It does **not** currently preserve arbitrary user constraint sentences across compaction; those still live only in the summarization prompt and the summarized text.

Separately from that state block, the context manager injects a `[Session State Note - refreshed after compaction]` system message after every compaction, on every compaction path. The agent owns its content (`Agent.renderPostCompactNote`): the open autopilot goal comes first, then the task-board digest. The goal rides the conversation rather than the system head (see [prompt-prefix-cache.md](prompt-prefix-cache.md)), so without this note a compaction would drop it and the run would lose sight of what it was working toward.

## System Prompt Sections (Background SectionCollector)

`internal/agentruntime/section_collector.go` runs a background goroutine that pre-computes I/O-heavy system-prompt sections every 10 seconds (30 seconds when idle; the first refresh has an 800 ms budget so prompt construction never blocks on a slow filesystem), so prompt construction never blocks on subprocess calls. The sections below feed the system prompts. Which prompt carries what follows two policies, because the interactive head is rebuilt and byte-compared at every run start (see [prompt-prefix-cache.md](prompt-prefix-cache.md)):

| Section | Source | Purpose |
|---------|--------|---------|
| **Project layout** | Directory walk (depth 2, max 60 entries); in a git work tree **tracked paths only**, falling back to the disk listing while nothing is tracked yet | Codebase structure awareness without tool calls |
| **Modified files** | `git status --short` (max 20 files; `.ggcode/` harness state excluded - see below) | Working-tree state; one-shot prompts only, interactive sessions get it from the live **Repo state** tail |
| **Repo HEAD** | `git rev-parse --abbrev-ref HEAD` + `git log -1` sha + upstream behind-count | Single-line change-detection marker in one-shot prompts; interactive sessions get the live one from the **Repo state** tail. Commit context is on-demand via `git_log` (#5370) |
| **Project commands** | Build/test/lint command detection | Verify command suggestions |
| **Toolchain** | Go/Node/Python version detection | Compatible code generation |
| **Package symbols** | Go exported declarations per package | API surface awareness for Go projects |

The git sections run under one shared budget (`repoStateTimeout` = 2s for HEAD + the modified-files pass) and fail silently (empty string) on error; the collector is initialized once and shared globally, and pipe/test mode falls back to direct computation.

### Two refresh policies

One changed byte in the cached head invalidates the provider cache of the
whole history, so the collector treats its sections differently:

- **Frozen for the process** (recomputed after 6 hours): project layout,
  project profile, project commands, toolchain, package symbols and package
  dependencies. They all follow the project's marker files or source tree,
  so a commit, a scaffolded `go.mod` or an ordinary edit would otherwise
  rewrite the head. They are orientation aids; live detail comes from the
  tools they point at. Once they are frozen, an idle refresh runs only the
  git pass.
- **Live on every refresh**: HEAD and uncommitted files. They render as the
  change-gated **Repo state** tail paragraph (`agentruntime.VolatileRepoState`),
  which the interactive, daemon and desktop entries register. The tail is an
  append and is re-sent only when its text changes. One-shot prompts
  (sub-agents, pipe mode) still embed `## Modified files` and `## Repo HEAD`
  as built.

### Harness state never reaches a review surface

`.ggcode/` (auto memory `memory/*.md` and `memory/experience/`, checkpoints,
usage / guidance statistics, compaction facts, skills, worktrees) is
maintained by the harness as a side effect of running and is often **tracked**
in the user's repository, so it shows up as `M` / `D` on every turn. It is
not the user's working-tree change and every review surface leaves it out
(`util.IsHarnessStatePath`, any path segment named `.ggcode`):

| Surface | Exclusion |
|---|---|
| **Modified files** section and **Repo state** tail | harness porcelain lines dropped before the 20-line window; no section when only harness state changed |
| Self-review summary (`diff_summary_gate.go`) | `.ggcode/` and gitignored paths dropped before the min-files check |
| Adversarial evaluator diff (`evaluator.go`) | `.ggcode/` scopes dropped; whole-tree fallback uses `:(exclude,top).ggcode`; untracked `.ggcode/` lines skipped |
| `review_changes` tool | diff pathspec `util.HarnessStateExcludePathspec` (`:(exclude,top).ggcode`); untracked scan skips harness paths |

The reason is volume: on one tracked session 452 of 475 porcelain lines were memory-curator churn, so the Modified-files window showed only harness state and the self-review made the agent attribute deletions that were the curator's prune. Explicitly user-invoked `git_status` / `git_diff` are untouched - only the surfaces that review "the agent's changes" filter.

## Persistent Storage

Session messages are persisted as JSONL files in `~/.ggcode/sessions/`. The context manager itself is in-memory; the session store restores messages into it on resume.

See also `docs/ARCHITECTURE.md` for the full subsystem layout and `docs/design/agent-loop.md` for agent loop details.

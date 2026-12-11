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
- ~~`CompactOldReasoningBlocks()` / `CompactSupersededReads()` / `CompactSupersededCommands()`~~ — **removed as harmful** (2026-12): each was a mid-conversation rewrite that broke the prompt prefix on every turn near the threshold. See *Compaction Pipeline*.
- ~~`ClearOldToolResults(keepN)`~~ / ~~`ClearOldToolUseInputs()`~~ — **removed as dead code** (see v1.3.153 / #718): never wired into `Compact` or any other call path; compaction uses the summary-payload path instead.
- `buildPostCompactState(msgs)` — build a short post-compact state string (recent files + todo summary).

## Token Estimation

`internal/context/tokenizer.go` provides `EstimateTokens(text string)` using a heuristic `len(text)/4` for ASCII, adjusted for CJK and code. `TokenCalibrator` (if present) uses `RecordUsage` feedback to self-calibrate the ratio per session.

## Compaction Pipeline

When context fills up, this is the whole pipeline:

1. **Background precompact** — `agent_precompact.go` starts an LLM summarization in a background goroutine with a 6-second delay and 180-second timeout. It triggers when the token count reaches the precompact threshold (see [Compaction Threshold](#compaction-threshold)). The result is applied at the next run boundary, or before the next request of a long run once it has finished — `conversation_loop.go` calls `consumeReadyPreCompact` at the top of every iteration.
2. **Reactive compact — prompt-too-long only** — when the provider rejects a request, `agent_compact.go` (`tryReactiveCompact`) applies a finished precompact result if there is one, otherwise runs a synchronous summarization, and only if that is unavailable or leaves the context over the prompt budget drops the oldest conversation groups (`compactLocallyForSendBudget`, the last resort) before retrying.

Nothing else shrinks or rewrites the context. There is no pre-send truncation: a request goes out with the conversation as it stands, and the local group-drop is reached only through the prompt-too-long retry.

> Note: until 2026-12 the pipeline began with two mechanical folds — *reasoning block compaction* (`CompactOldReasoningBlocks`, placeholders over old reasoning text) and *superseded reads / commands compaction* (`CompactSupersededReads` / `CompactSupersededCommands`, placeholders over outputs that a later read or re-run had superseded). `StartPreCompact` ran them on every call, i.e. on every turn once the context neared the threshold, and skipped the LLM summary whenever a fold dipped the count back below it. They were removed for what that did to the prompt prefix: a fold rewrites mid-history, so the next request re-read the whole context uncached. On a measured ~275K-token session each fold freed ~15 KB and was followed by a request with 0% cached input, while requests inside an unchanged window ran at 87% cached. The LLM summary is now the only thing that shrinks a near-limit context; it invalidates the prefix too, but once per compaction instead of once per turn (see [`prompt-prefix-cache.md`](prompt-prefix-cache.md)).

> The same month removed the **pre-send hard guard**, for the same reason. `ensurePromptSendable` dropped the oldest conversation groups whenever the token count reached the prompt budget — and that budget sits *below* the auto-compact threshold, so a turn running in that band dropped 6-14 groups on *every* request. Each drop rewrote the prompt prefix (0% cached input for the whole turn), and because the cut always landed back below the threshold the LLM summary never ran at all.

### What stays verbatim (`buildSummaryPlan`)

A compaction replaces everything before a verbatim tail with the summary. The tail is the newest whole interaction groups (a user turn plus everything up to the next user turn) that fit in `maxRecentGroupTokenRatio` (15%) of the window, and never more than half of the conversation - a compaction that kept most of what it was asked to shrink would not be one. The newest group always survives (issue #324: the live request is never summarized away).

When that newest group is itself bigger than the budget - one long turn, a request plus hundreds of tool calls - it is cut inside: the opening user turn stays, the newest part of the turn that fits the budget stays, and everything in between goes to the summary. The cut only lands on an assistant message with no tool call still awaiting a result on the summarized side, so neither side ends up with half of a tool exchange. With no valid cut the group is kept whole.

> Until 2026-12 the planner looked at the newest group only and kept it whole whatever its size. In a long turn that group *was* the context: on a measured session auto-compact fired ten times in 22 minutes at ~345K tokens and every pass left 345-374K, because the only thing outside the group was the previous summary (~1.4K tokens), which each pass then re-summarized at full price with a 0% cache hit.

`Manager.CompactGain()` is the size of that summarized part minus the summary budget. `maybeAutoCompact` skips the background pass while it is `<= 0`, so a context that cannot shrink no longer re-runs the summarization on every cooldown expiry.

### Summary generation (`summarizeMessages`)

All three LLM summarization paths (manual `/compact`, reactive, background precompact) go through `context.Manager.Summarize` on `Agent.SummarizationProvider()` — the `aux_model` when one is configured, else the main model.

- **Payload** (`buildSummaryPayload`): tool results are capped at 500 chars, tool inputs at 300, and text blocks at 4K (user) / 3K (assistant) / 2K (other); the verbatim user-requests preamble keeps the head of every user message.
- **Blocks** (`splitPayloadBlocks`): payloads over ~12K tokens are cut at message boundaries into at most 4 blocks of roughly equal size, summarized concurrently (`summarizeParallel`); the per-block budget is the summary budget divided by the block count. Blocks are balanced on purpose — an earlier greedy split produced one block holding the whole remainder, which exceeded the gateway's non-streaming limit and burned the entire retry budget before the compaction failed.
- **Transport**: summary requests are streamed (`chatTextStream`) and the text events concatenated. bigmodel and similar gateways reject long non-streamed requests ("streaming is required for operations that may take longer than 10 minutes"); retrying such a request can never succeed.
- **Observability**: the `[ctx]` debug log carries per-phase timings (`Summarize: plan_built_in / summary generated in / post-compact state built in / total / apply`) and per-block timings (`summarizeParallel: block i/n done in …`), so a slow compaction can be attributed to prefill, generation or retries.

> Note: the multi-tier progressive tool-result clearing schedule (50%/65%/75% thresholds, `ClearOldToolResults` + `ClearOldToolUseInputs`) was removed in v1.3.153 as an intentional simplification, and the two methods themselves were later deleted as dead code (they had zero callers repo-wide). See v1.3.153 release notes.

## Context-Fill-Aware Output Guard

`internal/agent/tool_output_guard.go` proactively truncates non-error tool outputs before they enter context, based on the current fill ratio:

| Fill level | Limit | Strategy |
|------------|-------|----------|
| < 50% | none | no truncation |
| 50–65% | 40 KB | head + tail preservation |
| 65–75% | 20 KB | head + tail preservation |
| 75%+ | 10 KB | head + tail preservation |

Error results are never truncated.

## Tool Argument Size Guard

`internal/agent/arg_size_guard.go` detects oversized tool arguments that waste context tokens in tool_use blocks. The guard inspects arguments for known bloat patterns and injects a guidance hint (does not block execution):

| Pattern | Threshold | Guidance |
|---------|-----------|----------|
| `edit_file`/`multi_edit_file` `old_text`/`new_text` | 4 KB warn, 16 KB severe | Use concise line-number anchors instead of pasting large code blocks |
| `write_file` `content` | 4 KB | Use `edit_file` with targeted anchors instead of rewriting entire file |
| `grep`/`search_files` `pattern` | 4 KB | Use shorter regex pattern |
| Any tool total arguments | 8 KB | Consider more concise parameters |

The guard fires at most once per run to avoid repetition. It resets at the start of each user turn. This complements the output guard (which truncates results) by addressing argument-side bloat before it enters context.

## Compaction Threshold

The precompact trigger is `AutoCompactThreshold()` = `contextWindow - outputReserve`. The default output reserve is 10% of the context window (capped at 25% when configured), and a configured early-compact ratio can cap the trigger further. For a 128k window with the default reserve that is 115,200 tokens — 90% of the window.

`PromptBudget()` = `contextWindow - outputReserve - safetyMargin` (5% safety margin) is the line the last-resort truncation of the prompt-too-long retry cuts down to. It is deliberately *below* the trigger, and nothing acts on it before a request.

## Post-Compact State

`buildPostCompactState()` currently preserves the most recent file paths (up to 5) and a todo summary, if any. It does **not** currently preserve arbitrary user constraint sentences across compaction; those still live only in the summarization prompt and the summarized text.

Separately from that state block, the context manager injects a `[Session State Note - refreshed after compaction]` system message after every compaction, on every compaction path. The agent owns its content (`Agent.renderPostCompactNote`): the open autopilot goal comes first, then the task-board digest. The goal rides the conversation rather than the system head (see [prompt-prefix-cache.md](prompt-prefix-cache.md)), so without this note a compaction would drop it and the run would lose sight of what it was working toward.

## System Prompt Sections (Background SectionCollector)

`internal/agentruntime/section_collector.go` runs a background goroutine that pre-computes I/O-heavy system-prompt sections every 10 seconds, so prompt construction never blocks on subprocess calls. The sections below feed the system prompts. Which prompt carries what follows two policies, because the interactive head is rebuilt and byte-compared at every run start (see [prompt-prefix-cache.md](prompt-prefix-cache.md)):

| Section | Source | Purpose |
|---------|--------|---------|
| **Project layout** | Directory walk (depth 2, max 60 entries); in a git work tree **tracked paths only**, falling back to the disk listing while nothing is tracked yet | Codebase structure awareness without tool calls |
| **Modified files** | `git status --short` (max 20 files; `.ggcode/` harness state excluded - see below) | Working-tree state; one-shot prompts only, interactive sessions get it from the live **Repo state** tail |
| **Repo HEAD** | `git rev-parse --abbrev-ref HEAD` + `git log -1` sha + upstream behind-count | Single-line change-detection marker in one-shot prompts; interactive sessions get the live one from the **Repo state** tail. Commit context is on-demand via `git_log` (#5370) |
| **Project commands** | Build/test/lint command detection | Verify command suggestions |
| **Toolchain** | Go/Node/Python version detection | Compatible code generation |
| **Package symbols** | Go exported declarations per package | API surface awareness for Go projects |

Each section has a 2-second timeout and fails silently (returns empty string) on error. The collector is initialized once and shared globally; pipe/test mode falls back to direct computation.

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
| `review_changes` tool | diff pathspec `:(exclude,top).ggcode`; untracked scan skips `.ggcode/` |

Field incident 2026-11-26 (GGAiAce): 452 of 475 porcelain lines were memory
curator churn, so the Modified-files window showed only harness state and the
self-review made the agent spend a turn attributing "92 deletions" that were
the curator's prune; the evaluator's whole-tree diff shrank from 143 files /
5.9k lines to the 21 real files / 76 lines once excluded. Explicitly
user-invoked `git_status` / `git_diff` are untouched - only the surfaces
that review "the agent's changes" filter.

## Persistent Storage

Session messages are persisted as JSONL files in `~/.ggcode/sessions/`. The context manager itself is in-memory; the session store restores messages into it on resume.

See also `docs/ARCHITECTURE.md` for the full subsystem layout and `docs/design/agent-loop.md` for agent loop details.

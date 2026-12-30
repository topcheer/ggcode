# Prompt Prefix Cache

Why a stable prompt prefix matters, what breaks it, how to tell.

## Why it matters

Providers bill cached input tokens at a fraction of fresh ones; on a long session the prefix is re-sent on every call, so a stable prefix is the largest cost lever. A prefix survives only if everything up to the cache breakpoint is **byte-identical** to the previous call - one changed byte early in the list and every token after it is billed as new input.

## The invariant

> The message list shipped to the provider is **append-only** for the life of a session. Nothing is inserted, rewritten or reordered before the current tail.

1. **No system-role message anywhere but index 0.** The openai-compatible adapters call `provider.MergeSystemMessages` (`internal/provider/merge_system.go`), which folds every system message into `messages[0]`; a system message appended at the tail lands at the head and invalidates the whole conversation behind it.
2. **Per-turn content is drained on first use.** A turn runs several model calls; anything staged on shared turn state and not cleared is appended again on every call.

## Routes

| Content lifetime | Route | Lands in |
|---|---|---|
| Session-stable (base prompt, project-memory hints, keyed instructions) | `Agent.AppendStableSystemSection`, assembled by `maybeInjectStableSystemHead` | the single head write |
| Per-turn (prompt-scoped context, observations about the previous run) | `Agent.queueTurnContext` -> `Agent.renderVolatileTurnContext` | trailing text block of the new user turn |
| One-shot mid-turn (lazily discovered memory, injected file content) | `Agent.injectDeferredProjectMemory` | one appended **user** message, cleared after injecting |
| Live but rarely changing (peer roster, repo state) | `Agent.AddTurnContextSection` -> `renderVolatileTurnContext` | trailing block of the new user turn, only when its text changed |
| Open for a while, appearing mid-session (the autopilot goal) | `Agent.autopilotGoalTurnContext` -> `renderVolatileTurnContext`, `Agent.autopilotGuidanceText`, `Agent.renderPostCompactNote` | every user turn while open (`## Active autopilot goal`), the first line of each strategist guidance, the post-compaction note |

The head carries only session-stable sections: `SectionCollector` (`internal/agentruntime/section_collector.go`) computes the tree-derived sections once per process (6 h) and the `Git:` line of `## Environment` says only that the directory is a repository. Anything that follows the working tree goes into a change-gated tail section (`agentruntime.RepoStateTurnSection`; `BuildInteractiveSystemPrompt*` takes no roster input). One-shot prompts (sub-agents, pipe) embed `## Modified files` / `## Repo HEAD` - they are built once.

## Determinism requirements beyond the message list

- The tools array is part of the cached prefix: lists rendered into it must be stable - `acpclient.Manager.Available()` returns a sorted list and the `delegate` description sorts again (`TestDelegateToolDefinitionIsDeterministic`); tool usage hints ride tool descriptions (`internal/agent/tool_usage_hints.go`), so a qualifying tool error costs two cold requests.
- `reasoning_effort` partitions the cache: it changes only when the user switches it (`/effort`, `reasoning_effort`); there is no per-turn adaptive switcher.
- `tool_search` activation appends to the tools array and is a full miss for one request (`internal/agent/tool_search_match.go` keeps activations rare); MCP servers connecting mid-session change the array once per event.
- tui2 user turns carry `agent.OriginHuman` (`tui2.TurnRequest.Origin`), so identical prompts are not collapsed on reload (`TestShellUserTurnsCarryHumanOriginAndSurviveReload`); `/compact` persists the summary and the backend records the cut point (`TestBackendCompactRecordsCheckpointAndRestoresCompactedContext`); a rejected image turn is removed before the retry (`TestShellImageFallbackDropsRejectedTurn`); `prompt_cache_key` is rebound on `SetProvider` and forwarded by `FallbackProvider.SetPromptCacheKey`; the persistent-teams hint carries a day-level "last active" stamp (`agentruntime/prompt.go`); MCP sampling overrides live on a per-call provider copy (`agentruntime/mcp_sampling.go`).

## Instrumentation

- Always on (`internal/context/prefix_drift.go`): counters `head_rewrites`, `head_inserts`, `bare_inserts`, attached to the `prompt-cache` debug line `system head rewritten ... changed-section=<first differing "## " section>`. Healthy: they stop growing after the first assembly; growth per turn means a bypass is back, growth per call means something is not drained.
- Opt-in deep dive: `touch ~/.ggcode/prefixdrifting` appends a JSONL record per head mutation to `~/.ggcode/prefix-drift/` with per-block sha256 and the first divergent line.
- Per-turn sampler: `touch ~/.ggcode/ctx-sample` writes one line per turn to `~/.ggcode/ctxstats-<pid>.jsonl` (`internal/context/ctxstats.go`): `head_sha256`, `merged_head_sha256` (all system turns as `MergeSystemMessages` folds them), `system_msgs` (stable 2 is normal: base prompt + root project memory), `payload_sha256`, `prefix_preserved` (is the previous payload still a byte-prefix of this one), `drift_reason`. `prefix_preserved=false` with a low hit rate is ours (find the mutation; the one legitimate case is a compaction landing, once, with the token count dropping); `true` with a low hit rate is provider-side eviction.

## Enforcement

`internal/agent/zz_system_message_guard_test.go` parses the package and fails on any `provider.Message{Role: "system"}` literal outside a `file:func`-keyed allowlist with a reason per entry (the stable-head writer, the construction-time prompt, four isolated one-shot LLM calls: evaluator, ratchet, verify, autopilot strategist); stale entries also fail.

## Known exceptions (correct, prefix-breaking)

Compaction (once per compaction), `removeOrphanToolResults`, the prompt-too-long retry truncation, `ReconcileToolCalls` (tail-first). Their frequency is the metric: a healthy session compacts because it filled up, not because duplicate injections filled it up.

## Debugging a regression

1. With `~/.ggcode/ctx-sample` present, read the last records: `prefix_preserved=false` -> ours; `true` + low hit -> provider eviction, stop.
2. Watch `head_rewrites` across turns (`prompt-cache` category); the line names the first differing section.
3. Still growing: enable the anchor file and diff `FirstDiffLine` / `DiffOld` / `DiffNew`.
4. Check the guard test's allowlist: a new entry is a new risk surface.
5. `system_msgs` grew: a system message appeared mid-session; find the writer with the guard test's output.

# Prompt Prefix Cache

Why a stable prompt prefix is worth designing for, what breaks it, and how to tell.

---

## Why it matters

Providers bill cached input tokens at a fraction of fresh input tokens. On a long
session the conversation prefix is re-sent on every model call, so a stable prefix
is the single largest lever on cost: same work, a tenth of the input bill.

A prefix survives only if everything the provider sees up to the cache breakpoint
is **byte-identical** to the previous call. One changed byte early in the list and
every token after it is billed as new input. Before the rules below were enforced a
real session ran at a 17% cache hit rate over ~20M input tokens with the context
pushed to 89% by duplicated content; the same traffic should have been >85% cached.

## The invariant

> The message list shipped to the provider must be **append-only** for the life of
> a session. Nothing may be inserted, rewritten, or reordered before the current
> tail.

Two consequences that are easy to violate:

1. **No system-role message may appear anywhere but index 0.** The openai-compatible
   adapters call `provider.MergeSystemMessages` (`internal/provider/merge_system.go`),
   which folds *every* system message's blocks into `messages[0]`. A system message
   appended at the tail therefore lands at the **head** and invalidates the entire
   conversation behind it. This is not a provider quirk we can patch around; it is
   how the API is shaped.
2. **Content injected "for this turn" must not be re-injected per model call.**
   A turn runs several model calls (one per tool round trip). Anything staged on
   shared turn state must be *drained* on first use, or it is appended again on
   every call and the head moves forward each time.

## The legitimate routes

| Content lifetime | Route | Lands in |
|---|---|---|
| Session-stable (base prompt, project-memory hints, keyed instructions) | `Agent.AppendStableSystemSection`, assembled by `maybeInjectStableSystemHead` | the single head write, once |
| Per-turn (prompt-scoped context, observations about the previous run) | `Agent.queueTurnContext` → `Agent.renderVolatileTurnContext` | trailing text block of the **new user turn** |
| One-shot mid-turn (lazily discovered memory, injected file content) | `Agent.injectDeferredProjectMemory` | an appended **user** message, drained on use |
| Live but rarely changing (shared-workspace roster, repo state: HEAD and uncommitted files) | `Agent.AddTurnContextSection` → `Agent.renderVolatileTurnContext` | trailing text block of the **new user turn**, only when the text changes |
| Open for a while but appearing and disappearing mid-session (the autopilot goal) | `Agent.autopilotGoalTurnContext` → `Agent.renderVolatileTurnContext`, plus `Agent.autopilotGuidanceText` and the post-compaction note | trailing text block of the **new user turn**, on every turn while open |

The volatile tail is what makes per-turn content cheap: the turn itself is an
append, so the prefix stays byte-identical and only the tail block pays a cache
write. Change-gated sections take that one step further: an unchanged roster is
not re-sent, so a long session does not accumulate one copy per turn. Their
provider must render byte-identical text for unchanged state, or the block looks
changed and is re-sent. The goal is deliberately not change-gated: while it is
open every user turn carries it (`## Active autopilot goal`), every strategist
guidance message leads with `[Autopilot goal: …]`, and the post-compaction note
restores it (`Agent.renderPostCompactNote`); the tail is the only place a new run
can learn the goal without touching the head.

The head side of the same rule: every section the head carries must be
session-stable. `SectionCollector` (`internal/agentruntime/section_collector.go`)
computes the marker- and tree-derived sections (project layout, project profile,
project commands, toolchain, package symbols, dependencies) once per process and
reuses them, and the `Git:` line of `## Environment` says only that the directory
is a repository. Nothing that follows the working tree may be added to the head;
put it in a change-gated tail section instead (`agentruntime.RepoStateTurnSection`
is the precedent; `BuildInteractiveSystemPrompt*` takes no roster input, so the
lanchat roster cannot return to the head either). One-shot (sub-agent, pipe)
prompts still embed `## Modified files` / `## Repo HEAD`: they are built once.

## What has gone wrong, and the rule each case now enforces

Every item below looked locally correct and was a bypass of the routes above.

| Defect | Effect | Rule it pins |
|---|---|---|
| Path-scoped project memory appended as a **system** message and never cleared (`pendingProjectMemoryForTool` → consumer) | the same path injected 93 times in one turn; head moved on every model call | `injectDeferredProjectMemory` merges into one **user** message and clears the deferred state |
| Turn-impact report and env-drift warning sent as system messages at turn start | head rewritten at every turn boundary | both go through `queueTurnContext` |
| Peer roster (`lanchat.FormatWorkspaceAgents`) in the head | every peer idle/busy flip rewrote the prefix without changing its size | change-gated tail section |
| `## Modified files`, `## Repo HEAD`, the `Git:` line and the project-profile sections in the head | a commit, checkout, marker file or edit rewrote the head on the next run | repo state in the tail; tree-derived sections frozen per process (6h); `system head rewritten … changed-section=<section>` names the drifting input; `internal/agentruntime/head_stability_test.go` |
| Open cruise-mode goal rendered by `maybeInjectStableSystemHead` | up to two full-price re-reads per autopilot session (129K and 171K input tokens with nothing cached on a measured session) | goal rides appends only; `internal/agent/autopilot_goal_prefix_test.go` |
| `delegate` listed discovered ACP agents in Go map order | a different tools array on nearly every run | `acpclient.Manager.Available` returns a sorted list; `TestDelegateToolDefinitionIsDeterministic` |
| tui2 user turns carried no `Origin` | the session store collapsed repeated identical prompts on reload; no session rule could be recorded | composer, queued follow-ups, slash prompts and cron firings are `agent.OriginHuman` (`tui2.TurnRequest.Origin`, `TestShellUserTurnsCarryHumanOriginAndSurviveReload`) |
| `/compact` summary not persisted (checkpoint handler unwired) | a reload replayed the uncompacted transcript, a different and larger prefix | `Summarize` persists the summary and the backend records the cut point (`TestBackendCompactRecordsCheckpointAndRestoresCompactedContext`) |
| Image-block fallback left the rejected image turn in context | every later request re-sent it and paid the rejection | the rejected turn is removed before the retry (`TestShellImageFallbackDropsRejectedTurn`) |
| `prompt_cache_key` bound to the provider current at bind time; the fallback wrapper dropped it | a model switch or provider swap lost the key | `agent.SetProvider` rebinds; `FallbackProvider.SetPromptCacheKey` forwards |
| Persistent-teams hint carried a minute-level "last active" stamp | every head rebuild after team activity changed the bytes | day-level stamp (`internal/agentruntime/prompt.go`) |
| MCP `sampling/createMessage` set temperature/stop/max_tokens on the shared provider | sub-agents calling through the same object inherited them | per-call copy (`internal/agentruntime/mcp_sampling.go`) |

## Two prefix breakers outside the message list

Measured against the live `zai/cn-coding-openai` endpoint (glm-5.4; 12.7K tokens of
byte-identical messages, streaming, fixed `prompt_cache_key`): an identical repeat
cached 12672 of 12714 tokens; appending **one** tool definition, reordering the
tools array, dropping it, or changing `reasoning_effort` cached 0; returning to a
value used before hit that value's own older entry.

- **The tools array sits at the head of the cached prefix**, before the
  system prompt and the messages. A `tool_search` activation is a pure
  tail-append to the array and still a complete miss: the insertion point
  precedes everything, and what remains a valid prefix (the built-in tools)
  is below the provider's minimum cacheable block. Reordering buys nothing.
  The cost is one cold request per activation; the request after it hits
  again. The lever is fewer activations: stricter matching and one complete
  query per task (`internal/agent/tool_search_match.go`).
- **The cache is partitioned by `reasoning_effort`.** The parameter never
  enters the messages, yet a changed value is a cold request. The effort is
  therefore the user's and only changes when the user switches it
  (`/effort`, `reasoning_effort`); the per-turn adaptive switcher that used
  to flip it on tool results was removed (each of its switches was a silent
  cold full-prefix request).

Still open, by design or pending a decision: usage hints from past failures ride
the tool **description** (`internal/agent/tool_usage_hints.go`), so a qualifying
tool error costs two cold requests (hint appears, then disappears after the next
success); moving them into the turn-context tail would keep the array stable. MCP
servers that connect or reconnect mid-session change the array once per event;
`tool_search` activation remains the documented exception.

## Instrumentation

Two layers, `internal/context/prefix_drift.go`.

**Always on (near-zero cost).** Three atomic counters:

| Counter | Meaning |
|---|---|
| `head_rewrites` | the stable head was rewritten with different bytes |
| `head_inserts` | a head was inserted where there was none |
| `bare_inserts` | a system-role `Add` onto an empty list |

There is no exported accessor: the rewrite path attaches them to the
`system head rewritten` debug line (`prompt-cache` category):

```
[prompt-cache] system head rewritten: prefix-cache invalidation event
               (est old=18234 new=18390 tokens, head_rewrites=1 head_inserts=0 bare_inserts=0)
```

**What healthy looks like**: the counters stop growing after the first assembly.
Growth per turn means a bypass is back. Growth per model call means something is
not being drained.

**Deep dive (opt-in).** Fingerprinting a ~20K head per event is real I/O, so it
stays off:

```bash
touch ~/.ggcode/prefixdrifting    # enable; rm it to disable
```

Each head mutation then appends a JSONL record to `~/.ggcode/prefix-drift/` with
per-block sha256, line maps, and a first-divergence line number with a diff
bracket — enough to name the block and the line that moved.

## Per-turn attribution: `ctxstats`

Counters tell you *that* the head moved. They cannot tell you whether a **low hit
rate** is your fault, because the head can be perfectly stable while the payload
behind it changes — and the head is only the first few thousand tokens. The
per-turn sampler (`internal/context/ctxstats.go`) settles it. Opt in with the
marker file:

```bash
touch ~/.ggcode/ctx-sample     # one JSONL line per turn in ~/.ggcode/ctxstats-<pid>.jsonl
```

| Field | Meaning |
|---|---|
| `head_sha256` / `head_bytes` | fingerprint of `messages[0]` as stored (legacy, head-only view) |
| `merged_head_sha256` | fingerprint of **all** system turns folded in order — what `MergeSystemMessages` actually puts in `messages[0]` |
| `system_msgs` | count of system-role messages; a stable 2 is normal (base prompt + root project memory), a *growth* means someone bypassed the append-only routes |
| `payload_sha256` / `payload_bytes` | fingerprint of the whole message list as the provider receives it |
| `prefix_preserved` | **the invariant, measured**: is the previous payload still a byte-prefix of this one? |

`prefix_preserved` is the field that makes the diagnosis unambiguous:

| `prefix_preserved` | hit rate | Conclusion |
|---|---|---|
| `false` | low | **ours** — something was inserted, rewritten or reordered mid-history. Find it (`drift_reason`, then the drift JSONL). The one legitimate case is an LLM compaction landing, which shows up once, with the token count dropping. |
| `true` | low | **provider-side** — the bytes were identical and the cache still evicted (idle TTL, retention). Not a code defect. |

A stable head plus a systematic `prefix_preserved=false` run is exactly the shape
the removed pre-send hard guard produced (it truncated the oldest groups on every
send while the context sat between the prompt budget, 85% of the window, and the
auto-compact threshold, 90%: 163 of 168 turns false with a 0.68 hit ratio on a
measured session, against 59 unbroken `true` turns at 0.97 under 278K input). A
healthy fresh headless session reads 13/13 `prefix_preserved=true`, `system_msgs=1`
on every turn, one `merged_head_sha256`, and 99.6-99.9% of input tokens served from
cache on every turn after the first.

One caveat worth knowing: `head_sha256` alone is blind to the whole mid-conversation
system-message failure class. Hashing only `messages[0]` looks perfectly clean while
the provider folds such a message into the head and invalidates everything behind
it. That is exactly why the merged and whole-payload fields exist.

## Enforcement

`internal/agent/zz_system_message_guard_test.go` parses the package and fails on
any `provider.Message{Role: "system"}` literal outside an explicit allowlist:

```
system-role message outside the allowlist (it will be folded into messages[0]
by MergeSystemMessages and invalidate the provider prefix cache):
  internal/agent/some_file.go:51
```

The allowlist is keyed `file:func` with a reason per entry. It currently holds the
single stable-head writer, the construction-time prompt, and four isolated one-shot
LLM calls (evaluator, ratchet, verify, autopilot strategist) that build their own
message slices. The test also fails on **stale** entries, so a site that moves or
disappears cannot stay silently approved.

Adding a legitimate site means adding it to the allowlist with a reason — a
deliberate act, which is the point.

## Known exceptions (correct, but prefix-breaking)

These mutate earlier messages and do invalidate the prefix. They are not bypasses;
each is required for correctness:

- **Compaction** (LLM summarize) — replaces history by design, once per
  compaction. The pre-compact mechanical folds were removed: they rewrote
  mid-history on every turn near the threshold, which made each turn a
  full-price cache miss instead of a saving (see
  [`context-management.md`](context-management.md), *Compaction Pipeline*).
- **`removeOrphanToolResults`** — a tool result whose call is not open is rejected
  by the API, so it must be dropped even from mid-history.
- **PTL retry truncation** — after a context-length rejection, something must go.
- **`ReconcileToolCalls`** — repairs interleaving, tail-first.

Treat their *frequency* as a metric: a healthy session compacts because it filled
up, not because duplicate injections filled it up.

## Debugging a regression

1. **Attribute first.** With `~/.ggcode/ctx-sample` present, read the last few
   records: `prefix_preserved=false` means the mutation is ours (go to step 2);
   `prefix_preserved=true` with a low hit means the provider evicted an identical
   payload — stop, there is no code bug to chase.
2. Watch `head_rewrites` across a few turns (`debug_log` category `prompt-cache`).
   Each line names the first section that differs (`changed-section=`).
3. Still growing? Enable the anchor file, then diff the recorded `FirstDiffLine` /
   `DiffOld` / `DiffNew` to see exactly which block moved.
4. Check the guard test's allowlist — a new entry is a new risk surface, and an
   entry whose function now runs per-turn is a bug wearing a permission slip.
5. `system_msgs` grew? A new system message appeared mid-session. The merged head
   moved with it; find the writer with the guard test's failure output.

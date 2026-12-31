# Prompt Prefix Cache

Why a stable prompt prefix is worth designing for, what breaks it, and how to tell.

---

## Why it matters

Providers bill cached input tokens at a fraction of fresh input tokens. On a long
session the conversation prefix is re-sent on every model call, so a stable prefix
is the single largest lever on cost: same work, a tenth of the input bill.

A prefix survives only if everything the provider sees up to the cache breakpoint
is **byte-identical** to the previous call. One changed byte early in the list and
every token after it is billed as new input.

Measured on a real session before the fixes described here: **17% cache hit rate**
over ~20M input tokens, with the context pushed to 89% by duplicated content. The
same session's traffic should have been >85% cached.

## The invariant

> The message list shipped to the provider must be **append-only** for the life of
> a session. Nothing may be inserted, rewritten, or reordered before the current
> tail.

Two consequences that are easy to violate:

1. **No system-role message may appear anywhere but index 0.** The openai-compatible
   adapters call `provider.MergeSystemMessages`, which folds *every* system
   message's blocks into `messages[0]`. A system message appended at the tail
   therefore lands at the **head** and invalidates the entire conversation behind
   it. This is not a provider quirk we can patch around; it is how the API is
   shaped.
2. **Content injected "for this turn" must not be re-injected per model call.**
   A turn runs several model calls (one per tool round trip). Anything staged on
   shared turn state must be *drained* on first use, or it is appended again on
   every call and the head moves forward each time.

## The three legitimate routes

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
open every user turn carries it, because the tail is the only place a new run
can learn the goal without touching the head.

The head side of the same rule: every section the head carries must be
session-stable. `SectionCollector` computes the marker- and tree-derived
sections (project layout, project profile, project commands, toolchain,
package symbols, dependencies) once per process and reuses them, and the
`Git:` line of `## Environment` says only that the directory is a repository.
Nothing that follows the working tree may be added to the head; put it in a
change-gated tail section instead.

## Incidents fixed in #5993

Both were bypasses of the routes above, and both looked locally correct.

### Path-scoped project memory re-injected every model call

`loopState` is shared for the whole turn. The producer (`pendingProjectMemoryForTool`)
correctly emits a path's nested memory once per turn — but the consumer appended it
as a **system** message and never cleared the deferred state. Every subsequent model
call in that turn appended it again.

Observed: the same path injected **93 times** in one turn (~254 tokens each, ~24K
tokens of pure duplication). Two effects: the context hit 89% and kept triggering
compaction — itself a full prefix rewrite — and defect (1) above moved the head on
every call.

Fix: `injectDeferredProjectMemory` merges the blocks into one **user** message and
clears the deferred triple after injecting.

### Turn-impact report and env-drift warning in the system role

Both change every turn by design (files touched, risk tier, fingerprint drift) and
were shipped as system messages at turn start. `MergeSystemMessages` hoisted them
into the head, so **the head was rewritten at every turn boundary** and the whole
conversation prefix was invalidated once per user prompt.

Fix: both go through `queueTurnContext` and ride the new user turn's volatile tail.

### Shared-workspace roster in the stable head

`lanchat.FormatWorkspaceAgents` lists same-workspace peers with an `idle`/`busy`
flag and was appended to the system head, which is rebuilt per run. Every peer
flip or membership change therefore rewrote the cached prefix, and because the
two status words have the same byte length the rewrite did not even change the
head size. Fix: the roster is a change-gated tail section
(`Agent.AddTurnContextSection`) and `BuildInteractiveSystemPrompt*` takes no
roster input, so the head cannot carry it again.

### Live repository state in the stable head (2026-12-07)

More head sections followed the working tree: `## Modified files`,
`## Repo HEAD`, the `Git: on branch …, N uncommitted file(s)` line of
`## Environment`, and through the project-profile detection also
`Project: lang=…`, `## Project commands`, `## Toolchain`,
`## Package symbols` and `## Package dependencies`. A commit, a checkout, a
scaffolded marker file or an ordinary edit changed one of them, and the next
run rewrote the head and with it the cache of the whole history. Fix:

- HEAD and uncommitted files are a change-gated tail section
  (`agentruntime.RepoStateTurnSection`). The interactive, daemon and desktop
  entries register it; pipe mode appends it to its one-shot prompt.
- `SectionCollector` freezes the marker- and tree-derived sections for the
  process and lists tracked paths only in the layout, so an untracked file
  does not move the head across restarts either. One-shot (sub-agent)
  prompts still read the live state: they are built once.
- `system head rewritten …` ends in `changed-section=<first differing
  "## " section>`, so the log line names the next drifting input.

`head_stability_test.go` pins the head byte-for-byte across untracked files,
commits, branch switches and marker-file changes.

### Autopilot goal in the stable head (2026-12-08)

`maybeInjectStableSystemHead` rendered the open cruise-mode goal as a head
segment, on the assumption that a goal is session-stable. It is not: the head is
assembled once per run, the goal is parsed from the model's first response, and
the strategist clears it once the goal is achieved. The goal therefore entered
the head at the first user turn after its declaration and left it at the first
user turn after completion — up to two head rewrites per autopilot session, each
a full-price re-read of the whole history. Measured in a 130K-171K-token
session: 129K and 171K input tokens with nothing cached.

Fix — the goal reaches the model through appends only:

- Every new user turn while the goal is open carries it in the volatile tail
  (`## Active autopilot goal`).
- Every strategist guidance message leads with `[Autopilot goal: …]`, so the
  goal is the first line of the most recent message at each iteration.
- Compaction restores it deterministically: the post-compaction note composes
  the goal with the task-board digest (`Agent.renderPostCompactNote`) instead
  of hoping the summarizer keeps it.
- The base prompt carries one stable sentence saying where the goal lives, so
  the instruction itself never changes.

The run that declares the goal never had it in the head to begin with, which is
the evidence that the strategist guidance drives the loop, not the head segment.

`autopilot_goal_prefix_test.go` pins the head byte-for-byte across goal
declaration, clearing and a run boundary, and pins the three append points.

## Two prefix breakers outside the message list (measured 2026-12-07)

A controlled probe against the live `zai/cn-coding-openai` endpoint
(glm-5.4; 12.7K tokens of byte-identical messages, streaming, fixed
`prompt_cache_key`):

| Only this changed | `cached_tokens` |
|---|---|
| nothing (identical repeat) | 12672 of 12714 |
| one tool definition **appended** to the tools array | 0 |
| tools reordered, or dropped entirely | 0 |
| `reasoning_effort` set to `low`, then to `medium` | 0 |
| the same value again, or back to a value used before | 12672 |

- **The tools array sits at the head of the cached prefix**, before the
  system prompt and the messages. A `tool_search` activation is a pure
  tail-append to the array and still a complete miss: the insertion point
  precedes everything, and what remains a valid prefix (the built-in tools)
  is below the provider's minimum cacheable block. Reordering buys nothing.
  The cost is one cold request per activation; the request after it hits
  again. The lever is fewer activations: stricter matching and one complete
  query per task (`tool_search_match.go`).
- **The cache is partitioned by `reasoning_effort`.** The parameter never
  enters the messages, yet a changed value is a cold request, and returning
  to a value used before hits that value's own, older entry. The effort is
  therefore the user's and only changes when the user switches it
  (`/effort`, `reasoning_effort`); the per-turn adaptive switcher that used
  to flip it on tool results was removed (each of its switches was a silent
  cold full-prefix request).

## Determinism gaps closed by the 2026-12-21 audit

The tui2 request path was audited end to end (`internal/tui2` → `agent` →
`context` → `provider`) with the invariant above as the yardstick. The
append-only message list held; the gaps were in the **tools array**, the
**request parameters** and **restore fidelity**. Each is pinned by a test:

- `delegate` listed the discovered ACP agents in Go map order
  (`internal/tool/delegate.go`); with two or more agents installed nearly
  every run shipped a different tools array — a full miss at the very head
  of the prefix. The registry returns a sorted list now
  (`internal/acpclient/manager.go`), and the description sorts again
  (`TestDelegateToolDefinitionIsDeterministic`).
- tui2 user turns carried no `Origin`, unlike every other frontend: the
  session store collapsed repeated identical human prompts on reload and
  no session rule could ever be recorded. Composer, queued follow-ups,
  slash prompts and cron firings are `agent.OriginHuman`; machine-written
  idle digests stay untagged (`TurnRequest.Origin`,
  `TestShellUserTurnsCarryHumanOriginAndSurviveReload`).
- tui2 did not wire the agent's compaction checkpoint handler and the
  manual `/compact` summary was never persisted, so a reload replayed the
  whole uncompacted transcript (a different, larger prefix than the live
  one, and large enough to compact again). `Summarize` persists the
  summary now and the backend records the cut point
  (`TestBackendCompactRecordsCheckpointAndRestoresCompactedContext`).
- The image-block fallback left the rejected image turn in the live
  context, so every later request re-sent it (and paid the rejection) and
  the retry added a second user turn. The rejected turn is removed before
  the retry (`TestShellImageFallbackDropsRejectedTurn`).
- `prompt_cache_key` was bound once, to the provider current at the time;
  a model switch or session provider swap dropped it and the fallback
  wrapper never forwarded it (`agent.SetProvider`,
  `FallbackProvider.SetPromptCacheKey`).
- The persistent-teams hint in the head carried a minute-level "last
  active" stamp, so every head rebuild after team activity changed the
  bytes; it is day-level now (`agentruntime/prompt.go`).
- MCP `sampling/createMessage` set its temperature/stop/max_tokens on the
  shared provider instance; sub-agents calling through the same object in
  that window inherited them. The override lives on a per-call copy
  (`agentruntime/mcp_sampling.go`).

Still open, by design or pending a decision: usage hints from past
failures ride the tool **description** (`internal/agent/tool_usage_hints.go`),
so a qualifying tool error costs two cold requests (hint appears, then
disappears after the next success); moving them into the turn-context tail
would keep the array stable. MCP servers that connect or reconnect
mid-session change the array once per event; adaptive `reasoning_effort`
and `tool_search` activation remain the documented exceptions.

## Instrumentation

Two layers, `internal/context/prefix_drift.go`.

**Always on (near-zero cost).** Three atomic counters:

| Counter | Meaning |
|---|---|
| `head_rewrites` | the stable head was rewritten with different bytes |
| `head_inserts` | a head was inserted where there was none |
| `bare_inserts` | a system-role `Add` onto an empty list |

There is no exported accessor: the rewrite path attaches them to the
`system head rewritten` debug line:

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
per-turn sampler settles it. Opt in with the marker file:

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
| `false` | low | **ours** — something was inserted, rewritten or reordered mid-history. Find it (`drift_reason`, then the drift JSONL). |
| `true` | low | **provider-side** — the bytes were identical and the cache still evicted (idle TTL, retention). Not a code defect. |

One `false` + low-hit shape **is ours, and used to be systematic**: with the context sitting between the
prompt budget (85% of the window) and the auto-compact threshold (90%), a pre-send hard guard
truncated the oldest conversation groups on every send (`pre-send hard guard ... dropped_groups=N`
in the debug log, `non_tail_mut_seq` climbing by exactly N each turn), so the prompt prefix was
rewritten on every request while the cut kept the context below the threshold and the LLM summary
never ran. Measured on the v1.3.302 binary (327,680-token window): 163 of 168 turns at 276K-288K
input reported `prefix_preserved=false` with a 0.68 hit ratio, while the same session under 278K
input had a 59-turn unbroken `true` run at 0.97. The guard was removed in 2026-12 together with the
pre-compact folds, so a stable head plus `prefix_preserved=false` is a real mutation again — find
it (`drift_reason`, then the drift JSONL). The one legitimate case is an LLM compaction landing,
which shows up once, with the token count dropping.

The healthy baseline for comparison (v1.3.302 binary, fresh headless session, 13 turns): 13/13
`prefix_preserved=true`, `system_msgs=1` on every turn, one `merged_head_sha256`, and 99.6-99.9%
of input tokens served from cache on every turn after the first.

Measured on the session that motivated #5993, after the fix: every low-hit turn
reported `prefix_preserved=true` — the remaining misses were cache expiry across
idle gaps, not drift. Before the fix the same session sat at 28.9% hit with the
head stable and the payload rewritten on nearly every call.

One caveat worth knowing: `head_sha256` alone is blind to this whole failure
class. Hashing only `messages[0]` looks perfectly clean while the provider folds
a mid-conversation system message into the head and invalidates everything behind
it. That is exactly why the merged and whole-payload fields exist.

## Enforcement

`internal/agent/regressions_system_test.go` (section `regressions_system_test.go` (section `regressions_system_test.go` (section `from zz_system_message_guard_test.go`))) parses the package and fails on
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

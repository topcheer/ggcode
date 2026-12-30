# Auto-memory lifecycle

Code: `internal/memory` (`curation.go`, `gc.go`, `duplicate_check.go`, `supersede.go`,
`staleness.go`, `consolidation.go`, `taint.go`, `forget.go`), consumer `internal/tool/save_memory.go`,
startup wiring `internal/agentruntime/startup_assets.go`.

Auto-memory entries are markdown files (`<key>.md`) plus sidecar JSON under
`.ggcode/memory/` (project) and `~/.ggcode/memory/` (global). Everything below is
deterministic pattern matching; no LLM call is involved. The system prompt does not inject
memories any more - it only tells the agent to call `memory_recall`
(`memoryRecallPointerSection`, `internal/agentruntime/prompt.go`).

## Classification (`curation.go`)

`classifyMemory(key)` applies regexes to the key, first match wins:

| Category | Patterns | Curation |
|---|---|---|
| persistent | `-impl$`, `-design$`, `-architecture`, `^build-`, `^release-` | never expires |
| evolving | `^competitor-`, `^research-`, `^perf-`, `^ux-research-`, `^frontier-`, `^multi-agent-research-` | same dedup key keeps the newest |
| transient | `^impl-task-`, `-fix$`, `-bug$`, `-fix-` | expires after `transientExpiry` (30 days) |
| default | anything else | counts toward the cap |

`curateEntries(metas, now)` returns the active list plus what was expired, deduplicated and
capped; the active set is capped at `maxActiveMemories = 60` (oldest default-category entries
evicted first). `dedupKeyFor` strips dates, version tags (`r12`, `cycle3`) and trailing
`summary` so `research-foo-2026-01-01` and `research-foo-2026-02-02` share a dedup key.

## Write-time checks (`save_memory` tool)

In this order, each only appends a note to the tool result:

1. `CheckDuplicate(key, content)` - token/bigram similarity against existing keys; a
   similarity >= 0.6 yields `Warning: memory %q is very similar to existing %q (similarity: %.0f%%)...`
   (or `Warning: memory %q already exists...` at 1.0).
2. `CheckContradiction(key, content)` - warns when the new content contradicts an existing
   entry on the same subject.
3. `DetectSupersession(key, content)` - only when the content carries an explicit active-voice
   replacement marker (`replaces`, `supersedes`, `instead of`, `switched to`, `migrated to`,
   `now use`, `no longer`, `deprecated`, 取代/改用/替换为/不再/弃用) and contradicts an older
   entry: `ApplySupersession` retires the older key (recorded in `.superseded.json`, up to
   `maxSupersedeTargets = 3` shown) and revives the new key if it was itself retired. Retired
   files stay on disk; `SupersededSet()` excludes them from recall.
4. `DetectInjectionTaint(key, content)` (`taint.go`) - an entry that carries an instruction-like
   payload is marked tainted in a sidecar; tainted keys are reported as `key [tainted: <pattern>]`
   by recall instead of being returned verbatim.

`ForgetKey` / `RestoreKey` (`forget.go`) record user-forgotten keys; GC is the only deleter.

## Startup (`internal/agentruntime/startup_assets.go`)

In a background goroutine per memory store:

- `GarbageCollect()` (`gc.go`) removes expired, deduplicated and forgotten files (archived with
  a tombstone, under a file lock), and prunes forgotten digests.
- `Consolidate(workingDir)` (`consolidation.go`), skipped when the last run was less than
  `startupConsolidationSkipWindow` (6 h) ago: scans at most `maxConsolidationEntries = 120`
  entries, reports stale findings, contradiction pairs and superseded pairs into
  `consolidation-state.json`.

## Staleness scan (`staleness.go`)

`ScanStaleness(workingDir)` flags, per entry: file paths that no longer exist, content longer
than `maxInlineBytes` (1200 bytes; "oversized"), and persistent entries older than
`ancientThreshold` (180 days). `annotateStaleInline` attaches up to `maxStaleInlineAnnotations`
(5) such notes to entries handed to recall.

## Not wired

`HealthReport` / `FormatHealthReport`, `RepairSuggestions` and `LoadForPrompt` /
`LoadForPromptForTask` (`auto.go`, `relevance.go`) compile and are unit-tested but have no
caller outside the package; the two-tier inline/index prompt injection the last pair served was
replaced by the recall pointer.

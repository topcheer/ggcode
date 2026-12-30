# Auto-memory lifecycle

`internal/memory` (`curation.go`, `gc.go`, `duplicate_check.go`, `supersede.go`, `staleness.go`, `consolidation.go`, `taint.go`, `forget.go`), consumer `internal/tool/save_memory.go`, startup wiring `internal/agentruntime/startup_assets.go`

Entries are `<key>.md` files plus JSON sidecars under `.ggcode/memory/` (project) and `~/.ggcode/memory/` (global). Everything is deterministic pattern matching; the system prompt does not inject memories, it only points at `memory_recall` (`memoryRecallPointerSection`, `internal/agentruntime/prompt.go`).

## Classification (`classifyMemory`, first match wins)

| Category | Key patterns | Curation |
|---|---|---|
| persistent | `-impl$`, `-design$`, `-architecture`, `^build-`, `^release-` | never expires |
| evolving | `^competitor-`, `^research-`, `^perf-`, `^ux-research-`, `^frontier-`, `^multi-agent-research-` | same dedup key keeps the newest |
| transient | `^impl-task-`, `-fix$`, `-bug$`, `-fix-` | expires after `transientExpiry` (30 days) |
| default | anything else | counts toward the cap |

`curateEntries(metas, now)` returns the active set plus what expired, deduplicated or was capped; the cap is `maxActiveMemories = 60` (oldest default-category entries evicted first). `dedupKeyFor` strips dates, version tags (`r12`, `cycle3`) and a trailing `summary`.

## Write-time checks (`save_memory`, in order)

| Function | Effect |
|---|---|
| `CheckDuplicate(key, content)` | token/bigram similarity >= 0.6 -> `Warning: memory %q is very similar to existing %q (similarity: %.0f%%)...`; 1.0 -> `Warning: memory %q already exists...` |
| `CheckContradiction(key, content)` | warns when the content contradicts an existing entry |
| `DetectSupersession` / `ApplySupersession` | only with an explicit replacement marker (`replaces`, `supersedes`, `instead of`, `switched to`, `migrated to`, `now use`, `no longer`, `deprecated`, 取代/改用/替换为/不再/弃用) and a conflicting older entry: the older key is retired in `.superseded.json` (max `maxSupersedeTargets = 3` shown), the new key revived if retired; retired files stay on disk, `SupersededSet()` excludes them from recall |
| `DetectInjectionTaint(key, content)` | an instruction-like entry is marked tainted in a sidecar; recall reports `key [tainted: <pattern>]` |

`ForgetKey` / `RestoreKey` record user-forgotten keys; GC is the only deleter.

## Startup (background goroutine per store, `startup_assets.go`)

`GarbageCollect()` removes expired, deduplicated and forgotten files (archived with a tombstone under a file lock) and prunes forgotten digests. `Consolidate(workingDir)`, skipped when the last run was less than `startupConsolidationSkipWindow` (6 h) ago, scans up to `maxConsolidationEntries = 120` entries and records stale findings, contradiction pairs and superseded pairs in `consolidation-state.json`.

## Staleness (`ScanStaleness(workingDir)`)

Flags file paths that no longer exist, content over `maxInlineBytes` (1200 bytes) and persistent entries older than `ancientThreshold` (180 days); `annotateStaleInline` attaches up to `maxStaleInlineAnnotations` (5) notes to recalled entries.

`HealthReport`, `RepairSuggestions`, `LoadForPrompt` / `LoadForPromptForTask` are unit-tested but have no caller outside the package.

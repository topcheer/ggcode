# Code index (BM25 background index for `code_search`)

Code: `internal/tool/code_index_manager.go`; consumer `internal/tool/code_search.go`.
User-facing guide: [`docs/guide/code-index.md`](../guide/code-index.md).

## The loop

```
agent edit --MarkDirty--> dirtyFiles --debounce 3s--> rebuildDirty --> persistIndex (JSON, atomic rename)
       ^                                                                    |
       |                                                                    v
TUI @-mention <--FilePathFuzzy-+                                     loadDiskCache / doBuild (mtime hit -> reuse TF)
                               |                                            |
periodic tick (5 min) --scanForExternalChanges (walk, compare mtimes)--+
                               |
                               +-- deletions -> dirty (-1) -> removeDocFromIndex

idle 60 min  --> release in-memory index (ready=false) --Search--> lazyLoad (doBuild from cache)
home dir     --> disabled (never builds)
two procs    --> flock on <index>.json.lock: loser = degraded reader, reloads disk cache each tick
```

Invariants:

- The in-memory index is the truth. The periodic scan compares file mtimes against
  `idx.docs[*].mtime` and `budgetExcluded`, never against the disk cache.
- Every agent shares its registry's manager: `NewAgent` wires `reg.CodeIndex()`
  (`internal/agent/agent.go`), so `MarkDirty` fires in headless / daemon / ACP / A2A runs too.
- Empty is terminal: a tree with nothing indexable reports `ready=true, empty=true`; `Search`
  returns `errIndexEmpty` (`code index is empty: no indexable files found under the working
  directory ... Use grep or search_files with an explicit path`) instead of "being built".
- Size cap is enforced incrementally: a file that grows past `codeIndexMaxFileSize` (256 KB) is
  dropped by the next scan + incremental rebuild.
- Cold start: `code_search` waits up to `codeIndexSearchWait` (2 s, `WaitReady`) for an
  in-flight build before answering `errIndexNotReady` (`code index is being built in the
  background, please try again in a few seconds`). With no manager wired (`Index == nil`) the
  tool falls back to `executeLegacy`, which reads candidate files directly.

Budgets: `codeIndexMaxFiles = 50000`, `codeIndexMaxTotalTerms = 1.5M`
(`GGCODE_CODE_INDEX_MAX_TERMS` overrides), `codeIndexBuildTimeout = 5 min`,
`codeIndexRebuildTick = 5 min`, `codeIndexRebuildDebounce = 3 s`,
`codeIndexIdleRelease = 60 min`. Files past the budget are remembered in `budgetExcluded`
and never re-added incrementally. The persisted index is rewritten in full on every rebuild;
`Stop()` is never called by a lifecycle owner because in A2A the registry is shared by
per-task agents.

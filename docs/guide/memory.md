# Memory

ggcode keeps a durable memory of patterns and decisions across sessions in two stores, both managed by the agent through tools:

| Scope | Stored in | Loads for |
|---|---|---|
| `project` (default) | `<workspace>/.ggcode/memory/<key>.md` | sessions in that workspace |
| `global` | `~/.ggcode/memory/<key>.md` | every project (use sparingly) |

Project memory files such as `GGCODE.md` / `AGENTS.md` are a separate mechanism; the memory tools never touch them.

## Tools

- `save_memory(key, content, scope)` - persist a pattern or experience. Re-saving an existing key supersedes it: the previous version is archived under `<store>/.history/` (file name = nanosecond archive stamp), never destroyed.
- `memory_recall(query, scope, limit)` - keyword search over titles and bodies of both scopes (title hit 3 points, body hit 1 point per query token, plus a small usage bonus; `limit` defaults to 8, capped at 20). This is the only way memories reach a session: the system prompt carries a fixed pointer to this tool instead of injecting memory bodies, so call it whenever prior-session knowledge might exist.
- `list_memory(scope, key, as_of)` - list stored keys with content preview and usage; `key` inspects one entry (current content + archived version count); `key` + `as_of` (RFC3339, nanosecond-precise) reads the version that held at that instant. A version holds from its own write until the next version's archive stamp, so the nanosecond stamp distinguishes two versions written within the same second.
- `delete_memory(key, scope)` - remove an entry: the live file is archived to `.history/` with a tombstone and forgotten by the usage index.

Scopes: `all` (default), `project`, `global`.

## Automatic user-preference capture

When the user states a lasting preference in a session ("from now on always run tests with -p=1"), the run-end hook distills it deterministically (marker-phrase matching, no LLM call, Chinese and English) into the project memory entry `user-preferences`: at most 2 captures per run, merged and de-duplicated with the existing entry, capped at 30 entries (oldest dropped first). The entry is an ordinary project memory - inspect or remove it with `list_memory` / `delete_memory`.

## Curator

The TUI and `--plain` runs start a resident memory curator (`internal/agentruntime/memory_curator.go`) that reacts to memory save/delete events with a debounced curation pass (tag, merge duplicates, archive stale temporal facts) over the global and project stores. `pipe`, `daemon`, ACP and desktop sessions do not start one; a memory saved there is curated by the next TUI start.

```yaml
memory:
  curator:
    enabled: true          # default; false keeps the curator from starting
    model: ""              # curator model; empty = the current default model
    sweep: false           # opt-in weekly LLM adjudication round over global memory
    dry_run_rounds: 0      # first N sweep rounds only produce a verdict table
    dry_run: false         # force observe-only for every round
```

## Related

- [project-profiling.md](project-profiling.md) - the on-demand `symbols` tool for package export tables.
- [knowledge-graph.md](knowledge-graph.md) - structured codebase facts with typed edges, a different store from memory.

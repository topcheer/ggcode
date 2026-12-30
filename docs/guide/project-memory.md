# Project Memory

Project memory gives ggcode persistent context about your project across sessions: you write instructions once in a memory file and ggcode loads them automatically (`internal/memory/project.go`).

## File hierarchy

All of these files are loaded and merged when present in the project root:

| File | Source |
|------|--------|
| `AGENTS.md` | Cross-CLI standard (agents.md); the file `/init` creates |
| `GGCODE.md` | ggcode's own convention file |
| `CLAUDE.md` | Claude Code |
| `COPILOT.md` | GitHub Copilot |
| `.cursorrules` | Cursor |
| `.windsurfrules` | Windsurf |
| `.clinerules` | Cline |
| `.github/copilot-instructions.md` | GitHub Copilot |

The same names are also read from `~/.ggcode/` as **global memory** (`~/.ggcode/AGENTS.md`, `~/.ggcode/GGCODE.md`, ...) and apply to every project; project files are loaded after them.

## Nested discovery (monorepos)

Following the AGENTS.md convention, when the agent works on a file it looks for memory files from that file's directory up to the repository root (the directory containing `.git`, at most 64 levels):

```
repo/
├── AGENTS.md              # repo-wide conventions
└── packages/
    └── api/
        ├── AGENTS.md      # API-specific conventions (takes precedence)
        └── src/main.go    # editing this file discovers both files above
```

- **Closest wins** - files nearer the edited file are applied after (and override) repo-level files on the same topic.
- Discovery stops at the repository root; memory from unrelated ancestor directories is never loaded.
- Discovered files are injected lazily the first time the agent touches a file in that subtree, each at most once per session, appended to the conversation as a user turn - the system prompt (and the provider's cache of it) stays valid. See [Prompt Prefix Cache](../design/prompt-prefix-cache.md).

## What to put in these files

Coding standards, architecture notes, common patterns, build commands:

```markdown
# AGENTS.md

## Build
- `npm run build` - compile TypeScript
- `npm test` - run the test suite

## Conventions
- Use named exports, not default exports
- Error handling: throw typed errors, never return null
```

## Saved memories (`save_memory`, `memory_recall`, `delete_memory`)

Besides the memory files, the agent can persist structured notes with the `save_memory` tool:

```
save_memory(key="build-process", content="Run 'make test' before committing")
```

| Scope | Storage | Applies to |
|-------|---------|------------|
| `project` (default) | `.ggcode/memory/` | Current project |
| `global` | `~/.ggcode/memory/` | All projects |

Durable memories are **not** injected into the system prompt: the prompt carries a fixed pointer to the `memory_recall` tool, which searches them on demand by keyword (scope `all` | `project` | `global`), so the prompt stays byte-stable however large the store grows. `delete_memory` removes an auto-saved entry (memory files are not affected); re-saving an existing key archives the previous version.

### Recalling past experience

Completed runs are distilled into a case-based experience store (`.ggcode/memory/experience/`, at most 50 cases, one Markdown file per case with the task, the approach - turns, tools, files - and the outcome). The read-only `recall_experience` tool returns the most relevant cases for a query (lexical scoring, up to 3):

```
recall_experience(query="flaky login test wall time", max=3)
```

The store is also queried once when a failing-strategy pattern is confirmed mid-run, injecting up to 2 matching cases as `## Possibly Related Past Experience`. Re-running the same task updates its case; an empty store injects nothing.

### Pre-compaction fact flush

Before a compaction summarizes the older conversation, constraint-carrying lines from user and assistant messages ("never push directly to main", "must keep X in sync") are merged into the auto-saved `compaction-facts` memory key, so they survive the compaction chain even when the summary drops them. The entry is auto-saved memory and can be deleted like any other.

### Skill suggestions

When the same task shape succeeds a second time with a clean, multi-tool run, the reflection pass records a line in the `skill-suggestions` memory key; `/skill suggest` and `/skill accept <n>` turn a suggestion into a skill draft (see [Slash Commands](slash-commands.md#tools-and-integrations)). Nothing is written to the skill library automatically.

### Garbage collection

At session start ggcode removes expired transient memories (implementation task logs older than 30 days) and superseded evolving entries (older versions of a research note that a newer version replaces). Best-effort; never blocks startup.

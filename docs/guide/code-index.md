# Code Search and the Background Code Index

`code_search` ranks files by BM25 relevance to a natural-language query ("OAuth token refresh logic") and re-ranks the candidates, so it finds conceptually related code rather than exact matches. Use `grep` for exact patterns. The TUI composer's `@file` mention uses the same index for fuzzy file-name completion once it is ready (`Code index ready: N files indexed - @ fuzzy search enabled`).

## What gets indexed

- **Files**: source, config and doc files (`.go .js .jsx .ts .tsx .py .rb .rs .java .kt .swift .c .h .cpp .cc .hpp .cs .php .scala .clj .ex .exs .erl .vim .lua .pl .sh .bash .zsh .ps1 .sql .graphql .proto .thrift .dart .r .yaml .yml .toml .json .xml .html .css .scss .md .txt .rst`), up to 256 KB each.
- **Skipped**: VCS and IDE directories (`.git`, `.svn`, `.hg`, `.idea`, `.vscode`, `.ggcode`), dependency and build output (`node_modules`, `vendor`, `target`, `build`, `dist`, `bin`, `.cache`, `coverage`, `__pycache__`, `.venv`, ...), and nested git repositories (a sub-directory with its own `.git` belongs to its own session).
- **Nothing** when ggcode starts in the home directory: `code_search` then says it is disabled and points at `grep` / `search_files` with an explicit path.

## Budgets

| Limit | Value | Past it |
|---|---|---|
| Files | 50,000 | the walk stops; the rest is not indexed |
| Distinct terms | 1,500,000 (`GGCODE_CODE_INDEX_MAX_TERMS`; negative = unlimited) | the index is truncated and the remaining files stay excluded until the budget is raised |
| Single build | 5 minutes | the indexed subset is published |

`term budget reached ... set GGCODE_CODE_INDEX_MAX_TERMS to adjust, or start ggcode inside a single project` - raise the variable or start ggcode in the sub-project instead of the monorepo root.

## Keeping fresh

The index is built once in the background at startup and cached per working directory under `~/.ggcode/cache/codeindex/` (reused by file mtime; several instances in one directory share it - one builds under a file lock, the others read).

- **Edits through ggcode** (`edit_file`, `write_file`, `apply_patch`, `batch_replace`, `file_ops`, `lsp_rename`, `notebook_edit`, whole-tree git tools) mark the files dirty and trigger an incremental rebuild after a 3-second debounce, in every mode (TUI, pipe, daemon, ACP, A2A).
- **External changes** (editor, `git checkout`, builds) are picked up by a scan every 5 minutes; files that grew past the size cap are dropped.
- **Idle**: after 60 minutes without searches the in-memory index is released; the next `code_search` reloads it from disk.

## Tool parameters

| Parameter | Description |
|---|---|
| `query` | Natural-language description (required) |
| `max_results` | 1-50, default 10 |
| `path`, `type` | Only in legacy mode (no background index) |

The first call on a cold start waits up to 2 seconds for an in-flight build, then answers `code index is being built in the background, please try again in a few seconds`. Design notes: [docs/design/code-index.md](../design/code-index.md).

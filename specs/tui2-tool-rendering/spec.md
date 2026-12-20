# tui2 工具调用行:逐工具族渲染规格

Status: accepted · Scope: `internal/tui2` (opentui shell) + `internal/tool` presentation layer + go-opentui primitives · Supersedes the "7 categories + generic JSON dump" model of #6125/#6126.

## 0. Why a per-tool design

#6126 made every tool's arguments render as labelled fields, but results for
everything outside the 7 bespoke categories still fell through to the raw text,
and the category bodies ignored what each tool *means*. Mining the last 250
sessions (1.63M message events, 403 distinct tool names) shows the transcript is
dominated by a few dozen tools whose results have **stable, parseable shapes**:

| tool | calls | result shape (observed) |
|---|---|---|
| run_command | 329k | shell output; `command failed: exit status N`; harness notes `[non-atomic] …`, `[fallback] …`, `[Error guidance: …]` |
| read_file | 56k | `[indent: tab]` + `NNNN<TAB>code` numbered lines |
| todo_write | 28k | `Todos updated (N total: a pending, b in_progress, c done)` + `[x]/[>]/[ ]` checklist |
| edit/multi_edit/write_file | 65k | diff preview (exists) or `edits[0]: old_text not found …` |
| wait_agent | 21k | `title [running] (7m45s)` + `ID:/Task:/Tool calls:/Phase:` block, or the final report |
| lanchat | 14k | `Message sent to <nick> as agent.` |
| start/wait/read/stop_command | 32k | `Job ID: …` + `Command:/Status:/Duration:/Timeout:/Total lines:/Recent output:` |
| grep | 12k | `path:line: text` hits, `No matches found.` |
| spawn_agent / use_namedagent | 12k | `Sub-agent spawned with ID: sa-N` + hint |
| browser | 6.5k | `URL:/Title:/Page Structure:` or `Result:` or `[error_code=…]` |
| multi_file_read | 5.4k | summary line + `=== FILE: path ===` segments |
| MCP (github/appstore/gitea) | 7k | JSON documents, `mcp[server]: API Error: …` |
| save_memory / list_memory / memory_recall | 6k | `project memory saved: key`; `[scope] key (N archived):` + body; `N match(es) …` + entries |
| git_commit / git_add / git_status / git_log | 4.3k | `[branch hash] subject` + hook output; `Staged N file(s).`; porcelain; oneline |
| cron_* | 3.2k | JSON (`cron_create`), `- cron-N [flags] expr next=…` (list), `ID:/State:/…` (get), `✓ Job … updated` |
| task_*/swarm_task_*/teammate_*/list_agents | 6k | `- id [status] text → tm-N`, `N agent run(s):` + blocks, JSON task objects |
| desktop_control / mobile_device / screenshot | 6k | `OK`, `N. action: OK`, `Platform: iOS`, `Screenshot captured: WxH …` |
| batch_replace / file_ops / multi_file_edit / multi_file_write | 6.4k | JSON `{"summary":…,"results":[…]}` or `✓ path (N bytes)` lines |
| web_search / web_fetch | 2.5k | `N. Title / URL: / snippet`; `Prompt: … --- content` or `HTTP 404: …` |
| runtime / current_time / ci_status / cron_get / ask_user | 4.7k | `Key: Value` blocks; `CI PASSED|IN PROGRESS|FAILED …`; JSON answers |

Each of these deserves a renderer that understands the shape. Everything else
(long tail) gets the generic field/JSON presentation from #6126, so no tool
regresses.

## 1. Design principles

1. **Tool semantics live in `internal/tool`, widgets in tui2.** A UI-agnostic
   `presentation` package function turns `(toolName, args, result, isError)`
   into a list of *blocks*. tui2 maps blocks to go-opentui widgets. The legacy
   TUI, IM and web keep consuming `DescribeToolResult` strings.
2. **Never rewrite tool output.** Parsers may split, label, colour and reorder
   known shapes; when a shape is not recognised the raw text is shown
   verbatim. Parsed fields are always the verbatim substrings.
3. **Header carries identity, body carries structure.** The header shows what
   was done (file, command, agent id, job id, server·tool); the body shows
   inputs not visible in the header, then the result.
4. **Harness annotations are de-emphasised, not hidden.** Paragraphs the
   runtime appends for the model (`[non-atomic]`, `[fallback]`,
   `[Error guidance: …]`, `[Harness Rules — …]`, `[provenance: …]`,
   `[CUSUM Drift]`, `Semantic duplicate:`) render dim below the real output.
5. **Height parity.** Every block kind has one height function backed by the
   same widget option set used to draw it (`HeightFor(width)`), so VirtualList
   measurement equals the drawn lines at every width.

## 2. Block primitives

| Block | Fields | Widget | New |
|---|---|---|---|
| `Text` | text, tone (text/muted/danger/note) | `widgets.Text` | — |
| `Rich` | lines of spans `{text, style-role}`; wrap word/char | **`widgets.RichText`** | go-opentui |
| `Fields` | `[{label, value, valueRole}]`, aligned label column | `RichText` (muted label + value, hanging indent) | — |
| `Table` | headers, rows, per-cell roles, align | `widgets.TextTable` + **`CellStyles`** | go-opentui |
| `Code` | text, lang, optional line-number gutter | `widgets.CodeBlock` (+ **json highlighting**) | go-opentui |
| `Diff` | unified diff | `widgets.Diff` | — |
| `Checklist` | `[{status: done|active|pending, text}]` | `RichText` | — |
| `Label` | section label (localized) | `widgets.Text` | — |

Style roles are resolved by tui2 against the theme: `text`, `muted`, `accent`,
`success`, `warning`, `danger`, `bold`, `underline`.

## 3. go-opentui additions (v0.4.8)

- `widgets.RichText`: `Span{Text, Style, Link}`, `SetSpans`, `SetWrap`, paragraphs
  split on `\n`, word/char wrap via the existing `richLine` layout, `HeightFor`.
  Measures like `Text` so it drops into flow layouts and VirtualList rows.
- `widgets.TextTable.CellStyles [][]core.Style`: per-cell style (zero value →
  table style). Enables status colouring in list renders.
- `CodeBlock`: `json` language family — object keys (string followed by `:`)
  in keyword style, `true/false/null` keywords, strings/numbers as today.

## 4. Per-family rendering

Notation: **header** = collapsed row label; **args** = fields before the
result; **result** = blocks. "Hide" means the key never renders because the
header already carries it.

### 4.1 Shell commands — run_command, bash, powershell
- header: `$ <first-line `# comment` or first command line>` (existing).
- args: `Timeout`, `Detach`, `Dry run` fields; the command renders as a `Code`
  block (`sh`) **without** the leading `# comment` line (it is the header).
- result: split into *output* and *annotations* (§6). Output: if it contains a
  unified diff (`diff --git`/`@@ … @@`) → `Diff`; otherwise `Text`. Lines
  matching `^(ok|FAIL|---\s*(PASS|FAIL)|PASS$)` keep their text; `command
  failed: exit status N` is consumed by the existing exit-status meta and not
  repeated. Annotations → `Text` tone=note.
- states: running → command + "waiting"; cancelled → frozen output, muted.

### 4.2 Background jobs — start_command, wait_command, read_command_output, stop_command, write_command_input, list_commands
- header: `$ <description>` (start) / `Job cmd-N` (others) — job id from args.
- result: parse the fixed block `Job ID:`, `Command:` (continuation lines),
  `Status:`, `Duration:`, `Timeout:`, `Total lines:`, then output after
  `Recent output:` / blank line. Render: `Fields` (`Status` with role by value:
  running=warning, completed=success, failed/cancelled=danger; `Duration`,
  `Total lines`), one-line `Command` (muted, truncated — full command is only
  shown for start_command whose header lacks it), then output `Text`. Unparsed
  text falls back to `Text`.

### 4.3 code_execution
- args: `Code` block (`js`) with a muted summary line (`Code · 662 B · 12 lines`).
- result: console output `Text` (annotations split as §6).

### 4.4 File read — read_file, read_mcp_resource
- header: `▤ Read path` (existing); args: `Offset`, `Limit`.
- result: drop the `[indent: …]` meta line; if ≥ 60% of lines match
  `^\s*(\d+)\t` → `Code` block with language from the file extension and a
  muted line-number gutter built from the captured numbers (preserves the
  tool's own numbering); otherwise `Text`. Truncation notes (`[… lines
  omitted]`) stay as text.

### 4.5 Multi-file read — multi_file_read
- result: summary line → `Fields`-like meta (`requested 2 · ok 2 · failed 0`);
  each `=== FILE: path ===` segment → meta `path · N lines` + the §4.4 code
  block. Header shows the first path (existing).

### 4.6 File edits — edit_file, multi_edit_file, write_file, multi_file_*, apply_patch, batch_replace, file_ops, notebook_edit, undo_edit
- existing diff preview stays. Additions:
  - args: `Replace all`, `Dry run`, `Mode`; for multi-file tools a `Files`
    checklist (`path`) before the diff.
  - JSON results (`{"summary":…,"results":[{path,status,…}]}`) → meta from
    `summary` (digits kept verbatim) + a `Table` of `path | status | matches`
    with status roles (success/danger/muted for skipped).
  - `multi_file_write` text results (`✓ path (N bytes)`) → `Rich` lines with
    `✓` success, `✗` danger.
  - error `edits[0]: old_text not found …` → danger text (existing).

### 4.7 Search — grep, search_files
- header/meta as today. Hits `path:line: text` → `Rich`: path muted, `:line`
  accent, text normal. `files_with_matches` → paths as `Rich` lines. Zero
  hits → muted text. Args: `Type`, `Glob`, `After/Before/Context`, `Ignore
  case`, `Mode` (existing).

### 4.8 Listing — glob, list_directory
- list_directory entries `name  [dir]` / `name  [file] (N bytes)` → `Rich`:
  name (dirs accent+bold), type/size muted. glob → paths as text lines.

### 4.9 Web — web_search, web_fetch, browser
- web_search: `N. Title` / `   URL: …` / snippet → `Rich` per result (number
  muted, title bold, URL accent+underline, snippet text), blank line between.
- web_fetch: hide the `Prompt: … ---` echo (args show it); body `Text`;
  `HTTP 4xx/5xx` / `fetch failed` → danger.
- browser: `URL:`/`Title:` → `Fields`; following text → `Text`; `Result:` →
  text; `[error_code=…]` → danger.

### 4.10 Agents — spawn_agent, use_namedagent, wait_agent, list_agents, cancel_agent, subagent_context, delegate, send_message, report_to_leader, leader_inbox
- spawn/use_namedagent: result `Sub-agent spawned with ID: sa-N` / `Named
  subagent 'x' started with ID: sa-N` → `Fields` (`ID` accent) + muted hint.
  args: `Task` as summary+body, `Model`, `Mode`, `Isolation`.
- wait_agent: status block `title [state] (elapsed)` + `ID/Task/Tool
  calls/Phase` → `Rich` first line (title bold, state role, elapsed muted) +
  `Fields`; a final report (no block) → `Text`.
- list_agents: `N agent run(s):` + indented blocks → `Table`
  `ID | State | Elapsed | Task` (state roles), "No agent runs" → muted.
- subagent_context: first line → meta; `current tool:`/`tool calls=…` →
  `Fields`; events → text.
- send_message / report_to_leader: guidance text → muted.

### 4.11 Teams & tasks — task_*, swarm_task_*, teammate_*, team_*
- list-shaped results `- id [status] text → owner` → `Table`
  `ID | Status | Text | Owner` with status roles (completed=success,
  in_progress/working=warning, failed/danger, idle/pending=muted).
- JSON task objects → `Fields` (`ID` accent, `Status` role, `Subject` bold) +
  `Description` summary/body; list JSON arrays → `Table`.
- teammate_results: `─── name (tm-N, last active …) ───` → meta + report text.
- create/delete/restore team: text.

### 4.12 Scheduling — cron_*, sleep, current_time, runtime, restart
- cron_create JSON → `Fields` (`ID` accent, `Cron` code, `Next fire`,
  `Type`, `Queue`); validation errors → danger.
- cron_list lines → `Table` `ID | State | Cron | Next` (paused=muted,
  active=success).
- cron_get `Key: Value` block + `Prompt:` → `Fields` + body.
- cron_update/delete `✓ Job …` → one line with ✓ success.
- sleep → muted one-liner. current_time/runtime → `Fields` (aligned).

### 4.13 Git — git_*, pr_delta, ci_status, merge_preflight, merge_worktree
- git_status porcelain → `Rich` per line: code role (`??`/`A` success-ish
  accent, `M` warning, `D` danger, `R` accent) + path; branch line → meta.
- git_log oneline → `Rich`: hash accent + subject.
- git_diff/show/blame/merge_worktree → `Diff` when a diff is present, else
  text; `--stat` tables stay text.
- git_commit → `Rich`: `[branch hash] subject` accent; `N files changed…`
  muted; hook output (`[pre-commit]…`, `[Pre-commit scan]…`) note tone.
- git_add `Staged N file(s).` → one line. ci_status → `Fields` with state role
  (PASSED success / IN PROGRESS warning / FAILED danger) + run id.

### 4.14 Memory & knowledge — save_memory, delete_memory, list_memory, memory_recall, session_recall, recall_*, knowledge_graph, goal_graph, skill, scan_todos, code_health, dep_graph, why, review_changes, symbols
- save/delete → one line (`key` accent). list_memory `[scope] key (N):` →
  meta + body. memory_recall header `N match(es)` + entries (`[scope] key
  (updated …, score …)` meta + snippet). Trees/graphs → text.

### 4.15 todo_write
- header: `Todo 3/10 done` (from args). Body: `Checklist` from args
  (`✓` success, `▸` warning, `○` muted). Errors (`invalid status …`) → danger.

### 4.16 Desktop / mobile / share / IM — desktop_control, mobile_device, screenshot, im, send_file_to_mobile, start_share, stop_share, warp, clipboard, open_editor
- `OK` → muted one-liner. `N. action: OK` → `Rich` lines. `Platform:`,
  `Screenshot captured:`, `Message sent/File … uploaded` → `Fields`/one line.
  Observations (UI trees) → text.

### 4.17 Worktrees & planning — enter/exit_worktree, list_worktree, enter/exit_plan_mode, set_goal
- `Created worktree at PATH (branch: X). Base: …` → `Fields` (`Path` accent,
  `Branch`, `Base`). Others → text.

### 4.18 LSP — lsp_*, symbols
- `Name (N) l:c-l:c` → `Rich` (name accent, count muted, range muted).
  `no supported LSP server …` → muted.

### 4.19 ask_user
- JSON → `Fields` (`Status` role, `Title` bold) + answers as `Rich`
  (`Q title` → `answer`). Validation error → danger.

### 4.20 MCP / plugin — `mcp__server__tool`
- header `Tool · server` (existing). args → fields (existing). result: pure
  JSON → `Code` (`json`, indented); `mcp[server]: API Error: …` → danger;
  else text.

### 4.21 Everything else
- #6126 generic: fields + structured `DescribeToolResult` + JSON indent.

## 5. States
- running: args blocks + "waiting for result…" (existing).
- failed: result blocks use danger where the shape is an error; structured
  success shapes never colour as error even when `isError` (e.g. a JSON error
  body keeps its table but gets a danger header line).
- cancelled: muted body (existing).
- restored history: same renderer, no duration (existing).

## 6. Harness annotations
A result is split at the first blank line that precedes a paragraph starting
with one of: `[non-atomic]`, `[fallback]`, `[Error guidance:`, `[Harness
Rules`, `[Rules —`, `[provenance:`, `[CUSUM Drift]`, `Semantic duplicate:`,
`[Harness`, `[Overseer:`. Everything from there on is a *note* block (dim),
the rest is the tool output. If the whole result is a note, it is still shown.

## 7. Tests
- go-opentui: `richtext_test.go` (wrap, CJK width, HeightFor == drawn rows,
  paragraph split, link hit), table cell styles, json highlighting; storybook
  fixture + goldens.
- `internal/tool`: one table-driven test per family with the real sample
  shapes from §0 (verbatim field assertions; fallback cases for unrecognised
  text; annotation splitting).
- `internal/tui2`: block→widget mapping, height parity at 40/84/150 columns for
  every block kind, header labels (Todo/Job/agent), error/cancelled tones,
  i18n of labels.

## 8. Rollout
go-opentui v0.4.8 → ggcode `go get` → feature branch → PR → CI green → merge →
rebuild `bin/ggcode`. No behaviour change for legacy TUI / IM / web (they keep
using the string presentation).

## 9. Implementation log

- go-opentui v0.4.8 (tag `v0.4.8`, commit `84c482e`): `widgets.RichText`
  (`richtext.go`), `TextTable.CellStyles`, `CodeBlock` json family +
  `LineNumberStart`; storybook `rich_text` fixture; race suite green.
- `internal/tool/blocks.go`: the `PresBlock` model (`Text/Label/Rich/Table/
  Code/Diff/Checklist`), `ArgBlocks` (args → fields + code bodies with language
  hints), `SplitHarnessNotes`, `ParseNumberedLines`, `IsUnifiedDiff`,
  `langForPath`.
- `internal/tool/result_pres.go` / `result_pres2.go`: `ResultBlocks(name, args,
  result, isError) ([]PresBlock, ok)` with the per-family parsers (§4.1–4.20),
  `ParseJobResult`, status-role mapping, JSON document → identity fields +
  results table + bodies, and the unknown-tool fallback (`ok=false`).
- `internal/tool/labels.go`: `todo_write` header `Todo done/total`.
- `internal/tui2/tool_row_blocks.go` + `tool_row.go`: block → widget mapping
  (`RichText`, `TextTable` + cell styles, `CodeBlock` with gutter, checklist
  rows), `itemHeight` measured with the drawing widget so VirtualList
  measurement equals the drawn rows, command → `sh` code block, unstructured
  text results keep the localized `result` label.
- Deviations from §4: `Fields` blocks are emitted as `Rich` lines (muted label +
  value) rather than an aligned label column; `read_file` requires every line
  to be numbered (mixed content falls back to text) so the rebuilt gutter is
  always faithful; list tables keep a leading count line (`2 scheduled job(s):`)
  as a muted caption above the table.
- Tests: `internal/tool/result_pres_test.go` (families, real shapes),
  `internal/tui2/tool_row_blocks_test.go` (mapping, height parity at 40/80/120,
  command code block, checklist glyphs) plus the updated category tests.
- Not covered by a family parser (generic path): `knowledge_graph`,
  `goal_graph`, `why`, `review_changes`, `skill`, `scan_todos`, `code_health`,
  `dep_graph` bodies, `delegate`, `merge_preflight`, `list_worktree`,
  `enter/exit_plan_mode`, `warp`, `open_editor`.

### Round 2 — the human never sees the model's fence; outputs get panels

- **Fence stripping.** The agent fences every persisted tool result for the
  model (`<untrusted_tool_output source="x">` + `UNTRUSTED DATA` banner,
  `internal/agent/untrusted_spotlight.go`); restored rows therefore rendered
  the fence verbatim. `tool.StripUntrustedOutput` removes it (partial fences
  while streaming included, escaped spoofed close tags restored) and is applied
  where results enter the UI: `tui2.entryFromMessage` (session restore),
  `toolResultDisplay` (generic path), `ResultBlocks` (defensive) and
  `DescribeToolResult` (IM / web / mobile / legacy TUI share it). Live stream
  results never carried the fence.
- **Output panels (`BlockOutput`).** Multi-line tool output is no longer bare
  text: it renders as a panel — `widgets.RichText` with the code background and
  one styled line per output line — mirroring the code panels used for inputs.
  Single-line results stay inline. Applies to command/job/console output, MCP
  and unknown-tool text, file listings, UI trees, error text, agent reports,
  page bodies and memory snippets (prose without status colouring).
- **Terminal colouring (`tool.TerminalLines`).** Console-style output is coloured
  by status vocabulary only, never rewritten: go test verdicts (`ok`, `--- FAIL`,
  `=== RUN`, `?` no-test-files lines, `panic:`), CI/job words anywhere in a line
  (`completed success`, `failure`, `in_progress`, `skipped`), leading verdicts
  (`MERGED`, `Error:`, `warning:`, `exit status N`, `✓`), `git status --short`
  rows inside command output (`??` accent, `A` green, `M` amber, `D` red),
  leading short commit hashes, dimmed durations and timestamps. For a failed call
  unmarked lines take the danger tone.
- **Unnumbered file content** (`read_file` of markdown/unknown types) renders as
  a code block in the file's language instead of text.
- Tests: `untrusted_test.go` (fence shapes + fenced job/DescribeToolResult),
  `output_test.go` (every colouring rule, verbatim round-trip, family routing),
  `tool_row_blocks_test.go` `TestRestoredResultsStripSpotlightFence`,
  `TestOutputPanelHeightAndDraw` and the on-screen end-to-end
  `TestRestoredToolOutputRendersAsPanelOnScreen` (real tcell sim: no fence text,
  panel background painted, status line coloured, row count matches the plan).

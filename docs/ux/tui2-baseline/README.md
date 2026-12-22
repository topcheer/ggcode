# tui2 UX baseline

Baseline for the layout polish merged in PR #6070 (commit `1543b232d`).

## Capture procedure

Run the installed binary in a pty at the two target sizes and capture the pane:

```sh
# compact
stty cols 80 rows 24
script -q /tmp/tui2-80x24.typescript /Volumes/new/ggai/ggcode/bin/ggcode
# interact, then Ctrl-D; convert the typescript to text/png with your terminal capture tool

# tall
stty cols 120 rows 40
script -q /tmp/tui2-120x40.typescript /Volumes/new/ggai/ggcode
```

Or under tmux:

```sh
tmux new-session -d -s tui2-base -x 80 -y 24 /Volumes/new/ggai/ggcode/bin/ggcode
tmux capture-pane -p -t tui2-base > baseline-80x24.txt
tmux kill-session -t tui2-base

tmux new-session -d -s tui2-base -x 120 -y 40 /Volumes/new/ggai/ggcode/bin/ggcode
tmux capture-pane -p -t tui2-base > baseline-120x40.txt
tmux kill-session -t tui2-base
```

## Checkpoints

- [x] No top header row; session/brand information is not lost.
- [x] Sidebar is on the right, with readable spacing at 80×24.
- [x] Transcript role markers are colored dots/glyphs with no YOU/ASSISTANT/TOOL/THINKING words.
- [x] Composer, status, and queued count remain visible.
- [x] Sidebar filtering, session switching, and panel opening still work by keyboard.
- [x] No clipped actions in compact width; no excessive empty bands at tall height.

Store final captures next to this file as `baseline-80x24.*` and `baseline-120x40.*`.

## Final comparison (2026-12-17)

Final captures: `docs/ux/tui2-final-80x24.txt` and `docs/ux/tui2-final-120x40.txt`.

| Checkpoint | 80×24 | 120×40 | Result |
|---|---|---|---|
| No top header row | pass | pass | session/brand information remains in the right sidebar |
| Sidebar on the right | pass | pass | fixed 26-column sidebar; no overlap at either size |
| Role markers | pass | pass | `○`/`●`/`❯` glyphs present; no YOU/ASSISTANT/TOOL/THINKING labels |
| Composer and status visible | pass | pass | `❯ Message or /command…` and `● Ready` at both sizes |
| No clipped primary actions | pass | pass | compact view keeps composer/status; tall view has no excessive empty band |

Color itself is not represented in plain-text captures; `TestRoleColorsAcrossThemes`
verifies the dark, light, and high-contrast role-color mappings, and
`TestThemeContrastMeetsAccessibilityFloors` keeps their contrast above the
accessibility floors.

### Small-size and locale checks

- `docs/ux/tui2-final-60x15-zh.txt` — 60×15 with `/lang zh-CN`: no crash; composer and
  status remain visible; the long Chinese placeholder truncates with an ellipsis rather
  than pushing the status line off-screen.
- `docs/ux/tui2-final-80x24-light-command.txt` — 80×24 after `/theme light`: the command is
  accepted and reports "Restart ggcode to apply"; the live palette switch is covered by
  `TestThemePickerAppliesLive` and `TestRoleColorsAcrossThemes`.
- `TestTinyLayoutKeepsComposerUsable` — 40×10 render keeps the composer focused and
  produces a non-empty screen.

## Tool-call rows (2026-12-20)

tui2 renders every transcript tool call from a per-category plan
(`internal/tui2/tool_row.go`, category mapping in `internal/tool/category.go`).
The collapsed row stays one line: category glyph + friendly label + status /
duration / expand affordance. Expanding renders the category-specific body.

### Category matrix

| Category | Glyph | Tools (representative) | Collapsed row | Expanded body |
|---|---|---|---|---|
| Read | `▤` U+25A4 | `read_file`, `multi_file_read`, `list_directory` | `▤ Read README.md · 0.1s` | meta `path · N lines` (localized count) + secondary args (`Offset  120`, `Limit  50`) + file content: a syntax-highlighted code block with a muted line-number gutter that starts at the read offset (`NNNN<TAB>` output is parsed back into code + numbers; `[indent: …]` dropped); `multi_file_read` shows a `summary` line and a `path · N lines` meta per segment |
| Edit | `✎` U+270E | `edit_file`, `write_file`, `multi_edit*`, `multi_file_edit`, `multi_file_write`, `apply_patch`, `batch_replace`, `notebook_edit` | `✎ Edit internal/tui2/entry.go · 1.2s` | meta `path · +12 −3` + secondary args (`Replace all`, `Dry run`) + colored unified diff (add=green, del=red, hunk=accent); multi-file diffs carry `--- path` segments; a failed edit appends the error `result` section. JSON results (`batch_replace`, `file_ops`, `multi_file_edit`) render `Summary` + a `path | status | matches` table with status colors; `multi_file_write` text results render `✓`/`✗` colored lines |
| Search | `⌕` U+2315 | `glob`, `grep`, `search_files`, `code_search` | `⌕ Search CategoryOf · 0.1s` | meta `N matches · M files` (`glob`: `N files`; zero hits: `0 matches · no matches`) + secondary args (`Type  go`, `After  3`, `Ignore case`) + hits as styled lines (path muted, `:line:` accent, content verbatim) |
| Command | `$` | `run_command`, `bash`, `powershell`, `start_command`, `stop_command`, `*_command` | `$ ls -la · 0.8s` | multi-line commands as an `sh` code block (the leading `# comment` the header carries is dropped) + secondary args (`Timeout  30`, `Detach`) + `exit status N` when the result carries one (`Command failed: exit status N` / `[Exit Code] N`; never fabricated) + `output` section (or `no output`); output containing a unified diff renders as a diff. Background jobs (`wait/read/stop_command`) render `Status  completed   Duration  32s   Lines  134` (status colored) + the job's command as code + output; harness notes (`[fallback] …`, `[Overseer: …]`) are split off and dimmed |
| Web | `◈` U+25C8 | `browser`, `web_fetch`, `web_search` | `◈ Fetch example.com · 0.4s` | argument fields (`URL  …`, `Action  navigate`, `Wait for  #app`) + body. `web_search` results render per result: numbered bold title, underlined accent URL, snippet text, blank line between; `web_fetch` hides the echoed prompt and colors HTTP errors red; `browser` shows `URL`/`Title` fields + content |
| Agent | `◆` U+25C6 | `spawn_agent`, `teammate_*`, `task_*`, `swarm_*`, `cron_*`, `*_namedagent`, agent/team management | `◆ Spawn agent … · click` (click opens the live agent panel); `todo_write` header shows `Todo 3/10 done` | argument fields + structured result: `wait_agent` → bold title + `[state]` colored + `(elapsed)` then `ID`/`Tool calls`/`Phase` fields; `list_agents` → `ID | State | Elapsed | Task` table; `cron_list`/`teammate_list`/`swarm_task_list` → tables with status colors; `task_*`/`ask_user`/`cron_create` JSON → identity fields (`ID` accent, `Status` colored, `Subject` bold) + bodies; `todo_write` → checklist (`[x]` green, `[>]` amber, `[ ]` muted); model guidance (`send_message`…) muted |
| Generic | `●` U+25CF | MCP/plugin/unknown tools | `● Create Issue · github · 0.3s` (MCP: humanised tool name, server as qualifier) | argument fields + result: pure JSON as a highlighted `json` code block, `mcp[server]: API Error: …` red, otherwise a `result` section (see below) |

### Argument fields (all tools)

Every category renders arguments through one data-driven presentation
(`tool.DescribeToolArgs` in `internal/tool/args_pres.go`), so built-in,
plugin and MCP tools need no per-tool code:

- Key order is the order the caller used (JSON maps are unordered; the raw
  document is decoded in order). Well-known keys get labels (`file_path` →
  `File`, `before` → `Before`); other keys are humanised (`maxCount` → `Max
  Count`, `user_id` → `User ID`).
- Empty values, `false` booleans, `null`, empty lists/objects and the
  `description` that already forms the row header are dropped; `arg_rationale`
  (audit metadata) is never shown.
- Values by shape: short single-line values inline (`Pattern  needle`); long or
  multi-line text as a muted summary (`Content  ·  1.2 KB · 34 lines`) followed
  by the text — or by a highlighted code block for commands (`sh`), file
  `content` (language from the written path) and `code`; short string lists
  inline (`Labels  bug, tui`), longer lists as a bulleted body; nested
  objects/arrays as a shape summary + a highlighted `json` code block (HTML not
  escaped); `true` flags as a bare label (`Ignore case`).
- Category rows hide the keys their header/meta already shows (the path,
  pattern, command or diff texts) and only add what is new; generic/Agent/Web
  rows show every field. Short values are regular text with muted labels, flags
  and summaries muted.
- Results go through the per-family presentation (`tool.ResultBlocks` in
  `internal/tool/result_pres*.go`, designed in `specs/tui2-tool-rendering/`):
  styled lines, tables with status colors, code with gutters, checklists and
  diffs for the ~20 tool families that have a recognizable output shape (see the
  matrix). Tools without a family parser keep the generic path:
  `tool.DescribeToolResult` when the tool layer has a structured view, otherwise
  a pure JSON document highlighted (`{"number": 6126}`), anything else verbatim
  under a muted `result` label. Raw tool output is never rewritten: parsers only
  split, label and colour; every value is a verbatim substring.
- **The model's fence never reaches the screen.** Persisted results are fenced
  for the LLM (`<untrusted_tool_output source=…>` + `UNTRUSTED DATA` banner,
  `internal/agent/untrusted_spotlight.go`); `tool.StripUntrustedOutput` removes
  it where results enter the UI (session restore, generic path, `ResultBlocks`,
  and `DescribeToolResult` for IM/web/mobile), so restored rows render exactly
  like live ones.
- **Output panels.** Multi-line output renders as a panel with the code
  background (one styled line per output line) instead of bare text; single-line
  results stay inline. Console-style output is coloured by status vocabulary only
  (`ok`/`--- FAIL`/`=== RUN`, `completed success`/`failure`/`in_progress`,
  `MERGED`, `Error:`/`warning:`, `git status --short` rows, short hashes,
  dimmed durations/timestamps); prose (pages, reports, memory) uses plain panel
  lines. Unnumbered file content is a code block in the file's language.

### State and timing

- Colors carry state (the glyph never changes with state): running = Warning,
  failed = Danger, cancelled = Muted, success = Success (gutter icon color; the
  success header text stays Accent bold).
- Durations render as `<0.1s`, `0.4s`, `12s`, `1m12s`; unknown timing (restored
  history) renders no duration at all.
- Header suffix priority: `failed` > `cancelled` > `running <elapsed>` >
  `<duration>`. Collapsed rows carry no "click to expand" hint: the whole row is
  already the click target (Alt+E toggles it), and repeating the hint on every
  row was noise. Spawn rows keep `· click` because they open the live agent
  panel instead of expanding. Collapsed thinking blocks likewise show only
  `N chars`.
- A 1-second ticker (started/stopped with the status spinner) refreshes only
  running tool rows, so the elapsed suffix updates live without touching the
  rest of the transcript.
- A tool abandoned by a cancelled/failed turn is marked `cancelled` with a
  frozen duration; it never renders as a successful call.
- Restored history rows go through the same renderer. The session log records
  no per-call timing, so those rows show no duration at all.

### Tests pinning the matrix

- `internal/tool/category_test.go` — full tool-name-to-category mapping.
- `TestToolCategoryGlyphsAreDistinct`, `TestToolMarkerGlyphPerCategory` — glyph matrix.
- `TestToolHeaderSuffixComposition`, `TestCollapsedRowsExposeExpandAffordance` — header/suffix/affordance.
- `TestEditToolBodyRendersDiffWithCounts`, `TestCommandToolBodyShowsOutputAndExitStatus`,
  `TestSearchToolBodySummarizesHitsAndZeroHits`, `TestReadToolBodyMetaAndContent`,
  `TestGenericToolBodyRendersArgFieldsAndResult`, `TestGenericToolBodyLongAndNestedArgs`,
  `TestCategoryBodiesSurfaceSecondaryArgs`, `TestUnknownJSONResultIsIndented` — per-category bodies.
- `internal/tool/args_pres_test.go` — field ordering, labels/humanising, hide
  rules, value shaping, `SplitMCPToolName`, MCP header, `PrettyJSONText`.
- `internal/tool/result_pres_test.go` — per-family result parsers with real
  session shapes: harness-note splitting, numbered file reads, job blocks,
  todo checklists, agent blocks, list tables, JSON documents, git/search/listing,
  web, memory, CI/LSP, MCP and the unknown-tool fallback.
- `TestStructuredResultBodies`, `TestStructuredBodiesMeasureAndDraw`,
  `TestWebToolBodySearchResults`, `TestCommandCodeBlock`, `TestChecklistGlyphs`,
  `TestRestoredResultsStripSpotlightFence`, `TestOutputPanelHeightAndDraw`,
  `TestRestoredToolOutputRendersAsPanelOnScreen` (real tcell sim: no fence text,
  panel background painted, status line coloured)
  (`internal/tui2/tool_row_blocks_test.go`) — block-to-widget mapping, height
  parity at 40/80/120 columns, code gutters, status colors, output panels.
- `internal/tool/untrusted_test.go` — spotlight fence shapes (full, partial while
  streaming, escaped close tags) and fenced job/`DescribeToolResult` results.
- `internal/tool/output_test.go` — every terminal colouring rule with a verbatim
  round-trip check, panel routing per family.
- `TestExpandedToolBodyHeightMatchesRenderedLines` — plan height equals rendered rows at two widths.
- `TestToolResultFreezesMeasuredDuration`, `TestElapsedTickerUpdatesRunningRow`,
  `TestTurnCancelMarksRunningToolCancelled`, `TestElapsedTickerStopsWithTurn` — state/timing.
- `TestRestoredHistoryUsesCategoryRendererWithoutDuration`, `TestSessionSwitchKeepsCategoryRendering` — history parity.


## Anchored dropdowns (2026-12-20)

go-opentui v0.4.9 adds `widgets.Dropdown`: a true floating list anchored to
a node (opens below it, flips above near the screen bottom, shrinks when
neither side fits, clamps horizontally, closes on pick / outside click / Esc /
Tab, re-places itself on resize) and `App.ShowDropdown`, which pushes it as
the top modal layer with the list focused. Design notes:
`specs/tui2-dropdown/spec.md`.

tui2 consumers:

- Sidebar **History** is a one-row trigger `History ▾ N` instead of a permanent
  five-row viewport. Click / Enter / Space on it (or its row) opens every older
  session as a dropdown under the trigger; the active session is preselected and
  a pick switches sessions. Filtering the sidebar (`Alt+F`) still renders
  matching history rows inline so results stay visible while typing; clearing
  the filter restores the trigger. The trigger survives short terminals when at
  least one row is free after the Today rows. Keyboard: the palette command
  `Open session history` (`Ctrl+P`) opens the dropdown anchored to the trigger.
- Status bar **model** segment (`<model> ▾`, hidden until a model is
  configured): every configured model with vendor/endpoint as the description,
  `current` marked, models without a key disabled, plus `Search models…`
  which opens the full picker (Alt+M unchanged).
- Status bar **mode** segment (`SUPERVISED` / `BYPASS`): Supervised / Bypass
  with `current` first; Shift+Tab cycling unchanged.

Tests: `internal/tui2/dropdown_test.go` (trigger-only sidebar, anchored panel,
keyboard and mouse picks, Esc, filter keeps rows inline, status-bar dropdowns,
no stacking on an open layer) plus `widgets/dropdown_test.go` and
`opentui/dropdown_test.go` in go-opentui.

## Render polish (2026-12-20)

Transcript polish modelled on the reference TUI (collapsed thinking rows carry
their duration, tool calls preview their body, todos surface in the sidebar).

### Thinking rows

- Expanded thinking renders as **markdown** through the assistant path
  (`newMarkdownNodeWith`) with a muted base style (muted headings, bullets and
  links; code keeps its colours). No whole-block italics. Height comes from
  `markdownHeightWithTables`, exactly like assistant text.
- The collapsed header reads `Thinking 10.3s`. `Entry.ReasoningStarted` is
  stamped on every creation path (`flushDeltas`, `appendReasoningText`, the
  `</think>` promotion); `Entry.ReasoningDuration` freezes when the block ends
  (first assistant delta, a tool/agent row, `finishTurn`). While open, the
  existing 1s elapsed ticker also calls `refreshOpenReasoningRows`. Restored
  history has no timing and shows `Thinking · N chars`.
- Strings go through `trUI` (`Thinking`, `char`/`chars`; zh: 思考, 字符).

### Tool rows: 12-line preview

- A collapsed tool row is the header plus up to `toolPreviewLines = 12` body
  lines. Click (or Alt+E) toggles the full body and back. When lines are
  hidden the header suffix adds `+N lines · click` (`Read entry.go · 0.1s ·
  +37 lines · click`); a body that fits stays bare. Spawn rows keep only their
  `click` (they open the agent panel).
- The cap lives in the item layer: `toolBodyPlanFor(e, cw)` projects the
  width-independent item plan into the items to draw plus the hidden count,
  cached per (width, expanded) on the entry. `toolBodyHeight` and
  `addToolBodyNodes` both consume that plan, so VirtualList measurement and
  drawing cannot disagree. The item plan is validated on every access before
  the plan cache is consulted: a streamed result, a state flag or a language
  switch rebuilds the items and with them the cached projection, even at an
  unchanged width (otherwise a finished row kept its "waiting for result"
  placeholder).
- Partially showable items (text/meta/rich/code/output/diff) are cut to the
  remaining lines with a trailing `…`; code is cut through the real
  `CodeBlock` measurement (long lines wrap, gutters shift); output panels keep
  whole lines and end on a muted `…` row. Atomic items (labels, tables,
  checklist rows) are shown whole or hidden together with everything after
  them; a label is dropped when the section it titles cannot start.

### Todos

- `checkGlyph` renders `[x]` done, `[.]` in progress, `[ ]` pending (inline
  `todo_write` checklist is visible through the preview).
- Sidebar **TODO** section between the history list and the dashboard, only
  while the session has an open todo: hidden when the list is empty and again
  once every item is settled (done / failed / blocked / cancelled, like the
  legacy TUI); a new open item brings it back. The list stays reachable from
  the tasks panel. Visible state: title `TODO 2/5`, rows `glyph content`
  truncated to width, at most six rows then `+N more` (zh: `+N 更多`). Any row
  or the title opens `OpenTasks`. Height is budgeted in `applySidebarHeights`
  (`todoH` in `nonHistory`, `total`, `fixed`), so it follows the compact
  layout and `applySidebarAuto` like the other sections.
- Structural blank rows around the **SubAgents** section: one row between the
  TODO list and the `SUBAGENTS` header, one between the agent rows and the
  stats block (`input` / `output` / `cached input` / `cache ratio`), so the
  three stacked lists never read as one. Each row exists only while both
  neighbours are on screen; it is part of the fixed height budget
  (`agentsGapH`), so a short column shrinks the agents section itself before
  the separation disappears. Tests: `internal/tui2/sidebar_section_gaps_test.go`.
- Sidebar token stats come from `AgentBackend.Info()`: the usage bucket of the
  session's current vendor/endpoint, falling back to the session total when
  that bucket is empty (a session must never show `input 0 / output 0` while
  it has recorded spend). Tests: `backend_usage_fallback_test.go`.
- Sidebar vendor usage (the `Usage` row with balance / quota windows) describes
  the provider the active session talks to: the session's own
  vendor/endpoint/model when the config resolves it, otherwise the configured
  selection - the one `applySessionProvider` leaves the agent on when a restored
  session names a vendor, endpoint or key the config no longer has. A failing
  probe renders `probe failed` (never a blank section); a provider without a
  probe renders no row. Switching sessions or re-running `/model` re-probes and
  drops the in-flight result of the previous selection. Tests:
  `cmd/ggcode/tui2_usage_retry_test.go`, `internal/tui2/sidebar_usage_test.go`.
- Live state: `applyToolChunk/Done/Result` call `syncTodosFromTool`, which
  parses the `todo_write` arguments (`{"todos":[{id,content,status}]}`); an
  empty list clears the section, a partial JSON chunk is ignored. Restored
  sessions (`New`, `SetMessages`, `AppendMessage`) replay the last
  `todo_write` from history; `NewSession` clears it (the host's `OnNewSession`
  path reaches the same state through `SetMessages(nil)`).

Tests: `internal/tui2/render_polish_test.go` (markdown thinking, live and
frozen thinking durations, preview cap / atomic items / height parity /
click toggle / result arriving at a constant width, sidebar TODO section
live + restored + narrow layout) plus the updated `tool_row_test.go`,
`shortcuts_test.go`, `history_tool_test.go`, `shell_test.go` and
`tool_row_blocks_test.go` assertions.

## Agents sidebar + full-screen view (2026-12-20)

Sub-agent and swarm progress left the main transcript. The chat panel now
reads as a conversation with the leader; the workers live in the sidebar, in a
full-screen view and in the status strip. Files: `internal/tui2/agent_sidebar.go`,
`internal/tui2/agent_view.go`, `agents.go`, `agent_panels.go`.

- **Hidden orchestration rows.** `hiddenAgentTool(name)` hides every
  `ToolCategoryAgent` call from the transcript (chunk, call-done, result and
  restored history) except the keep-list whose results the user reads:
  `delegate`, `leader_inbox`, `teammate_results`, `team_review_digest`,
  `wait_agent`. The category map (`internal/tool/category.go`) stays the
  source of truth, so new `task_*` / `swarm_*` / `cron_*` / `*_namedagent`
  tools hide without further edits. A nameless first chunk still creates the
  usual placeholder row; it is dropped again as soon as the name arrives.
- **Sub-agent progress rows** (`EntrySubagent`) are no longer appended to
  `s.entries`. The records stay in `agentEntries`: `/export` appends an
  `### Agent` block per tracked agent, `/info` counts them, and `/find`
  indexes them (an agent hit opens the full-screen view instead of scrolling).
- **Sidebar `SUBAGENTS n/m` section** between History and the dashboard, visible
  only while agents are tracked: header with working/total counts (click opens
  the Agents panel; a teammate parked at `idle`/`shutdown` counts as not
  working), one row per agent - status dot, name, elapsed, current
  tool or status - capped at six rows followed by `+N more`. Row click opens the
  full-screen view. Elapsed time (`StartedAt` stamped at first sight, `Duration`
  frozen at completion) ticks once per second while any agent runs, including
  after the leader's turn ended (teammates keep working). The section is part
  of `applySidebarHeights`: it never exceeds a third of the usable height and
  yields before the fixed chrome.
- **Full-screen agent view** (`OpenAgentView`): header `name · status · elapsed
  · kind[ · model]`, then the agent's conversation rendered with the main
  panel's vocabulary - text as Markdown, `Thinking · N chars` rows that expand
  into muted Markdown, tool rows with the shared label/suffix helpers whose
  bodies use `addToolBodyNodes` when expanded. Data comes from
  `Backend.AgentContext`, which the runtime backs with the same rings the
  `subagent_context` tool reads (`subagent.Manager.Snapshot/RecentEvents` for
  `agent-*`, `swarm.Manager.TeammateSnapshot` for `tm-*`); a tool result fills
  the matching open call so call and output share one row. Consecutive text and
  reasoning events merge into one block - the rings only coalesce deltas that
  land within a 50 ms window, so a slow stream arrives as one event per chunk,
  and the view shows one `Thinking` row per model block, not per chunk; any
  other event kind starts a new block. Without a ring (or
  on error) the view falls back to the streamed `AgentState` text/reasoning and
  says so in a notice row. Live updates re-fetch at most once per second and
  keep the scroll position unless the viewport is at the bottom (then it
  follows). Esc returns to the transcript. `←`/`→` switch the view to the
  previous/next tracked agent in place (wrapping; the footer hint advertises it
  only while more than one agent is tracked). Openers: sidebar rows, the status
  strip, `/find` hits, Enter inside the agent list panels (Agent loop /
  Subagents / Swarm) and Enter in the `/agents` overview (see below).
  `Alt+A` opens the overview.
- **Agents & teams overview** (`OpenAgents`, `/agents`, `Alt+A`, the sidebar
  header, the status strip): a list panel, one hover/click hotspot per agent -
  status icon + name, then `status · elapsed · current tool` - and a status
  card in the detail pane (status, elapsed, kind, id, team, tool, started/ran).
  It never shows an agent's task text, streamed output or result: those belong
  to the full-screen view behind Enter. The cursor starts on the primary agent
  (first working, else first unfinished, else the most recent); `↑`/`↓` move it,
  a click moves it too, Enter opens that agent's full-screen view. The rows
  refresh live; elapsed times tick once per second while anything works.
- **Status strip** `◆ N agents` between the status message and the sidebar
  hint: bold while something runs, dim once everything finished, click opens
  the Agents panel. Hidden without agents and below 60 columns so the
  mode/model controls stay visible.

Tests: `internal/tui2/agent_sidebar_test.go` (predicate, hidden rows incl.
placeholder and restored history, find jump, sidebar section incl. `+N more`
and tight-height layout, full view render/toggle/Esc/fallback/live follow,
status strip) and `agents_test.go` (streaming feeds the sidebar and panel,
teammate view, row click opens the view and follows output, spawn results stay
out of the transcript, export/find/info keep agent output, Enter openers, the
overview's status-only rows incl. an idle teammate, click hotspots and `←`/`→`
switching in the view).

## Status bar: resident segments keep their width (2026-12-20)

The bottom bar has one flexible segment and fixed ones. The activity text
(`Ready`, `Agent <task>: <tool>...`) has a fixed 24-column flex basis
(independent of its length) with `flex-grow: 1`, so it grows into whatever
the other segments leave and truncates with an ellipsis inside that width.
The resident segments - `ctrl+b sidebar`, the agents strip, `<model> ▾`,
the mode and the `ctx` meter - never change width while statuses change, so
nothing jumps while a run reports progress. Previously a long status hid the
hint and collapsed the meter to its minimum; both moved on every status
change.

Narrow terminals are handled by width-driven rules only: the hint hides below
96 columns (was 72), and below 120 columns the meter uses its compact
18-column width with a percentage-only text (`ctx [██] 42%`, no
token usage) so the activity keeps a readable share. None of these depends on
the status text.

Tests: `TestSidebarCtrlBHintVisibleAndStableAcrossToggle` asserts the resident
segments' bounds are identical before, during and after a long status (at 120
columns with the full meter, at 100 columns with the compact one), that the
status truncates with an ellipsis without overrunning the hint, and that the
hint/meter rules follow the width (80 columns: hint hidden, compact meter
still shows its label).

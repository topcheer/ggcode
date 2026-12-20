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
| Read | `▤` U+25A4 | `read_file`, `multi_file_read`, `list_directory` | `▤ Read README.md · 0.1s · click to expand` | meta `path · N lines` (localized count) + file content |
| Edit | `✎` U+270E | `edit_file`, `write_file`, `multi_edit*`, `multi_file_edit`, `multi_file_write`, `apply_patch`, `batch_replace`, `notebook_edit` | `✎ Edit internal/tui2/entry.go · 1.2s` | meta `path · +12 −3` + colored unified diff (add=green, del=red, hunk=accent); multi-file diffs carry `--- path` segments; a failed edit appends the error `result` section |
| Search | `⌕` U+2315 | `glob`, `grep`, `search_files`, `code_search` | `⌕ Search CategoryOf · 0.1s` | meta `N matches · M files` (`glob`: `N files`; zero hits: `0 matches · no matches`) + raw hits |
| Command | `$` | `run_command`, `bash`, `powershell`, `start_command`, `stop_command`, `*_command` | `$ ls -la · 0.8s · click to expand` | command line meta + `exit status N` when the result carries one (`Command failed: exit status N` / `[Exit Code] N`; never fabricated) + `output` section (or `no output`) |
| Web | `◈` U+25C8 | `browser`, `web_fetch`, `web_search` | `◈ Fetch example.com · 0.4s` | first result line as meta + remaining body |
| Agent | `◆` U+25C6 | `spawn_agent`, `teammate_*`, `task_*`, `swarm_*`, `cron_*`, `*_namedagent`, agent/team management | `◆ Spawn agent … · click` (click opens the live agent panel) | generic args/result sections |
| Generic | `●` U+25CF | MCP/plugin/unknown tools | `● Tool Name · 0.3s · click to expand` | `args` and `result` sections (muted labels, pretty-printed JSON args) |

### State and timing

- Colors carry state (the glyph never changes with state): running = Warning,
  failed = Danger, cancelled = Muted, success = Success (gutter icon color; the
  success header text stays Accent bold).
- Durations render as `<0.1s`, `0.4s`, `12s`, `1m12s`; unknown timing (restored
  history) renders no duration at all.
- Header suffix priority: `failed` > `cancelled` > `running <elapsed>` >
  `<duration>`, then `· click to expand` for collapsed rows (spawn rows keep
  `· click`).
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
  `TestGenericToolBodyFallsBackToArgsAndResult` — per-category bodies.
- `TestExpandedToolBodyHeightMatchesRenderedLines` — plan height equals rendered rows at two widths.
- `TestToolResultFreezesMeasuredDuration`, `TestElapsedTickerUpdatesRunningRow`,
  `TestTurnCancelMarksRunningToolCancelled`, `TestElapsedTickerStopsWithTurn` — state/timing.
- `TestRestoredHistoryUsesCategoryRendererWithoutDuration`, `TestSessionSwitchKeepsCategoryRendering` — history parity.

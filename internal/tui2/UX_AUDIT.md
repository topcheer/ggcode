# tui2 UX audit (2026-12-17)

The opentui shell is no longer a spike. This is the current user-facing
baseline and the prioritized backlog for making it a complete daily driver.

## User journeys

| Journey | Current state | Gaps |
|---|---|---|
| First run | 3-step onboarding (model, mode, theme) when `OnboardingRequired`; `/onboard` reopens it | No API-key validation feedback inside the picker; no "skip and explore" affordance |
| Daily chat | Composer, queueing, Ctrl+C cancel/quit state machine, history, find, per-session draft persistence | Busy placeholder is text-only |
| Tool approvals | Preview + `y`/`a`/`n`/`Esc` | No "always allow this project" distinction beyond tool name |
| Sessions | Sidebar, Alt+Up/Down, `/sessions`, `/search`, rename/pin/delete, sidebar filter (`Alt+F`), grouping by recency or project (`/group`) | Sidebar footer shows workspace/branch; project group headers are truncated in narrow sidebars |
| Images | Auto-detect, thumbnails, fullscreen preview, native Kitty/iTerm2/Sixel, half-block fallback | Preview navigation added in this slice; no zoom/rotate |
| Customization | `/model`, `/mode`, `/theme`, `/lang`, `/config`, `/onboard`; zh chrome, help and session info translated | Remaining panel body/detail prose is still English |
| Recovery | Retry, compact, checkpoints, `/debug`, error rows with 401/403/429 guidance | No guided recovery beyond provider auth/quota errors |
| Help | `/help` with filtering, Ctrl+P palette with shortcut hints and recents, inline slash suggestions | Help content is static per language (no embedded search across commands) |

## What is strong

- One mental model: header, sidebar, transcript, composer, status bar.
- Keyboard-first: every major action has a shortcut and a palette entry.
- Safe fallbacks: images degrade to half-block; panels close with `Esc`/`Ctrl+C`.
- Session context is visible: model in the header, mode/context in the status
  bar, workspace and branch in the sidebar footer.
- Fast paths: virtualized transcript, cached image thumbnails, cached image plan.

## Implemented in this slice

- Sidebar workspace + git branch label, read without invoking `git`.
- `Alt+I` previews the newest image; palette command "Preview latest image".
- Image preview supports `←/→` across multiple images with `N of M` in the title.
- `Alt+C` copies the last assistant response.
- `/onboard` reopens setup after first run.
- Help dialog has a fixed filter row: typing filters sections/lines, Esc clears
  the filter before closing, and PgUp/PgDn still scroll.
- Provider 401/403 errors append an auth next-step row; 429 appends a
  rate/quota next-step row; `/retry` works immediately after either.
- Common panel titles, filters, action labels, status labels and error
  guidance now follow `/lang`; Chinese and English both have coverage tests.
- Help/welcome text updated; tests cover all four additions.
- Unsent composer drafts persist per session under `~/.ggcode/drafts`
  (debounced 300ms, 0600 files) and are restored after restart or session
  switch; submitting clears the draft. Tests: `TestDraftPersistenceSavesAndClears`,
  `TestDraftPersistenceRestoresOnStartup`, `TestDraftPersistencePerSessionSwitch`,
  `TestDraftPersistenceClearedOnSubmit`, `TestDraftPersistenceOnTypedInput`,
  `TestDraftPersistenceSurvivesCompactingSubmit`.
- Sidebar has an always-visible session filter (`Alt+F`, click to focus) with
  multi-token case-insensitive matching across title/preview/detail/tags, a
  no-match row, Enter-to-open when one match remains, and Esc to clear/refocus
  the composer. Tests: `TestSidebarFilterNarrowsSessionsAndClears`,
  `TestSidebarFilterEnterSelectsOnlyMatch`, `TestSessionMatchesFilterTokens`.
- Sidebar sessions are grouped into Pinned / Today / This week / Earlier using
  the stored session `UpdatedAt`, with one-line headers and preserved recency
  order inside each group. Test: `TestSidebarGroupsSessionsByRecency`.
- Command palette descriptions now show the direct keyboard or slash shortcut
  (`[ctrl+n]`, `[/help]`, ...) and recently used commands float to the top on
  an empty query, capped at five entries. Tests:
  `TestPaletteShowsShortcutHints`, `TestPaletteRecentActionsFloatToTop`,
  `TestPaletteRunRecordsRecent`, `TestPaletteRecentListIsBoundedAndDeduplicated`.
- Transient toasts are retained in a 50-entry history panel: `Alt+T`,
  `/toasts`, or palette "Notification history" shows newest-first messages with
  timestamps; Enter copies a notification. Tests:
  `TestToastHistoryRecordsNewestFirstAndCaps`, `TestToastHistoryOpensNewestFirstPanel`,
  `TestToastHistorySlashAndAltT`.
- The full help document is translated when `/lang zh` is active, including
  Chinese section filtering. Tests: `TestHelpDocumentLanguageSelection`,
  `TestHelpDialogRendersChineseDocument`.
- Accessibility: all three themes now meet WCAG AA contrast floors for body
  and muted text (4.5:1) and status accents (3.0:1); modal focus and Esc are
  covered by existing dialog tests. `--plain` remains the line-oriented,
  no-color fallback for dumb terminals and screen readers. Test:
  `TestThemeContrastMeetsAccessibilityFloors`.
- Transcript bookmarks: `Alt+B` or `/bookmark` toggles a bookmark on the
  latest assistant response; the entry header shows `★ bookmarked`, and
  `/bookmarks` opens a searchable panel that jumps back to the saved response.
  `/note <text>` saves a short annotation with the bookmark. Tests:
  `TestBookmarkToggleAndHeader`, `TestBookmarkSlashAndPanelJump`, `TestBookmarkNote`.
- Session info panel labels and values are translated for `/lang zh`, including
  model, context, usage and transcript counts. Test: `TestSessionInfoChineseLabels`.
- Theme picker: `/themes` opens a live-preview panel for dark/light/high-contrast;
  Enter applies and persists the selection immediately. Test:
  `TestThemePickerAppliesLive`.
- MCP and IM panel details are translated for `/lang zh`, including status
  summaries, counts, field labels, hints and action labels. Test:
  `TestMCPAndIMDetailsChinese`.
- Skills, tools and file-browser panel details/hints are translated for
  `/lang zh`, including metadata labels and directory navigation text. Test:
  `TestSkillAndToolDetailsChinese`.
- Custom keybindings: `/keys` lists effective shortcuts and copies keys; config
  `ui.keybindings` overrides defaults (the old key becomes a no-op and conflicts
  are skipped with a warning). Tests: `TestCustomKeybindingOverridesDefault`,
  `TestKeybindingConflictIsSkipped`, `TestUIConfigKeybindingsParse`.
- Workspace switcher: `/workspaces` (alias `/ws`) lists recent workspaces with
  session counts; Enter restarts the opentui TUI in the selected directory.
  Restart preserves `--tui=opentui`. Tests: `TestWorkspaceSwitcherSelectsWorkspace`,
  `TestWorkspaceSwitcherUnavailableWithoutProvider`, `TestOpenTUIWorkspacesActiveFirstAndCounts`.
- Fixed two test-only callback/UI races (`lifecycle_test.go`, `slash_test.go`).
- Project-based sidebar grouping: `/group [recency|project|none]` toggles the
  sidebar grouping mode; project mode groups sessions under their project path
  with an active-project header. Tests: `TestSidebarGroupsSessionsByProject`.
- Config profile switcher: `/profiles` lists the default config and
  `~/.ggcode/profiles/*.yaml`; Enter restarts the opentui TUI with `--config`
  for the selected profile. `--profile <name>` selects a profile at startup.
  Tests: `TestProfilePathListAndName`, `TestProfileSwitcherSelectsProfile`,
  `TestProfileSwitcherUnavailableWithoutProvider`, `TestOpenTUIProfilesListsDefaultAndNamed`.
- Low-traffic panel i18n: static empty/search hints in checkpoints, cron,
  plugins/hooks, session search/picker, task board, notifications, history,
  find and usage panels now follow `/lang`; stats/config/usage panels and
  plugin/hook/checkpoint/cron/task/branch detail markdown labels are
  translated. Test: `TestLowTrafficDetailsChinese`.
- Bookmark notes are shown inline in the assistant entry header in addition
  to the bookmarks panel.

## Prioritized remaining work

### P0 — complete daily-driver gaps

All three P0 items from 2026-12-17 are closed: help filtering, provider
error guidance, and common panel i18n. Remaining panel body/detail prose is
still English; that is tracked under P1 below.

### P1 — polish

- Raw diagnostic panel bodies (debug log, instructions/diff, goal graph, live stream) remain in their source format; panel chrome, hints and structured details are translated.

### P2 — power-user depth

All P2 items from 2026-12-17 are closed: workspace switcher, config profile
switcher, custom keybindings, theme picker, transcript bookmarks/notes and
inline bookmark annotations.

## Verification baseline

- `go test -tags goolm ./internal/tui2 ./cmd/ggcode`
- `go test -race -tags goolm ./internal/tui2`
- `go vet -tags goolm ./internal/tui2 ./cmd/ggcode`
- Real-terminal checks on kitty, tmux passthrough, iTerm2, and the Mac mini
  SSH bench; see `PARITY_AUDIT.md` for the evidence log.

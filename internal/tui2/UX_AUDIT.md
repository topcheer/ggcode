# tui2 UX audit (2026-12-17)

The opentui shell is no longer a spike. This is the current user-facing
baseline and the prioritized backlog for making it a complete daily driver.

## User journeys

| Journey | Current state | Gaps |
|---|---|---|
| First run | native opentui setup wizard (`tui2.RunOnboardingWizard`) for language/provider/endpoint/API key/model/mode; `/onboard` reopens the in-shell setup panel | Key presence/status is shown in onboarding and the model picker; missing keys warn before switching (remote validation happens on first request) |
| Daily chat | Composer, queueing, Ctrl+C cancel/quit state machine, history, find, per-session draft persistence, animated busy placeholder | None |
| Tool approvals | Preview + `y` allow once, `p` always this project, `a` always tool, `n`/`Esc` deny | Project allow list is session-scoped (not persisted across restarts) |
| Sessions | Sidebar, Alt+Up/Down, `/sessions`, `/search`, rename/pin/delete, sidebar filter (`Alt+F`), grouping by recency or project (`/group`) | None (project headers use basename + ellipsis; footer shows workspace/branch) |
| Images | Auto-detect, thumbnails, fullscreen preview, native Kitty/iTerm2/Sixel, half-block fallback; Ctrl+V image paste; preview zoom/rotate/reset | None |
| Customization | `/model`, `/mode`, `/theme`, `/lang`, `/config`, `/onboard`; zh / zh-TW / ja / ko / es / fr / de / ru / pt / vi chrome and panel hints/details translated; help body zh-family only | Raw diagnostic report bodies (debug entries, diff lines, goal graph content) remain source format by design |
| Recovery | Retry, compact, checkpoints, `/debug`, guided error rows for auth, quota, context limit, missing model/endpoint, network/timeout and 5xx | Unknown errors show the raw provider message |
| Help | `/help` with filter row, `/help <query>` pre-filter, Ctrl+P palette with shortcut hints and recents, inline slash suggestions | None |

## What is strong

- One mental model: header, sidebar, transcript, composer, status bar.
- Keyboard-first: every major action has a shortcut and a palette entry.
- Safe fallbacks: images degrade to half-block; panels close with `Esc`/`Ctrl+C`.
- Session context is visible: model in the header, mode/context in the status
  bar, workspace and branch in the sidebar footer.
- Fast paths: virtualized transcript, cached half-block thumbnails, real
  downscaled PNG thumbnails for native image protocols (a scrolled frame
  re-sends kilobytes, not the full-size file), cached image plan, header
  pixel sizes cached per image.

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
- Ctrl+V in the composer pastes clipboard images as pending attachments and
  falls back to text paste when the clipboard holds no image; `/image paste`
  remains available. Tests: `TestCtrlVPastesClipboardImage`,
  `TestCtrlVFallsBackToTextPaste`.
- GFM pipe tables in assistant markdown render as aligned, wrapping
  `TextTable` rows (inline cell markup stripped, column alignment honored,
  fenced code blocks left untouched). Tests: `TestSplitMarkdownTables`,
  `TestMarkdownTableInsideFenceIgnored`, `TestMarkdownTableRendersInTranscript`.
- Onboarding shows API-key status and a skip-and-explore item; the model picker
  surfaces missing keys and warns before switching. Tests:
  `TestOnboardingShowsMissingKeyAndSkip`, `TestModelPickerWarnsOnMissingKey`.
- Busy composer placeholder animates the spinner frame and follows `/lang`.
  Test: `TestBusyPlaceholderAnimatesSpinner`.
- Approval dialog distinguishes allow once (`y`), always this project (`p`),
  always this tool (`a`) and deny; project allow skips re-prompting for that
  tool in the session. Test: `TestApprovalProjectAlwaysSkipsNextPrompt`.
- Image preview supports center-zoom (`+`/`-`, 1x-4x), rotate (`r`/`R`) and
  reset (`0`) with title/hint indicators. Test: `TestImagePreviewZoomRotate`.
- Transcript image thumbnails are compact (<=20 cols, <=6 rows), aspect-sized
  and left-aligned instead of full-width centered. Pending pasted/attached
  images render as a distinct accent card with a compact thumbnail and a
  clickable `remove (Del)` action; Backspace/Delete on an empty composer also
  removes the newest pending image before sending. Tests:
  `TestImageThumbnailIsSmallAndLeftAligned`, `TestPendingImageCardStyleAndDeletion`.
- While a modal layer (including the fullscreen image preview) is open,
  root-level native thumbnails are suppressed so they cannot paint over the
  dialog's cells; only images inside the active layer are flushed. Test:
  `TestNativePreviewSuppressesBackgroundThumbnails`.
- iTerm2/Sixel inline images stay locked to their image-node region across
  tcell redraws (the sticky screen wrapper) so they no longer flash once and
  vanish; locks are released when the image moves, changes payload or closes.
  Tests: `TestStickyImageScreenKeepsLocksUntilImageMoves`,
  `TestStickyITerm2ImagePersistsAcrossFrames`.
- Session-load and streaming image detection now inserts each image directly
  after the message/tool entry that referenced it (context order preserved)
  and dedupes by image content hash across filenames. Repeated content renders
  once; later occurrences become a compact `↳ SAME IMAGE ... click to jump`
  bar that scrolls to and highlights the first rendered anchor. Tests:
  `TestSetMessagesImageOrderAndContentDedupe`,
  `TestStreamingDuplicateImagesDedupeOnceAndStayInOrder`,
  `TestImageAliasClickJumpsToAnchor`.
- Session locks are enforced in the opentui shell: the active session is held
  for the whole process lifetime, session switches/new/branch/delete move the
  lock atomically, and restart/update/workspace/profile exec handoffs release
  it first. Locked sessions in the sidebar and `/sessions` show a `⊘` marker and
  `locked (PID n)` detail (or suspended-PID badge); clicking/Entering one shows
  the holder warning with `fg` / `kill -CONT` / `kill -KILL` guidance and keeps
  the current session. Tests: `TestLockedSessionShowsMarkerAndBlocksSwitch`,
  `TestSessionPickerLockedKeepsPanelOpenAndShowsSuspendedHint`.
- Error guidance expanded to context limits, missing model/endpoint,
  network/timeout failures and 5xx provider outages. Tests:
  `TestProviderErrorGuidance`, `TestGenericErrorHasNoGuidance`.
- `/help <query>` opens help pre-filtered to matching commands/sections. Test:
  `TestHelpSlashQueryFilters`.
- Remote approvals: local tool-approval dialogs are mirrored to the
  workspace's bound IM channels and to the active mobile share; IM `y/a/n`
  replies and mobile `approval_response` events resolve the same pending
  request (first answer wins). Tests:
  `TestApprovalBridgeMirrorsRequestAndExternalResolution`,
  `TestApprovalCurrentResolutionFromIM`.
- IM surfaces: `/im` is now only the current-workspace binding status/control
  panel; each platform keeps its own panel (`/qq`, `/telegram`, `/discord`,
  `/feishu`, `/slack`, ...). Test:
  `TestCurrentWorkspaceIMInfosScopesToWorkspace`.
- Share/etunnel/WebUI are separate surfaces. The right sidebar shows their
  status rows (WebUI, etunnel, Share) when the column has room or a tunnel is
  active; each row opens its detail panel. The etunnel QR is shown inline in
  its panel, with Esc returning to the panel and a second Esc closing to chat;
  share/IM QR codes use the modal QR dialog. Tests:
  `TestSidebarConnectionsRowsOpenPanels`,
  `TestETunnelSlashIsSeparateFromShare`, `TestETunnelPanelStartShowsInlineQR`,
  `TestLifecycleSlashCommandsWireRuntimeCallbacks`.
- Project grouping headers use the project basename plus ellipsis; diagnostic
  panel chrome and hints follow `/lang`.

## Prioritized remaining work

### P0 — complete daily-driver gaps

All three P0 items from 2026-12-17 are closed: help filtering, provider
error guidance, and common panel i18n. Remaining panel body/detail prose is
still English; that is tracked under P1 below.

### P1 — polish

All P1 items from 2026-12-17 are closed: panel chrome, hints and structured
details follow `/lang`; raw diagnostic report bodies (debug entries, diff
lines, goal graph content) stay in source format by design.

### P2 — power-user depth

All P2 items from 2026-12-17 are closed: workspace switcher, config profile
switcher, custom keybindings, theme picker, transcript bookmarks/notes and
inline bookmark annotations.

## Verification baseline

- `go test -tags goolm ./internal/tui2 ./cmd/ggcode`
- `go test -race -tags goolm ./internal/tui2`
- `go vet -tags goolm ./internal/tui2 ./cmd/ggcode`
- Real-terminal checks on kitty, tmux passthrough, iTerm2, and the Mac mini
  SSH bench; see `docs/archive/reviews/tui2-retirement/PARITY_AUDIT.md` (archived) for the evidence log.

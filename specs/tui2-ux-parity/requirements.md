# tui2 UX Parity & Polish — Requirements

Feature: `tui2-ux-parity` · Scope: `internal/tui2`, `cmd/ggcode` wiring, shared mention/command helpers · Status: DRAFT for approval

## Current state (verified 2026-12-18)

- The opentui shell (`internal/tui2`) has a single normal composer. `Shell.Submit` handles slash commands and normal chat turns; there is no shell-command mode, LAN-chat mode, or `@` file/mention mode.
- Legacy Bubble Tea already implements the interaction model the user expects:
  - `internal/tui/shell_mode.go`: `$` or `!` on an empty composer enters shell mode, prompt `$ `; command output streams through `CommandJobManager`.
  - `internal/tui/update_keys.go`: `$`/`!` and `#` switch modes only when the composer is empty; `Esc` leaves the mode first.
  - `internal/tui/chat_mode.go`: `#` enters LAN-chat mode; `@` opens participant completion; Enter sends broadcast or DM.
  - `internal/tui/completion.go` + `commands.go`: `@` in normal input opens fuzzy file completion/mention insertion with directory navigation and budget guards.
- tui2 has a reusable `listPanel` with filter typing, arrows, PgUp/PgDn, Enter, Esc, and mouse actions, but the panel-by-panel keyboard contract is not centrally specified or tested.
- The baseline layout polish is in PR #6070: top bar removed, sidebar moved right, transcript entries use colored role markers and blank-line spacing.
- The user explicitly wants the refactor to **raise** the TUI's quality; a feature that is merely different from legacy, slower, or less discoverable is a regression and not acceptable.

## Goals

1. Bring the legacy input model to tui2 without losing any existing tui2 capability.
2. Make every panel and picker fully keyboard-first, with mouse as an optional accelerator.
3. Close the user-facing parity gaps systematically, not one-off: inventory, implement, test, document.
4. Establish a repeatable UX quality bar (spacing, hierarchy, focus, feedback, empty/error/loading states, responsive behavior).
5. Preserve the new visual language from PR #6070 while making it feel more refined than the legacy TUI.

## Non-goals

- No change to agent/provider protocols, session storage formats, or permission semantics.
- No new backend features that legacy does not already expose.
- No rewrite of the opentui rendering engine.
- No removal of tui2-only commands or panels; parity is additive unless a replacement is explicitly better and documented.

## Personas

- **Keyboard-first terminal user** — never wants to reach for the mouse; expects arrows, Tab, Enter, Esc, and type-to-filter everywhere.
- **Mouse-friendly terminal user** — expects clickable hotspots and visible hover/focus states, but must never be forced to use them.
- **Legacy ggcode user migrating to tui2** — expects `$`, `#`, `@`, slash commands, panels, and shortcuts to behave the same or better.
- **New user** — needs discoverable hints and no dead ends.

## Requirements & acceptance criteria (EARS)

### R1 — Shell command mode (`$` and `!`)

**US-1.1 As a user, I can run a shell command without leaving the composer.**
- WHEN the normal composer is empty and the user types `$` or `!` THEN tui2 SHALL enter shell mode, replace the prompt with `$ `, and show a localized shell placeholder.
- WHILE in shell mode IF the user presses Enter with a non-empty command THEN tui2 SHALL execute it in the workspace through the existing command-job infrastructure, without starting an agent turn.
- WHEN a shell command starts THEN tui2 SHALL append a transcript entry prefixed with `$ ` and stream stdout/stderr into the transcript as output.
- WHEN the command finishes THEN tui2 SHALL show the final status (success/failed/cancelled) and keep the output scrollable.
- WHILE a shell command is running IF the user submits another command THEN tui2 SHALL reject it with an actionable system notice.
- WHILE in shell mode IF the user presses Esc THEN tui2 SHALL cancel a running command (if any), clear the mode, and return focus to the normal composer.
- IF the command-job manager is unavailable THEN tui2 SHALL show an actionable error and preserve the typed command.
- WHEN shell mode exits THEN the composer prompt and placeholder SHALL return to normal and focus SHALL remain in the composer.
- WHEN shell commands are run THEN they SHALL be added to prompt history so Up/Down can recall them.

### R2 — LAN chat mode (`#`)

**US-2.1 As a user, I can send LAN chat messages from the composer.**
- WHEN the normal composer is empty and the user types `#` THEN tui2 SHALL enter LAN-chat mode, replace the prompt with `# `, and show a localized placeholder.
- WHILE in LAN-chat mode IF the user presses Enter THEN tui2 SHALL send the message through the LAN chat hub without starting an agent turn.
- WHEN the message starts with `@nick ` THEN tui2 SHALL send a direct message to that participant and render `[DM → nick]` in the transcript.
- WHEN the message has no mention THEN tui2 SHALL send a team broadcast and render `[Broadcast]` in the transcript.
- IF the LAN chat hub is unavailable THEN tui2 SHALL show an actionable system notice and keep the composer usable.
- WHILE in LAN-chat mode IF the user presses Esc THEN tui2 SHALL leave the mode, clear the chat draft, and restore the normal composer.
- WHEN entering LAN-chat mode with an unread direct message THEN tui2 SHALL prefill the sender mention, matching legacy behavior.

### R3 — `@` file picker and mentions

**US-3.1 As a user, I can reference workspace files with `@`.**
- WHEN the user types `@` in the normal composer THEN tui2 SHALL open the file/mention picker without submitting the chat.
- WHILE the picker is open IF the user types a query THEN tui2 SHALL filter workspace files and directories with a bounded, non-blocking search.
- WHEN the user presses Up/Down THEN tui2 SHALL move the selection; WHEN the user presses Enter THEN tui2 SHALL insert `@relative/path ` at the cursor and close the picker.
- WHEN the selected entry is a directory THEN Enter/Tab SHALL navigate into it rather than inserting a file mention.
- WHILE the picker is open IF the user presses Esc THEN tui2 SHALL close the picker and restore the composer text/cursor.
- IF no files match THEN tui2 SHALL show a clear empty state and keep the picker dismissible.
- WHEN a mention is submitted THEN tui2 SHALL expand the referenced file content using the same safety limits as legacy (workspace confinement, binary/oversize skip).
- WHEN the user clicks a picker row THEN tui2 SHALL select/insert it, but every action SHALL also be reachable by keyboard.
- WHEN the picker is open THEN focus SHALL be visibly indicated and the picker SHALL not leak unhandled keys to the transcript.

### R4 — Keyboard-first contract

**US-4.1 As a keyboard user, I can operate every panel without a mouse.**
- WHEN any panel, picker, dialog, or menu is open THEN tui2 SHALL provide keyboard navigation for all visible actions (arrows, Home/End, PgUp/PgDn, Enter, Esc, Tab/Shift+Tab where focus moves).
- WHEN a panel opens THEN tui2 SHALL give focus to a predictable control (filter/list/first action) and show a focus/hover indicator.
- WHEN a panel closes THEN focus SHALL return to the composer (or the previously focused control) deterministically.
- WHILE a panel is open IF the user presses an unhandled key THEN tui2 SHALL NOT submit a chat message or trigger an unrelated global shortcut.
- WHEN a panel has actions THEN every action SHALL have a visible keyboard hint or be discoverable through the command palette/help.
- WHEN a control is disabled THEN it SHALL be visually distinguishable and its shortcut SHALL do nothing harmful.
- WHEN the terminal is resized or the panel content changes THEN keyboard focus and selection SHALL remain stable.

### R5 — Panel-by-panel UX audit and parity

**US-5.1 As a migrating user, every legacy workflow has a clear tui2 equivalent.**
- WHEN the audit runs THEN it SHALL inventory every tui2 panel and every legacy user-facing command/panel, with entry points, keyboard map, mouse actions, loading/empty/error states, refresh behavior, and focus return.
- IF a legacy capability is missing THEN tui2 SHALL either implement it, expose a documented replacement, or record it as an accepted gap with a reason — never a silent dead end.
- WHEN a panel has a button/hotspot THEN it SHALL also have a keyboard path; if a keyboard path is impossible, the panel SHALL explain why.
- WHEN a panel is opened from the sidebar, slash command, palette, or shortcut THEN it SHALL land in the same state and honor the same keyboard contract.
- WHEN a panel loads data THEN it SHALL show a loading state; WHEN data is empty THEN it SHALL show an empty state with next actions; WHEN data fails THEN it SHALL show a retry/error state.
- WHEN a panel changes state (MCP reconnect, IM mute, skill insert, checkpoint undo, cron save, agent update) THEN it SHALL refresh visibly without losing selection or focus.
- WHEN a destructive action is available THEN it SHALL require confirmation or be clearly reversible, and the confirmation SHALL be keyboard-operable.

**Audit scope (minimum):**
- Sidebar/session list, session picker, model/provider picker, theme picker, command palette, find, history, notifications/toasts.
- Agents/subagents/swarm panels, tasks, checkpoints, branches, files/diff, context/instructions, goals.
- MCP, IM, skills, tools, plugins, hooks, cron, stats, usage, debug, lanchat, stream, impersonate, update, onboarding.
- Composer, slash completion, image preview, approval dialogs, ask-user dialogs, mobile share/session flows where applicable.

### R6 — Visual and interaction polish

**US-6.1 As a user, the interface feels calm, spacious, and intentional.**
- WHEN the transcript renders THEN entries SHALL have consistent role markers, readable hierarchy, and blank-line separation; no role words such as YOU/ASSISTANT/TOOL/THINKING SHALL appear in the main chat.
- WHEN the sidebar renders THEN it SHALL remain on the right with a clear divider, aligned stats/hotspots, and enough whitespace at common terminal sizes.
- WHEN a panel renders THEN its title, filter, list, detail, hint, and actions SHALL use a consistent spacing scale and align to the same grid.
- WHEN a state changes (running, streaming, success, error, disabled) THEN color and text SHALL both convey it; color SHALL not be the only signal.
- WHEN the terminal is narrow/short THEN panels SHALL degrade to compact layouts without clipping actions or hiding keyboard hints.
- WHEN text is localized THEN layout SHALL not truncate critical actions; Chinese and English SHALL both fit.
- WHEN hover/focus changes THEN feedback SHALL be immediate and not cause layout shift.

### R7 — Discoverability and help

**US-7.1 As a new user, I can learn the interface without leaving it.**
- WHEN the welcome/help surface renders THEN it SHALL document `$` shell mode, `#` LAN chat, `@` file picker, slash commands, palette, panel navigation, and focus return.
- WHEN a mode is active THEN the composer placeholder/prompt SHALL state how to exit and what Enter does.
- WHEN the command palette opens THEN it SHALL list mode actions and panel actions with their shortcuts.
- WHEN a shortcut is user-configurable THEN the current binding SHALL be visible in the keybindings panel and help text.
- WHEN an action is unavailable THEN the message SHALL explain the prerequisite or next step.

### R8 — No-regression and quality gates

**US-8.1 As a maintainer, I can prove the refactor is better than legacy.**
- WHEN any interaction in R1–R7 is implemented THEN it SHALL have a simulation/E2E test that exercises the real key path (not only internal helpers).
- WHEN the test suite runs THEN it SHALL cover: mode entry/exit, Enter/Esc behavior, focus restoration, picker filtering/navigation, panel keyboard paths, and mouse equivalence.
- WHEN a visual/spacing change lands THEN a rendered-layout test or screenshot check SHALL cover at least one compact and one tall terminal size.
- WHEN a panel is audited THEN its keyboard map and state transitions SHALL be recorded in `docs/archive/reviews/tui2-retirement/PARITY_AUDIT.md` (archived) or a linked UX matrix.
- WHEN the final UX review runs THEN every legacy user-facing capability SHALL be accounted for, and any remaining gap SHALL be listed with severity and owner.
- WHEN the binary is rebuilt and smoke-tested THEN it SHALL pass a real terminal session covering `$`, `#`, `@`, one panel open/close, and one mouse+keyboard action.
- Performance SHALL NOT regress: picker search remains bounded, panel filtering stays responsive, and transcript streaming stays smooth.

## Assumptions / defaults

- `$`/`!` keep the legacy shell-command semantics; `#` keeps LAN-chat semantics; `@` keeps file-mention semantics. Any new aliases are additive.
- Mouse support remains; keyboard is the primary contract. No mouse-only actions.
- Existing tui2-only commands and panels remain available and are included in the audit.
- Legacy per-platform IM panels are represented by the unified IM workbench; the audit must verify each platform workflow is reachable, not reproduce duplicate panels.
- The current right-sidebar/hidden-top-bar layout from PR #6070 is the baseline for visual polish.

## Out of scope for this spec

- Implementing provider/agent protocol changes.
- Redesigning the desktop/mobile apps.
- New backend services or external integrations.
- Full legacy i18n catalog parity (covered separately; this spec requires all new UX strings to be localized).

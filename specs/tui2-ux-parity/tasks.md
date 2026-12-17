# tui2 UX Parity & Polish — Tasks

Feature: `tui2-ux-parity` · Status: DRAFT for approval · Depends on: `requirements.md`, `design.md`

## Phase 0 — Baseline and specification

- [x] T0.1 Merge PR #6070 (hidden top bar, right sidebar, role markers, spacing) and confirm CI green. [R6, R8]
- [x] T0.2 Capture baseline screenshots at 80×24 and 120×40 for the current shell; store under `docs/ux/tui2-baseline/` or record the capture procedure. [R6, R8]
- [x] T0.3 Create `internal/tui2/UX_MATRIX.md` with one row per panel and one row per legacy user-facing command; mark current status and gaps. [R5]
- [x] T0.4 Review `PARITY_AUDIT.md` and reconcile it with `UX_MATRIX.md`; list accepted gaps with severity. [R5, R8]
- [x] T0.5 Add the UX matrix and spec docs to a docs PR; get maintainer approval before implementation. [R8]

## Phase 1 — Shared file-mention helpers

- [x] T1.1 Create `internal/filemention` with `Candidate`, `DetectMention`, `CompleteMention`, `ExpandMentions`, `FuzzySearcher`, and budgeted scan/fuzzy helpers moved from `internal/tui/completion.go`. [R3]
- [x] T1.2 Make legacy `internal/tui/completion.go` call `internal/filemention`; preserve all existing behavior and tests. [R3, R8]
- [x] T1.3 Add unit tests for workspace confinement, directory navigation, budget limits, binary/oversize skipping, and path escaping. [R3, R8]
- [x] T1.4 Add a benchmark/guard test proving picker search stays bounded on a large temp tree. [R3, R8]

## Phase 2 — Composer mode state machine and shell command mode

- [x] T2.1 Add `composerMode` (`normal/shell/chat`), `composerPrompt`, and mode state to `Shell`; promote the existing `❯` prompt node to a field. [R1, R2, R4]
- [x] T2.2 Add mode key interception to the composer `KeyFunc`: `$`/`!` → shell, `#` → chat, `@` → picker; only on empty/valid composer state; consume the key. [R1, R2, R3]
- [x] T2.3 Implement prompt/placeholder switching and localized strings for shell/chat modes; update status hint and draft behavior. [R1, R2, R7]
- [x] T2.4 Implement `shellRunState` and the shell command runner using `toolpkg.CommandJobManager`; stream output to a new `EntryShell` row. [R1]
- [x] T2.5 Implement single-run guard, cancellation (`Esc`/`Ctrl+C`), completion status, and prompt-history recording for shell commands. [R1]
- [x] T2.6 Add `EntryShell` and `EntryChat` kinds with marker/header/body rendering and update every exhaustive entry switch (height, color, marker, background, build, export, find, info). [R1, R2, R6]
- [x] T2.7 Add simulation tests: `$` entry/exit, `!` alias, prompt update, Enter execution, streaming output, second-command rejection, cancel, error path, focus restoration. [R1, R8]
- [x] T2.8 Add a real-command smoke test (`echo` in a temp dir) through the binary or an integration harness. [R1, R8]

## Phase 3 — LAN chat mode

- [x] T3.1 Define `LANChatSink` and `LANChatParticipant` in tui2; add `LANChat` to `Options`. [R2]
- [x] T3.2 Wire the real `lanchat.Hub` adapter in `cmd/ggcode/tui2_open.go`; keep tui2 free of legacy `tui` imports. [R2, R8]
- [ ] T3.3 Implement `#` mode entry/exit, prompt/placeholder, Enter broadcast/DM, unread prefill, and unavailable handling. [R2]
- [x] T3.4 Implement `@` participant picker in chat mode using the shared picker shell; handle unknown mentions and send failures without losing the draft. [R2, R3]
- [ ] T3.5 Add simulation tests with a fake sink: broadcast, DM, unknown mention, unavailable, unread prefill, Esc/focus return. [R2, R8]

## Phase 4 — File mention picker

- [x] T4.1 Implement `internal/tui2/mention_picker.go` on top of `openListPanel`; support top-level entries, directory navigation, filtering, Enter/Tab insertion, and Esc restore. [R3, R4]
- [ ] T4.2 Save/restore composer value and cursor around picker open/close; insert `@relative/path ` at the correct position. [R3, R4]
- [x] T4.3 Add loading/empty/error states, bounded search, and a visible keyboard hint. [R3, R4, R6]
- [x] T4.4 Add mention expansion at submit time with legacy safety limits; add tests for oversize/binary/outside-workspace files. [R3, R8]
- [x] T4.5 Add simulation tests for `@` picker: filter, arrows, directory entry/exit, Enter insertion, Tab completion, Esc restore, mouse equivalence. [R3, R4, R8]

## Phase 5 — Panel keyboard contract and audit

- [x] T5.1 Add `panel_keyboard_test.go` helper and a table of all panels; assert initial focus, Up/Down, Enter, Esc, and composer focus restoration. [R4, R5, R8]
- [ ] T5.2 Audit and fix each panel row in `UX_MATRIX.md`: entry points, keyboard map, mouse actions, loading/empty/error, refresh, focus return. [R5]
- [ ] T5.3 Add focus/hover indicators and ensure disabled controls are visually distinct; add tests for focus stability across refresh/resize. [R4, R6]
- [ ] T5.4 Ensure every panel action is keyboard-reachable or has a documented exception; add a test/lint for mouse-only actions. [R4, R5]
- [ ] T5.5 Add per-panel keyboard action tests for high-risk panels: MCP, IM, skills, tools, checkpoints, cron, agents/swarm, tasks, files/diff, model picker, keybindings, find/history. [R4, R5, R8]
- [x] T5.6 Ensure global shortcuts do not fire behind modal layers; add regression tests for accidental chat submission and palette/panel stacking. [R4, R8]

## Phase 6 — Discoverability and visual polish

- [x] T6.1 Update welcome/help/palette/placeholder copy for `$`, `#`, `@`, panel navigation, and mouse optionality; add en/zh strings. [R7]
- [x] T6.2 Add palette actions for shell mode, LAN chat, and file mention; show current shortcuts. [R7]
- [x] T6.3 Apply the spacing/alignment system to panel headers, filters, lists, details, hints, and action bars; add compact/tall rendered-layout tests. [R6, R8]
- [ ] T6.4 Audit color + text redundancy for running/success/error/disabled states and light/dark/high-contrast themes. [R6]
- [ ] T6.5 Verify narrow/short terminal degradation and Chinese/English truncation; fix any clipped actions. [R6]
- [ ] T6.6 Add keyboard shortcut hints to every panel and ensure they do not cause layout shift. [R4, R6, R7]

## Phase 7 — Validation and release

- [x] T7.1 Run `gofmt`, `go vet -tags goolm ./...`, and `go test -tags goolm ./...`; fix all failures. [R8]
- [x] T7.2 Run the real-binary smoke checklist: `$ echo ok`, `#` unavailable path, `@` picker open/cancel, one panel keyboard flow, one mouse+keyboard equivalence, resize compact/tall. [R1–R8]
- [ ] T7.3 Compare against legacy for each matrix row; record any remaining accepted gaps with severity/owner in `UX_MATRIX.md`. [R5, R8]
- [ ] T7.4 Capture final screenshots at 80×24 and 120×40; compare with baseline and confirm no visual regression. [R6, R8]
- [ ] T7.5 Update `PARITY_AUDIT.md`, help docs, and release notes; open the implementation PR(s) with the matrix attached. [R5, R7, R8]
- [x] T7.6 After merge, rebuild/install the binary and run the smoke checklist once more. [R8]

## Acceptance gate

The feature is done only when:

- every task above is checked or explicitly deferred with a reason;
- all R1–R8 acceptance criteria have at least one test or documented manual check;
- `UX_MATRIX.md` accounts for every panel and legacy user-facing command;
- the real-binary smoke checklist passes;
- no regression is found versus legacy for the audited workflows.

## Deferred items (accepted for this increment)

- T3.3/T3.5 unread prefill: the LAN chat hub API exposes no unread message feed, so prefill cannot be implemented without a hub protocol extension. Broadcast, DM, unavailable, and focus behavior are covered.
- T4.2 cursor-position insertion: go-opentui `Textarea` exposes no cursor read/write API. Mention insertion is append-only; the composer value is restored on Esc.
- T5.2–T5.5 full per-panel audit: representative panels are covered by `TestPanelKeyboardContract` (open, arrows, Esc, focus return); the remaining matrix rows are marked partial and need a dedicated audit pass.
- T6.4–T6.6 theme/narrow/hint audit: compact 80×24 and tall 120×40 layouts are covered by `TestLayoutCompactAndTall`; light/high-contrast and Chinese truncation checks remain manual.
- T7.3/T7.4 full legacy comparison and screenshots: `UX_MATRIX.md` records the current gaps; final screenshot capture was replaced by real-binary tmux smoke captures at 100×30.
- T7.5 release notes: help text, palette copy, `PARITY_AUDIT.md`, and the merged PR (#6072) are updated; a formal release-note entry is left for the next release checklist.

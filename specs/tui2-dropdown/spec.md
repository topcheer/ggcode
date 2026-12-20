# tui2 anchored dropdowns (session history, model, permission mode)

Status: implemented (2026-12-20). Library part shipped as go-opentui v0.4.9.

## Problem

- The right sidebar always spent up to five rows on a scrollable **History**
  viewport; on short terminals the whole section was dropped first, so older
  sessions were reachable only through the filter box.
- Model switching and permission-mode switching had no pointer entry point in
  the status bar (Alt+M opened a centered dialog, Shift+Tab cycled modes).
- go-opentui had no anchored popup: `Select` is an inline list and `Dialog` a
  centered modal, so every "trigger opens a list" surface had to be a dialog.

## Library: `widgets.Dropdown` (go-opentui v0.4.9)

A true floating list anchored to a node:

- Transparent full-layer `Root` (catches outside clicks, Esc/Tab) + an
  absolutely positioned bordered `Panel` hosting a `Select`, so keyboard,
  wheel and mouse behaviour match every other list.
- `Open(anchor, screenW, screenH)` places the panel below the anchor, flips it
  above when the screen bottom is close, shrinks the visible rows when neither
  side fits, clamps horizontally (`Align` left/right, explicit or anchor width,
  `MinWidth`). `Root.OnLayoutFunc` re-places it on every layout pass so it
  follows resizes.
- `opentui.App.ShowDropdown(d, anchor)` pushes it as the top modal layer with
  the list focused; picks close before `OnSelect`; `OnClose` runs once.

## tui2 consumers

| Consumer | Trigger | Items | Action |
|---|---|---|---|
| Sidebar **History** | one-row header `History ▾ N` (hover, click, Enter/Space) | every older session (★/lock markers, sidebar detail as description), active session preselected, 10-row window | `SelectSession` |
| Status bar **model** | `model · vendor ▾` segment | every configured model (vendor / endpoint, `current`, key-missing rows disabled) + `Search models…` opening the full picker | `switchModel` (shared with the picker dialog) |
| Status bar **mode** | `SUPERVISED` / `BYPASS` segment | Supervised, Bypass (`current` first) | `PermissionModeSetter.SetPermissionMode` |

Shared plumbing lives in `internal/tui2/dropdown.go`: `openDropdown` (refuses
to stack on an approval or an open layer, like every modal surface),
`dropdownStyles` (theme), `clickableSegment` (hover + click + Enter for a
status-bar `Text`).

## Behaviour kept

- Filtering the sidebar (`Alt+F`, typing) still renders matching history rows
  inline under the `History` header, so results stay visible while typing;
  clearing the filter restores the trigger (`sidebarHistoryCollapsed`).
- Project grouping (`sidebarGrouping = project`) never had a History section
  and is unchanged.
- Height budget: the collapsed section is exactly one row and survives tight
  terminals when at least one row is free after the Today rows
  (`applySidebarHeights`, `histTrigger`).
- Alt+M (full picker with filter), Shift+Tab (cycle mode) and `/model`,
  `/mode` are unchanged.
- Keyboard path to the collapsed history: the palette command **Open session
  history** (`Ctrl+P`) opens the dropdown anchored to the trigger; `Alt+F`
  keeps the type-to-find inline list.

## Tests

- `internal/tui2/dropdown_test.go`: trigger-only sidebar (rows hidden, count,
  viewport height 1), dropdown anchored under the trigger with every session,
  keyboard pick switches and closes, Esc closes without switching, filter keeps
  history inline, the palette command opens it, status-bar model dropdown (right-aligned and flipped above,
  pick switches through `OnModelSwitch`, last row opens the picker), mode
  dropdown marks `current` and switches, dropdowns never stack on a layer.
- go-opentui: `widgets/dropdown_test.go` (placement below/flip/shrink/clamp/
  right-align, re-anchor on resize, pick/outside/Esc/Tab close),
  `opentui/dropdown_test.go` (layer push, focus, pick/Esc with focus restore),
  storybook `dropdown` fixture.
- Existing sidebar tests were adapted to the trigger (`sidebar_dashboard_test`,
  `sidebar_test`, `sidebar_filter_test`, `shell_test`).

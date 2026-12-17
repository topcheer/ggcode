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

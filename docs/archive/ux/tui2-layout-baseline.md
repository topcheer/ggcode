# tui2 layout baseline and final captures (2026-12)

Historical record of the tui2 layout polish merged in PR #6070 (commit
`1543b232d`) and validated in PR #6072. Kept for the checkpoint list and the
captures; the current rendering rules live in `docs/ux/tui2-rendering.md`.

## Capture procedure

Run the built binary in a pty at the two target sizes and capture the pane:

```sh
# compact
stty cols 80 rows 24
script -q /tmp/tui2-80x24.typescript ./bin/ggcode
# interact, then Ctrl-D; convert the typescript to text/png with your terminal capture tool

# tall
stty cols 120 rows 40
script -q /tmp/tui2-120x40.typescript ./bin/ggcode
```

Or under tmux:

```sh
tmux new-session -d -s tui2-base -x 80 -y 24 ./bin/ggcode
tmux capture-pane -p -t tui2-base > tui2-final-80x24.txt
tmux kill-session -t tui2-base

tmux new-session -d -s tui2-base -x 120 -y 40 ./bin/ggcode
tmux capture-pane -p -t tui2-base > tui2-final-120x40.txt
tmux kill-session -t tui2-base
```

## Checkpoints

- No top header row; session/brand information is not lost.
- Sidebar is on the right, with readable spacing at 80x24.
- Transcript role markers are colored dots/glyphs with no YOU/ASSISTANT/TOOL/THINKING words.
- Composer, status, and queued count remain visible.
- Sidebar filtering, session switching, and panel opening still work by keyboard.
- No clipped actions in compact width; no excessive empty bands at tall height.

## Final comparison

Captures: `tui2-final-80x24.txt` and `tui2-final-120x40.txt` in this directory.

| Checkpoint | 80x24 | 120x40 | Result |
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

- `tui2-final-60x15-zh.txt`: 60x15 with `/lang zh-CN`; no crash; composer and
  status remain visible; the long Chinese placeholder truncates with an ellipsis
  rather than pushing the status line off-screen.
- `tui2-final-80x24-light-command.txt`: 80x24 after `/theme light`; the command is
  accepted and reports "Restart ggcode to apply"; the live palette switch is
  covered by `TestThemePickerAppliesLive` and `TestRoleColorsAcrossThemes`.
- `TestTinyLayoutKeepsComposerUsable`: 40x10 render keeps the composer focused and
  produces a non-empty screen.

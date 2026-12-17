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

- [ ] No top header row; session/brand information is not lost.
- [ ] Sidebar is on the right, with readable spacing at 80×24.
- [ ] Transcript role markers are colored dots/glyphs with no YOU/ASSISTANT/TOOL/THINKING words.
- [ ] Composer, status, and queued count remain visible.
- [ ] Sidebar filtering, session switching, and panel opening still work by keyboard.
- [ ] No clipped actions in compact width; no excessive empty bands at tall height.

Store final captures next to this file as `baseline-80x24.*` and `baseline-120x40.*`.

# Go screen-control stack

## Overview

Design for a Go screen-control stack inside ggcode: change-gated continuous
capture, a timestamped frame ring, screenshot-pixel to logical-point mapping,
pure-function input-event planning, change-driven settle, and a layered safety
gate. The stack backs an enhanced `screenshot` / `desktop_control` pair and a
bounded `screen_agent` tool that plans from live frames and verifies each
action against the screen.

The design follows the screen-control loop of
[freefall](https://github.com/walidboulanouar/freefall) (MIT, studied at
v0.2.0, commit `8189603`), re-expressed for one Go binary: no Python brain, no
WebSocket client split, no Swift app. What is ported is the algorithm layer
(change gate, ring, mapping, event planning, settle, gate rules); every OS
binding is new Go code.

## Why

Today each screen action pays for subprocesses and each observation pays for a
blind wait. Measured on a 1920 px macOS display:

| Step | Today | Cost |
|------|-------|------|
| Post one input event | `swift -e` per event (`internal/tool/desktop_control_darwin.go`) | 230 ms warm, 1.1 s cold |
| Grab one frame | `screencapture` CLI (`internal/image/screenshot_darwin.go`) | 110-160 ms |
| Accessibility walk | `osascript -l JavaScript` (`desktopFrontmostJXA`) | 150 ms + tree time |
| Settle after an action | poll full capture every 200 ms until two frames match (`desktop_settle.go`) | 1.5 s floor, ~110 ms per poll |

There is also no continuous capture, no change detection, no sequence-matched
element table (the AX walk can race a screen change), no "no visible screen
change after the click" feedback, and no safety rules for the dangerous cases
of computer use (typing `curl … | sh` or `sudo` into a terminal, a typed
`Return` that sends a message, a risk-named button under the pointer).

## Reference: how freefall does it

| Layer | freefall | Where |
|-------|----------|-------|
| Capture | ScreenCaptureKit `SCStream` at 4 fps, BGRA, GPU scale to 1280 px, `showsCursor`, `queueDepth 3`; Windows Graphics.Capture + D3D11 staging + WIC; Linux X11 `XGetImage` / portal ScreenCast + PipeWire | `app/Sources/FreefallClient/Capture.swift`, `clients/windows/src/win/capture.rs`, `clients/linux/src/portal.rs` |
| Change gate | 256x160 luma grid per frame, threshold 6, returns the changed rect; baseline kept until a change is reported | `app/Sources/FreefallClient/FrameGate.swift` |
| Second gate | 96x60 grey thumbnails, mean abs diff >= 1.5, 2 s heartbeat (remote clients) | `src/freefall/capture/gate.py` |
| Frame ring | 8 frames, `seq`, session time, `changed`, `changed_rect`, `captured`, `verified_t`, change counter, async wait | `src/freefall/capture/ring.py` |
| Coordinate mapping | screenshot pixel -> global logical point (points, never Retina pixels; +0.5 centre; clamp; negative secondary origins) | `src/freefall/act/mapping.py` |
| Event planning | pure functions: move-before-click, click state, 15 ms hover gap, 8-step drag with 12 ms sleeps, scroll 40 px/line (min 1), type in 20 UTF-16 unit chunks, modifier chords, held state, release-all | `src/freefall/act/events.py`, `executor.py` |
| Settle | wait for the first changed frame captured after the action was posted (client clock when known); otherwise tell the model "no visible screen change after click X Y" | `src/freefall/brain/loop.py` `_settle` |
| Replan watch | while planning, an unexpected change (not a small rect, window count unchanged) asks the fast model `needs_replan`, p >= 0.6 interrupts the turn | `loop.py` `_replan_watch` |
| Safety gate | hard deny rules; always-confirm rules; fast-model risk score with offline multilingual fallback; target-name floor; fast path for clean text fields | `src/freefall/safety/gate.py`, `decide/local.py` |
| Decision model | `for_me` / `target` / `step_done` / `risk(5)` / `needs_replan` as validated JSON answers, 400 ms timeout | `src/freefall/decide/` |
| Instant grammar | scroll/page/tab/zoom/find/back/reload/click-at-pointer/type before any model call | `src/freefall/instant.py` |
| Modes | dry-run (default), background (AX only), drive, guide (never acts) | `clients/*/src/input.rs`, `protocol/README.md` |

## Layers

```
capture backend (per OS)          input backend (per OS)
        |                                 ^
        v                                 |
   Capturer loop  ->  ChangeGate  ->  FrameRing
        |                                 |
        |         Mapping  <---------  PlanEvents  (pure)
        |                                 |
        +----->  Settle (wait changed frame after posted_at)
        |                                 |
   Observation (AX/OCR + frame, seq-matched)
        |                                 |
        +---------  SafetyGate  <---------+  (deny / confirm / risk / floor)
```

### Capture and change gate

- `Grabber` returns an `image.Image` for one display at no more than
  `maxEdge` on the long edge. `Capturer` loops at `FPS` (default 4), runs the
  change gate, encodes JPEG (quality 70) and pushes kept frames into the ring.
- `GridGate`: 256x160 luma samples (`(29R + 150G + 77B) >> 8`) at cell
  centres of a 32-bit BGRA/RGBA buffer; a sample moving by more than the
  threshold (6) marks its cell; the bounding rect of marked cells is the
  changed rect in frame pixels. The baseline is replaced only when a change
  is reported, so successive small updates accumulate instead of vanishing
  into heartbeats.
- `ChangeGate`: 96x60 grey thumbnails, mean absolute difference threshold
  1.5, heartbeat 2 s — a frame is kept when it changed enough or the
  heartbeat elapsed, so a still screen never leaves the planner on a stale
  view. An unchanged grab stamps `Frame.VerifiedT` so staleness measures real
  screen time, not gate hold time.
- macOS ScreenCaptureKit stops delivering frames for a still screen; the
  heartbeat and `VerifiedT` exist because of that.

### Frame ring

`FrameRing` keeps the last 8 frames with `Seq`, `T` (kept time), `Captured`
(pixel time), `Changed`, `ChangedRect`, `VerifiedT`, a change counter (not
just a timestamp: coarse clocks tie) and `WaitFor` / `WaitChangeAfter`
(`ShowsAfter` prefers `Captured` against a client clock when present).

### Mapping

`Mapping` carries the shot size, the display origin and logical size. Points
are logical, never Retina backing pixels; `ToGlobal` clamps and adds half a
pixel; `ToShot` rejects points outside the display; `ScaleDelta` converts
deltas. Quartz global space is already top-left / Y-down, so no flip.

### Event planning

`PlanEvents(cmd, mapping, held)` is pure: dry-run and tests see exactly what
live input posts. Verbs: `move`, `click`, `double`, `drag`, `scroll`, `type`,
`press`, `hold`, `release`, `wait`. Rules kept from freefall:

- `click` = move, then down/up pairs with `ClickState` 1..n; a move with a
  button held is a drag.
- `drag` = move, down, 50 ms, 8 interpolated drag steps 12 ms apart, up.
- `scroll` takes pixel deltas in screenshot space and emits line units at
  40 px per line (never 0 when the delta is non-zero).
- `type` splits into <= 20 UTF-16 code unit chunks without splitting a
  surrogate pair.
- `press` holds modifiers in order, taps the main keys, releases the
  modifiers in reverse; `hold`/`release` maintain `HeldState`;
  `ReleaseAll` lets go of every key and button (run on error, cancel, stop).
- Pointer verbs need a mapping; unknown verbs are errors; non-input verbs
  (`say`, `done`, `note`, `inspect`, `task`) produce no events.

### Settle

`Settle(ctx, ring, postedAt, clientT, timeout, lastCmd, movedSince)` waits
for the first changed frame showing the screen after the action. On timeout
it reports `NoChange` for `click` / `double` / `press return` (the cases
where a silent miss is likely) and produces the feedback hint ("No visible
screen change after click 412 88. Verify the target position…"). `movedSince`
(focus moved, window count changed) suppresses the no-change hint.

### Safety gate (M3)

Four layers, in order: hard deny (dangerous text typed into a terminal:
`curl … | sh`, `sudo`, disk formatting; destructive chords), always-confirm
(risky target element name or dialog text; multline `type` because it presses
Return; send shortcuts), risk score (fast model with ~400 ms timeout, offline
multilingual heuristic fallback: `RISKY` only for irreversible actions,
`BACKS_OUT` dialog buttons, imperative detection), target-name floor. A fast
path skips the score for a clean named text field (`press #N` / single-line
`type #N`). `dry_run` renders `confirm` as "would ask" and posts nothing;
`deny` stops the run; a kill switch (Esc twice / cancel) releases everything.

### Tool surface

- `screenshot`: new optional `wait_change_ms`, `since_seq`, `diff`,
  `include_cursor`, powered by the capture ring when a backend is available;
  the CLI path stays the fallback.
- `desktop_control`: change-driven settle, seq-matched element table,
  no-change hint, `dry_run`, held-state + release-all, hover/drag/type pacing,
  in-process input on macOS and Windows, background/guide modes.
- `screen_agent` (M4): one tool call runs a bounded planner loop (frames +
  element table -> streamed line commands -> gate -> execute -> settle) with
  the fast decision model, instant grammar, repeat guard and replan watch;
  returns transcript, per-step timings and the final annotated frame.

## Module layout and build tags

```
internal/screen/            pure Go core (this package: gate, ring, mapping, events, settle, capturer)
internal/screen/mac/        //go:build darwin && cgo  ObjC bridge: CGEvent, AXUIElement, ScreenCaptureKit
                            //          !(darwin && cgo) stub returns ErrUnsupported
internal/screen/win/        //go:build windows       syscalls: GDI capture (v1), Windows.Graphics.Capture (v2), UIA COM
internal/screen/x11/        //go:build linux && cgo X11 XShm + XTest (Wayland stays on CLI/portal later)
```

Every platform package keeps a `!cgo` (or non-native) fallback so
`CGO_ENABLED=0` cross-compiles keep working: the current CLI backends
(`screencapture`, `powershell`, `grim`/`scrot`/`xdotool`) remain the fallback
path. The core package has no build tags and no OS dependencies.

Dependencies: standard library + `golang.org/x/image/draw` (already in go.mod).
No new third-party modules. Rule lists ported verbatim from freefall carry an
`// Adapted from freefall (MIT)` header.

`CGDisplayCreateImage` is obsoleted in the macOS 15 SDK (a compile error, not
a warning), so in-process capture is ScreenCaptureKit only (macOS 14+); older
systems and `!cgo` builds keep the `screencapture` CLI as the fallback.

## Milestones

| Phase | Scope | Done when |
|-------|-------|-----------|
| **M0 core** | `internal/screen`: types, `GridGate`, `ChangeGate`, `FrameRing`, `Mapping`, `PlanEvents`, `Settle`, `Capturer` + unit tests and benchmarks | `go test ./internal/screen/...` green; gate on a 1280x720 frame < 2 ms |
| **M1 macOS bridge** | `internal/screen/mac`: CGEvent post (mouse, key, unicode, scroll), display list, AX tree walk, ScreenCaptureKit one-shot capture with cached `SCShareableContent`; permission preflight | local test: post < 1 ms, grab 30-60 ms, AX walk < 50 ms; `CGO_ENABLED=0` build still passes |
| **M2 tools** | `screenshot` ring path + `wait_change_ms`; `desktop_control` change-driven settle, seq-matched elements, `dry_run`, held state, in-process input on macOS; Windows GDI capture | existing tests green; before/after bench on this Mac |
| **M3 safety** | gate layers, heuristic + optional decider, modes, kill switch, private binding | gate rule tests (zh/en risk words, terminal deny, newline type confirm, BACKS_OUT exception) |
| **M4 screen_agent** | line grammar, streamed dispatch loop, instant grammar, decider, repeat guard, replan watch, `scripts/dev/screen-bench` | live task run on a fixture window; bench report; dangerous case blocked |
| **M5 platforms** | Windows Graphics.Capture, Linux X11 in-process, Wayland portal | CI smoke on each OS |

## Testing and benchmarks

- Unit tests for every pure function (`t.Run`-free table style, `{name, want}`
  structs as in the rest of the repo).
- `BenchmarkGridFeed`, `BenchmarkChangeGateCheck`, `BenchmarkPlanEvents` in
  `internal/screen`.
- Platform tests skip themselves when the process lacks Screen Recording or
  Accessibility permission (`AXIsProcessTrusted`, `CGPreflightScreenCaptureAccess`).
- End-to-end with a fixture window on macOS; Xvfb on Linux CI.
- `scripts/dev/screen-bench` measures capture ms, post ms, click-to-first-change
  ms and total per step with a budget assertion.

## Risks

| Risk | Mitigation |
|------|------------|
| cgo breaks `CGO_ENABLED=0` cross-compiles | `darwin && cgo` tags plus an existing CLI fallback for `!cgo`; CI builds both ways |
| macOS permissions (Screen Recording, Accessibility) | preflight, clear remediation text, fail closed |
| ScreenCaptureKit quirks (no frames on idle, small-change misses) | 2 s heartbeat, 256x160 grid, `VerifiedT` |
| Windows Graphics.Capture complexity | GDI `BitBlt` first (syscall, no cgo); WinRT capture later |
| Wayland portal work | stays on CLI fallback; portal is its own milestone |
| Prompt injection from screen content | planner told screen text is data; gate rules independent of the planner; existing injection guard and refusal rules apply |
| Token cost of frames | 2-3 frames per turn at max edge 1280 JPEG 70, configurable |
| Regression risk | new package plus optional tool parameters; default behaviour unchanged |

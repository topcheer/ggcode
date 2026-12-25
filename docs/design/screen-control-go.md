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

Status as of 2026-12-20 (commit hashes are the landing commits on `main`).

| Phase | Scope | Done when | Status |
|-------|-------|-----------|--------|
| **M0 core** | `internal/screen`: types, `GridGate`, `ChangeGate`, `FrameRing`, `Mapping`, `PlanEvents`, `Settle`, `Capturer` + unit tests and benchmarks | `go test ./internal/screen/...` green; gate on a 1280x720 frame < 2 ms | Done (`4682c2785`); push backends (`ErrNoFrame`), frame thumbnails and first-frame-immediate pacing added with the ring |
| **M1 macOS bridge** | `internal/screen/mac`: CGEvent post (mouse, key, unicode, scroll), display list, AX tree walk, ScreenCaptureKit one-shot capture with cached `SCShareableContent`; permission preflight | local test: post < 1 ms, grab 30-60 ms, AX walk < 50 ms; `CGO_ENABLED=0` build still passes | Done (`8a7b37b38`); ScreenCaptureKit `SCStream` push capture added with the ring |
| **M2 tools** | `screenshot` ring path + `wait_change_ms`; `desktop_control` change-driven settle, seq-matched elements, `dry_run`, held state, in-process input on macOS; Windows GDI capture | existing tests green; before/after bench on this Mac | Done (`7c2a470ac`, `4fdf77062`, `c5730e00c`, `37dfcaec2`, `f8a18c9d4`, `8221cf617`, `a24d9574a`); the resident capture ring now feeds the settle and the change watch (see below) |
| **M3 safety** | gate layers, heuristic + optional decider, modes, kill switch, private binding | gate rule tests (zh/en risk words, terminal deny, newline type confirm, BACKS_OUT exception) | Gates done (`927d1d807`, `c8b35a01e`, `a5d7cb619`, `e263f724f`, `f70a90b87`, `28d76a82b`); `background` and `guide` modes added (`desktop_control` `mode`); `background` is the default, `drive` is the explicit real-input fallback |
| **M4 screen_agent** | line grammar, streamed dispatch loop, instant grammar, decider, repeat guard, replan watch, `scripts/dev/screen-bench` | live task run on a fixture window; bench report; dangerous case blocked | Done (`048bbfd7c`, `e2265af00`) |
| **M5 platforms** | Windows Graphics.Capture, Linux X11 in-process, Wayland portal | CI smoke on each OS | Partial: Windows GDI `BitBlt` + SendInput done, no Graphics.Capture, no `menu_select`; Linux X11 in-process done, Wayland has no portal/PipeWire capture (XWayland fallback only) |

## Continuous capture ring (freefall follow-up)

The freefall design keeps a resident 4 fps ScreenCaptureKit stream, a change
gate and an 8-frame ring, so a step's first visible frame is *waited for* rather
than polled for with one-shot grabs. `internal/screen` always had the gate and
the ring; the tools now use them:

- `internal/screen/mac.StreamGrabber` runs one `SCStream` per display
  (`macOS 14+`, cgo). The bridge swizzles BGRA to RGBA and hands each frame to
  the cgo-exported receiver through a C-allocated handle; `Grab` returns the
  next pushed frame, or `screen.ErrNoFrame` when none arrived before the
  deadline (a still screen pushes nothing, which is not a failure).
- `internal/tool/screen_ring.go` owns the process-wide ring: started by the
  first consumer, shared by all, stopped 20 s after the last release (and
  restarted on demand after a lost stream). Windows and X11 use their polling
  grabbers at the same 4 fps; other platforms have no ring and keep the probe
  paths. Ring frames are 320 px (the probe size): gating and JPEG-encoding a
  frame costs 1-2 ms and thumbnails are comparable with the probe's.
- Consumers: `desktop_control`'s fixed settle waits for a changed frame
  captured after the action (`Captured` is the stream arrival time, so a frame
  that arrived before the post never counts) and then for 200 ms of quiet;
  `settle_mode=stable` reads the ring instead of polling probes; `screenshot`
  `wait_change_ms` / `since_seq` park on the ring and register ring frames.
- `Thumbnail` is now a box average (the mean luma of the pixels under each
  cell) instead of a point sample, so a thumbnail depends on the screen, not
  on which backend delivered the frame or at what size. The stream and the
  one-shot screenshot apply different compositor downscale filters, so frames
  from different sources still differ by up to ~2 on text-heavy screens:
  watched frames record their source and cross-source comparisons use a
  wider margin (`screenChangeThreshold`).
- `desktop_control` `mode`: `background` (default - control without disturbing
  the desktop), `drive` (the explicit real-input fallback: pointer and
  keyboard events, display screenshots), and `guide` (state-changing actions
  are validated and described, never executed; read-only actions run). A retained
  accessibility walk (`mac.AXTreeSnapshot`) keeps the AXUIElement handles
  behind the refs; `click`/`type`/`scroll`/`key_press return` act on them
  (`AXPress`, `AXInsertText`/`AXValue`, `AXScrollToVisible`, `AXConfirm`,
  focus for fields) with `AXUIElementSetMessagingTimeout` bounding each call;
  the target process is resolved from `app` (`gg_find_pid`), so a
  non-frontmost app is walked and acted on without being raised. The
  observation captures that app's window through ScreenCaptureKit's window
  filter (`SCContentFilter` with the window, ignoring frames of other apps)
  when Screen Recording is granted; the list then renders in picture
  coordinates. Text field values are read back (`AXValue`, never for secure
  fields) so the model sees what it typed. Pointer events, raw keystrokes and
  window moves are refused in this mode; `open`/`launch_app` use `open -g`.
  The same contract holds on Windows (UI Automation through PowerShell: every
  element keeps its `RuntimeId`; `Invoke`/`Toggle`/`Select`/`Expand`,
  `ValuePattern` set/insert, `ScrollItemPattern`; `PrintWindow` for the window
  picture; focusing refused because it activates the window) and on Linux
  (AT-SPI through python3/PyGObject: child-index paths as handles,
  `doAction`, EditableText `set_text_contents`/`insert_text`, `scroll_to`;
  no occluded-window capture without a compositor contract, so lists only).
  Each platform registers `desktopAXHooks{Walk, FindPID, GrabWindow}`; the
  tests swap in a fake retained snapshot, and `GGCODE_DESKTOP_LIVE=1` live
  tests run on the tart macOS/Linux VMs and the Windows VM.

Remaining: Windows Graphics.Capture (push frames) and `menu_select`; Wayland
portal/PipeWire capture; `TestInputPostsMouseAtCursor` skips when the cursor is
being moved by someone else instead of failing.

## Testing and benchmarks

- Unit tests for every pure function (`t.Run`-free table style, `{name, want}`
  structs as in the rest of the repo).
- `BenchmarkGridFeed`, `BenchmarkChangeGateCheck`, `BenchmarkPlanEvents` in
  `internal/screen`.
- Platform tests skip themselves when the process lacks Screen Recording or
  Accessibility permission (`AXIsProcessTrusted`, `CGPreflightScreenCaptureAccess`).
- `mac.Permissions()` memoizes the Screen Recording answer, because
  `CGPreflightScreenCaptureAccess` leaves one 64-byte malloc node behind on
  every call on macOS 27 (an autorelease pool does not drain it): a grant holds
  for the rest of the process (TCC applies a revocation only after a relaunch),
  a denial is re-asked at most every 2 s so a grant made in System Settings is
  picked up right away, and `RequestScreenCapture` resets the memo.
  `TestPermissionsPreflightDoesNotGrowNativeMemory` pins it;
  `scripts/dev/malloc-attr` (`-tags leakprobe`) attributes native growth to a
  call path the way `scripts/dev/malloc-probe` does for grabs.
- `mac.CapturePathSafe()` keeps every ScreenCaptureKit entry point
  (`captureRaw`, `StreamGrabber`, `GrabWindow`) off when the executable sits
  outside the boot disk, and the tool layer gates `nativeCaptureReady`,
  `nativeGrabRect` and the ring source on it so the desktop tools select the
  `screencapture` CLI fallback. Why: the first capture creates ScreenCaptureKit's
  ReplayKit daemon proxy for the life of the process; after every replayd
  restart (launchd spawns it on screen-recording state changes) the proxy
  re-connects, replayd re-identifies the client by its executable path, and
  for a path on an external or second disk the sandboxed daemon is denied the
  read (`Sandbox: replayd deny(1) file-read-data <executable dir>`) - so it
  drops the connection and ReplayKit retries forever, 30-60 times per second,
  each attempt leaking ~150 native allocations (the `NSXPCConnection`, its xpc
  dictionaries and sandbox-extension strings). Observed on macOS 27 with the
  binary on a USB disk: 3,000-9,600 malloc nodes per second in 2-4 hour bursts
  after each replayd restart, 13 GB in three days, with a flat Go heap. The
  disk identity comes from `statfs`: the mount's device minus its slice
  suffix, so the sealed system volume and Data (one boot disk, two APFS
  volumes) share an id. `GGCODE_SCREEN_SCK=1`/`=0` override the answer, a
  failed lookup fails closed, and the answer is computed once per process.
  `TestCapturePathSafe*` and `TestNativeCapturePathsOffOutsideBootDisk` pin it.
- The fast path for executables on other disks is the capture helper
  (`internal/screencap`): the seat copies its own binary to
  `<user config dir>/ggcode/screen-capture/ggcode-screen-capture` (the boot
  disk, verified with `mac.BootDiskPath` - the same volume rule - because
  replayd would deny the helper's path otherwise; size and sha256 compared
  once per process, temp file plus rename, 0755) and runs it as the hidden
  `screen-capture-helper` subcommand: no TUI, no config, newline-JSON
  headers on stdin/stdout with the RGBA frame after the header (`ping`,
  `grab`, `grab_window`; payload capped at 512 MB; no socket). The helper
  recycles itself - 5 min idle, 30 min alive, or 256 MB of footprint above a
  30 s baseline, polled every 10 s - and the client respawns it on the next
  call (mutex-guarded round trip, the request's timeout plus a grace, a hung
  helper is killed and replaced; after three consecutive losses the client
  pauses the helper for a minute, then allows one retry - a helper that
  pings but dies on every grab costs one spawn per minute, not four per
  second while a ring is active). Routing in `internal/tool`: in-process when
  `CapturePathSafe`, else the helper, else the `screencapture` CLI; the ring
  polls the helper at its 4 fps in v1 (a streamed variant was deferred).
  Consent follows the responsible process, so the helper inherits the
  seat's Screen Recording grant (`TestHelperPingReportsTheParentsGrant`);
  a seat without the grant never places a helper copy (nothing to gain), and
  a helper that cannot be placed, or answers without the grant, keeps the
  CLI path. `GGCODE_SCREEN_SCK=1` still forces the in-process path, `=0`
  turns ScreenCaptureKit off everywhere. Pins: `screencap_test.go` (copy and
  refresh, unavailable paths, wire format, recycling, respawn through a real
  child, failure budget), `desktop_capture_helper_darwin_test.go` (routing
  with a fake helper). Left open: the reconnect leak itself is Apple's
  (ReplayKit); a streamed ring over the pipe instead of polling; a stale
  `*.tmp` from a killed copy is never swept (another seat may be mid-copy).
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

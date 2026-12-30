# Go screen-control stack

## Overview

A Go screen-control stack inside ggcode: change-gated continuous capture, a timestamped frame ring, screenshot-pixel to logical-point mapping, pure-function input-event planning, change-driven settle, and a layered safety gate. It backs the enhanced `screenshot` / `desktop_control` pair and the bounded `screen_agent` tool that plans from live frames and verifies each action against the screen.

The algorithm layer (change gate, ring, mapping, event planning, settle, gate rules) follows the screen-control loop of [freefall](https://github.com/walidboulanouar/freefall) (MIT), re-expressed for one Go binary - no Python brain, no WebSocket split, no Swift app; every OS binding is new Go code. Ported rule lists carry an `// Adapted from freefall (MIT)` header.

## Why

Each CLI-backed screen action paid for a subprocess and each observation for a blind wait (macOS, 1920 px: `swift -e` per input event 230 ms warm / 1.1 s cold, `screencapture` 110-160 ms per frame, the JXA accessibility walk 150 ms plus tree time, a settle floor of 1.5 s). There was no continuous capture, no change detection, no sequence-matched element table (the AX walk could race a screen change), no "no visible screen change after the click" feedback, and no safety rules for the dangerous cases of computer use.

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

- `Grabber` returns an `image.Image` for one display at no more than `maxEdge` on the long edge. `Capturer` loops at `FPS` (default 4), runs the change gate, encodes JPEG (quality 70) and pushes kept frames into the ring.
- `GridGate`: 256x160 luma samples (`(29R + 150G + 77B) >> 8`) at cell centres; a sample moving by more than the threshold (6) marks its cell; the bounding rect of marked cells is the changed rect in frame pixels. The baseline is replaced only when a change is reported, so successive small updates accumulate instead of vanishing into heartbeats.
- `ChangeGate`: 96x60 grey thumbnails, mean absolute difference threshold 1.5, heartbeat 2 s - a frame is kept when it changed enough or the heartbeat elapsed, so a still screen never leaves the planner on a stale view. An unchanged grab stamps `Frame.VerifiedT` so staleness measures real screen time, not gate hold time (ScreenCaptureKit stops delivering frames for a still screen).
- `Thumbnail` is a box average per cell, so a thumbnail depends on the screen, not on which backend delivered the frame or at what size; stream and one-shot frames still differ by up to ~2 on text-heavy screens (different compositor downscale filters), so watched frames record their source and cross-source comparisons use the wider `screenChangeThreshold`.

### Frame ring

`FrameRing` keeps the last 8 frames with `Seq`, `T` (kept time), `Captured` (pixel time), `Changed`, `ChangedRect`, `VerifiedT`, a change counter (not just a timestamp: coarse clocks tie) and `WaitFor` / `WaitChangeAfter` (`ShowsAfter` prefers `Captured` against a client clock when present).

### Mapping

`Mapping` carries the shot size, the display origin and logical size. Points are logical, never Retina backing pixels; `ToGlobal` clamps and adds half a pixel; `ToShot` rejects points outside the display; `ScaleDelta` converts deltas. Quartz global space is already top-left / Y-down, so no flip.

### Event planning

`PlanEvents(cmd, mapping, held)` is pure: dry-run and tests see exactly what live input posts. Verbs: `move`, `click`, `double`, `drag`, `scroll`, `type`, `press`, `hold`, `release`, `wait`.

- `click` = move, then down/up pairs with `ClickState` 1..n; a move with a button held is a drag.
- `drag` = move, down, 50 ms, 8 interpolated drag steps 12 ms apart, up.
- `scroll` takes pixel deltas in screenshot space and emits line units at 40 px per line (never 0 when the delta is non-zero).
- `type` splits into <= 20 UTF-16 code unit chunks without splitting a surrogate pair.
- `press` holds modifiers in order, taps the main keys, releases the modifiers in reverse; `hold`/`release` maintain `HeldState`; `ReleaseAll` lets go of every key and button (run on error, cancel, stop).
- Pointer verbs need a mapping; unknown verbs are errors; non-input verbs (`say`, `done`, `note`, `inspect`, `task`) produce no events.

### Settle

`Settle(ctx, ring, postedAt, clientT, timeout, lastCmd, movedSince)` waits for the first changed frame showing the screen after the action. On timeout it reports `NoChange` for `click` / `double` / `press return` (the cases where a silent miss is likely) and produces the feedback hint ("No visible screen change after click 412 88. Verify the target position..."). `movedSince` (focus moved, window count changed) suppresses the no-change hint.

### Safety gate

Four layers, in order: hard deny (dangerous text typed into a terminal: `curl ... | sh`, `sudo`, disk formatting; destructive chords), always-confirm (risky target element name or dialog text; multi-line `type` because it presses Return; send shortcuts), risk score (fast model with ~400 ms timeout, offline multilingual heuristic fallback: `RISKY` only for irreversible actions, `BACKS_OUT` dialog buttons, imperative detection), target-name floor. A fast path skips the score for a clean named text field (`press #N` / single-line `type #N`). `dry_run` renders `confirm` as "would ask" and posts nothing; `deny` stops the run; a kill switch (Esc twice / cancel) releases everything.

### Tool surface (`internal/tool`)

- `screenshot`: optional `wait_change_ms`, `since_seq`, `diff`, `include_cursor`, powered by the capture ring when a backend is available; the CLI path stays the fallback.
- `desktop_control`: modes `background` (default - control without disturbing the desktop: a retained accessibility walk keeps the AXUIElement handles behind the `@dN` refs and `click`/`type`/`scroll`/`key_press return` act on them; the target app is resolved from `app`, so a non-frontmost app is walked and acted on without being raised; its window is captured through ScreenCaptureKit's window filter; pointer events, raw keystrokes and window moves are refused), `drive` (real input events and display screenshots) and `guide` (state-changing actions are validated and described, never executed; read-only actions run). Change-driven settle, seq-matched element table, no-change hint, `dry_run`, held state + release-all, hover/drag/type pacing. The same contract holds on Windows (UI Automation through PowerShell, `PrintWindow` for the picture) and Linux (AT-SPI through python3/PyGObject; lists only without a compositor contract); each platform registers `desktopAXHooks{Walk, FindPID, GrabWindow}`.
- `screen_agent` (`screen_agent.go`, `screen_agent_grammar.go`, `screen_agent_risk.go`): one tool call runs a bounded planner loop (frames + element table -> streamed line commands -> gate -> execute -> settle) with the fast decision model, an instant grammar (scroll/page/tab/zoom/find/back/reload/click-at-pointer/type before any model call), a repeat guard and a replan watch; returns the transcript, per-step timings and the final annotated frame.

## Continuous capture ring

The tools use a resident 4 fps stream, the change gate and the ring, so a step's first visible frame is *waited for* rather than polled for:

- `internal/screen/mac.StreamGrabber` runs one `SCStream` per display (macOS 14+, cgo); `Grab` returns the next pushed frame or `screen.ErrNoFrame` when none arrived before the deadline (a still screen pushes nothing, which is not a failure). Windows and X11 use polling grabbers at the same 4 fps; other platforms have no ring and keep the probe paths.
- `internal/tool/screen_ring.go` owns the process-wide ring: started by the first consumer, shared by all, stopped `screenRingIdle` (20 s) after the last release and restarted on demand after a lost stream. Ring frames are 320 px (the probe size); gating and JPEG-encoding a frame costs 1-2 ms.
- Consumers: `desktop_control`'s settle waits for a changed frame captured after the action (`Captured` is the stream arrival time, so a frame that arrived before the post never counts) and then for 200 ms of quiet; `settle_mode=stable` reads the ring instead of polling probes; `screenshot` `wait_change_ms` / `since_seq` park on the ring and register ring frames.

## Capture routing on macOS (`CapturePathSafe`, capture helper)

The first ScreenCaptureKit capture creates a ReplayKit daemon proxy for the life of the process; when the executable sits on a non-boot disk, the sandboxed `replayd` is denied the read of the client's path after every daemon restart, drops the connection, and ReplayKit retries forever (30-60 times per second, each attempt leaking native allocations: GBs over days with a flat Go heap). Therefore:

- `mac.CapturePathSafe()` keeps every ScreenCaptureKit entry point (`captureRaw`, `StreamGrabber`, `GrabWindow`) off when the executable is outside the boot disk (mount device identity from `statfs`; the sealed system volume and Data share one id); the tool layer gates `nativeCaptureReady`, `nativeGrabRect` and the ring source on it. `GGCODE_SCREEN_SCK=1`/`=0` override the answer, a failed lookup fails closed, the answer is computed once per process.
- The fast path for other disks is the capture helper (`internal/screencap`): the seat copies its own binary to `<user config dir>/ggcode/screen-capture/ggcode-screen-capture` (on the boot disk - `mac.BootDiskPath`, same volume rule - size and sha256 compared once per process, temp file plus rename) and runs it as the hidden `screen-capture-helper` subcommand: no TUI, no config, newline-JSON headers on stdin/stdout followed by the RGBA frame (`ping`, `grab`, `grab_window`; payload `MaxPayload` 512 MB; no socket). The helper recycles itself (idle 5 min, max life 30 min, or 256 MB of footprint above a 30 s baseline, polled every 10 s); the client respawns it on the next call, kills a hung helper, and after three consecutive losses pauses it for a minute. Routing in `internal/tool`: in-process when `CapturePathSafe`, else the helper, else the `screencapture` CLI; the ring polls the helper at 4 fps. Consent follows the responsible process, so the helper inherits the seat's Screen Recording grant; a seat without the grant never places a helper copy.
- `mac.Permissions()` memoizes the Screen Recording answer: `CGPreflightScreenCaptureAccess` leaks a malloc node per call on current macOS, a grant holds for the rest of the process (TCC applies a revocation only after a relaunch) and a denial is re-asked at most every 2 s.

## Module layout and build tags

```
internal/screen/            pure Go core: gate.go, ring.go, mapping.go, events.go, settle.go, capturer.go, pix/
internal/screen/mac/        //go:build darwin && cgo   ObjC bridge: CGEvent, AXUIElement, ScreenCaptureKit; !(darwin && cgo) stub returns ErrUnsupported
internal/screen/win/        //go:build windows        syscalls: GDI BitBlt capture, SendInput, UIA COM
internal/screen/x11/        //go:build linux && cgo   X11 XShm + XTest (Wayland: XWayland fallback only)
internal/screencap/         the capture helper (protocol, server, client, binary placement)
```

Every platform package keeps a `!cgo` (or non-native) fallback so `CGO_ENABLED=0` cross-compiles keep working: the CLI backends (`screencapture`, `powershell`, `grim`/`scrot`/`xdotool`) remain the fallback path. The core package has no build tags and no OS dependencies beyond `golang.org/x/image/draw`. `CGDisplayCreateImage` is obsoleted in the macOS 15 SDK (a compile error), so in-process capture is ScreenCaptureKit only (macOS 14+); older systems keep the `screencapture` CLI.

### Platform status

| Area | State |
|---|---|
| Core (gate, ring, mapping, events, settle, capturer) | done; push backends (`ErrNoFrame`), frame thumbnails, first-frame-immediate pacing |
| macOS bridge (CGEvent post, display list, AX walk, ScreenCaptureKit one-shot and stream, permission preflight) | done |
| Tools (`screenshot` ring path, `desktop_control` settle / seq-matched elements / modes / in-process input) | done |
| Safety gate, modes, kill switch | done |
| `screen_agent` | done |
| Windows | GDI `BitBlt` + SendInput done; no Graphics.Capture, no `menu_select` |
| Linux | X11 in-process done; Wayland has no portal/PipeWire capture |

## Testing and benchmarks

- Unit tests for every pure function (table style as in the rest of the repo); `BenchmarkSampleGrid1280`, `BenchmarkGridGateFeed`, `BenchmarkThumbnailAndCheck`, `BenchmarkEncodeJPEG1280`, `BenchmarkPlanEventsClick` in `internal/screen/bench_test.go`.
- Platform tests skip themselves when the process lacks Screen Recording or Accessibility permission (`AXIsProcessTrusted`, `CGPreflightScreenCaptureAccess`); live tests run with `GGCODE_DESKTOP_LIVE=1` on the macOS/Linux and Windows VMs. `TestPermissionsPreflightDoesNotGrowNativeMemory`, `TestCapturePathSafe*`, `TestNativeCapturePathsOffOutsideBootDisk` pin the capture-path and permission behaviour; `screencap_test.go` and `desktop_capture_helper_darwin_test.go` pin helper placement, wire format, recycling, respawn and routing.
- `scripts/dev/screen-bench` measures capture ms, post ms, click-to-first-change ms and total per step with a budget assertion; `scripts/dev/malloc-attr` (`-tags leakprobe`) attributes native growth to a call path.

## Risks

| Risk | Mitigation |
|------|------------|
| cgo breaks `CGO_ENABLED=0` cross-compiles | `darwin && cgo` tags plus the CLI fallback for `!cgo`; CI builds both ways |
| macOS permissions (Screen Recording, Accessibility) | preflight, clear remediation text, fail closed |
| ScreenCaptureKit quirks (no frames on idle, small-change misses) | 2 s heartbeat, 256x160 grid, `VerifiedT` |
| Windows Graphics.Capture complexity | GDI `BitBlt` first (syscall, no cgo); WinRT capture later |
| Wayland portal work | CLI fallback; the portal is its own milestone |
| Prompt injection from screen content | the planner is told screen text is data; gate rules are independent of the planner; the injection guard and refusal rules apply |
| Token cost of frames | 2-3 frames per turn at max edge 1280 JPEG 70, configurable |

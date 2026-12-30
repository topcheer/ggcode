# Go screen-control stack

`internal/screen` (pure core), `internal/screen/{mac,win,x11}` (OS bridges), `internal/screencap` (capture helper), tools in `internal/tool`

Change-gated continuous capture, a timestamped frame ring, screenshot-pixel to logical-point mapping, pure input-event planning, change-driven settle and a layered safety gate, backing `screenshot`, `desktop_control` and `screen_agent`. The algorithm layer follows the screen-control loop of [freefall](https://github.com/walidboulanouar/freefall) (MIT; ported rule lists carry an `// Adapted from freefall (MIT)` header); every OS binding is Go code written here.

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

- `Grabber` returns one display as `image.Image` at most `maxEdge` on the long edge; `Capturer` loops at `FPS` (default 4), runs the gate, encodes JPEG (quality 70) and pushes kept frames to the ring.
- `GridGate`: 256x160 luma samples (`(29R + 150G + 77B) >> 8`), a sample moving more than 6 marks its cell, the bounding rect of marked cells is the changed rect; the baseline is replaced only when a change is reported.
- `ChangeGate`: 96x60 grey thumbnails, mean abs diff >= 1.5 or a 2 s heartbeat keeps a frame, so a still screen never leaves the planner stale; an unchanged grab stamps `Frame.VerifiedT`.
- `Thumbnail` is a per-cell box average, so it depends on the screen, not on the backend or frame size; stream and one-shot frames still differ by up to ~2 on text-heavy screens, so cross-source comparisons use `screenChangeThreshold`.

### Frame ring

`FrameRing` keeps the last 8 frames: `Seq`, `T`, `Captured` (pixel time), `Changed`, `ChangedRect`, `VerifiedT`, a change counter, `WaitFor` / `WaitChangeAfter` (`ShowsAfter` prefers `Captured` against a client clock).

### Mapping

`Mapping` carries the shot size, display origin and logical size. Points are logical, never Retina pixels; `ToGlobal` clamps and adds half a pixel, `ToShot` rejects points outside the display, `ScaleDelta` converts deltas. Quartz global space is already top-left / Y-down.

### Event planning

`PlanEvents(cmd, mapping, held)` is pure - dry-run sees exactly what live input posts. Verbs: `move`, `click`, `double`, `drag`, `scroll`, `type`, `press`, `hold`, `release`, `wait`. `click` = move then down/up pairs (`ClickState`); `drag` = move, down, 50 ms, 8 steps 12 ms apart, up; `scroll` emits line units at 40 px per line (never 0 for a non-zero delta); `type` splits into <= 20 UTF-16 units without breaking a surrogate pair; `press` holds modifiers in order and releases them in reverse; `ReleaseAll` runs on error, cancel and stop. Pointer verbs need a mapping; unknown verbs are errors; `say`, `done`, `note`, `inspect`, `task` produce no events.

### Settle

`Settle(ctx, ring, postedAt, clientT, timeout, lastCmd, movedSince)` waits for the first changed frame captured after the action; on timeout it reports `NoChange` for `click` / `double` / `press return` with the hint "No visible screen change after click X Y. Verify the target position...". `movedSince` (focus or window count changed) suppresses the hint.

### Safety gate

Hard deny (dangerous text typed into a terminal - `curl ... | sh`, `sudo`, disk formatting - and destructive chords) -> always-confirm (risky target or dialog text, multi-line `type`, send shortcuts) -> risk score (fast model, ~400 ms timeout; offline multilingual fallback: `RISKY` only for irreversible actions, `BACKS_OUT` dialog buttons, imperative detection) -> target-name floor. Clean named text fields (`press #N`, single-line `type #N`) skip the score. `dry_run` renders `confirm` as "would ask" and posts nothing; `deny` stops the run; Esc twice / cancel releases everything.

## Tool surface (`internal/tool`)

- `screenshot`: `wait_change_ms`, `since_seq`, `diff`, `include_cursor` on the capture ring; the CLI path is the fallback.
- `desktop_control` modes: `background` (default; a retained accessibility walk keeps the element handles behind the `@dN` refs and `click`/`type`/`scroll`/`key_press return` act on them, the target app is resolved from `app` so it is not raised, its window is captured through the window filter; pointer events, raw keystrokes and window moves are refused), `drive` (real input events, display screenshots), `guide` (state-changing actions are validated and described, never executed). Same contract on Windows (UI Automation through PowerShell, `PrintWindow`) and Linux (AT-SPI through python3/PyGObject, lists only); each platform registers `desktopAXHooks{Walk, FindPID, GrabWindow}`.
- `screen_agent` (`screen_agent.go`, `_grammar.go`, `_risk.go`): one bounded planner loop (frames + element table -> streamed line commands -> gate -> execute -> settle) with the fast decision model, an instant grammar (scroll/page/tab/zoom/find/back/reload/click-at-pointer/type before any model call), a repeat guard and a replan watch; returns the transcript, per-step timings and the final annotated frame.

## Continuous capture ring

- `mac.StreamGrabber` runs one `SCStream` per display (macOS 14+, cgo); `Grab` returns the next pushed frame or `screen.ErrNoFrame` (a still screen pushes nothing). Windows and X11 poll at 4 fps; other platforms keep the probe paths.
- `internal/tool/screen_ring.go` owns the process-wide ring: started by the first consumer, stopped `screenRingIdle` (20 s) after the last release, restarted on demand; ring frames are 320 px, gating + JPEG costs 1-2 ms.
- Consumers: `desktop_control` settle (changed frame captured after the action, then 200 ms of quiet), `settle_mode=stable`, `screenshot` `wait_change_ms` / `since_seq`.

## Capture routing on macOS

- `mac.CapturePathSafe()` keeps every ScreenCaptureKit entry point (`captureRaw`, `StreamGrabber`, `GrabWindow`) off when the executable is outside the boot disk: the ReplayKit daemon proxy re-identifies the client by executable path after every restart and is denied the read for non-boot paths, retrying dozens of times per second and leaking native memory each time. Disk identity comes from `statfs` (system and Data volumes share one id); `GGCODE_SCREEN_SCK=1`/`=0` override, a failed lookup fails closed, computed once per process.
- The fast path for other disks is the capture helper (`internal/screencap`): the seat copies its binary to `<user config dir>/ggcode/screen-capture/ggcode-screen-capture` on the boot disk (size and sha256 compared once per process, temp file plus rename) and runs it as the hidden `screen-capture-helper` subcommand (newline-JSON headers on stdin/stdout followed by the RGBA frame; `ping`, `grab`, `grab_window`; `MaxPayload` 512 MB; no socket). The helper recycles itself (idle 5 min, max life 30 min, or 256 MB above a 30 s baseline, polled every 10 s); the client respawns it, kills a hung helper, and after three consecutive losses pauses it for a minute. Consent follows the responsible process, so the helper inherits the seat's Screen Recording grant; a seat without the grant never places a copy. Routing: in-process when `CapturePathSafe`, else the helper, else the `screencapture` CLI.
- `mac.Permissions()` memoizes the Screen Recording answer (the preflight leaks a malloc node per call): a grant holds for the process, a denial is re-asked at most every 2 s.

## Module layout and platform status

```
internal/screen/       gate.go, ring.go, mapping.go, events.go, settle.go, capturer.go, pix/   (no build tags, no OS deps beyond golang.org/x/image/draw)
internal/screen/mac/   //go:build darwin && cgo    CGEvent, AXUIElement, ScreenCaptureKit (CGDisplayCreateImage is a compile error in the macOS 15 SDK); stub otherwise
internal/screen/win/   //go:build windows         GDI BitBlt capture, SendInput, UIA COM
internal/screen/x11/   //go:build linux && cgo    X11 XShm + XTest (Wayland: XWayland only)
internal/screencap/    capture helper (protocol, server, client, binary placement)
```

`!cgo` builds keep the CLI backends (`screencapture`, `powershell`, `grim`/`scrot`/`xdotool`). Done: core, macOS bridge, tools, safety gate and modes, `screen_agent`, Windows GDI + SendInput, Linux X11. Not done: Windows Graphics.Capture and `menu_select`, Wayland portal/PipeWire capture.

## Tests and benchmarks

Table-style unit tests for every pure function; `BenchmarkSampleGrid1280`, `BenchmarkGridGateFeed`, `BenchmarkThumbnailAndCheck`, `BenchmarkEncodeJPEG1280`, `BenchmarkPlanEventsClick` (`internal/screen/bench_test.go`). Platform tests skip without Screen Recording / Accessibility permission; live tests need `GGCODE_DESKTOP_LIVE=1`. Pins: `TestPermissionsPreflightDoesNotGrowNativeMemory`, `TestCapturePathSafe*`, `TestNativeCapturePathsOffOutsideBootDisk`, `screencap_test.go`, `desktop_capture_helper_darwin_test.go`. `scripts/dev/screen-bench` measures capture, post and click-to-first-change timings; `scripts/dev/malloc-attr` (`-tags leakprobe`) attributes native growth.

## Risks

cgo vs `CGO_ENABLED=0` cross-compiles (tags plus CLI fallback, CI builds both); macOS permissions (preflight, remediation text, fail closed); ScreenCaptureKit quirks (heartbeat, grid, `VerifiedT`); prompt injection from screen text (the planner is told screen text is data, gate rules are independent of the planner); token cost (2-3 frames per turn at 1280 px JPEG 70, configurable).

# Driving the desktop with `desktop_control`

`desktop_control` controls native desktop applications outside the browser (Finder, System Settings, Xcode, terminal windows): click, type, scroll, manage windows, launch apps, read the accessibility tree, list and pick menu items, wait for the UI, run batches, and a bounded planner loop (`screen_agent`). macOS has every action; Linux covers X11 and Wayland with different backends; Windows has mouse/keyboard/app/window management and element lists through UI Automation, no menu enumeration.

The default is the **background** mode: the tool operates an application through its accessibility tree without bringing it forward, moving the cursor or sending system keystrokes. `mode=drive` switches to real input (pointer and keyboard events, whole-display screenshots) when a task needs coordinates, drags or raw keys.

## Every step returns an annotated picture

Actions that change the screen (clicks, drags, scrolling, typing, key combos, window/app actions, `menu_select`, `find_and_click`, `wait_and_click`, `wait_for`, `menu_items` with `open=true`, `batch`) observe after `settle_ms` (default 400 ms) and return:

- a screenshot of the capture target scaled to its **logical** size (one image pixel = one click coordinate, no Retina conversion);
- every `@d` element boxed and labelled on the image (pink = clickable, blue = labelled text / OCR, orange = dialog);
- the frontmost app and window title, `DIALOG DETECTED` when a sheet, alert or dialog is on screen (its buttons lead the list);
- a compact element list with centres in **image coordinates** and `@d` refs:

```
OK

Observed 400ms after click
Capture: primary display - origin (0,0) 1920x1080 logical (display scale 2.0); image 1920x1080 1.00x: screen = image pixel + origin (0,0)
Frontmost: TextEdit "Untitled"
Elements (IMAGE coordinates - they match the picture; refs valid until the next snapshot_ui/observation):
  @d1 button      "Close" center (28,52) 14x14
  @d2 textarea    "text entry area" center (960,519) 1920x979
```

`action: "observe"` gives exactly this picture without acting. In `background` mode the observation walks the target application and captures at most its own window.

| `capture` | Target |
|-----------|--------|
| `auto` | the display under the mouse cursor - where you just acted (default) |
| `window` | the frontmost window only - far fewer tokens on big screens |
| `display` | the primary display |

| Parameter | Effect |
|-----------|--------|
| `settle_ms` | 0-5000 ms to wait before observing (default 400); raise it for slow app launches |
| `settle_mode` | `fixed` (default) or `stable`: poll until two consecutive frames match (bounded by `settle_ms`, min 1.5 s) |
| `mode` | `background` (default), `drive` or `guide` - see [Modes](#modes-background-drive-guide) |
| `observe_max_width` | downscale the image to at most this width for cheap overviews (default 0 = 1:1); the header reports the scale (`2.00x: screen = image pixel x 0.50 + origin (0,0)`) |
| `observe_format` | `jpeg` (default, quality 85) or `png` |
| `annotate` | `false` turns the boxes and labels off |
| `ocr` | `auto` (default: when the app exposes fewer than 5 interactive elements), `on`, `off` |

OCR runs on the full-resolution capture (macOS: Vision; Linux: `tesseract` when installed; Windows: `Windows.Media.Ocr` with the OCR language pack), so Electron/Chromium/custom UIs with an empty accessibility tree still yield clickable text boxes with `@d` refs.

With Screen Recording granted on macOS the `fixed` settle is change-driven: a small signature of the screen is taken just before the action, the observation returns as soon as the screen has changed and re-settled (~200 ms after the visible reaction), and the full `settle_ms` is waited only when nothing changed. A click or Return press with no visible change is flagged in the header: `Observed 380ms after click on @d3 (center 412,88) [no visible screen change - verify the target position before assuming it worked]`. Platforms without the native probe never claim a miss.

Both settles read the resident capture ring where one exists (macOS 14+: a 4 fps ScreenCaptureKit stream when the ggcode executable is on the boot disk, otherwise 4 fps grabs through the capture helper - see [Platform notes](#platform-notes); Windows and X11: 4 fps polling grabs). The ring starts with the first consumer, is shared by every settle and change watch in the process and stops 20 s after the last one; the observation screenshot is always a fresh full-resolution capture, never a ring frame. macOS shows its screen-recording indicator while the stream runs.

## Modes: `background`, `drive`, `guide`

| `mode` | What it does |
|--------|--------------|
| `background` | Default. `observe` / `snapshot_ui` walk the target app through accessibility; `click` (a ref, `x`/`y`, or `find_and_click` by text), `type`, `scroll`, `key_press return` act on the element through accessibility (no pointer event, nothing raised, the user's app keeps the keyboard); the observation captures at most its window |
| `drive` | Real input: pointer/keyboard events at coordinates or on refs, then a display screenshot. Use for coordinates, drags, raw keys, window moves or the whole screen |
| `guide` | State-changing actions (click, type, keys, scroll, drag, window/app actions) are validated and described - target, position, gate verdict - but never executed; read-only actions run normally |

`guide` walks a user through a click path while they keep the mouse; a blocked action reads like a dry run (`would click @d3 (center 412,88)`). Batch items inherit the batch's mode unless they set their own.

### Background control (`mode=background`)

| Platform | Walk and actions | Window picture |
|----------|------------------|----------------|
| macOS | Accessibility (needs the Accessibility permission) | ScreenCaptureKit (needs Screen Recording and a boot-disk executable; otherwise element list only) |
| Windows | UI Automation through PowerShell (no permission needed) | PrintWindow (even when covered; needs a desktop) |
| Linux | AT-SPI (`python3-gi` + `at-spi2-core` on a session bus) | none: element list only |

1. `observe` or `snapshot_ui` with `app=<name>` walks that application (the frontmost one when omitted) and keeps its element handles. The list shows each element's accessibility actions (`ax:press`) and a text field's content (`value="..."`). A walker that cannot tell which process it walked lists elements only and says `pass app=<name>`. Electron apps nest their web content deep (VS Code, ZCode at depth 14-22), so the native walk's depth floor is 24 regardless of `max_depth`; a `[element walk truncated by the depth bound]` note means the page is deeper still.
2. Act on the element: `click` presses it - by ref, by `x`/`y` (the element under the point is found on a fresh walk), or by text through `find_and_click` / `wait_and_click`; a text field has no press and is focused instead. `type` inserts text (or replaces it with `clear_first=true`); `key_press text=return` confirms the field (macOS); `scroll` brings the element into view. `type` without a ref goes to the application's focused element (macOS; Windows and Linux need a ref).
3. The observation captures the target's window (macOS through the compositor, so an occluded window renders as it would appear; Windows through PrintWindow) and the element list is then in picture coordinates: the `Capture:` header names the window's origin and scale. When neither the walk nor the capture can tell the frame, the picture is for reading only and the list stays in screen coordinates, labelled so.

Actions that would show on the desktop are refused with the reason and the `mode=drive` hint: real pointer events, `move`, `drag`, `hold_key`, double and right clicks, raw keystrokes other than a lone `return`, window focus/close/minimize. Nothing is posted and the user is not prompted. `release_all` / `mouse_up` stay available (they move nothing). `open` and `launch_app` open the target in the background (`open -g` on macOS; on Windows and Linux the new process may activate its own window - the background actions that follow never touch it). The safety gates (`confirm_risky`, denied targets) run exactly as in drive mode. Refs come from the latest observation; a new snapshot releases the previous handles.

### `observe`

| `observe` | Returns |
|-----------|---------|
| `auto` | screenshot + interactive elements (default) |
| `screenshot` | image only - skips the accessibility walk, fastest |
| `full` | screenshot + the whole tree up to `max_depth` |
| `none` | the action's text only |

Read-only actions (`list_windows`, `list_apps`, `active_app`, `display_info`, `mouse_position`, `snapshot_ui`, `find_element`, `menu_items` without `open`) never observe.

## Click by reference

`snapshot_ui`, `find_element` and every observation number their elements `@d1`, `@d2`, ... with their centre; mouse and typing actions accept `ref`:

```
desktop_control action=snapshot_ui
desktop_control action=click ref=@d3
desktop_control action=type ref=@d7 text="hello" clear_first=true
desktop_control action=scroll ref=@d2 direction=down amount=5
```

- `clear_first=true` selects the field (Cmd/Ctrl+A) before typing, so the text replaces its content.
- Refs stay valid until the next `snapshot_ui` or observation; an unknown ref is a soft error (`[error_code=UNKNOWN]`) asking for a fresh snapshot, never a click in the wrong place.
- `mouse_down` leaves its button held across calls (press-and-hold, hover drags); `release_all` lets go of every held button where the cursor was last moved and reports what it released.
- `find_element` / `find_and_click` / `wait_and_click` take `index` (1-based) for the nth match of a label; `index=0` (default) picks the smallest-area match, so a button inside a large panel wins.

## Menus

`menu_items text="File"` lists a menu bar menu with its items, shortcuts, disabled and submenu markers, and the whole menu bar (`app` targets a background app). `open=true` also opens it and the observation gives every item an `@d` ref:

```
desktop_control action=menu_items text="View" open=true
desktop_control action=click ref=@d3        # "as Columns"
desktop_control action=menu_select text="View > as Columns"   # or by name
```

An open menu is walked first by every observation, so its items are listed even when the window's tree is large.

## Waiting: `wait_for`

```
desktop_control action=wait_for text="Done" timeout_ms=10000
desktop_control action=wait_for text="Uploading…" state=disappear
desktop_control action=wait_for window="Save"
```

Polls the frontmost accessibility tree every 250 ms (bounded by `timeout_ms`, default 5 s, max 60 s) until the element label appears or disappears and/or the window title matches; on success the result carries the matched element and the usual observation, on timeout the element that is still there.

## Batches

```
desktop_control action=batch actions='[
  {"action":"click","ref":"@d2"},
  {"action":"type","text":"report.pdf"},
  {"action":"key_press","text":"enter"}
]'
```

Runs the items in order, stops at the first error and observes once at the end. Refs resolve when each item runs; each item may set its own `timeout_ms` / `index`; the transcript is one line per item. Up to 20 items; nesting `batch` is rejected.

## `screen_agent`: a bounded planner loop

`screen_agent` runs the whole observe -> plan -> act -> settle loop inside one call. Give it a one-sentence `task`; it observes the screen, asks a model for the next line commands, runs each through `desktop_control`, settles, re-observes and repeats until the planner says `done`, a guard stops it, or `max_steps` (default 12, max 40) is reached. The result is a transcript with per-step timings and the final annotated frame.

The planner answers in line commands (at most four per round):

| Line | Action |
|------|--------|
| `click @e3` / `click 412 88` / `click "Save"` | left click on an element ref, a point, or a visible label |
| `double_click @e1`, `right_click 10 20` | refs and points only |
| `move x y`, `drag x1 y1 x2 y2` | pointer moves |
| `type <text>` | typed as keys into the focused field |
| `press cmd+s`, `press return` | key chord |
| `scroll down 5 at 30 40` | scroll lines at a point |
| `menu File > Save` | menu bar path |
| `wait <ms>` | pause (max 5000) |
| `note <text>`, `done <summary>` | transcript only / finish |

Guards, each ending the run with a clear status line:

- **Safety gate**: every action goes through the `desktop_control` gate; a denied chord stops with `blocked by the safety gate - refused: ...`, an action needing confirmation stops with the `confirm_risky` hint (`confirm_risky=true` after checking with the user; denials stay denials).
- **Repeat guard**: the same line twice in a row without a visible change, or three times in a row at all, stops the loop.
- **Replan watch**: a large screen change while the planner thinks drops the plan and re-observes, at most three times in a row; a screen that never settles (streaming terminal output, video) gets the plan executed against the latest observation - refs resolve at execution time and the gate still applies.
- **Cancel**: cancelling the call releases any held button.

Whole-phrase tasks skip the model: `scroll down`, `page down`, `reload`, `back`, `new tab`, `close tab`, `next tab`, `previous tab`, `zoom in`, `zoom out`, `find <text>`, `minimize`, `fullscreen`.

Options: `dry_run=true` previews every planned action (gate verdict plus the events it would post) without posting; `model` picks the planner model on the current endpoint (a cheap fast model is enough); `include_frame=true` attaches the annotated observation (refs drawn, max 1280 px) for vision-capable models. `fast_model` turns on the model risk layer: a cheap fast model scores every planned action 1..5 within `risk_timeout_ms` (default 400 ms; API models usually need 2000+). A score of 4 or more needs `confirm_risky` - the run stops with `needs confirm_risky (risk N/5): ...`, `dry_run` shows `would require confirm_risky`, a confirmed action is noted in the transcript. The offline heuristic stays the floor and the fallback on a timeout or a bad answer; moves, waits, notes and a short single-line `type` into a known text field are not scored. The same model decides whether a screen change during planning invalidates the plan (a clock or cursor blink keeps it, a dialog or navigation re-plans).

## Safety

- `quit_app`, `close_window`, quit key combos (`cmd+q`, `ctrl+q`, `alt+f4` in any spelling) and the send shortcuts (`cmd+return`, `cmd+enter`, `ctrl+return`, `ctrl+enter`) refuse without `confirm_risky=true`; so does `type` text containing a line break (a newline presses Return, which submits forms and runs commands in a terminal).
- Destructive typed shell text (`sudo`, `mkfs`, `dd if=`, `> /dev/`, a recursive forced delete of `/`, `/*` or `~`, a fork bomb, `diskutil eraseDisk`, `format c:`, `shutdown` / `reboot`, a download piped into a shell) and the force-quit chords (`cmd+alt+esc`, `ctrl+alt+delete`) are refused outright; `confirm_risky` does not override them.
- `dry_run=true` validates the action and prints what it would do without posting input or capturing a screenshot: `gate: would require confirm_risky`, `gate: would deny outright`, or `target risk: would require confirm_risky` for a risky click target.
- A click whose **target names an irreversible action** needs `confirm_risky=true`: the element a `ref` points at, the text `find_and_click` / `wait_and_click` searches for, or the last item of a `menu_select` path (`Move to Trash`, `Format`, `Reset All`, `Pay Now`, `删除`, `格式化`, `付款`, ...). A back-out button (`Cancel`, `No`, `Back`, `Close`, `Keep`, `取消`, `返回`, `保留`) is never blocked.
- Typing into a password field reports `Typed N characters into password field @dN (value hidden)`; the secret never reaches the transcript.
- Errors carry `[error_code=X]` (`TIMEOUT`, `UNKNOWN`, `INVALID_INPUT`, ...) with a desktop-specific hint.

## Coordinates

Mouse coordinates are logical points from the top-left of the primary display. On Retina displays the standalone `screenshot` tool returns physical (2x) pixels - `display_info` gives the scale factor - while the observation image is already logical.

## Waiting for the screen to change (`screenshot`)

| Parameter | Effect |
|-----------|--------|
| `wait_change_ms` | poll until the screen changes (or the wait elapses), then capture |
| `since_seq` | wait for a change relative to an earlier watched capture's `seq` (default 2 s) |
| `diff` | attach a change summary against the previous watched frame (`changed`, `score`, `rect`) |

Any of these makes the capture *watched*: it registers a 96x60 thumbnail of the frame and reports a `seq` to pass to `since_seq` next time:

```
Screenshot captured: 1280x800 JPEG, saved: /tmp/shot.png
seq: 7 (pass since_seq=7 to wait for the next change)
since seq 6: changed=true score=12.5 rect=412,88 220x64 logical
```

An unknown `since_seq` is rejected with the latest `seq`. Plain captures register nothing. On a platform with the capture ring a watched wait reads the ring's frames instead of taking a grab per poll; the baseline and the frame carry their source (`ring` or `probe`), and a cross-source comparison uses a wider margin than a same-source one (`since seq 7: changed=false score=1.6 (base ring, frame probe: cross-source margin 3.75)`).

## Platform notes

- **macOS** needs Accessibility permission for the app that runs ggcode and Screen Recording for the observation. Input goes through CGEvent, the element tree through System Events (JXA), OCR through the Vision framework (zh-Hans / en-US, no language pack).
- **ScreenCaptureKit location rule.** The first in-process capture creates ScreenCaptureKit's ReplayKit proxy for the life of the process; from an executable on an external or second disk the sandboxed daemon reconnects in a tight loop after every `replayd` restart and leaks native memory, so the fast path depends on where the executable sits (a symlink is judged by its target):
  - On the boot disk (`/usr/local/bin`, `~/bin`, `/Applications`, a package manager path) ggcode captures in-process through ScreenCaptureKit.
  - Anywhere else ggcode copies its binary to `~/Library/Application Support/ggcode/screen-capture/ggcode-screen-capture` (refreshed when the binary changes) and captures through that helper, which serves frames over stdin/stdout and exits by itself after 5 idle minutes, 30 minutes of life or 256 MB of native growth; ggcode respawns it on the next capture. Screen Recording consent follows the responsible process (the terminal that runs ggcode, or the app bundle / launchd context), so the helper inherits the existing grant. If the helper cannot be placed or holds no grant, the tools fall back to the `screencapture` CLI (slower, ~110-160 ms per frame against ~30-60 ms; background window capture degrades to the element list).
  - `GGCODE_SCREEN_SCK=1` forces the in-process path regardless of location (grant the app that runs ggcode access to Removable Volumes first); `GGCODE_SCREEN_SCK=0` turns ScreenCaptureKit off everywhere, leaving the CLI path only.
- On macOS 15+ a Screen Recording grant can be time-limited: once it lapses, captures fail with the ScreenCaptureKit error and the tools take the CLI fallback until ggcode is relaunched after the grant is renewed (a grant made in System Settings is picked up at the next capture; a revocation applies after a relaunch).
- The element walk has a time and node budget; large containers (terminal grids, long tables) are skipped with `[element walk truncated by time/node budget]` - use the screenshot or `observe: "full"` for them.
- **Linux**: element list from AT-SPI (`python3-gi`), cursor and window geometry from `xdotool` (X11 only; Wayland captures the primary display), OCR from `tesseract` (`tesseract-ocr-chi-sim` for Chinese). `menu_items` is macOS-only. On X11 ggcode builds with an in-process Xlib + XTEST backend (`internal/screen/x11`; needs `libx11-dev`, `libxtst-dev`, `libxinerama-dev` at build time): pointer and keyboard actions go through the same planner as macOS (`drag` honours `duration`, text is typed by remapping a spare keycode) and the observation image, `screenshot` and change probe use `XGetImage`. A multi-monitor desktop is one display per Xinerama monitor, so `display: 2` captures the second monitor and the observation follows the monitor under the pointer. Without a reachable `$DISPLAY`, on Wayland or in a cgo-free build, the `xdotool` and CLI paths stay in charge.
- **Windows**: element list from UI Automation through PowerShell (`System.Windows.Automation`, up to 400 elements); the capture probe is DPI-aware while the UIA walk and input share the DPI-unaware logical desktop, so one coordinate system covers both. OCR needs the optional OCR language pack of the profile languages. In an interactive session (console or RDP) pointer and keyboard actions are planned in-process (`internal/screen/win`: `SetCursorPos` + `SendInput`) and captures go through GDI `BitBlt`, so no PowerShell per frame; from a service session (WinRM, SSH, Task Scheduler without the interactive flag) there is no desktop to capture or type into and the legacy paths stay in charge.

# Driving the desktop with `desktop_control`

The `desktop_control` tool lets the agent control native desktop applications
outside the browser (Finder, System Settings, Xcode, terminal windows): click,
type, scroll, manage windows, launch apps, read the accessibility tree, list
and pick menu items, wait for the UI, and run several steps in one call. macOS
has every action; Linux covers X11 and Wayland with different backends;
Windows has mouse/keyboard/app/window management, element lists through UI
Automation, and no menu enumeration yet.

By default the tool works in the **background**: it operates an application
through its accessibility tree without bringing it forward, moving the
cursor or sending system keystrokes. `mode=drive` switches to real input
(pointer and keyboard events, whole-display screenshots) when a task needs
coordinates, drags or raw keys - see [Modes](#modes-background-drive-guide).

## Every step returns an annotated picture of what happened

Actions that change the screen - clicks, drags, scrolling, typing, key
combos, window/app actions, `menu_select`, `find_and_click`, `wait_and_click`,
`wait_for`, `menu_items` with `open=true`, `batch` - do not stop at `OK`.
After `settle_ms` (default 400 ms) the result carries:

- a screenshot of the capture target scaled to its **logical** size, so one
  image pixel is exactly one click coordinate - no Retina 2x conversion;
- every `@d` element **boxed and labelled on that image** (pink = clickable,
  blue = labelled text / OCR, orange = dialog);
- the frontmost app and window title, and `DIALOG DETECTED` when a sheet,
  alert or dialog is on screen (its buttons lead the element list);
- a compact list of that app's elements with centre coordinates in **image
  coordinates** and `@d` refs:

```
OK

Observed 400ms after click
Capture: primary display - origin (0,0) 1920x1080 logical (display scale 2.0); image 1920x1080 1.00x: screen = image pixel + origin (0,0)
Frontmost: TextEdit "Untitled"
Elements (IMAGE coordinates - they match the picture; refs valid until the next snapshot_ui/observation):
  @d1 button      "Close" center (28,52) 14x14
  @d2 textarea    "text entry area" center (960,519) 1920x979
```

One tool call per step instead of action + `screenshot` + `snapshot_ui`.
`action: "observe"` gives exactly this picture without acting. This is
`drive` behaviour; in the default `background` mode the observation walks the
target application and captures at most its own window (see Modes below).

### What to capture

| `capture`   | Target                                                                      |
| ----------- | --------------------------------------------------------------------------- |
| `auto`      | the display under the mouse cursor - where you just acted (default)         |
| `window`    | the frontmost window only - far fewer tokens on big screens                 |
| `display`   | the primary display                                                         |

The header states the capture origin and the image scale; refs need no
conversion, and at the default size `screen = image pixel + origin`.

### Settling, size and format

| Parameter            | Effect                                                                                       |
| -------------------- | -------------------------------------------------------------------------------------------- |
| `settle_ms`          | 0-5000 ms to wait before observing (default 400); raise it when launching slow apps          |
| `settle_mode`        | `fixed` (default) or `stable`: poll until two consecutive frames match (bounded by `settle_ms`, min 1.5 s) |
| `mode`               | `background` (default), `drive` or `guide` - see [Modes](#modes-background-drive-guide)    |
| `observe_max_width`  | downscale the image to at most this width for cheap overviews (default 0 = 1:1); the header then reports the scale, e.g. `2.00x: screen = image pixel x 0.50 + origin (0,0)` |
| `observe_format`     | `jpeg` (default, quality 85) or `png`                                                        |
| `annotate`           | `false` turns the boxes and `@d` labels off (default on)                                     |
| `ocr`                | `auto` (default: when the app exposes fewer than 5 interactive elements), `on`, `off`        |

OCR runs on the full-resolution capture (macOS: Vision; Linux: `tesseract`
when installed; Windows: `Windows.Media.Ocr` when the OCR language pack is
installed), so Electron/Chromium/custom UIs whose accessibility tree is empty
still yield clickable text boxes - they get `@d` refs like any other element.

With Screen Recording granted on macOS the default `fixed` settle is
change-driven: ggcode records a small signature of the screen just before the
action, returns as soon as the screen has changed and re-settled (~200 ms
after the visible reaction), and still waits the full `settle_ms` when
nothing changed. If a click or Return press produced no visible change at
all, the observation header says so:

    Observed 380ms after click on @d3 (center 412,88) [no visible screen change - verify the target position before assuming it worked]

Scrolling, moving, typing and detected reactions carry no such hint, and
platforms without the native probe never claim a miss.

Both settles read the resident capture ring when the platform has one
(macOS 14+: a 4 fps ScreenCaptureKit stream when the ggcode executable is on
the boot disk, otherwise 4 fps grabs through the capture helper - see
[Platform notes](#platform-notes); CLI probes only when neither is
available; Windows and X11: 4 fps polling grabs). The ring starts with the first
consumer, is shared by every settle
and change watch in the process, and stops 20 s after the last one; the
observation screenshot itself is always a fresh full-resolution capture,
never a ring frame. macOS shows its screen-recording indicator while the
stream runs.

### Modes: `background`, `drive`, `guide`

| `mode`        | What it does                                                                                           |
| ------------- | ------------------------------------------------------------------------------------------------------ |
| `background`  | the default: control an application without disturbing the desktop: `observe`/`snapshot_ui` walk the target app through accessibility, `click` (a ref, `x`/`y`, or `find_and_click` by text)/`type`/`scroll`/`key_press return` act on the element through accessibility (no pointer event, nothing raised, the user's app keeps the keyboard), the observation captures at most its own window - see [Background control](#background-control-modebackground) |
| `drive`       | real input: act with pointer/keyboard events at coordinates or on refs, then observe with a display screenshot. Pass `mode=drive` when the task needs coordinates, drags, raw keys, window moves or the whole screen - see [Background control](#background-control-modebackground) |
| `guide`       | state-changing actions (click, type, keys, scroll, drag, window/app actions) are validated and described - target, position, gate verdict - but never executed; read-only actions run normally |

`guide` is for walking a user through a click by click while they keep their hands on the mouse; the result of a blocked action reads like a dry run (`would click @d3 (center 412,88)`). Batch items inherit the batch's mode unless they set their own; a `background` or `guide` batch applies to every item.

### Background control (`mode=background`)

Background mode - the default - lets the agent operate an application while the user keeps
working in another one: nothing is brought to the front, the cursor never
moves, and no keystroke is sent to the system. Platform support:

| Platform | Walk and actions                                           | Window picture                                  |
| -------- | ---------------------------------------------------------- | ----------------------------------------------- |
| macOS    | Accessibility (needs the Accessibility permission)          | ScreenCaptureKit (needs Screen Recording and a boot-disk executable; otherwise element list only - see [Platform notes](#platform-notes)) |
| Windows  | UI Automation through PowerShell (no permission needed)     | PrintWindow (even when covered; needs a desktop) |
| Linux    | AT-SPI (python3-gi + at-spi2-core on a session bus)         | none: element list only (no compositor contract) |

1. `observe` or `snapshot_ui` with `app=<name>` walks that application (the
   frontmost one when `app` is omitted) and keeps its element handles. The
   list shows each element's accessibility actions (`ax:press`) and a text
   field's content (`value="..."`). The frontmost app's window is captured
   like a named app's; a walker that cannot tell which process it walked
   (no element handles) lists elements only and says `pass app=<name>`.
   Electron apps (VS Code, ZCode) nest their web content deep - ZCode's
   settings page exposes its web area at depth 14 and its buttons at 22 -
   so the native walk's depth floor is 24 regardless of `max_depth`; a
   `[element walk truncated by the depth bound]` note means the page is
   deeper still: raise `max_depth`.
2. Act on the element: `click` presses it - named by a ref, by `x`/`y` (the
   element under the point is found on a fresh walk, so a coordinate-driven
   loop works too), or by text through `find_and_click` / `wait_and_click`
   (same press, no synthesized pointer click); a text field has no press, so
   it is focused instead. `type` inserts the text into the field (or replaces
   it with `clear_first=true`); `key_press text=return` confirms the field
   (macOS); `scroll` brings the element into view. `type` without a ref goes
   to the application's own focused element (macOS; Windows and Linux need a
   ref - a background app holds no focus).
3. The observation after an action captures the target's window (macOS
   through the compositor: an occluded window renders as it would appear;
   Windows through PrintWindow) when available, and the element list is then
   in picture coordinates: the `Capture:` header names the window's origin and
   scale, which the capture itself reports (an app whose tree exposes no
   window element, such as Finder with none open, still gets its real frame on
   macOS). When neither the walk nor the capture can tell the frame, the
   picture is included for reading only and the list stays in screen
   coordinates, labelled so. `observe_max_width` bounds the picture like a
   drive capture.

Actions that would show on the desktop are refused with the reason and the
`mode=drive` hint (real pointer events, `move`, `drag`, `hold_key`, double and
right clicks, raw keystrokes other than a lone `return`, window
focus/close/minimize) - nothing is posted and the user is not prompted; the
agent either names the element another way or asks for `mode=drive`. Letting
go of a button (`release_all`, `mouse_up`) stays
available: it moves nothing and is the way out of a hold started in drive
mode. `open` and `launch_app` open the target in the background
(`open -g` on macOS; on Windows and Linux the new process is started
normally and may activate its own window - that is the application's doing,
the background actions that follow never touch it). The safety gates
(`confirm_risky`, denied targets) run exactly as
in drive mode. Refs come from the latest observation; a new snapshot releases
the previous handles.

### `observe`

| `observe`     | Returns                                                             |
| ------------- | ------------------------------------------------------------------- |
| `auto`        | screenshot + interactive elements (default)                         |
| `screenshot`  | image only - skips the accessibility walk, fastest                  |
| `full`        | screenshot + the whole tree up to `max_depth`                       |
| `none`        | legacy behaviour: the action's text only                            |

Read-only actions (`list_windows`, `list_apps`, `active_app`, `display_info`,
`mouse_position`, `snapshot_ui`, `find_element`, `menu_items` without `open`)
never observe.

## Click by reference instead of coordinates

`snapshot_ui`, `find_element` and every observation number the elements they
report with `@d1`, `@d2`, ... and give their centre. Mouse and typing actions
accept `ref` and target that centre:

```
desktop_control action=snapshot_ui
desktop_control action=click ref=@d3
desktop_control action=type ref=@d7 text="hello" clear_first=true
desktop_control action=scroll ref=@d2 direction=down amount=5
```

`mouse_down` leaves its button held across calls (press-and-hold, hover
drags). If a sequence is interrupted, `release_all` lets go of every held
button at the position the cursor was last moved to and reports what it
released - an abandoned press cannot leave the desktop stuck.

`clear_first=true` selects the field's content (Cmd/Ctrl+A) before typing, so
the text replaces what was there. Refs stay valid until the next
`snapshot_ui` or observation renumbers them; an unknown ref is a soft error
(`[error_code=UNKNOWN]`) that asks for a fresh snapshot, never a click in the
wrong place.

`find_element` / `find_and_click` / `wait_and_click` take `index` (1-based) to
pick the nth match when several elements carry the same label; `index=0` (the
default) picks the smallest-area match, so a button inside a large panel wins.

## Menus

`menu_items text="File"` lists a menu bar menu with its items, shortcuts,
disabled and submenu markers, and the whole menu bar; `app` targets a
background app. `open=true` also opens the menu, and the observation then
gives every item an `@d` ref to click:

```
desktop_control action=menu_items text="View" open=true
desktop_control action=click ref=@d3        # "as Columns"
desktop_control action=menu_select text="View > as Columns"   # or by name
```

An open menu (menu bar or `menu_items open=true`) is walked first by every
observation, so its items are listed even when the window's tree is large.

## Waiting: `wait_for`

```
desktop_control action=wait_for text="Done" timeout_ms=10000
desktop_control action=wait_for text="Uploading…" state=disappear
desktop_control action=wait_for window="Save"
```

Polls the frontmost accessibility tree every 250 ms (bounded by `timeout_ms`,
default 5 s, max 60 s) until the element label appears or disappears and/or
the window title matches; on success the result carries the matched element
and the usual observation. A timeout names the element that is still there.

## Batches

```
desktop_control action=batch actions='[
  {"action":"click","ref":"@d2"},
  {"action":"type","text":"report.pdf"},
  {"action":"key_press","text":"enter"}
]'
```

Runs the items in order, stops at the first error, and observes once at the
end. Refs are resolved when each item runs (so a ref from the previous step
stays valid), each item may set its own `timeout_ms`/`index`, and the
transcript is one line per item. Up to 20 items; nesting `batch` is rejected.

## `screen_agent`: a bounded planner loop

`screen_agent` runs the whole observe -> plan -> act -> settle loop inside one
tool call. Give it a one-sentence `task`; it observes the screen (header plus
the numbered element table), asks a model for the next line commands, runs
each one through `desktop_control`, settles, re-observes and repeats until the
planner says `done`, a guard stops it, or `max_steps` (default 12, max 40) is
reached. The result is a transcript with per-step timings and the final
annotated frame.

Line grammar the planner answers in (one command per line, at most four):

| Line | Action |
|------|--------|
| `click @e3` / `click 412 88` / `click "Save"` | left click on an element ref, a point, or a visible label |
| `double_click @e1`, `right_click 10 20` | refs and points only |
| `move x y`, `drag x1 y1 x2 y2` | pointer moves |
| `type <text>` | typed as keys into the focused field |
| `press cmd+s`, `press return` | key chord |
| `scroll down 5 at 30 40` | scroll lines at a point |
| `menu File > Save` | menu bar path |
| `wait 500` | pause (max 5000 ms) |
| `note <text>`, `done <summary>` | transcript only / finish |

Guards, each of which ends the run with a clear status line:

- **Safety gate**: every action goes through the `desktop_control` gate, so a
  denied chord stops with `blocked by the safety gate - refused: ...` and an
  action that needs confirmation stops with the `confirm_risky` hint. Pass
  `confirm_risky=true` after checking with the user; denials stay denials.
- **Repeat guard**: the same line twice in a row without a visible change, or
  three times in a row at all, stops the loop.
- **Replan watch**: when the screen changes over a large area while the planner
  is thinking, the plan is dropped and the screen is re-observed - at most three
  times in a row. A screen that never settles (a terminal streaming output, a
  video) then gets the plan executed against the latest observation instead of
  an unfinished task; refs are resolved at execution time and the gate still
  applies.
- **Cancel**: cancelling the call releases any held button (`release_all`).

Whole-phrase tasks skip the model entirely: `scroll down`, `page down`,
`reload`, `back`, `new tab`, `close tab`, `next tab`, `previous tab`,
`zoom in`, `zoom out`, `find <text>`, `minimize`, `fullscreen`.

`dry_run=true` observes the screen but previews every planned action (gate
verdict plus the events it would post) without posting anything - a cheap way
to see what the planner would do. `model` picks the planner model on the
current endpoint; a cheap fast model is enough.

`fast_model` turns on the model risk layer (M3): a cheap fast model scores
every planned action 1..5 within `risk_timeout_ms` (default 400 ms; API
models usually need 2000+). A score of 4 or more needs `confirm_risky` - the
run stops with `needs confirm_risky (risk N/5): ...` unless the caller
confirms, `dry_run` shows `would require confirm_risky`, and a confirmed
action is noted in the transcript. The offline heuristic stays the floor (it
runs in `desktop_control` regardless) and the fallback on a timeout or a bad
answer; moves, waits, notes and a short single-line `type` into a known text
field are not scored. The same model decides whether a screen change during
planning invalidates the plan (the replan watch): a clock or a cursor blink
keeps the plan, a dialog or a navigation re-plans.

`include_frame=true` attaches the annotated observation (refs drawn, max
1280 px) to the planner prompt for vision-capable models.

## Safety

- `quit_app`, `close_window`, quit key combos (`cmd+q`, `ctrl+q`,
  `alt+f4`, in any spelling) and the send shortcuts (`cmd+return`,
  `cmd+enter`, `ctrl+return`, `ctrl+enter`) refuse with `confirm_risky`
  unless `confirm_risky=true` is passed - ask the user first. The same goes
  for `type` text that contains a line break: typing a newline presses
  Return, which submits forms and runs commands in a terminal.
- Destructive typed shell text (`sudo`, `mkfs`, `dd if=`, `> /dev/`, a
  recursive forced delete of `/`, `/*` or `~`, a fork bomb, `diskutil
  eraseDisk`, `format c:`, `shutdown`/`reboot`, a download piped into a
  shell) and the force-quit chords (`cmd+alt+esc`, `ctrl+alt+delete`) are
  refused outright - `confirm_risky` does not override them.
- `dry_run=true` validates the action and prints what it would do - the gate
  verdict plus the OS events it would post - without posting input or
  capturing a screenshot. A risky action shows `gate: would require
  confirm_risky`, a denied one `gate: would deny outright`, and a risky
  click target `target risk: would require confirm_risky`.
- A click whose **target names an irreversible action** also needs
  `confirm_risky=true`: the element a `ref` points at, the text
  `find_and_click` / `wait_and_click` searches for, or the last item of a
  `menu_select` path (`Move to Trash`, `Format`, `Reset All`, `Pay Now`,
  `删除`, `格式化`, `付款`, ...). A back-out button (`Cancel`, `No`, `Back`,
  `Close`, `Keep`, `取消`, `返回`, `保留`) is never blocked, so backing out of
  a dangerous dialog always works.
- Typing into a password field (`ref` on a secure field) reports
  `Typed N characters into password field @dN (value hidden)` - the secret
  never reaches the transcript.
- Errors carry `[error_code=X]` (`TIMEOUT`, `UNKNOWN`, `INVALID_INPUT`, ...)
  with a desktop-specific hint.

## Coordinates

Mouse coordinates are logical points from the top-left of the primary display.
On Retina displays the standalone `screenshot` tool returns physical (2x)
pixels - use `display_info` for the scale factor - while the observation
image is already logical, which is the easiest surface to reason over.

## Waiting for the screen to change (`screenshot`)

The standalone `screenshot` tool is change-aware, which is often cheaper than
polling from the agent:

| Parameter        | Effect                                                                                     |
| ---------------- | ------------------------------------------------------------------------------------------ |
| `wait_change_ms` | poll until the screen changes (or the wait elapses), then capture                         |
| `since_seq`      | wait for a change relative to an earlier watched capture's `seq` (default 2 s)             |
| `diff`           | attach a change summary against the previous watched frame (`changed`, `score`, `rect`)   |

Any of these makes the capture *watched*: it registers its frame's coarse
96x60 thumbnail and reports a `seq` you can pass to `since_seq` next time:

    Screenshot captured: 1280x800 JPEG, saved: /tmp/shot.png
    seq: 7 (pass since_seq=7 to wait for the next change)
    since seq 6: changed=true score=12.5 rect=412,88 220x64 logical

An unknown `since_seq` is rejected with the latest `seq` in the message. Plain
captures (no watch parameter) do not probe or register anything, so nothing
changes for callers that just want a picture.

On a platform with the resident capture ring (see desktop_control above) a
watched wait reads the ring's frames instead of taking a grab every poll:
the baseline and the registered frame carry their source (`ring` or `probe`).
Stream and one-shot frames of the same still screen differ slightly by the
compositor's downscale filter, so a comparison across sources uses a wider
margin than a same-source one; the summary says which applied:

    since seq 7: changed=false score=1.6 (base ring, frame probe: cross-source margin 3.75)

## Platform notes

- macOS needs Accessibility permission for the app that runs ggcode (System
  Settings > Privacy & Security) and Screen Recording for the observation.
  Input goes through CGEvent, the element tree through System Events (JXA),
  OCR through the Vision framework (zh-Hans / en-US, no language pack).
- ScreenCaptureKit never lives in a long-lived ggcode process that runs from
  an external or second disk. The first in-process capture creates
  ScreenCaptureKit's ReplayKit proxy for the life of the process, and after
  every replayd restart it re-connects in a tight loop when the sandboxed
  daemon cannot read the executable's path on that disk, leaking ~150 native
  allocations per attempt (13 GB in three days from a single screenshot).
  So the fast path depends on where the executable sits (a symlinked install
  is judged by the file it points at):
  - On the boot disk (`/usr/local/bin`, `~/bin`, `/Applications`, a package
    manager path) ggcode captures in-process through ScreenCaptureKit.
  - Anywhere else ggcode copies its own binary to
    `~/Library/Application Support/ggcode/screen-capture/ggcode-screen-capture`
    (the boot disk; refreshed when the binary changes) and captures through
    that helper process, which serves frames over stdin/stdout and exits by
    itself after 5 idle minutes, 30 minutes of life, or 256 MB of native
    growth - so the leak can never accumulate. ggcode respawns it on the next
    capture. Screen Recording consent follows the responsible process (the
    terminal that runs ggcode), so the helper inherits the existing grant
    without a second prompt; under a desktop app bundle or launchd context
    the helper follows that process's grant, exactly as the in-process path
    does. If the helper cannot be placed (the app-support directory is not
    on the boot disk or not writable), or holds no grant, the desktop tools
    fall back to the `screencapture` CLI: slower (~110-160 ms per frame
    against ~30-60 ms through ScreenCaptureKit, measured on one machine) and
    background window capture degrades to the element list.
  `GGCODE_SCREEN_SCK=1` forces the in-process path regardless of the
  executable's location (only after granting the app that runs ggcode access
  to Removable Volumes under System Settings > Privacy & Security > Files and
  Folders); `GGCODE_SCREEN_SCK=0` turns ScreenCaptureKit off everywhere -
  in-process and the helper - leaving the CLI path only.
- On macOS 15 and newer a Screen Recording grant can be time-limited: once it
  lapses, captures fail with the ScreenCaptureKit error, the tools log it and
  take the `screencapture` CLI fallback until ggcode is relaunched after the
  grant is renewed (a grant made in System Settings is picked up at the next
  capture; a revocation applies only after a relaunch).
- The element walk has a time and node budget; large containers (terminal
  grids, long tables) are skipped and the result says
  `[element walk truncated by time/node budget]`. Use the screenshot for
  them, or `observe: "full"` for a deeper tree.
- On Linux the element list comes from AT-SPI (`python3-gi`), the cursor and
  window geometry from `xdotool` (X11 only; Wayland captures the primary
  display), OCR from `tesseract` (install `tesseract-ocr-chi-sim` for
  Chinese). `menu_items` is macOS-only.
- On an X11 session, ggcode builds with an in-process Xlib + XTEST backend
  (`internal/screen/x11`, needs `libx11-dev`, `libxtst-dev` and
  `libxinerama-dev` at build time): pointer and keyboard actions go through
  the same planner as macOS (XTEST fake events, `drag` honours `duration`,
  text is typed by remapping a spare keycode) and the observation image,
  `screenshot` and change probe use `XGetImage` instead of spawning a
  capture CLI per frame. A multi-monitor desktop is split into one display
  per Xinerama monitor (which is also how Xorg exposes a RandR layout), so
  `display: 2` captures the second monitor and the observation follows the
  monitor under the pointer. Without a reachable `$DISPLAY`, on Wayland, or
  in a cgo-free build, the `xdotool` and CLI paths stay in charge.
- On Windows the element list comes from UI Automation through Windows
  PowerShell (`System.Windows.Automation`, up to 400 elements); the capture
  probe is DPI-aware while the UIA walk and input share the DPI-unaware
  logical desktop, so one coordinate system covers both. OCR needs the
  optional OCR language pack of the profile languages.
- On Windows, a process running in an interactive session (console or RDP)
  plans every pointer and keyboard action in-process (`internal/screen/win`:
  `SetCursorPos` + `SendInput`, the same planner as macOS, so `drag` honours
  `duration`) and captures through GDI `BitBlt` in-process: the observation
  image, the `screenshot` tool and the change probe (`settle`, `wait_change`)
  no longer spawn PowerShell per frame. From a service session (WinRM, SSH,
  Task Scheduler without the interactive flag) there is no desktop to capture
  or type into, so the legacy paths stay in charge there.

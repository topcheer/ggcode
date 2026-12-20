package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type DesktopControlTool struct {
	WorkingDir string
}

func (t DesktopControlTool) Clone() Tool { return &DesktopControlTool{WorkingDir: t.WorkingDir} }

func (DesktopControlTool) Name() string { return "desktop_control" }

func (DesktopControlTool) Description() string {
	return `Control the desktop OS: click, type, scroll, manage windows, and launch applications.

Use when you need to interact with native desktop applications outside the browser (e.g. Finder, System Settings, Xcode, terminal windows).

Actions:
  Mouse:   click, double_click, triple_click, right_click, middle_click, move, drag, scroll, modifier_click, mouse_position, mouse_down, mouse_up, release_all
  Keyboard: type, key_press, key_combo, hold_key
  Window:  list_windows, focus_window, close_window, minimize_window, maximize_window, set_window_bounds
  App:     launch_app, quit_app, list_apps, active_app, open (open URL/file with default or specified app)
  UI Tree: snapshot_ui (get accessibility tree of frontmost app), find_element (locate UI element by text)
  Combo:   find_and_click (find element by text and click it), wait_and_click (wait for element then click)
  Wait:    wait_for (wait until an element text appears/disappears or the window title matches)
  Menus:   menu_select (click a menu bar item by path, e.g. "File > Export…"), menu_items (list a menu's items; open=true opens it so they get @d refs)
  Batch:   batch (run actions: [ {action: ...}, ... ] in order, one observation at the end)
  Look:    observe (screenshot + annotated element list without acting)
  Display: display_info (get logical/physical resolution and scale factor for HiDPI/Retina)

For mouse actions, coordinates are in logical pixels (points) from top-left of the primary display.
For key_combo, use + to chain modifiers: "cmd+c", "ctrl+shift+tab", "cmd+shift+4".
Note: On Retina/HiDPI displays, screenshots are in physical pixels (2x). Use display_info to
get the scale factor and convert: logical = physical / scale.
snapshot_ui returns a JSON tree of UI elements (role, label, frame, enabled).
find_element searches the accessibility tree for elements matching the given text, returns coordinates.
find_and_click combines find_element + click in one step (reduces LLM coordinate reasoning).
menu_select clicks a menu bar item path like "File > Save" or "View > Sort By > Name" (macOS only).
modifier_click holds modifiers (e.g. "cmd", "shift", "cmd+shift") while clicking — for multi-select.
triple_click triple-clicks to select a paragraph/line.
mouse_position returns the current cursor location in logical pixels.
mouse_down/mouse_up split a click into separate press and release calls — for
  long-press interactions and cross-call timing (e.g. press, drag via move, release).
release_all lets go of every button mouse_down left held (an interrupted
  press-and-hold cannot leave the desktop stuck); it posts the release where the
  cursor was last moved to and reports what it released.
hold_key presses a key/combo, holds it for duration_ms, then releases — e.g.
  hold_key "w" 1500ms in a game, or holding arrows for continuous scroll.
set_window_bounds positions and sizes a window: x,y = top-left; to_x,to_y = width,height. Target selection: macOS always the frontmost window; Linux/Windows target by 'text' (window title substring; Linux falls back to the active window when omitted, Windows requires a title match). The 'app' param is not yet honored for this action.
open launches a URL or file path with the default handler app (use "app" to force a specific app).

Observation (saves a screenshot/snapshot_ui round trip after every step): actions that change state
(click family, drag, scroll, type, key actions, window/app actions, menu_select, find_and_click,
wait_and_click, wait_for, menu_items with open=true, batch) return, after settle_ms, a screenshot of the
capture target scaled to its LOGICAL size - so image pixel (px,py) == click coordinate (x,y) when the
image is 1.00x, no Retina 2x conversion - with every @d element boxed and labelled ON the image, plus
the frontmost app/window title and a compact list of its interactive elements with centers and @d refs:
  @d3  button "Save"  center (412, 88)  120x28
Pass ref="@d3" to click/type/scroll/drag/move/mouse_down/mouse_up instead of x/y (type clicks it
first). Refs stay valid until the next snapshot_ui or observation (they are renumbered each time);
on an unknown ref take a fresh snapshot_ui. Element centers in the list are IMAGE coordinates (they
match the picture); the header states the capture origin and image scale for converting to screen
coordinates - refs need no conversion.
  observe: "auto" (default: screenshot + elements) | "screenshot" (only the image; skips the
    accessibility walk, faster) | "full" (screenshot + whole tree up to max_depth) | "none".
  settle_ms (default 400) is how long to wait before observing; settle_mode "stable" instead polls
    until two consecutive frames match (bounded by settle_ms, min 1.5s) - use for slow apps.
  capture: "auto" (default: the display under the mouse cursor, i.e. where you just acted) |
    "window" (frontmost window only - far fewer tokens on big screens) | "display" (primary).
  observe_format: "jpeg" (default, quality 85) | "png"; observe_max_width (default 0 = 1:1) downscales
    the image for cheap overviews - the header then reports the scale to apply to coordinates.
  ocr: "auto" (default: OCR text boxes are added as elements when the app exposes fewer than 5
    interactive elements - Electron/Chromium/custom UIs) | "on" | "off". OCR lines get @d refs too.
  annotate: false turns the @d boxes/labels off (default on).
Dialogs: when a sheet/dialog/alert is on screen the observation starts with "DIALOG DETECTED" and
its buttons lead the element list.
Risky actions (quit_app, close_window, cmd+q / ctrl+q / alt+f4, a line break in typed text, send shortcuts, open of an executable script / app / installer or open -a Terminal) refuse unless confirm_risky=true;
destructive typed shell text and the force-quit chords (cmd+alt+esc, ctrl+alt+delete) are refused outright - confirm_risky does not override them.
typing into a password field never echoes the text.
Read-only actions (list_windows, list_apps, active_app, display_info, mouse_position, snapshot_ui,
find_element, menu_items without open) never observe.
find_element / find_and_click / wait_and_click accept index (1-based) to pick the nth match instead
of the smallest one. type accepts clear_first=true to select-all before typing (form fields that
already hold text).

Platform support: all actions on macOS; on Linux both X11 (xdotool/wmctrl; UI-tree actions via AT-SPI python3-gi) and Wayland (ydotool + ydotoold for input; UI-tree actions via AT-SPI — display-server independent; scroll has no ydotool equivalent and window management has no Wayland protocol for external clients); on Windows mouse/keyboard/app plus window management (Win32: list/focus/close/minimize/maximize/set_window_bounds, display_info) via SendInput and EnumWindows, element lists through UI Automation (PowerShell, System.Windows.Automation); menu_items is macOS-only. maximize_window is idempotent on every platform: a no-op when the window is already maximized/fullscreen, so retries never restore the window (#4058).

Modes (mode parameter):
  background (default): operate an application without disturbing the user. observe/snapshot_ui walk the
    target app (app=<name>, else the frontmost one) through accessibility and keep element handles; click
    (ref=@dN, or x/y of the element - hit-tested on a fresh walk), find_and_click/wait_and_click (by text),
    type/scroll/key_press act on that element - no pointer moves, nothing raised, no system keystrokes.
    The observation captures at most that app's window (macOS: Screen Recording; Windows: PrintWindow; Linux:
    element list only). What has no accessibility equivalent is refused: pointer moves, drags, double/right
    clicks, raw keystrokes, window moves.
  drive: real input. act with pointer/keyboard events (coordinates or refs), settle, observe with a screenshot +
    element list of the display. The settle watches a resident capture stream (macOS) so the observation
    returns as soon as the UI reacted. Ask for it explicitly when the task needs coordinates, drags, raw keys
    or the whole screen; the safety gates run exactly as in background mode.
  guide: never act. State-changing actions are validated and described instead of run (planned events,
    gate verdict, resolved coordinates); read-only actions (snapshot_ui, find_element, list_windows,
    observe, ...) run normally. Use it to walk a UI and tell the human what to click.`
}

func (DesktopControlTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["click", "double_click", "triple_click", "right_click", "middle_click", "move", "drag", "scroll", "modifier_click", "mouse_position", "mouse_down", "mouse_up", "release_all",
               "type", "key_press", "key_combo", "hold_key",
               "list_windows", "focus_window", "close_window", "minimize_window", "maximize_window", "set_window_bounds",
               "launch_app", "quit_app", "list_apps", "active_app", "open",
               "snapshot_ui", "find_element", "find_and_click", "wait_and_click",
               "wait_for", "menu_select", "menu_items", "batch", "observe", "display_info"],
      "description": "The desktop action to perform. batch runs the actions array in order."
    },
    "x": {"type": "integer", "description": "X coordinate (logical pixels from left). Required for mouse position actions."},
    "y": {"type": "integer", "description": "Y coordinate (logical pixels from top). Required for mouse position actions."},
    "text": {"type": "string", "description": "Text to type (for 'type') or key combo string (for 'key_combo'/'key_press') or app name (for 'launch_app'/'quit_app'/'focus_window') or menu path like 'File > Save' (for 'menu_select') or modifiers like 'cmd+shift' (for 'modifier_click') or URL/file path (for 'open') or window title substring (for 'set_window_bounds' on Linux/Windows). Key names: 'delete' is backspace on macOS but forward delete on Windows/Linux; use 'backspace' or 'forward-delete' (macOS only) for unambiguous behavior."},
    "app": {"type": "string", "description": "Application name. In mode=background it selects the application to observe and act on (the frontmost one when omitted) without raising it. Also: the app to open the target with (for 'open'), or whose menu bar to use (for 'menu_select'). Not yet honored for 'set_window_bounds': target that action's window via 'text' (title substring) on Linux/Windows, or the frontmost window on macOS."},
    "button": {"type": "string", "enum": ["left", "right", "middle"], "default": "left", "description": "Mouse button for click actions."},
    "direction": {"type": "string", "enum": ["up", "down"], "default": "down", "description": "Scroll direction."},
    "amount": {"type": "integer", "default": 1, "minimum": 1, "description": "Scroll amount (number of steps)."},
    "to_x": {"type": "integer", "description": "Destination X for drag."},
    "to_y": {"type": "integer", "description": "Destination Y for drag."},
    "duration": {"type": "integer", "default": 0, "minimum": 0, "description": "Duration in milliseconds: drag animation time, or hold_key hold time."},
    "max_depth": {"type": "integer", "default": 8, "minimum": 1, "description": "Max depth for snapshot_ui accessibility tree traversal."},
    "timeout_ms": {"type": "integer", "default": 5000, "minimum": 1, "description": "Timeout for wait_and_click (polls for element)."},
    "observe": {"type": "string", "enum": ["auto", "screenshot", "full", "none"], "default": "auto", "description": "What to return after a state-changing action: auto = screenshot (logical 1:1) + interactive elements with @d refs; screenshot = image only (faster); full = image + whole accessibility tree; none = action text only."},
    "settle_ms": {"type": "integer", "default": 400, "minimum": 0, "maximum": 5000, "description": "Milliseconds to wait for the UI to react before observing (default 400; raise for slow apps/launches)."},
    "ref": {"type": "string", "description": "Element reference from a previous snapshot_ui or observation, e.g. \"@d3\". click/double_click/triple_click/right_click/middle_click/modifier_click/type/scroll/move/drag/mouse_down/mouse_up then target the element's center instead of x/y (type clicks it first). In mode=background, click/type/scroll/key_press act on the element through accessibility (no pointer event): the ref is required for click and scroll. Refs stay valid until the next snapshot."},
    "index": {"type": "integer", "default": 0, "minimum": 0, "description": "For find_element/find_and_click/wait_and_click: 1-based match to use when several elements match; 0 = smallest-area match (default)."},
    "clear_first": {"type": "boolean", "default": false, "description": "For type: select-all (cmd+a / ctrl+a) before typing so existing field content is replaced."},
    "settle_mode": {"type": "string", "enum": ["fixed", "stable"], "default": "fixed", "description": "fixed: wait settle_ms then observe. stable: poll until two consecutive frames match (bounded by settle_ms, min 1.5s) - for slow apps."},
    "mode": {"type": "string", "enum": ["background", "drive", "guide"], "default": "background", "description": "How to work: background (default) = operate an application without disturbing the user: observe/snapshot_ui walk the app (app=<name>, else frontmost) through accessibility; click (ref=@dN, or x/y of the element, hit-tested on a fresh walk), find_and_click/wait_and_click (by text), type/scroll/key_press act on that element - no pointer moves, nothing raised, the user's app keeps the keyboard; the observation captures at most that app's window (macOS: Screen Recording; Windows: PrintWindow; Linux: element list only). What has no accessibility equivalent is refused (pointer moves, drags, double/right clicks, raw keystrokes, window moves). drive = real input: pointer/keyboard events at coordinates or on refs, settle, display screenshot + element list - pass it explicitly when drags, raw keys, window moves or the whole screen are needed. guide = navigate and read only: state-changing actions are validated and described (planned events, gate verdict, resolved target) but never executed - tell the human what to click."},
    "capture": {"type": "string", "enum": ["auto", "window", "display"], "default": "auto", "description": "Observation capture target: auto = display under the mouse cursor (where you just acted); window = frontmost window only (far fewer tokens); display = primary display."},
    "observe_format": {"type": "string", "enum": ["jpeg", "png"], "default": "jpeg", "description": "Observation image format (jpeg quality 85 by default; png for pixel-exact UI)."},
    "observe_max_width": {"type": "integer", "default": 0, "minimum": 0, "description": "Downscale the observation image to at most this width (0 = 1:1 logical). Cheaper overviews; the header then reports the scale to apply to coordinates."},
    "ocr": {"type": "string", "enum": ["auto", "on", "off"], "default": "auto", "description": "OCR fallback when the accessibility tree is sparse (auto: fewer than 5 interactive elements; Electron/Chromium/custom UIs). OCR text boxes become @d elements."},
    "annotate": {"type": "boolean", "default": true, "description": "Draw @d boxes and labels on the observation image."},
    "state": {"type": "string", "enum": ["appear", "disappear"], "default": "appear", "description": "wait_for: whether text must appear or disappear."},
    "window": {"type": "string", "description": "wait_for: frontmost window title substring to wait for (case-insensitive)."},
    "open": {"type": "boolean", "default": false, "description": "menu_items: also open the menu so its items appear in the observation with @d refs (macOS)."},
    "actions": {"type": "array", "minItems": 1, "maxItems": 20, "items": {"type": "object", "description": "One action object (same fields as a single call, without observe/settle/capture)."}, "description": "For action=batch: run these in order, stop at the first error, observe once at the end. Refs are resolved when each item runs."},
    "confirm_risky": {"type": "boolean", "default": false, "description": "Required to run quit_app, close_window, a quit key combo (cmd+q / ctrl+q / alt+f4), a send shortcut (cmd+return), typing text with a line break, or clicking a target that names an irreversible action (Delete / Format / Reset / Pay, 删除 / 格式化 / 付款; Cancel / 取消 are always allowed): the user confirmed the consequence. Destructive typed shell text and force-quit chords are denied outright and cannot be confirmed."},
    "dry_run": {"type": "boolean", "default": false, "description": "Validate the action and describe what it would do (safety gate verdict + planned OS events) without posting input or capturing a screenshot. Riskiness is reported as 'would require confirm_risky' instead of failing."}
  },
  "required": ["action"]
}`)
}

type desktopParams struct {
	Action string `json:"action"`
	// Mode shapes how the agent works: background (default: act on elements
	// through accessibility, never disturb the desktop), drive (real input at
	// coordinates or on refs, display screenshot), guide (navigate and read
	// only; never act).
	Mode       string `json:"mode"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Text       string `json:"text"`
	App        string `json:"app"`
	Button     string `json:"button"`
	Direction  string `json:"direction"`
	Amount     int    `json:"amount"`
	ToX        int    `json:"to_x"`
	ToY        int    `json:"to_y"`
	Duration   int    `json:"duration"`
	MaxDepth   int    `json:"max_depth"`
	TimeoutMs  int    `json:"timeout_ms"`
	Observe    string `json:"observe"`
	SettleMs   int    `json:"settle_ms"`
	SettleMode string `json:"settle_mode"`
	Capture    string `json:"capture"`
	Ref        string `json:"ref"`
	Index      int    `json:"index"`
	ClearFirst bool   `json:"clear_first"`
	Annotate   *bool  `json:"annotate"`
	Format     string `json:"observe_format"`
	MaxWidth   int    `json:"observe_max_width"`
	OCR        string `json:"ocr"`
	State      string `json:"state"`
	Window     string `json:"window"`
	Open       bool   `json:"open"`
	// Actions is the batch form (action "batch"): each item is a full
	// action object executed in order with one observation at the end.
	Actions      []json.RawMessage `json:"actions"`
	ConfirmRisky bool              `json:"confirm_risky"`
	DryRun       bool              `json:"dry_run"`
	// settle is set by runDesktopSingle / runDesktopBatch (never from JSON):
	// the resident capture ring and the moment the action was posted, so the
	// settle waits for a frame captured after the action instead of polling.
	settle *settleInput
	// appPID is the resolved `app` (0 = frontmost), set by Execute / the batch
	// loop: background mode observes and acts on that process.
	appPID int
}

func normalizeModifiers(spec string) ([]string, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, fmt.Errorf("empty modifier spec")
	}
	parts := strings.Split(spec, "+")
	mods := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "cmd", "command", "meta", "super", "win":
			if !seen["cmd"] {
				mods = append(mods, "cmd")
				seen["cmd"] = true
			}
		case "ctrl", "control":
			if !seen["ctrl"] {
				mods = append(mods, "ctrl")
				seen["ctrl"] = true
			}
		case "alt", "option", "opt":
			if !seen["alt"] {
				mods = append(mods, "alt")
				seen["alt"] = true
			}
		case "shift":
			if !seen["shift"] {
				mods = append(mods, "shift")
				seen["shift"] = true
			}
		case "fn":
			if !seen["fn"] {
				mods = append(mods, "fn")
				seen["fn"] = true
			}
		case "":
			return nil, fmt.Errorf("empty modifier component in %q", spec)
		default:
			return nil, fmt.Errorf("unknown modifier %q (supported: cmd, ctrl, alt, shift, fn)", p)
		}
	}
	return mods, nil
}

func parseMenuPath(path string) ([]string, error) {
	parts := strings.Split(path, ">")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) < 2 {
		return nil, fmt.Errorf("menu path %q must have at least 'Menu > Item'", path)
	}
	return out, nil
}

func holdKeyDurationClamp(ms int) (int, error) {
	if ms <= 0 {
		return 0, fmt.Errorf("hold_key requires positive duration (ms)")
	}
	if ms > 30000 {
		return 0, fmt.Errorf("hold_key duration %dms exceeds the 30s cap (use separate press/sleep/release for longer holds)", ms)
	}
	return ms, nil
}

func ydoClickCode(button string) (string, error) {
	switch button {
	case "", "left":
		return "0xC0", nil
	case "right":
		return "0xC1", nil
	case "middle":
		return "0xC2", nil
	default:
		return "", fmt.Errorf("unsupported button %q (supported: left, right, middle)", button)
	}
}

func ydoButtonMask(button string) (int, error) {
	switch button {
	case "", "left":
		return 0x0, nil
	case "right":
		return 0x1, nil
	case "middle":
		return 0x2, nil
	default:
		return 0, fmt.Errorf("unsupported button %q (supported: left, right, middle)", button)
	}
}

func xdLiteralPattern(p string) string {
	return regexp.QuoteMeta(strings.TrimSpace(p))
}

func ydoMoveArgs(x, y int) []string {
	return []string{"ydotool", "move", "-a", fmt.Sprintf("%d", x), fmt.Sprintf("%d", y)}
}

func ydoClickArgs(button string, clicks int) ([][]string, error) {

	button = strings.ToLower(strings.TrimSpace(button))
	if button == "" {
		button = "left"
	}
	if button != "left" && button != "right" && button != "middle" {
		return nil, fmt.Errorf("unknown button %q (left, right, middle)", button)
	}
	code := "0xC0"
	if button == "right" {
		code = "0xC1"
	}
	if button == "middle" {
		code = "0xC2"
	}
	if clicks < 1 {
		clicks = 1
	}
	cmds := make([][]string, clicks)
	for i := range cmds {
		cmds[i] = []string{"ydotool", "click", code}
	}
	return cmds, nil
}

func ydoModifierKeyArgs(mod string) (press []string, release []string, ok bool) {
	var code int
	switch mod {
	case "ctrl":
		code = 29
	case "alt":
		code = 56
	case "shift":
		code = 42
	case "cmd":
		code = 125
	default:
		return nil, nil, false
	}
	p := fmt.Sprintf("%d:1", code)
	r := fmt.Sprintf("%d:0", code)
	return []string{"ydotool", "key", p}, []string{"ydotool", "key", r}, true
}

func ydoDragArgs(x, y, toX, toY int) [][]string {
	return [][]string{
		ydoMoveArgs(x, y),
		{"ydotool", "click", "0x40"},
		ydoMoveArgs(toX, toY),
		{"ydotool", "click", "0x80"},
	}
}

func ydoTypeArgs(text string) []string {
	return []string{"ydotool", "type", text}
}

func windowTitleMatches(title, needle string) bool {
	if strings.TrimSpace(needle) == "" {
		return false
	}
	return strings.Contains(strings.ToLower(title), strings.ToLower(needle))
}

type ATSPIElement struct {
	Role string `json:"role"`
	Name string `json:"name"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

func atspiCenter(e ATSPIElement) (int, int) {
	return e.X + e.W/2, e.Y + e.H/2
}

func atspiFind(els []ATSPIElement, needle string) []ATSPIElement {
	var out []ATSPIElement
	for _, e := range els {
		if e.Name != "" && windowTitleMatches(e.Name, needle) {
			out = append(out, e)
		}
	}
	return out
}

func atspiFormat(matches []ATSPIElement) string {
	var sb strings.Builder
	for _, e := range matches {
		cx, cy := atspiCenter(e)
		fmt.Fprintf(&sb, "%s %q at (%d,%d) size %dx%d\n", e.Role, e.Name, cx, cy, e.W, e.H)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (t DesktopControlTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var params desktopParams
	if err := json.Unmarshal(input, &params); err != nil {
		return Result{}, fmt.Errorf("parse params: %w", err)
	}
	switch params.Mode {
	case "", "drive", "background", "guide":
	default:
		return Result{IsError: true, Content: fmt.Sprintf("mode %q is not one of background, drive, guide", params.Mode)}, nil
	}
	clampDesktopDefaults(&params)
	if pid, err := desktopTargetPIDFor(params); err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	} else {
		params.appPID = pid
	}
	if params.Mode == "background" && len(params.Actions) == 0 {
		if reason, refuse := desktopBackgroundRefuses(params); refuse {
			return Result{IsError: true, Content: desktopBackgroundMessage(reason)}, nil
		}
	}
	if params.Mode == "guide" && desktopGuideBlocks(params.Action, params.Open) {
		params.DryRun = true
	}
	if len(params.Actions) > 0 || params.Action == "batch" {
		res, err := runDesktopBatch(ctx, params)
		if err != nil {
			return res, err
		}
		return annotateDesktopErrcode(releaseHeldIfCancelled(ctx, res)), nil
	}
	if reason, denied := desktopDeniedAction(params); denied {
		if !params.DryRun {
			return Result{IsError: true, Content: desktopDeniedMessage(reason)}, nil
		}
	}
	if reason, risky := desktopRiskyAction(params); risky && !params.ConfirmRisky && !params.DryRun {
		return Result{IsError: true, Content: desktopRiskyMessage(reason)}, nil
	}
	res, err := runDesktopSingle(ctx, params)
	if err != nil {
		return res, err
	}
	return annotateDesktopErrcode(releaseHeldIfCancelled(ctx, res)), nil
}

// desktopTargetPIDFor resolves `app` into a process for background mode's
// observation and element actions. Other modes, and open/launch_app (where
// `app` names the handler, which need not run), resolve nothing.
func desktopTargetPIDFor(p desktopParams) (int, error) {
	if p.Mode != "background" || p.App == "" || p.Action == "open" || p.Action == "launch_app" {
		return 0, nil
	}
	return desktopTargetPID(p.App)
}

// desktopShortActions renders an element's accessibility actions compactly
// for the element list ("press,confirm"). The bridge reports
// NSAccessibility action descriptions, which may carry selector details on
// further lines; only the name counts, and the common UI actions are hidden
// when a richer set is present.
func desktopShortActions(actions []string) string {
	seen := map[string]bool{}
	out := make([]string, 0, len(actions))
	for i, a := range actions {
		name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(a, "AX")))
		if j := strings.IndexAny(name, "\n\r"); j >= 0 {
			name = name[:j]
		}
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if len(out) == desktopMaxListedActions {
			out = append(out, fmt.Sprintf("+%d more", len(actions)-i))
			break
		}
		out = append(out, name)
	}
	return strings.Join(out, ",")
}

const desktopMaxListedActions = 6

// desktopGuideBlocks reports whether guide mode refuses to run the action:
// everything that posts input, opens things or changes windows/apps, plus
// menu_items when it would open the menu. Waiting, looking and asking stay
// available so the agent can walk the UI; a batch is judged per item.
func desktopGuideBlocks(action string, open bool) bool {
	if action == "batch" || action == "wait_for" {
		return false
	}
	if action == "menu_items" {
		return open
	}
	return desktopActionChangesState(action) || action == "mouse_down" || action == "release_all"
}

// runDesktopSingle resolves the ref, runs one action (gating risky ones)
// and appends the observation. Shared by the single-action path and every
// item of a batch.
func runDesktopSingle(ctx context.Context, p desktopParams) (Result, error) {
	// Background mode never posts pointer input: a refused action is
	// refused before anything else (even before its ref is resolved).
	if p.Mode == "background" {
		if reason, refuse := desktopBackgroundRefuses(p); refuse {
			return Result{IsError: true, Content: desktopBackgroundMessage(reason)}, nil
		}
	}
	// A ref from a previous snapshot_ui / observation names an element; the
	// registry holds its frame, so the action targets the element's center.
	secure := false
	if p.Ref != "" {
		if !desktopActionAcceptsRef(p.Action) && !(p.Mode == "background" && p.Action == "key_press") {
			return Result{IsError: true, Content: fmt.Sprintf("ref is not supported for action %q (use x/y or text)", p.Action)}, nil
		}
		e, ok := desktopRefElement(p.Ref)
		if !ok {
			return Result{IsError: true, Content: fmt.Sprintf("unknown element ref %q: refs come from snapshot_ui or the previous observation and are renumbered by each new snapshot - take a fresh snapshot_ui (or observe: auto) and retry", p.Ref)}, nil
		}
		p.X, p.Y = e.centerX(), e.centerY()
		secure = desktopSecureRole(e.Role)
	}
	if p.DryRun {
		return desktopDryRunResult(p), nil
	}
	if reason, denied := desktopDeniedAction(p); denied {
		return Result{IsError: true, Content: desktopDeniedMessage(reason)}, nil
	}
	if reason, risky := desktopRiskyAction(p); risky && !p.ConfirmRisky {
		return Result{IsError: true, Content: desktopRiskyMessage(reason)}, nil
	}
	// Target risk: the element (or menu item / search text) this click hits
	// names an irreversible action unless it is a back-out button.
	if reason, risky := desktopHeuristicRisk(desktopTargetLabel(p)); risky && !p.ConfirmRisky {
		return Result{IsError: true, Content: desktopRiskyMessage(reason)}, nil
	}
	// Background mode acts on the element through accessibility (after the
	// same gates) and observes the target app: no pointer event, nothing raised.
	if p.Mode == "background" {
		if res, handled := desktopBackgroundAction(ctx, p); handled {
			if res.IsError {
				return annotateDesktopErrcode(res), nil
			}
			if p.Observe != "none" && desktopActionObserves(p) {
				res = observeDesktopAfter(ctx, p, res)
			}
			return annotateDesktopErrcode(res), nil
		}
	}
	// Pre-action frame for the change-driven settle. With the resident ring
	// running (macOS ScreenCaptureKit stream) the settle reads frames from it,
	// so no probe grab is taken; otherwise the native probe supplies the
	// pre-action signature.
	var before []byte
	if p.Mode != "background" && p.Observe != "none" && desktopActionObserves(p) && p.SettleMs > 0 {
		if ring, release, ok := screenRingAcquire(); ok {
			p.settle = &settleInput{ring: ring, release: release}
		} else if p.SettleMode != "stable" && nativeFrameProbeAvailable() {
			if sig, ok := nativeFrameSignature(ctx); ok {
				before = sig
			}
		}
	}
	if p.settle != nil {
		defer p.settle.release()
	}
	// #5209 D4: same Execute-level errcode choke point as the browser tool
	// (narrow scope: browser + desktop_control only).
	if p.settle != nil {
		p.settle.postedAt = time.Now()
	}
	res, err := executeDesktopAction(ctx, p)
	if err != nil {
		return res, err
	}
	res = desktopMaskTypeResult(res, p, secure)
	res = observeDesktopAfter(ctx, p, res, before)
	return res, nil
}

// executeDesktopAction routes the common actions (wait_for, menu_items)
// before the platform dispatch.
func executeDesktopAction(ctx context.Context, p desktopParams) (Result, error) {
	if p.Action == "release_all" {
		return desktopReleaseAll(ctx)
	}
	var res Result
	var err error
	switch p.Action {
	case "observe":
		// Look without acting: the observation itself is the result.
		return Result{Content: "OK"}, nil
	case "wait_for":
		res, err = waitForDesktop(ctx, p)
	case "menu_items":
		res, err = menuItems(ctx, p)
	default:
		res, err = executeDesktopControl(ctx, p)
	}
	if err == nil && !res.IsError {
		// Remember what the action left held / where the cursor is, so
		// release_all can let go of a button mouse_down never released.
		desktopHeldNote(p)
	}
	return res, err
}

func clampDesktopDefaults(params *desktopParams) {
	if params.Button == "" {
		params.Button = "left"
	}
	if params.Direction == "" {
		params.Direction = "down"
	}
	if params.Amount < 1 {
		params.Amount = 1
	}
	if params.MaxDepth < 1 {
		params.MaxDepth = 8
	}
	if params.TimeoutMs < 1 {
		params.TimeoutMs = 5000
	}
	switch params.Observe {
	case "screenshot", "full", "none":
	default:
		params.Observe = "auto"
	}
	if params.SettleMs < 0 {
		params.SettleMs = 0
	}
	if params.SettleMs > 5000 {
		params.SettleMs = 5000
	}
	if params.Index < 0 {
		params.Index = 0
	}
	switch params.SettleMode {
	case "stable":
	default:
		params.SettleMode = "fixed"
	}
	switch params.Mode {
	case "drive", "guide":
	default:
		params.Mode = "background"
	}
	switch params.Capture {
	case "window", "display":
	default:
		params.Capture = "auto"
	}
	switch params.Format {
	case "png":
	default:
		params.Format = "jpeg"
	}
	switch params.OCR {
	case "on", "off":
	default:
		params.OCR = "auto"
	}
	if params.MaxWidth < 0 {
		params.MaxWidth = 0
	}
	if params.MaxWidth > 20000 {
		params.MaxWidth = 20000
	}
	switch params.State {
	case "disappear":
	default:
		params.State = "appear"
	}
	if len(params.Actions) > desktopBatchCap {
		params.Actions = params.Actions[:desktopBatchCap]
	}
}

// desktopAnnotate: boxes and @d labels are drawn on the observation image
// unless the caller turns them off (nil = default on).
func desktopAnnotate(p desktopParams) bool { return p.Annotate == nil || *p.Annotate }

func unknownAlphaKeyName(key string) bool {
	if len(key) <= 1 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

func xdModifierName(m string) (string, bool) {
	switch m {
	case "cmd":
		return "super", true
	case "ctrl", "alt", "shift", "super":
		return m, true
	default:
		return "", false
	}
}

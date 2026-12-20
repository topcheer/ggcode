//go:build linux

package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// Background control on Linux runs through AT-SPI (python3 + PyGObject, one
// process per call). The "handle" of an element is its child-index path from
// the application's window, re-walked when an action runs. Grabbing an
// occluded window's pixels needs a compositor, so background observations
// stay element lists here.

func init() {
	registerDesktopAXHooks(desktopAXHooks{
		Walk:    desktopAXWalkLinux,
		FindPID: desktopFindPIDLinux,
	})
}

// desktopAXAtspiScript: walk <pid> <maxDepth> | act <pid> <path> <op> <text>
// | find <query>. pid 0 = the application with the active window.
const desktopAXAtspiScript = `#!/usr/bin/env python3
import json, sys
import gi
gi.require_version('Atspi', '2.0')
from gi.repository import Atspi

def safe(fn, default=None):
    try:
        return fn()
    except Exception:
        return default

def child_at(node, i):
    if node is None:
        return None
    try:
        return node.get_child_at_index(i)
    except Exception:
        return None

def children(node):
    n = safe(lambda: node.get_child_count(), 0) or 0
    out = []
    for i in range(n):
        ch = child_at(node, i)
        if ch is not None:
            out.append((i, ch))
    return out

def read_text(node, start, end):
    # PyGObject (Ubuntu 24.04) binds Accessible.get_text(self) over the Text
    # interface's get_text(start, end); the explicit interface call works on
    # every version seen, the plain method on older ones.
    try:
        return Atspi.Text.get_text(node, start, end) or ""
    except Exception:
        pass
    try:
        return node.get_text(start, end) or ""
    except Exception:
        return ""

def node_name(node):
    name = safe(lambda: node.get_name()) or ""
    if name:
        return name
    # Static text (a counter's value, a result line) lives in the Text
    # interface, not the name: it stands in when the node's own children
    # carry no names and the text is short (see atspiScript).
    for _, child in children(node):
        if safe(lambda: child.get_name()):
            return ""
    n = safe(lambda: node.get_character_count(), 0) or 0
    if n <= 0 or n > 80:
        return ""
    return read_text(node, 0, n).strip()

def text_value(node):
    n = safe(lambda: node.get_character_count(), 0) or 0
    if n <= 0:
        return ""
    if n > 2000:
        n = 2000
    return read_text(node, 0, n)

def action_names(node):
    ai = safe(lambda: node.get_action_iface())
    if ai is None:
        return []
    n = safe(lambda: ai.get_n_actions(), 0) or 0
    names = []
    for i in range(min(n, 8)):
        nm = safe(lambda: ai.get_action_name(i))
        if nm:
            names.append(nm)
    return names

def find_app(pid):
    desk = Atspi.get_desktop(0)
    for a in range(safe(lambda: desk.get_child_count(), 0) or 0):
        app = child_at(desk, a)
        if app is None:
            continue
        if pid > 0:
            if (safe(lambda: app.get_process_id(), 0) or 0) == pid:
                return app
            continue
        for _, win in children(app):
            st = safe(lambda: win.get_state_set())
            if st is not None and st.contains(Atspi.StateType.ACTIVE):
                return app
    return None

def pick_window(app):
    best = None
    best_area = -1
    for _, win in children(app):
        ext = safe(lambda: win.get_extents(Atspi.CoordType.SCREEN))
        st = safe(lambda: win.get_state_set())
        if st is not None and not st.contains(Atspi.StateType.SHOWING):
            continue
        area = (ext.width * ext.height) if ext is not None else 0
        if area > best_area:
            best_area = area
            best = win
    return best

text_roles = {"entry", "text", "password text", "terminal", "document text", "paragraph"}

def node_editable(node):
    return safe(lambda: node.get_editable_text_iface()) is not None

def walk(node, depth, max_depth, path, out):
    if node is None or depth > max_depth or len(out) > 4000:
        return
    role = safe(lambda: node.get_role_name(), "") or ""
    ext = safe(lambda: node.get_extents(Atspi.CoordType.SCREEN))
    name = node_name(node)
    x, y, w, h = (ext.x, ext.y, ext.width, ext.height) if ext is not None else (0, 0, 0, 0)
    editable = node_editable(node)
    # An editable text (GTK4 entries are role "text") counts even before it
    # has an extent; static text without a name or extent is skipped.
    if w > 0 or h > 0 or name or editable:
        st = safe(lambda: node.get_state_set())
        enabled = st is None or st.contains(Atspi.StateType.ENABLED) or st.contains(Atspi.StateType.SENSITIVE)
        value = text_value(node) if (role in text_roles or editable) else ""
        out.append({"role": role, "name": name, "x": x, "y": y, "w": w, "h": h, "depth": depth,
                    "path": path, "enabled": bool(enabled), "actions": action_names(node),
                    "editable": bool(editable), "value": value})
    for i, child in children(node):
        walk(child, depth + 1, max_depth, (path + "/" + str(i)) if path else str(i), out)

def resolve(win, path):
    node = win
    for part in [p for p in path.split("/") if p]:
        node = child_at(node, int(part))
        if node is None:
            return None
    return node

cmd = sys.argv[1]
if cmd == "walk":
    pid = int(sys.argv[2]); max_depth = int(sys.argv[3])
    app = find_app(pid)
    if app is None:
        print(json.dumps({"error": ("no application with pid %d on the AT-SPI bus (is it running?)" % pid) if pid > 0 else "no active window found via AT-SPI"}))
        sys.exit(0)
    win = pick_window(app)
    if win is None:
        print(json.dumps({"error": "that application has no showing window on the AT-SPI bus"}))
        sys.exit(0)
    out = []
    walk(win, 0, max_depth, "", out)
    print(json.dumps({"app": safe(lambda: app.get_name(), "") or "", "pid": (safe(lambda: app.get_process_id(), 0) or 0), "elements": out}))
elif cmd == "act":
    pid = int(sys.argv[2]); path = sys.argv[3]; op = sys.argv[4]
    text = sys.argv[5] if len(sys.argv) > 5 else ""
    app = find_app(pid)
    win = pick_window(app) if app is not None else None
    node = resolve(win, path) if win is not None else None
    if node is None:
        print(json.dumps({"error": "element not found: the window changed since the observation - observe again and retry"}))
        sys.exit(0)
    try:
        if op == "press":
            ai = node.get_action_iface()
            n = ai.get_n_actions() if ai is not None else 0
            if n <= 0:
                print(json.dumps({"error": "press: the element exposes no AT-SPI action"}))
                sys.exit(0)
            idx = 0
            for i in range(n):
                nm = (ai.get_action_name(i) or "").lower()
                if nm in ("click", "press", "activate", "toggle"):
                    idx = i
                    break
            ai.do_action(idx)
        elif op == "setvalue":
            eti = node.get_editable_text_iface()
            if eti is None:
                print(json.dumps({"error": "set value: the element is not editable text"}))
                sys.exit(0)
            eti.set_text_contents(text)
        elif op == "insert":
            eti = node.get_editable_text_iface()
            if eti is None:
                print(json.dumps({"error": "insert text: the element is not editable text"}))
                sys.exit(0)
            eti.insert_text(eti.get_character_count(), text, len(text))
        elif op == "scroll":
            ci = node.get_component_iface()
            if ci is None:
                print(json.dumps({"error": "scroll: the element has no component interface"}))
                sys.exit(0)
            ci.scroll_to(Atspi.ScrollType.ANYWHERE)
        else:
            print(json.dumps({"error": "unknown action"}))
            sys.exit(0)
        print(json.dumps({"ok": True}))
    except Exception as e:
        print(json.dumps({"error": "%s: %s" % (op, str(e))}))
elif cmd == "find":
    q = sys.argv[2].lower()
    desk = Atspi.get_desktop(0)
    best = 0
    for a in range(safe(lambda: desk.get_child_count(), 0) or 0):
        app = child_at(desk, a)
        if app is None:
            continue
        name = (safe(lambda: app.get_name(), "") or "").lower()
        pid = safe(lambda: app.get_process_id(), 0) or 0
        if pid <= 0:
            continue
        if name == q:
            best = pid
            break
        if best == 0 and (name.startswith(q) or q in name):
            best = pid
    print(json.dumps({"pid": best}))
`

type linuxAXFlat struct {
	Role     string   `json:"role"`
	Name     string   `json:"name"`
	X        int      `json:"x"`
	Y        int      `json:"y"`
	W        int      `json:"w"`
	H        int      `json:"h"`
	Depth    int      `json:"depth"`
	Path     string   `json:"path"`
	Enabled  bool     `json:"enabled"`
	Editable bool     `json:"editable"`
	Actions  []string `json:"actions"`
	Value    string   `json:"value"`
}

type linuxAXWalkResult struct {
	Error    string        `json:"error"`
	App      string        `json:"app"`
	PID      int           `json:"pid"`
	Elements []linuxAXFlat `json:"elements"`
}

// linuxAXSnapshot is the retained handle set of an AT-SPI walk: the process
// and every element's child-index path.
type linuxAXSnapshot struct {
	pid    int
	paths  []string
	values []string
}

func runAtspiBG(timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", append([]string{"-"}, args...)...)
	cmd.Stdin = strings.NewReader(desktopAXAtspiScript)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("AT-SPI: %w (requires python3-gi with gir1.2-atspi-2.0 and a running accessibility bus) %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func (s *linuxAXSnapshot) act(i int, op, text string) error {
	if i < 0 || i >= len(s.paths) {
		return fmt.Errorf("element index out of range: observe again")
	}
	if s.pid <= 0 {
		return fmt.Errorf("the walk did not record a process: observe again")
	}
	out, err := runAtspiBG(15*time.Second, "act", strconv.Itoa(s.pid), s.paths[i], op, text)
	if err != nil {
		return err
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if jerr := json.Unmarshal(bytes.TrimSpace(out), &res); jerr != nil {
		return fmt.Errorf("AT-SPI %s: %w", op, jerr)
	}
	if res.Error != "" || !res.OK {
		return fmt.Errorf("%s", res.Error)
	}
	return nil
}

func (s *linuxAXSnapshot) Press(i int) error                { return s.act(i, "press", "") }
func (s *linuxAXSnapshot) SetValue(i int, v string) error   { return s.act(i, "setvalue", v) }
func (s *linuxAXSnapshot) InsertText(i int, t string) error { return s.act(i, "insert", t) }
func (s *linuxAXSnapshot) ScrollToVisible(i int) error      { return s.act(i, "scroll", "") }
func (s *linuxAXSnapshot) SetFocused(int, bool) error {
	return fmt.Errorf("focusing an element raises its window on Linux (the user would see it); type with a ref sets the field's text instead")
}
func (s *linuxAXSnapshot) Confirm(int) error {
	return fmt.Errorf("AT-SPI has no confirm action for a field (Return needs mode=drive)")
}
func (s *linuxAXSnapshot) FocusedIndex() int { return -1 } // a background app does not hold the keyboard focus
func (s *linuxAXSnapshot) FocusedInsertText(string) error {
	return fmt.Errorf("no focused element in a background app on Linux: type with ref=@dN")
}
func (s *linuxAXSnapshot) FocusedSetValue(string) error { return s.FocusedInsertText("") }
func (s *linuxAXSnapshot) Value(i int) (string, error) {
	if i < 0 || i >= len(s.values) {
		return "", fmt.Errorf("element index out of range")
	}
	return s.values[i], nil
}
func (s *linuxAXSnapshot) PID() int { return s.pid }
func (s *linuxAXSnapshot) Close()   {}

// linuxAXRole maps an AT-SPI role name to the AX-style name the element
// lists use on every platform (the model reads one vocabulary).
func linuxAXRole(raw string, editable bool) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "push button", "button", "toggle button", "push button menu":
		return "AXButton"
	case "check box", "check button":
		return "AXCheckBox"
	case "radio button":
		return "AXRadioButton"
	case "entry":
		return "AXTextField"
	case "password text", "password":
		return "AXSecureTextField"
	case "text":
		if editable {
			return "AXTextField" // a GTK4 entry
		}
		return "AXStaticText"
	case "label":
		return "AXStaticText"
	case "menu item", "check menu item", "radio menu item":
		return "AXMenuItem"
	case "menu":
		return "AXMenu"
	case "menu bar":
		return "AXMenuBar"
	case "dialog", "frame", "window", "alert":
		return "AXWindow"
	case "combo box":
		return "AXComboBox"
	case "link":
		return "AXLink"
	case "slider":
		return "AXSlider"
	case "spin button":
		return "AXIncrementor"
	case "scroll bar":
		return "AXScrollBar"
	case "separator":
		return "AXSeparator"
	case "table":
		return "AXTable"
	case "table cell":
		return "AXCell"
	case "tree", "tree table":
		return "AXOutline"
	case "tree item", "list item", "table row":
		return "AXRow"
	case "tab", "page tab", "page tab list":
		return "AXTabGroup"
	case "toolbar":
		return "AXToolbar"
	case "progress bar":
		return "AXProgressIndicator"
	case "image":
		return "AXImage"
	case "document frame", "document web", "document":
		return "AXWebArea"
	case "panel", "filler", "viewport", "title bar", "scroll pane", "split pane", "layered pane", "box", "grouping":
		return "AXGroup"
	case "", "unknown", "invalid role":
		return "AXUnknown"
	}
	// Anything else: AX + the role with spaces removed, title-cased words.
	var sb strings.Builder
	sb.WriteString("AX")
	for _, w := range strings.Fields(strings.ToLower(raw)) {
		if w == "" {
			continue
		}
		sb.WriteString(strings.ToUpper(w[:1]))
		sb.WriteString(w[1:])
	}
	return sb.String()
}

// linuxAXAction maps an AT-SPI action name to the AX-style name the element
// list shows.
func linuxAXAction(name string) string {
	switch strings.ToLower(name) {
	case "expand", "collapse", "showmenu", "menu":
		return "AXShowMenu"
	default:
		return "AXPress"
	}
}

// desktopAXWalkLinux walks a process's window (pid 0 = the active window's
// application) through AT-SPI, keeping every element's path.
func desktopAXWalkLinux(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool) {
	const minDepth = 14
	if maxDepth < minDepth {
		maxDepth = minDepth
	}
	out, err := runAtspiBG(20*time.Second, "walk", strconv.Itoa(pid), strconv.Itoa(maxDepth))
	if p := os.Getenv("GGCODE_ATSPI_RAW"); p != "" {
		_ = os.WriteFile(p, out, 0o644)
	}
	if err != nil {
		desktopAXSetLastError(err.Error())
		debug.Log("screen", "atspi walk (pid %d) failed: %v", pid, err)
		return desktopFrontmostInfo{}, nil, false
	}
	var res linuxAXWalkResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		desktopAXSetLastError("decode: " + err.Error())
		return desktopFrontmostInfo{}, nil, false
	}
	if res.Error != "" {
		desktopAXSetLastError(res.Error)
		debug.Log("screen", "atspi walk (pid %d): %s", pid, res.Error)
		return desktopFrontmostInfo{}, nil, false
	}
	els := make([]desktopElement, 0, len(res.Elements))
	snap := &linuxAXSnapshot{pid: res.PID}
	for i, f := range res.Elements {
		interactive := linuxInteractiveRole(f.Role) || f.Editable
		var acts []string
		// Actions are listed for interactive elements only (GTK labels expose
		// clipboard actions that mean nothing to a click).
		if interactive {
			acts = make([]string, 0, len(f.Actions)+1)
			for _, a := range f.Actions {
				acts = append(acts, linuxAXAction(a))
			}
		}
		if f.Value != "" || f.Editable {
			acts = append(acts, "AXValue")
		}
		role := f.Role
		label := f.Name
		value := f.Value
		if value != "" && label != "" && (value == label || strings.HasPrefix(value, strings.TrimSuffix(label, "\u2026"))) {
			label = "" // the content is not the field's name
		}
		els = append(els, desktopElement{
			Role: linuxAXRole(role, f.Editable), Label: label, X: float64(f.X), Y: float64(f.Y), W: float64(f.W), H: float64(f.H), Depth: f.Depth,
			Enabled: f.Enabled, Interactive: interactive,
			Actions: acts, Value: value, Secure: strings.Contains(strings.ToLower(role), "password"), AX: i,
		})
		snap.paths = append(snap.paths, f.Path)
		snap.values = append(snap.values, value)
	}
	info := desktopFrontmostInfo{App: res.App, Elements: els, Truncated: len(res.Elements) >= 4000}
	if len(els) > 0 {
		info.Bounds = desktopWindow{X: els[0].X, Y: els[0].Y, W: els[0].W, H: els[0].H}
		info.Bounds.Valid = els[0].W > 0 && els[0].H > 0
	}
	return info, snap, true
}

// desktopFindPIDLinux resolves an application through AT-SPI first, then the
// process table (/proc) by name.
func desktopFindPIDLinux(query string) int {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0
	}
	if n, err := strconv.Atoi(q); err == nil && n > 0 {
		return n
	}
	if out, err := runAtspiBG(15*time.Second, "find", q); err == nil {
		var res struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(bytes.TrimSpace(out), &res) == nil && res.PID > 0 {
			return res.PID
		}
	}
	// /proc: the executable name (comm) matches the query case-insensitively,
	// exactly or with the query as a prefix.
	target := strings.ToLower(strings.TrimSuffix(q, ".exe"))
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		comm, err := os.ReadFile("/proc/" + e.Name() + "/comm")
		if err != nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(comm)))
		if name == target || strings.HasPrefix(name, target) {
			return pid
		}
	}
	return 0
}

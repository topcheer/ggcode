package x11

import (
	"strings"

	"github.com/topcheer/ggcode/internal/screen"
)

// Printable ASCII range XStringToKeysym resolves through Latin-1.
const (
	printableASCIIFrom = 0x20
	printableASCIITo   = 0x7F
)

// keysymNames maps key names to X keysym names. Letters, digits and Latin-1
// punctuation resolve through XStringToKeysym directly; the table covers the
// named keys and aliases the planner accepts. "cmd" is Super (the Windows
// key on a PC keyboard), matching the macOS naming.
var keysymNames = map[string]string{
	"return": "Return", "enter": "Return", "tab": "Tab", "escape": "Escape", "esc": "Escape",
	"backspace": "BackSpace", "delete": "Delete", "forwarddelete": "Delete", "forward-delete": "Delete",
	"space": "space", "spacebar": "space",
	"home": "Home", "end": "End", "pageup": "Prior", "page-up": "Prior", "pagedown": "Next", "page-down": "Next",
	"left": "Left", "arrowleft": "Left", "arrow-left": "Left",
	"up": "Up", "arrowup": "Up", "arrow-up": "Up",
	"right": "Right", "arrowright": "Right", "arrow-right": "Right",
	"down": "Down", "arrowdown": "Down", "arrow-down": "Down",
	"insert": "Insert", "printscreen": "Print", "capslock": "Caps_Lock", "keypadenter": "KP_Enter",
	"f1": "F1", "f2": "F2", "f3": "F3", "f4": "F4", "f5": "F5", "f6": "F6",
	"f7": "F7", "f8": "F8", "f9": "F9", "f10": "F10", "f11": "F11", "f12": "F12",
	"f13": "F13", "f14": "F14", "f15": "F15", "f16": "F16",
	// modifiers
	"ctrl": "Control_L", "control": "Control_L", "shift": "Shift_L", "alt": "Alt_L", "option": "Alt_L", "opt": "Alt_L",
	"cmd": "Super_L", "command": "Super_L", "meta": "Super_L", "super": "Super_L", "win": "Super_L",
	"leftcmd": "Super_L", "rightcmd": "Super_R", "leftshift": "Shift_L", "rightshift": "Shift_R",
	"leftalt": "Alt_L", "rightalt": "Alt_R", "leftctrl": "Control_L", "rightctrl": "Control_R",
}

// KeysymName resolves a key name to the X keysym name the bridge binds.
// ok=false for names X11 cannot type (unknown, or "fn" which has no keysym);
// the caller keeps its legacy path and error message.
func KeysymName(key string) (string, bool) {
	k := screen.NormalizeKey(key)
	if k == "" {
		return "", false
	}
	if name, ok := keysymNames[k]; ok {
		return name, true
	}
	if len(k) == 1 {
		c := k[0]
		// Printable ASCII: XStringToKeysym knows Latin-1 for these. Uppercase
		// letters resolve to their own keysym (same keycode as lowercase).
		if c >= printableASCIIFrom && c < printableASCIITo && c != ' ' {
			return k, true
		}
	}
	// Freefall-style names use no separators: "page up", "page_up", "page-up".
	k = strings.NewReplacer(" ", "", "_", "", "-", "").Replace(k)
	if name, ok := keysymNames[k]; ok {
		return name, true
	}
	return "", false
}

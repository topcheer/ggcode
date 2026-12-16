package x11

import "testing"

func TestKeysymName(t *testing.T) {
	cases := map[string]string{
		"a": "a", "Z": "z", "7": "7", "/": "/", "-": "-", "space": "space",
		"return": "Return", "enter": "Return", "tab": "Tab", "escape": "Escape", "esc": "Escape",
		"backspace": "BackSpace", "delete": "Delete", "forward delete": "Delete",
		"cmd": "Super_L", "command": "Super_L", "win": "Super_L", "ctrl": "Control_L", "alt": "Alt_L", "shift": "Shift_L",
		"page-up": "Prior", "pageup": "Prior", "pagedown": "Next", "arrow-left": "Left", "down": "Down",
		"home": "Home", "end": "End", "f5": "F5", "f12": "F12", "rightcmd": "Super_R",
	}
	for name, want := range cases {
		got, ok := KeysymName(name)
		if !ok || got != want {
			t.Errorf("KeysymName(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
}

func TestKeysymNameUnknown(t *testing.T) {
	for _, name := range []string{"", "fn", "nostripkey", "volumeup"} {
		if got, ok := KeysymName(name); ok {
			t.Errorf("KeysymName(%q) = %q, want unknown", name, got)
		}
	}
}

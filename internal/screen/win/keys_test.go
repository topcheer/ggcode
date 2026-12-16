package win

import "testing"

func TestVKCode(t *testing.T) {
	cases := map[string]uint16{
		"a": 'A', "Z": 'Z', "0": '0', "9": '9',
		"return": 0x0D, "tab": 0x09, "escape": 0x1B, "esc": 0x1B,
		"delete": 0x2E, "backspace": 0x08, "forward delete": 0x2E,
		"cmd": 0x5B, "command": 0x5B, "win": 0x5B, "ctrl": 0x11, "alt": 0x12, "shift": 0x10,
		"page-up": 0x21, "pageup": 0x21, "arrow-left": 0x25, "down": 0x28,
		"f5": 0x74, "space": 0x20, "/": 0xBF,
		// shifted punctuation resolves to the unshifted key
		"!": '1', "?": 0xBF, ":": 0xBA, "@": '2',
	}
	for name, want := range cases {
		got, ok := VKCode(name)
		if !ok || got != want {
			t.Errorf("VKCode(%q) = %#x, %v; want %#x", name, got, ok, want)
		}
	}
}

func TestVKCodeUnknown(t *testing.T) {
	for _, name := range []string{"", "fn", "nostripkey", "volumeup"} {
		if got, ok := VKCode(name); ok {
			t.Errorf("VKCode(%q) = %#x, want unknown", name, got)
		}
	}
}

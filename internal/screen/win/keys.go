package win

import (
	"strings"

	"github.com/topcheer/ggcode/internal/screen"
)

// Virtual-key codes for US layouts. Key names mirror the macOS table so a
// planner prompt reads the same on both platforms; "cmd" is the Windows key.
var vkCodes = map[string]uint16{
	// modifiers (for hold/release and chords)
	"ctrl": 0x11, "control": 0x11, "shift": 0x10, "alt": 0x12, "option": 0x12, "opt": 0x12,
	"cmd": 0x5B, "command": 0x5B, "meta": 0x5B, "super": 0x5B, "win": 0x5B,
	"leftcmd": 0x5B, "rightcmd": 0x5C, "leftshift": 0xA0, "rightshift": 0xA1,
	"leftalt": 0xA4, "rightalt": 0xA5, "leftctrl": 0xA2, "rightctrl": 0xA3,
	// named keys
	"return": 0x0D, "enter": 0x0D, "tab": 0x09, "escape": 0x1B, "esc": 0x1B,
	"backspace": 0x08, "delete": 0x2E, "forwarddelete": 0x2E, "forward-delete": 0x2E,
	"space": 0x20, "home": 0x24, "end": 0x23, "pageup": 0x21, "page-up": 0x21,
	"pagedown": 0x22, "page-down": 0x22,
	"left": 0x25, "arrowleft": 0x25, "arrow-left": 0x25,
	"up": 0x26, "arrowup": 0x26, "arrow-up": 0x26,
	"right": 0x27, "arrowright": 0x27, "arrow-right": 0x27,
	"down": 0x28, "arrowdown": 0x28, "arrow-down": 0x28,
	"capslock": 0x14, "keypadenter": 0x9B, "insert": 0x2D, "printscreen": 0x2C,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"f13": 0x7C, "f14": 0x7D, "f15": 0x7E, "f16": 0x7F,
	// punctuation (US layout: VK of the unshifted key; shift arrives as a
	// held modifier event from planPress)
	"`": 0xC0, "-": 0xBD, "=": 0xBB, "[": 0xDB, "]": 0xDD, "\\": 0xDC,
	";": 0xBA, "'": 0xDE, ",": 0xBC, ".": 0xBE, "/": 0xBF,
}

// VKCode resolves a key name to its Windows virtual-key code. Unknown names
// report ok=false and nothing is posted (the caller falls back to its legacy
// path so the error message stays the platform's own).
func VKCode(key string) (uint16, bool) {
	k := screen.NormalizeKey(key)
	if k == "" {
		return 0, false
	}
	if vk, ok := vkCodes[k]; ok {
		return vk, true
	}
	if len(k) == 1 {
		c := k[0]
		if c >= 'a' && c <= 'z' {
			return uint16(c - 'a' + 'A'), true
		}
		if c >= '0' && c <= '9' {
			return uint16(c), true
		}
		// Shifted punctuation such as "!" or "?" maps to its unshifted key
		// through VkCode of the base character; the planner holds shift.
		if base, ok := shiftedBases[c]; ok {
			return VKCode(string(base))
		}
	}
	// Freefall-style names use no separators: "page up", "page_up", "page-up".
	k = strings.NewReplacer(" ", "", "_", "", "-", "").Replace(k)
	if vk, ok := vkCodes[k]; ok {
		return vk, true
	}
	return 0, false
}

// shiftedBases maps US-layout shifted punctuation to its unshifted character.
var shiftedBases = map[byte]byte{
	'!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8', '(': '9', ')': '0',
	'~': '`', '_': '-', '+': '=', '{': '[', '}': ']', '|': '\\', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/',
}

//go:build darwin

package mac

import (
	"strings"

	"github.com/topcheer/ggcode/internal/screen"
)

// CGEventFlags bits for the modifiers this stack holds. Values match
// CoreGraphics (kCGEventFlagMask*).
const (
	flagShift uint64 = 1 << 17
	flagCtrl  uint64 = 1 << 18
	flagAlt   uint64 = 1 << 19
	flagCmd   uint64 = 1 << 20
	flagFn    uint64 = 1 << 23
)

var modifierFlags = map[string]uint64{
	"shift": flagShift,
	"ctrl":  flagCtrl,
	"alt":   flagAlt,
	"cmd":   flagCmd,
	"fn":    flagFn,
}

// Flags converts canonical modifier names to CGEventFlags.
func Flags(mods []string) uint64 {
	var f uint64
	for _, m := range mods {
		if bit, ok := modifierFlags[screen.NormalizeKey(m)]; ok {
			f |= bit
		}
	}
	return f
}

// keyCodes maps key names to macOS virtual key codes (ANSI layout), matching
// freefall's act/keys.py plus the aliases the existing desktop tool accepted.
var keyCodes = map[string]uint16{
	// letters
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11,
	"q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "o": 31, "u": 32, "i": 34, "p": 35,
	"l": 37, "j": 38, "k": 40, "n": 45, "m": 46,
	// digits
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26, "8": 28, "0": 29,
	// punctuation
	"=": 24, "+": 24, "-": 27, "]": 30, "[": 33, "'": 39, ";": 41, "\\": 42, ",": 43, "/": 44,
	".": 47, "`": 50,
	// named keys
	"return": 36, "tab": 48, "space": 49, "delete": 51, "backspace": 51, "escape": 53,
	"forwarddelete": 117, "forward-delete": 117, "home": 115, "end": 119,
	"pageup": 116, "page-up": 116, "pagedown": 121, "page-down": 121,
	"left": 123, "arrowleft": 123, "arrow-left": 123,
	"right": 124, "arrowright": 124, "arrow-right": 124,
	"down": 125, "arrowdown": 125, "arrow-down": 125,
	"up": 126, "arrowup": 126, "arrow-up": 126,
	"help": 114, "capslock": 57, "keypadenter": 76,
	"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97,
	"f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111,
	// modifiers (key codes, for hold/release)
	"cmd": 55, "shift": 56, "alt": 58, "ctrl": 59, "fn": 63,
	// freefall-style directional modifier names
	"leftcmd": 55, "rightcmd": 54, "leftshift": 56, "rightshift": 60,
	"leftalt": 58, "rightalt": 61, "leftctrl": 59, "rightctrl": 62,
}

// KeyCode resolves a key name to its macOS virtual key code.
func KeyCode(key string) (uint16, bool) {
	k := screen.NormalizeKey(key)
	if c, ok := keyCodes[k]; ok {
		return c, true
	}
	// Freefall-style names use no separators; accept "forward delete" too.
	k = strings.ReplaceAll(k, " ", "")
	k = strings.ReplaceAll(k, "_", "")
	k = strings.ReplaceAll(k, "-", "")
	if c, ok := keyCodes[k]; ok {
		return c, true
	}
	return 0, false
}

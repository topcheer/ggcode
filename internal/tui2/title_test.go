package tui2

import "testing"

// The title reaches the terminal as an OSC 2 string: a control character in a
// directory (from an untrusted clone or archive) or the model name could
// inject sequences (title spoofing, OSC 8 links, OSC 52 on lenient terminals).
func TestTerminalTitleStripsControlCharacters(t *testing.T) {
	cases := []struct {
		workspace, model, want string
	}{
		{"dir\x1b]0;pwn\x07", "model", "dir]0;pwn [model]"},
		{"ok", "mo\x07del", "ok [model]"},
		{"tab\tname", "model", "tabname [model]"},
		{"\u0085", "model", "ggcode [model]"},
		{"plain", "m", "plain [m]"},
		{"", "", "ggcode"},
	}
	for _, c := range cases {
		if got := TerminalTitle(c.workspace, c.model); got != c.want {
			t.Errorf("TerminalTitle(%q, %q) = %q, want %q", c.workspace, c.model, got, c.want)
		}
	}
}

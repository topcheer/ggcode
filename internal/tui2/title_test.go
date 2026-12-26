package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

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

// The sanitised value must reach the terminal: updateInfo and
// updateTerminalTitle hand app.SetTitle exactly TerminalTitle's output, never a
// raw workspace/model string with its control characters intact.
func TestTerminalTitleSanitisedValueReachesTerminalSetter(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "glm\x1b]52;cGV3\x07-5.4", WorkingDir: "/tmp/ok", Mode: "supervised"}}
	sh := New(Options{App: app, SessionName: "title", Backend: backend, ActiveWorkspace: "/tmp/dir\x07\x1b"})
	startRun(t, app)
	check := func(where, want string) {
		t.Helper()
		got := uiEval(t, app, func() string { return sim.GetTitle() })
		// The control characters are gone; the printable remainder of the
		// payload stays as inert text.
		if got != want || strings.ContainsAny(got, "\x1b\x07") {
			t.Fatalf("%s: terminal title = %q, want the sanitised %q", where, got, want)
		}
	}
	check("after start", "dir [glm]52;cGV3-5.4]")
	// A new context is only reflected once the setters hand app.SetTitle the
	// sanitised title again.
	retitle := func(workspace, model string) {
		t.Helper()
		uiEval(t, app, func() bool {
			backend.mu.Lock()
			backend.info.Model = model
			backend.mu.Unlock()
			sh.opts.ActiveWorkspace = workspace
			return true
		})
	}
	retitle("/tmp/othe\x07r\x1b", "gpt\x1b]0;x\x07-5.4")
	uiEval(t, app, func() bool { sh.updateTerminalTitle(); return true })
	check("after updateTerminalTitle", "other [gpt]0;x-5.4]")
	retitle("/tmp/thi\x1b rd", "glm-\x07x")
	uiEval(t, app, func() bool { sh.updateInfo(); return true })
	check("after updateInfo", "thi rd [glm-x]")
}

package tui2

import (
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestTerminalTitleUsesStaticModelFormat(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{"glm-5.4", "ggcode [glm-5.4]"},
		{"  gpt-5.4  ", "ggcode [gpt-5.4]"},
		{"", "ggcode"},
	}
	for _, tc := range cases {
		if got := TerminalTitle(tc.model); got != tc.want {
			t.Fatalf("TerminalTitle(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

func TestShellUpdatesStaticTerminalTitle(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true, Title: "ggcode \u00b7 opentui"})
	backend := &fakeBackend{info: SessionInfo{Model: "glm-5.4", Mode: "supervised"}}
	sh := New(Options{App: app, SessionName: "title", Backend: backend})
	startRun(t, app)

	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "ggcode [glm-5.4]" {
		t.Fatalf("initial terminal title = %q, want %q", got, "ggcode [glm-5.4]")
	}

	uiEval(t, app, func() bool {
		backend.mu.Lock()
		backend.info.Model = "gpt-5.4"
		backend.mu.Unlock()
		sh.updateInfo()
		return true
	})
	if got := uiEval(t, app, func() string { return sim.GetTitle() }); got != "ggcode [gpt-5.4]" {
		t.Fatalf("updated terminal title = %q, want %q", got, "ggcode [gpt-5.4]")
	}
}

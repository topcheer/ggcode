package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSessionInfoSlashAndPalette(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{
		Vendor: "openai", Endpoint: "main", Model: "demo-model", Mode: "bypass",
		WorkingDir: "/tmp/project", ContextUsed: 2048, ContextWindow: 8192,
		InputTokens: 1234, OutputTokens: 567, CacheReadTokens: 900, CacheWriteTokens: 50,
		ReasoningEffort: "high",
	}}
	sh := New(Options{
		App: app, SessionName: "Info Session", Backend: backend,
		Messages: []Message{
			{Role: "user", Text: "hello"},
			{Role: "assistant", Text: "hi there"},
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "hello")

	typeAndEnter(sim, "/info")
	waitForUI(t, app, "session info dialog open", func() bool { return sh.infoOpen })
	text := waitText(t, app, sim, "Session info")
	for _, want := range []string{
		"Info Session", "demo-model", "openai / main", "BYPASS", "/tmp/project",
		"25%", "2.0k / 8.2k", "1.2k input", "567 output", "900 cache read", "50 cache write",
		"Reasoning effort: high", "2 rows",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("session info missing %q:\n%s", want, text)
		}
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "session info closed", func() bool { return !sh.infoOpen })
	waitForUI(t, app, "composer focus after info", func() bool {
		return app.Focused() == sh.composer.Node
	})

	// Legacy aliases open the same dialog.
	for _, alias := range []string{"/status"} {
		typeAndEnter(sim, alias)
		waitForUI(t, app, alias+" opens session info", func() bool { return sh.infoOpen })
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, alias+" closed info", func() bool { return !sh.infoOpen })
		waitForUI(t, app, "composer focused after "+alias, func() bool {
			return app.Focused() == sh.composer.Node
		})
	}

	// Palette command opens the same dialog.
	openPaletteCommand(t, sim, app, "session info")
	waitForUI(t, app, "session info opened from palette", func() bool { return sh.infoOpen })
	waitText(t, app, sim, "Session info")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "session info closed from palette", func() bool { return !sh.infoOpen })
}

func TestSessionInfoChineseLabels(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.SetLanguage("zh")
	text := sh.sessionInfoText()
	for _, want := range []string{"会话", "模型", "上下文", "对话记录"} {
		if !strings.Contains(text, want) {
			t.Fatalf("session info missing %q:\n%s", want, text)
		}
	}
}

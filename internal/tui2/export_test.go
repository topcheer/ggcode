package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestCopyTranscriptMarkdownSlashAndPalette(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	New(Options{
		App: app, SessionName: "Export Session", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "user", Text: "hello export"},
			{Role: "assistant", Text: "hi **there**"},
			{Role: "system", Text: "note line1\nline2"},
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "hi there")

	typeAndEnter(sim, "/export")
	waitForUI(t, app, "transcript copied to clipboard", func() bool {
		return strings.Contains(string(sim.GetClipboardData()), "hello export")
	})
	data := string(sim.GetClipboardData())
	for _, want := range []string{
		"# Export Session", "## You", "hello export", "## Assistant", "hi **there**",
		"> note line1", "> line2",
	} {
		if !strings.Contains(data, want) {
			t.Fatalf("exported markdown missing %q:\n%s", want, data)
		}
	}
	waitText(t, app, sim, "Copied transcript as Markdown")

	// Palette command runs the same export.
	openPaletteCommand(t, sim, app, "copy transcript as markdown")
	waitText(t, app, sim, "Copied transcript as Markdown")
}

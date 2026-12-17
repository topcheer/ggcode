package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestPendingImagePreviewStripShowsAndOpensPreview(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-pending-preview", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/image "+path)
	waitText(t, app, sim, "1 pending")
	waitText(t, app, sim, "\u2580")
	clickText(t, sim, app, "1 pending")
	waitForUI(t, app, "pending preview opens", func() bool { return sh.imagePreview != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "pending preview closes", func() bool { return sh.imagePreview == nil })

	typeAndEnter(sim, "/image clear")
	waitForUI(t, app, "pending image cleared", func() bool { return len(sh.pendingImages) == 0 })
}

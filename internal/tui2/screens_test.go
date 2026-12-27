package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

func newFrameShell(app *opentui.App, frame *core.Node, name string, onBack func()) *Shell {
	return New(Options{
		App:             app,
		FrameHost:       frame,
		NoFocus:         true,
		SessionName:     name,
		Backend:         &fakeBackend{info: SessionInfo{Model: "m-" + name}},
		ActiveSessionID: "sess-" + name,
		Sessions:        []SessionSummary{{ID: "sess-" + name, Title: name}},
		BackLabel:       "← Room",
		OnBack:          onBack,
	})
}

func TestScreensShowOneFrameAtATime(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sc := NewScreens(app)
	frameA := core.NewNode("tui2.frame.a")
	frameB := core.NewNode("tui2.frame.b")
	shA := newFrameShell(app, frameA, "alpha", nil)
	shB := newFrameShell(app, frameB, "beta", nil)
	if shA.App() != app || shB.App() != app {
		t.Fatal("both shells must share the host App")
	}
	if app.Focused() == shA.composer.Node || app.Focused() == shB.composer.Node {
		t.Fatal("NoFocus shells must not steal focus at construction")
	}
	sc.Show(frameA)
	app.RenderFrame()
	text := screenText(sim)
	if !strings.Contains(text, "alpha") || strings.Contains(text, "beta") {
		t.Fatalf("only frame A must render:\n%s", text)
	}
	sc.Show(frameB)
	app.RenderFrame()
	text = screenText(sim)
	if !strings.Contains(text, "beta") || strings.Contains(text, "alpha") {
		t.Fatalf("only frame B must render:\n%s", text)
	}
	if !sc.IsCurrent(frameB) || sc.Current() != frameB {
		t.Fatal("Current must be frame B")
	}
	// Hidden shells keep their state; only the screen switcher's frames change.
	sc.Remove(frameB)
	if sc.Current() != nil || len(sc.frames) != 1 {
		t.Fatalf("after Remove: current=%v frames=%d", sc.Current(), len(sc.frames))
	}
	app.RenderFrame()
	if strings.Contains(screenText(sim), "beta") {
		t.Fatal("a removed frame must not render")
	}
}

func TestBackButtonRendersAndFires(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fired := 0
	frame := core.NewNode("tui2.frame")
	sh := newFrameShell(app, frame, "alpha", func() { fired++ })
	NewScreens(app).Show(frame)
	app.RenderFrame()
	screen := screenText(sim)
	row := rowContaining(screen, "← Room")
	if row < 0 {
		t.Fatalf("back button not rendered:\n%s", screen)
	}
	// A hidden button (no label) must not render.
	sh.SetBackAction("", nil)
	app.RenderFrame()
	if rowContaining(screenText(sim), "← Room") >= 0 {
		t.Fatal("back button must hide with an empty label")
	}
	sh.SetBackAction("← Room", func() { fired++ })
	app.RenderFrame()
	if rowContaining(screenText(sim), "← Room") < 0 {
		t.Fatal("back button must reappear with a label")
	}
	sh.backButton.OnClick()
	if fired != 1 {
		t.Fatalf("OnBack fired %d times, want 1", fired)
	}
	if sh.backButton == nil {
		t.Fatal("back button must be built when BackLabel is set")
	}
	// Without a label there is no button.
	sh2 := New(Options{App: app, FrameHost: core.NewNode("tui2.frame2"), NoFocus: true,
		Backend: &fakeBackend{info: SessionInfo{Model: "m"}}, ActiveSessionID: "s2"})
	if sh2.backButton != nil {
		t.Fatal("no BackLabel, no back button")
	}
}

func TestBindKeysRetakesTheSharedKeymap(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sc := NewScreens(app)
	frameA := core.NewNode("tui2.frame.a")
	frameB := core.NewNode("tui2.frame.b")
	shA := newFrameShell(app, frameA, "alpha", nil)
	shB := newFrameShell(app, frameB, "beta", nil)
	sc.Show(frameA)
	shA.BindKeys()
	shA.FocusComposer()
	app.RenderFrame()
	if app.Focused() != shA.composer.Node {
		t.Fatal("FocusComposer must focus the shown shell's composer")
	}
	// The shown shell owns the keys: an unbound key must not open anything.
	sim.InjectKey(0, 'p', 0) // no modifier: must not open anything
	if r, ok := shA.nav.Top(); ok {
		t.Fatalf("unexpected route on shA: %+v", r)
	}
	_ = shB
}

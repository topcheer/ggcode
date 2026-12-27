package tui2

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/permission"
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

// A hidden fleet panel keeps approval requests queued (badge only) and opens
// them, one at a time with the agent's name, when it becomes foreground.
func TestHiddenPanelQueuesApprovalsUntilForeground(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	foreground, pending := false, 0
	frame := core.NewNode("tui2.frame.hidden")
	sh := New(Options{
		App:             app,
		FrameHost:       frame,
		NoFocus:         true,
		Backend:         &fakeBackend{info: SessionInfo{Model: "m"}},
		ActiveSessionID: "s-hidden",
		AgentLabel:      "reviewer",
		IsForeground:    func() bool { mu.Lock(); defer mu.Unlock(); return foreground },
		OnApprovalQueue: func(n int) { mu.Lock(); pending = n; mu.Unlock() },
	})
	sc := NewScreens(app)
	sc.Show(frame)
	// Like the fleet host: the shell is built and mounted before the loop.
	startRun(t, app)
	got := make(chan permission.Decision, 1)
	go func() { got <- sh.RequestApproval(context.Background(), "run_command", `{"command":"ls"}`) }()
	// Hidden: queued, no dialog, badge counts it.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		p := pending
		mu.Unlock()
		if p == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	state := make(chan string, 1)
	app.Post(func() {
		mu.Lock()
		defer mu.Unlock()
		if sh.approval == nil && len(sh.approvalQueue) == 1 && pending == 1 {
			state <- "queued"
			return
		}
		state <- "open"
	})
	queued := <-state == "queued"
	if !queued {
		t.Fatalf("hidden panel must queue the approval (pending=%d)", pending)
	}
	select {
	case d := <-got:
		t.Fatalf("answered %v without a dialog", d)
	case <-time.After(150 * time.Millisecond):
	}
	// Foreground: the queued request opens with the agent's name.
	mu.Lock()
	foreground = true
	mu.Unlock()
	sh.ResumeApprovals()
	text := waitText(t, app, sim, "Permission required · reviewer")
	if strings.Contains(text, "room · host") {
		t.Fatal("unexpected room text")
	}
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	select {
	case d := <-got:
		if d != permission.Deny {
			t.Fatalf("decision = %v, want deny", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dialog did not resolve")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		p := pending
		mu.Unlock()
		if p == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pending badge must drop to 0 after the dialog resolves")
}

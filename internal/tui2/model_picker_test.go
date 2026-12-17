package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestModelPickerSwitchFilterCurrentAndError(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main", Mode: "auto"}}
	var mu sync.Mutex
	var calls []string
	sh := New(Options{
		App: app, SessionName: "models", Backend: backend,
		ModelOptions: []ModelOption{
			{Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main"},
			{Vendor: "openai", Endpoint: "main", Model: "model-b", VendorName: "OpenAI", EndpointName: "main"},
			{Vendor: "anthropic", Endpoint: "main", Model: "claude-x", VendorName: "Anthropic", EndpointName: "main"},
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			calls = append(calls, vendor+"/"+endpoint+"/"+model)
			mu.Unlock()
			if model == "claude-x" {
				return fmt.Errorf("boom")
			}
			backend.mu.Lock()
			backend.info.Vendor = vendor
			backend.info.Endpoint = endpoint
			backend.info.Model = model
			backend.mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "model-a")

	// Alt+M opens the picker with the current model preselected.
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "Switch model")
	waitForUI(t, app, "model picker open and focused", func() bool {
		return sh.modelOpen && sh.modelIn != nil && app.Focused() == sh.modelIn.Node &&
			len(sh.modelHits) == 3 && sh.modelSel.SelectedIndex() == 0
	})
	text := waitText(t, app, sim, "3 models")
	for _, want := range []string{"model-a", "OpenAI / main", "current"} {
		if !strings.Contains(text, want) {
			t.Fatalf("model picker missing %q:\n%s", want, text)
		}
	}

	// Filter and switch to model-b.
	sim.InjectKeyBytes([]byte("model-b"))
	waitForUI(t, app, "filtered to model-b", func() bool { return len(sh.modelHits) == 1 })
	waitText(t, app, sim, "1 model")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Switch model")
	waitForUI(t, app, "model-b active in header", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 1 && calls[0] == "openai/main/model-b" &&
			backend.Info().Model == "model-b" && strings.Contains(sh.headerTitle.Value, "model-b")
	})
	waitText(t, app, sim, "Model: model-b")
	waitForUI(t, app, "composer focus restored after switch", func() bool {
		return app.Focused() == sh.composer.Node
	})

	// Reopening preselects the new current model; Enter on it is a no-op.
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "Switch model")
	waitForUI(t, app, "new current model preselected", func() bool {
		return sh.modelOpen && len(sh.modelHits) == 3 && sh.modelSel.SelectedIndex() == 1
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Switch model")
	waitText(t, app, sim, "Already using model-b")
	mu.Lock()
	if len(calls) != 1 {
		t.Fatalf("switching to current model invoked callback: %v", calls)
	}
	mu.Unlock()

	// Palette command exposes the picker; a failed callback keeps it open.
	openPaletteCommand(t, sim, app, "switch model")
	waitForUI(t, app, "model picker opened from palette", func() bool {
		return sh.modelOpen && sh.modelIn != nil && app.Focused() == sh.modelIn.Node
	})
	sim.InjectKeyBytes([]byte("claude"))
	waitForUI(t, app, "filtered to claude", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Switch failed: boom")
	waitForUI(t, app, "picker stays open after switch error", func() bool {
		return sh.modelOpen && backend.Info().Model == "model-b"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Switch model")
	waitForUI(t, app, "focus restored after cancelling picker", func() bool {
		return app.Focused() == sh.composer.Node
	})
}

func TestModelPickerUnavailableWhenNoOptions(t *testing.T) {
	sim := newSim(t, 100, 26)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "models", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "No configured models are available")
	waitForUI(t, app, "no picker opened", func() bool { return !sh.modelOpen })
}

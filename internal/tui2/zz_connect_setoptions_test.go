package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// SetModelOptions replaces the snapshot the picker and the status dropdown read:
// a model the host adds (a /connect save, a discovery result) becomes pickable
// in an open /model picker and in the composer's model dropdown without a
// restart. Mutation: drop the refresh and both waitTexts time out.
func TestConnectSetModelOptionsRefreshesOpenPickerAndDropdown(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var switched []string
	fb := &fakeBackend{info: SessionInfo{Vendor: "zai", Model: "m-a", Mode: "supervised"}}
	sh := New(Options{
		App: app, SessionName: "connect-setopts", Backend: fb, Vendor: "zai", Model: "m-a",
		ModelOptions: []ModelOption{{Vendor: "zai", Model: "m-a"}, {Vendor: "zai", Model: "m-b"}},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			switched = append(switched, vendor+"/"+model)
			mu.Unlock()
			fb.mu.Lock()
			fb.info.Model = model
			fb.mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "m-a ▾")

	// Open picker: the discovered model is not there yet.
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitForUI(t, app, "picker open", func() bool { return sh.modelOpen && len(sh.modelHits) == 2 })
	if screen := uiText(t, app, sim); strings.Contains(screen, "m-discovered") {
		t.Fatalf("m-discovered listed before SetModelOptions:\n%s", screen)
	}
	// The host calls from its callback (UI thread here); the call is marshalled
	// through s.ui so a background caller would be safe too.
	sh.SetModelOptions([]ModelOption{
		{Vendor: "zai", Model: "m-a"},
		{Vendor: "zai", Model: "m-b"},
		{Vendor: "zai", Model: "m-discovered"},
	})
	waitText(t, app, sim, "m-discovered")
	waitForUI(t, app, "picker re-filtered with the new option", func() bool {
		return len(sh.modelHits) == 3 && len(sh.modelSel.Items) == 3
	})
	// The new option is switchable from the still-open picker.
	sim.InjectKeyBytes([]byte("m-disc"))
	waitForUI(t, app, "filtered to the discovered model", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "switched to the discovered model", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(switched) == 1 && switched[0] == "zai/m-discovered"
	})
	waitNoText(t, app, sim, "Switch model")

	// The composer's status dropdown lists the new option as well.
	waitText(t, app, sim, "m-discovered ▾")
	clickStatusSegment(t, app, sim, sh.modelText.Node)
	waitForUI(t, app, "model dropdown open", func() bool { return sh.liveTopLayer() != nil && sh.modelDropdown != nil })
	sh.SetModelOptions([]ModelOption{
		{Vendor: "zai", Model: "m-discovered"},
		{Vendor: "openai", Model: "gpt-late"},
	})
	waitText(t, app, sim, "gpt-late")
	waitForUI(t, app, "dropdown rows rebuilt in place", func() bool {
		// two models plus the "Search models" picker entry
		return sh.modelDropdown != nil && len(sh.modelDropdown.Select.Items) == 3 &&
			sh.modelDropdown.Select.Items[1].Label == "gpt-late"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "dropdown closed and tracked pointer cleared", func() bool { return sh.modelDropdown == nil })
}

// SetModelOptions keeps a nil-safe path for a host that calls it before the
// app started (no ready channel yet): the snapshot is applied inline.
func TestConnectSetModelOptionsBeforeRunAppliesInline(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "connect-setopts-early", Backend: &fakeBackend{}})
	sh.SetModelOptions([]ModelOption{{Vendor: "v", Model: "late-model"}})
	if len(sh.modelOptions) != 1 || sh.modelOptions[0].Model != "late-model" {
		t.Fatalf("modelOptions not applied inline before run: %+v", sh.modelOptions)
	}
}

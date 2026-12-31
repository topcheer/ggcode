package tui2

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// Audit finding: /connect runs DiscoverModels for an endpoint, the /model
// picker could only pick configured models. ctrl+d runs the same discovery for
// the highlighted option's endpoint through the host's hooks; the persisted
// list refreshes the options and the new models are listed and selectable. A
// plain d is still a filter letter, and without a discovery hook the key says
// so instead of doing nothing.
func TestModelPickerDiscoversEndpointModelsOnCtrlD(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var asked []string
	var persisted []string
	var switched []string
	var sh *Shell
	sh = New(Options{
		App: app, SessionName: "model-discover",
		Backend:      &fakeBackend{info: SessionInfo{Vendor: "vendor-a", Endpoint: "ep-1", Model: "old-model", Mode: "supervised"}},
		ModelOptions: []ModelOption{{Vendor: "vendor-a", VendorName: "Vendor A", Endpoint: "ep-1", EndpointName: "main", Model: "old-model"}},
		OnConnectDiscover: func(vendor, endpoint string) (func() ([]string, error), error) {
			mu.Lock()
			asked = append(asked, vendor+"/"+endpoint)
			mu.Unlock()
			return func() ([]string, error) { return []string{"old-model", "new-model-x", "new-model-y"}, nil }, nil
		},
		OnConnectDiscovered: func(vendor, endpoint string, models []string) error {
			// The host persists and refreshes the options (cmd/ggcode's
			// connect.discovered -> SetModelOptions), which re-filters the picker.
			mu.Lock()
			persisted = append([]string(nil), models...)
			mu.Unlock()
			sh.SetModelOptions([]ModelOption{
				{Vendor: vendor, VendorName: "Vendor A", Endpoint: endpoint, EndpointName: "main", Model: "old-model"},
				{Vendor: vendor, VendorName: "Vendor A", Endpoint: endpoint, EndpointName: "main", Model: "new-model-x"},
				{Vendor: vendor, VendorName: "Vendor A", Endpoint: endpoint, EndpointName: "main", Model: "new-model-y"},
			})
			return nil
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			switched = append(switched, vendor+"/"+endpoint+"/"+model)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/model")
	waitForUI(t, app, "picker open on the only option", func() bool {
		return sh.modelOpen && len(sh.modelHits) == 1 && sh.modelSel.SelectedIndex() == 0
	})
	waitText(t, app, sim, "ctrl+d discover")
	waitNoText(t, app, sim, "new-model-y")

	// A plain d is a filter letter: nothing runs until the chord.
	sim.InjectKeyBytes([]byte("d"))
	waitForUI(t, app, "d typed into the filter", func() bool { return sh.modelIn.Value() == "d" })
	if n := uiEval(t, app, func() int { mu.Lock(); defer mu.Unlock(); return len(asked) }); n != 0 {
		t.Fatalf("typing d ran the discovery %d time(s)", n)
	}
	sim.InjectKey(tcell.KeyCtrlD, 0, 0)
	waitForUI(t, app, "endpoint models discovered and persisted", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(asked) == 1 && asked[0] == "vendor-a/ep-1" && strings.Join(persisted, ",") == "old-model,new-model-x,new-model-y" &&
			len(sh.modelOptions) == 3 && sh.modelIn.Value() == "" && len(sh.modelHits) == 3
	})
	screen := waitText(t, app, sim, "new-model-y")
	if !strings.Contains(screen, "new-model-x") || !strings.Contains(screen, "Discovered 3 models") {
		t.Fatalf("the discovered models and the toast must be on screen; screen:\n%s", screen)
	}

	// A discovered model is selectable: filter to it and switch.
	sim.InjectKeyBytes([]byte("new-model-x"))
	waitForUI(t, app, "filtered to the discovered model", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "switched to the discovered model", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(switched, ",") == "vendor-a/ep-1/new-model-x" && !sh.modelOpen
	})
}

// A failing listing reports through the redacted connect error path and leaves
// the picker usable; without a discovery hook the hint does not advertise the
// key (the key itself is consumed with a toast).
func TestModelPickerDiscoverFailedAndUnadvertisedWithoutHook(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "model-discover-none", Backend: &fakeBackend{},
		ModelOptions:  []ModelOption{{Vendor: "vendor-a", Endpoint: "ep-1", Model: "m"}},
		OnModelSwitch: func(vendor, endpoint, model string) error { return nil },
		OnConnectDiscover: func(vendor, endpoint string) (func() ([]string, error), error) {
			return func() ([]string, error) { return nil, errDiscoveryBoom }, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/model")
	waitForUI(t, app, "picker open", func() bool { return sh.modelOpen })
	sim.InjectKey(tcell.KeyCtrlD, 0, 0)
	waitText(t, app, sim, "Discovery failed")
	if !sh.modelOpen {
		t.Fatal("a failed discovery must leave the picker open")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Switch model")

	// No hook at all: the hint does not advertise the key.
	bare := New(Options{App: app, SessionName: "model-discover-bare", Backend: &fakeBackend{}, ModelOptions: []ModelOption{{Vendor: "vendor-a", Model: "m"}}})
	if strings.Contains(bare.modelPickerHint(1), "discover") {
		t.Fatalf("the hint must not offer discovery without a hook: %q", bare.modelPickerHint(1))
	}
	if !uiEval(t, app, func() bool { return bare.discoverModelsFromPicker() }) {
		t.Fatal("without a hook the key is still consumed (the toast says why)")
	}
}

var errDiscoveryBoom = errors.New("boom https://example.test/v1?sk=SECRET")

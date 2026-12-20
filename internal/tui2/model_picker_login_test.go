package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// DevEco Code takes a login instead of a key: choosing its model while nobody
// is logged in runs the host's login (browser page shown, answer awaited),
// then applies the switch; the options report the login from then on.
func TestModelPickerLogsIntoDevEcoBeforeSwitching(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main", Mode: "auto"}}
	var mu sync.Mutex
	var logins, switches []string
	sh := New(Options{
		App: app, SessionName: "login", Backend: backend,
		ModelOptions: []ModelOption{
			{Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main", KeyStatus: "key ready"},
			{Vendor: "deveco", Endpoint: "cn", Model: "glm-5.3", VendorName: "DevEco Code", EndpointName: "cn",
				KeyStatus: "not logged in: enter to log in", LoginBased: true, LoginNeeded: true},
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			switches = append(switches, vendor+"/"+endpoint+"/"+model)
			mu.Unlock()
			backend.mu.Lock()
			backend.info.Vendor = vendor
			backend.info.Endpoint = endpoint
			backend.info.Model = model
			backend.mu.Unlock()
			return nil
		},
		OnVendorLogin: func(vendor string, onOpen func(url string, openErr error)) (string, error) {
			mu.Lock()
			logins = append(logins, vendor)
			mu.Unlock()
			onOpen("https://example.test/login", nil)
			return "u-1", nil
		},
	})
	startRun(t, app)
	// The status bar's resident segments keep their width, so the 43-column
	// login status needs a terminal wide enough to show it in full.
	resizeSim(t, sim, 120, 30)
	waitText(t, app, sim, "model-a")

	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "Switch model")
	waitForUI(t, app, "picker lists both vendors", func() bool {
		return sh.modelOpen && sh.modelIn != nil && len(sh.modelHits) == 2
	})
	text := waitText(t, app, sim, "not logged in")
	if !strings.Contains(text, "enter to log in") {
		t.Fatalf("picker does not say how to log in:\n%s", text)
	}

	// Choosing the DevEco model runs the login first, then switches to it.
	sim.InjectKeyBytes([]byte("glm"))
	waitForUI(t, app, "filtered to the DevEco model", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Connected to DevEco Code (u-1)")
	waitNoText(t, app, sim, "Switch model")
	// The status names the new model with the login it now has.
	waitText(t, app, sim, "Model: glm-5.3 \u00b7 DevEco Code / cn \u00b7 logged")
	waitForUI(t, app, "login then switch", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(logins) == 1 && logins[0] == "deveco" &&
			len(switches) == 1 && switches[0] == "deveco/cn/glm-5.3" &&
			!sh.vendorLoginBusy && backend.Info().Model == "glm-5.3"
	})
	for _, opt := range sh.modelOptions {
		if opt.Vendor == "deveco" && (opt.LoginNeeded || opt.KeyStatus != "logged in") {
			t.Fatalf("DevEco options not marked logged in: %+v", opt)
		}
	}
}

// A failed login keeps the picker open, switches nothing and lets the user retry.
func TestModelPickerLoginFailureKeepsPickerOpen(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main", Mode: "auto"}}
	var mu sync.Mutex
	switches, attempts := 0, 0
	sh := New(Options{
		App: app, SessionName: "login-fail", Backend: backend,
		ModelOptions: []ModelOption{
			{Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main", KeyStatus: "key ready"},
			{Vendor: "deveco", Endpoint: "cn", Model: "glm-5.3", VendorName: "DevEco Code", EndpointName: "cn", LoginBased: true, LoginNeeded: true},
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			switches++
			mu.Unlock()
			return nil
		},
		OnVendorLogin: func(vendor string, onOpen func(url string, openErr error)) (string, error) {
			mu.Lock()
			attempts++
			mu.Unlock()
			onOpen("https://example.test/login", fmt.Errorf("no browser"))
			return "", fmt.Errorf("boom")
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "model-a")

	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "Switch model")
	waitForUI(t, app, "picker open", func() bool { return sh.modelOpen && len(sh.modelHits) == 2 })
	sim.InjectKeyBytes([]byte("glm"))
	waitForUI(t, app, "filtered to the DevEco model", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Login failed: boom")
	waitForUI(t, app, "picker stays open, nothing switched, login idle, page shown", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if sh.modelOpen && !sh.vendorLoginBusy && switches == 0 && backend.Info().Model == "model-a" {
			for _, e := range sh.entries {
				if e != nil && strings.Contains(e.Text, "https://example.test/login") {
					return true
				}
			}
		}
		return false
	})

	// A second attempt runs the login again.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "second login attempted", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts == 2 && switches == 0
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Switch model")
}

// ctrl+x on a logged-in DevEco entry drops ggcode's login: the entry goes
// back to the login hint and Enter logs in again; a plain x is still typed.
func TestModelPickerLogsOutOfDevEco(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "glm-5.3", Vendor: "deveco", Endpoint: "cn", Mode: "auto"}}
	var mu sync.Mutex
	var logouts []string
	sh := New(Options{
		App: app, SessionName: "logout", Backend: backend,
		ModelOptions: []ModelOption{
			{Vendor: "deveco", Endpoint: "cn", Model: "glm-5.3", VendorName: "DevEco Code", EndpointName: "cn",
				KeyStatus: "logged in", LoginBased: true},
			{Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main", KeyStatus: "key ready"},
		},
		OnVendorLogout: func(vendor string) (bool, error) {
			mu.Lock()
			logouts = append(logouts, vendor)
			mu.Unlock()
			return false, nil
		},
		OnVendorLogin: func(vendor string, onOpen func(url string, openErr error)) (string, error) {
			onOpen("https://example.test/login", nil)
			return "u-1", nil
		},
		OnModelSwitch: func(vendor, endpoint, model string) error { return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "glm-5.3")

	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "Switch model")
	waitForUI(t, app, "picker open on the logged-in entry", func() bool {
		return sh.modelOpen && sh.modelIn != nil && len(sh.modelHits) == 2 && sh.modelSel.SelectedIndex() == 0
	})
	waitText(t, app, sim, "ctrl+x logs out")

	// A plain x goes into the filter; only the chord logs out.
	sim.InjectKeyBytes([]byte("x"))
	waitForUI(t, app, "x typed into the filter", func() bool { return sh.modelIn.Value() == "x" })
	sim.InjectKey(tcell.KeyBackspace, 0, 0)
	waitForUI(t, app, "filter cleared", func() bool { return sh.modelIn.Value() == "" })
	mu.Lock()
	typed := len(logouts)
	mu.Unlock()
	if typed != 0 {
		t.Fatalf("typing x logged out %d time(s)", typed)
	}

	sim.InjectKey(tcell.KeyCtrlX, 0, 0)
	waitText(t, app, sim, "Logged out of DevEco Code")
	waitForUI(t, app, "entry back to the login hint, picker open", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(logouts) != 1 || logouts[0] != "deveco" || !sh.modelOpen {
			return false
		}
		for _, opt := range sh.modelOptions {
			if opt.Vendor == "deveco" && (!opt.LoginNeeded || opt.KeyStatus != "not logged in: enter to log in") {
				return false
			}
		}
		return true
	})
	waitText(t, app, sim, "enter logs in")

	// Enter on the same entry logs in again and switches.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Connected to DevEco Code (u-1)")
	waitForUI(t, app, "logged in again", func() bool {
		for _, opt := range sh.modelOptions {
			if opt.Vendor == "deveco" && (opt.LoginNeeded || opt.KeyStatus != "logged in") {
				return false
			}
		}
		return !sh.vendorLoginBusy
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
}

// When another login of the vendor keeps working (the CLI's), the logout says
// so and the entry stays logged in; a failed logout changes nothing.
func TestModelPickerLogoutKeepsWhatRemainsAndReportsFailures(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "glm-5.3", Vendor: "deveco", Endpoint: "cn", Mode: "auto"}}
	calls := 0
	fail := false
	sh := New(Options{
		App: app, SessionName: "logout-remains", Backend: backend,
		ModelOptions: []ModelOption{
			{Vendor: "deveco", Endpoint: "cn", Model: "glm-5.3", VendorName: "DevEco Code", EndpointName: "cn",
				KeyStatus: "logged in", LoginBased: true},
		},
		OnVendorLogout: func(vendor string) (bool, error) {
			calls++
			if fail {
				return false, fmt.Errorf("boom")
			}
			return true, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "glm-5.3")
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitText(t, app, sim, "ctrl+x logs out")

	sim.InjectKey(tcell.KeyCtrlX, 0, 0)
	waitText(t, app, sim, "another login remains")
	waitForUI(t, app, "still logged in", func() bool {
		return calls == 1 && sh.modelOpen && !sh.modelOptions[0].LoginNeeded && sh.modelOptions[0].KeyStatus == "logged in"
	})

	fail = true
	sim.InjectKey(tcell.KeyCtrlX, 0, 0)
	waitText(t, app, sim, "Logout failed: boom")
	waitForUI(t, app, "failed logout leaves the entry alone", func() bool {
		return calls == 2 && sh.modelOpen && !sh.modelOptions[0].LoginNeeded && sh.modelOptions[0].KeyStatus == "logged in"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Switch model")
}

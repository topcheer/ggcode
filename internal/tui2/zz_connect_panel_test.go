package tui2

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// connectTestInfos is the host snapshot the panel tests render: one row per
// key status, a vendor-scoped key, an oauth vendor, the active row and a
// non-deletable built-in.
func connectTestInfos() []ConnectInfo {
	return []ConnectInfo{
		{Vendor: "openai", VendorName: "OpenAI", Endpoint: "default", EndpointName: "Default", Protocol: "openai", BaseURL: "https://api.openai.com/v1",
			KeyStatus: "key ready", KeyEnvVar: "OPENAI_DEFAULT_API_KEY", Models: []string{"gpt-a", "gpt-b", "gpt-c"}, ContextWindow: 128000, MaxTokens: 0,
			Active: true, SupportsDiscovery: true, Deletable: true},
		{Vendor: "relay", VendorName: "My relay", Endpoint: "eu", EndpointName: "EU", Protocol: "openai", BaseURL: "https://eu.relay.test/v1",
			KeyStatus: "vendor key", KeyEnvVar: "RELAY_API_KEY", SupportsDiscovery: true, Deletable: true},
		{Vendor: "relay", Endpoint: "us", EndpointName: "US", Protocol: "anthropic", BaseURL: "https://us.relay.test",
			KeyStatus: "key missing", SupportsDiscovery: true, Deletable: true},
		{Vendor: "copilot", VendorName: "GitHub Copilot", Protocol: "copilot", KeyStatus: "oauth", Deletable: false, SupportsDiscovery: true},
		{Vendor: "deveco", VendorName: "DevEco", Protocol: "anthropic", KeyStatus: "connected", Models: []string{"pirs"}, Deletable: false},
		{Vendor: "broken", VendorName: "Broken", Endpoint: "default", Protocol: "openai", BaseURL: "https://broken.test/v1",
			KeyStatus: "not connected", Deletable: true},
	}
}

// connectTestShell is a /connect panel over connectTestInfos with recording
// callbacks; the list has focus so the single-key actions fire.
func connectTestShell(t *testing.T, language string, infos []ConnectInfo) (*Shell, tcell.SimulationScreen, *opentui.App, *connectTestState) {
	t.Helper()
	st := &connectTestState{}
	sim := newSim(t, 120, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "connect", Backend: &fakeBackend{info: SessionInfo{Vendor: "openai", Endpoint: "default", Model: "gpt-a", Mode: "supervised"}},
		ModelOptions: []ModelOption{{Vendor: "openai", Endpoint: "default", Model: "gpt-a"}},
		ConnectProvider: func() []ConnectInfo {
			st.mu.Lock()
			defer st.mu.Unlock()
			return append([]ConnectInfo(nil), st.infos...)
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.switches = append(st.switches, vendor+"/"+endpoint+"/"+model)
			return nil
		},
		OnConnectSave: func(in ConnectConfigInfo) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.saves = append(st.saves, in)
			if st.saveErr != nil {
				return st.saveErr
			}
			return nil
		},
		OnConnectDelete: func(kind, vendor, endpoint string) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.deletes = append(st.deletes, kind+":"+vendor+":"+endpoint)
			if st.deleteErr != nil {
				return st.deleteErr
			}
			kept := st.infos[:0]
			for _, info := range st.infos {
				if info.Vendor == vendor && (kind == "vendor" || info.Endpoint == endpoint) {
					continue
				}
				kept = append(kept, info)
			}
			st.infos = kept
			return nil
		},
		OnConnectDiscover: func(vendor, endpoint string) (func() ([]string, error), error) {
			st.mu.Lock()
			st.discoveries = append(st.discoveries, vendor+"/"+endpoint)
			err := st.discoverErr
			var models []string
			if err == nil {
				models = []string{"m-1", "m-2", "m-3"}
			}
			st.mu.Unlock()
			// The listing runs off the UI thread; a configured error surfaces
			// from it so the goroutine -> UI error path stays covered.
			return func() ([]string, error) { return models, err }, nil
		},
		OnConnectDiscovered: func(vendor, endpoint string, models []string) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			// The host persists the discovered list; the panel must re-read it.
			for i := range st.infos {
				if st.infos[i].Vendor == vendor && st.infos[i].Endpoint == endpoint {
					st.infos[i].Models = append([]string(nil), models...)
				}
			}
			return nil
		},
	})
	st.infos = append([]ConnectInfo(nil), infos...)
	if len(st.infos) == 0 {
		st.infos = connectTestInfos()
	}
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "connect")
	// Open through the composer like a user does: the shell's Open* methods
	// push layers and must run on the UI goroutine (race detector).
	typeAndEnter(sim, "/connect")
	waitForUI(t, app, "connect panel listed", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return sh.connectPanel != nil && sh.connectPanel.sel != nil && len(sh.connectPanel.sel.Items) == len(st.infos)
	})
	uiEval(t, app, func() bool { app.Focus(sh.connectPanel.sel.Node); return true })
	return sh, sim, app, st
}

type connectTestState struct {
	mu          sync.Mutex
	infos       []ConnectInfo
	switches    []string
	saves       []ConnectConfigInfo
	deletes     []string
	discoveries []string
	saveErr     error
	deleteErr   error
	discoverErr error
}

// Table over the statuses: the glyph and the translated description of a row
// in English and Chinese. The status string is the only key-related text and
// is always translated by the shell.
func TestConnectPanelStatusGlyphAndDescription(t *testing.T) {
	cases := []struct {
		status, glyph, en, zh string
	}{
		{"key ready", "\u25cf", "key ready", "密钥就绪"},
		{"vendor key", "\u25cf", "vendor key", "使用服务商密钥"},
		{"key missing", "\u25cb", "key missing", "密钥缺失"},
		{"oauth", "\u25cf", "oauth", "OAuth 登录"},
		{"connected", "\u25cf", "connected", "已连接"},
		// The host emits "logged in" for a login-based vendor (DevEco): a
		// logged-in row must read filled (#6222 review).
		{"logged in", "\u25cf", "logged in", "已登录"},
		{"not logged in: enter to log in", "\u25cb", "not logged in: enter to log in", "未登录：回车登录（打开浏览器）"},
		{"not connected", "\u25cb", "not connected", "未连接"},
	}
	en := &Shell{}
	zh := &Shell{}
	zh.SetLanguage("zh")
	for _, tc := range cases {
		info := ConnectInfo{Vendor: "v", Endpoint: "e", Protocol: "openai", KeyStatus: tc.status, Models: []string{"a", "b"}}
		if got := connectGlyph(tc.status); got != tc.glyph {
			t.Errorf("glyph(%q) = %q, want %q", tc.status, got, tc.glyph)
		}
		enItem := en.connectItem(info)
		if !strings.Contains(enItem.Description, tc.en) || !strings.HasPrefix(enItem.Label, tc.glyph) {
			t.Errorf("en row for %q = %+v, want description with %q", tc.status, enItem, tc.en)
		}
		if en.connectItem(info).Description != "openai \u00b7 "+tc.en+" \u00b7 2 models" {
			t.Errorf("en description for %q = %q", tc.status, en.connectItem(info).Description)
		}
		zhItem := zh.connectItem(info)
		if !strings.Contains(zhItem.Description, tc.zh) {
			t.Errorf("zh row for %q = %+v, want description with %q", tc.status, zhItem, tc.zh)
		}
	}
	// Active marker and the no-models wording.
	active := ConnectInfo{Vendor: "v", Endpoint: "e", Protocol: "openai", KeyStatus: "key ready", Active: true}
	if got := en.connectItem(active).Description; got != "openai \u00b7 key ready \u00b7 no models \u00b7 (current)" {
		t.Fatalf("active row description = %q", got)
	}
	if got := zh.connectItem(active).Description; got != "openai \u00b7 密钥就绪 \u00b7 无模型 \u00b7 （当前）" {
		t.Fatalf("zh active row description = %q", got)
	}
	// A vendor-without-endpoint row (the host may emit it) reads "(no endpoint)".
	noEp := en.connectItem(ConnectInfo{Vendor: "copilot", KeyStatus: "oauth"})
	if noEp.Label != "\u25cf copilot / (no endpoint)" || noEp.ID != connectRowID("copilot", "") {
		t.Fatalf("no-endpoint row = %+v", noEp)
	}
}

// The detail pane carries vendor, endpoint, protocol, base URL, the auth status
// with the env var NAME, the first eight models and the limits.
func TestConnectPanelDetailMarkdown(t *testing.T) {
	sh := &Shell{}
	models := make([]string, 10)
	for i := range models {
		models[i] = "model-" + string(rune('a'+i))
	}
	info := ConnectInfo{Vendor: "openai", Endpoint: "default", EndpointName: "Default", Protocol: "openai", BaseURL: "https://api.openai.com/v1",
		KeyStatus: "key ready", KeyEnvVar: "OPENAI_DEFAULT_API_KEY", Models: models, ContextWindow: 200000, MaxTokens: 32000, Active: true}
	got := sh.connectDetail(info)
	for _, want := range []string{"**Vendor**: openai", "**Endpoint**: default (Default)", "**Protocol**: openai",
		"**Base URL**: https://api.openai.com/v1", "**Auth**: key ready \u00b7 env OPENAI_DEFAULT_API_KEY",
		"**Models**: 10 configured: model-a, model-b, model-c, model-d, model-e, model-f, model-g, model-h \u00b7 ...",
		"**Limits**: context window 200000 \u00b7 max tokens 32000 \u00b7 0 = relay default", "**Active selection**: (current)"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "model-j") {
		t.Fatalf("detail lists more than the first 8 models:\n%s", got)
	}
	empty := sh.connectDetail(ConnectInfo{Vendor: "v", KeyStatus: "key missing"})
	for _, want := range []string{"**Endpoint**: (no endpoint)", "**Protocol**: (not set)", "**Models**: none", "context window 0 \u00b7 max tokens 0"} {
		if !strings.Contains(empty, want) {
			t.Errorf("empty detail missing %q:\n%s", want, empty)
		}
	}
	// The filter haystack covers ids, display names, protocol, base URL and models.
	hay := connectHaystack(info)
	for _, want := range []string{"openai", "default", "api.openai.com", "model-a", "openai"} {
		if !strings.Contains(hay, want) {
			t.Errorf("haystack missing %q: %q", want, hay)
		}
	}
}

// The page opens from the shell (slash dispatch is pinned by the registration
// tests); the filter narrows across vendor, endpoint, base URL and models.
func TestConnectPanelOpensAndFilters(t *testing.T) {
	sh, sim, app, _ := connectTestShell(t, "", nil)
	waitText(t, app, sim, "Connections")
	waitText(t, app, sim, "openai / default")
	waitText(t, app, sim, "relay / eu")
	waitText(t, app, sim, "copilot / (no endpoint)")
	// Detail of the selected row.
	waitText(t, app, sim, "OPENAI_DEFAULT_API_KEY")

	// Typing into the filter (the list is focused by default for the key tests).
	// Wait for the filter's full value: pasted text can arrive in chunks and a
	// partial chunk already narrows the list to the same row.
	uiEval(t, app, func() bool { app.Focus(sh.connectPanel.filter.Node); return true })
	sim.InjectKeyBytes([]byte("eu.relay"))
	waitForUI(t, app, "filter narrowed to the base URL match", func() bool {
		return sh.connectPanel.query() == "eu.relay" && len(sh.connectPanel.sel.Items) == 1
	})
	screen := uiText(t, app, sim)
	if !strings.Contains(screen, "relay / eu") || strings.Contains(screen, "openai / default") {
		t.Fatalf("filtered list wrong:\n%s", screen)
	}
	// A model id matches its own row.
	uiEval(t, app, func() bool {
		sh.connectPanel.filter.SetValue("")
		sh.connectPanel.applyFilter("", false)
		return true
	})
	waitForUI(t, app, "filter reset to the full list", func() bool { return len(sh.connectPanel.sel.Items) == len(connectTestInfos()) })
	sim.InjectKeyBytes([]byte("gpt-a"))
	waitForUI(t, app, "model id matches", func() bool {
		return sh.connectPanel.query() == "gpt-a" && len(sh.connectPanel.sel.Items) == 1 &&
			sh.connectPanel.sel.Items[0].ID == connectRowID("openai", "default")
	})
	// The footer actions are present.
	for _, want := range []string{"New vendor", "New endpoint", "Edit key", "Discover models"} {
		if sh.connectPanel.actionButton(want) == nil {
			t.Fatalf("footer action %q missing", want)
		}
	}
}

// Without a ConnectProvider the page reports unavailability instead of opening.
func TestConnectPanelUnavailableWithoutProvider(t *testing.T) {
	sim := newSim(t, 100, 26)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "connect-none", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.OpenConnect(); return true })
	waitForUI(t, app, "unavailable toast", func() bool {
		return len(sh.toastHistorySnapshot()) == 1 && sh.toastHistorySnapshot()[0].Message == "Connections are not available here"
	})
	if sh.connectPanel != nil {
		t.Fatal("panel opened without a provider")
	}
}

// d / D ask before deleting; nothing is deleted until the confirm button.
func TestConnectPanelDeleteRequiresConfirm(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForUI(t, app, "delete confirmation open", func() bool { return sh.connectConfirm != nil })
	if got := st.deletesSnapshot(); len(got) != 0 {
		t.Fatalf("endpoint deleted before confirm: %v", got)
	}
	if screen := uiText(t, app, sim); !strings.Contains(screen, "Remove endpoint") || !strings.Contains(screen, "relay / eu") {
		t.Fatalf("confirmation body wrong:\n%s", screen)
	}
	// Esc cancels: still nothing deleted.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "confirmation closed", func() bool { return sh.connectConfirm == nil })
	waitForUI(t, app, "panel reopened", func() bool { return sh.connectPanel != nil })
	if got := st.deletesSnapshot(); len(got) != 0 {
		t.Fatalf("Esc on the confirmation deleted something: %v", got)
	}

	// d + confirm calls OnConnectDelete("endpoint", v, e) exactly once.
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForUI(t, app, "delete confirmation reopen", func() bool { return sh.connectConfirm != nil })
	clickIMConfirm(t, app, sh.connectConfirm, "connect.delete.confirm")
	waitForUI(t, app, "endpoint deleted", func() bool { return len(st.deletesSnapshot()) == 1 })
	if got := st.deletesSnapshot()[0]; got != "endpoint:relay:eu" {
		t.Fatalf("delete call = %q", got)
	}
	waitForUI(t, app, "toast after delete", func() bool { return connectLastToast(sh) == "Deleted relay / eu" })

	// D deletes the whole vendor with endpoint "".
	selectRow(t, app, sh, "broken", "default")
	sim.InjectKey(tcell.KeyRune, 'D', 0)
	waitForUI(t, app, "vendor confirmation open", func() bool { return sh.connectConfirm != nil })
	clickIMConfirm(t, app, sh.connectConfirm, "connect.delete.confirm")
	waitForUI(t, app, "vendor deleted", func() bool { return len(st.deletesSnapshot()) == 2 })
	if got := st.deletesSnapshot()[1]; got != "vendor:broken:" {
		t.Fatalf("vendor delete call = %q", got)
	}
	waitNoText(t, app, sim, "broken / default")

	// A built-in / login vendor (Deletable false) is refused with a toast.
	selectRow(t, app, sh, "copilot", "")
	sim.InjectKey(tcell.KeyRune, 'D', 0)
	waitForUI(t, app, "refusal toast", func() bool {
		return connectLastToast(sh) == "This vendor is built in or login based and cannot be deleted here"
	})
	if got := st.deletesSnapshot(); len(got) != 2 || sh.connectConfirm != nil {
		t.Fatalf("built-in vendor deletion was not refused: %v confirm=%v", got, sh.connectConfirm)
	}
}

// #6222 review (D5-2): a host refusal is a *ConnectRefusal and the panel
// shows its reason verbatim - the "/model" hint must reach the screen. A plain
// host error keeps the provider mapping with the raw tail dropped (a relay may
// echo a key), as before.
func TestConnectPanelDeleteRefusalShowsTheReason(t *testing.T) {
	sh, sim, app, _ := connectTestShell(t, "", nil)
	uiEval(t, app, func() bool {
		sh.opts.OnConnectDelete = func(kind, vendor, endpoint string) error {
			return &ConnectRefusal{Reason: vendor + "/" + endpoint + " is the endpoint of the current session - switch with /model first"}
		}
		return true
	})
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForUI(t, app, "delete confirmation open", func() bool { return sh.connectConfirm != nil })
	clickIMConfirm(t, app, sh.connectConfirm, "connect.delete.confirm")
	want := "Delete failed: relay/eu is the endpoint of the current session - switch with /model first"
	waitForUI(t, app, "refusal toast carries the reason", func() bool { return connectLastToast(sh) == want })
	// A plain error still goes through the provider mapping, raw tail dropped.
	uiEval(t, app, func() bool {
		sh.opts.OnConnectDelete = func(kind, vendor, endpoint string) error {
			return errors.New(`GET https://relay.test/models: status 401: {"error":"bad key sk-sentinel-123"}`)
		}
		sh.OpenConnect()
		return true
	})
	waitForUI(t, app, "panel reopened", func() bool { return sh.connectPanel != nil && len(sh.connectPanel.sel.Items) > 0 })
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForUI(t, app, "delete confirmation reopen", func() bool { return sh.connectConfirm != nil })
	clickIMConfirm(t, app, sh.connectConfirm, "connect.delete.confirm")
	waitForUI(t, app, "mapped toast without the raw tail", func() bool { return connectLastToast(sh) == "Delete failed: Request failed. Please retry shortly" })
}

// enter activates the row through OnModelSwitch with the row's first model (or
// "" when the endpoint has no models).
func TestConnectPanelEnterActivatesThroughOnModelSwitch(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	selectRow(t, app, sh, "openai", "default")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "switched with the first model", func() bool {
		got := st.switchesSnapshot()
		return len(got) == 1 && got[0] == "openai/default/gpt-a"
	})
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "switched with an empty model", func() bool {
		got := st.switchesSnapshot()
		return len(got) == 2 && got[1] == "relay/eu/"
	})
}

// r runs discovery off the UI thread and toasts the count; the error path shows
// userFacingError text, never the raw error (a sentinel key inside the raw
// error must not appear anywhere rendered).
func TestConnectPanelDiscoverCountsAndRedactsErrors(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	selectRow(t, app, sh, "relay", "us")
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "discovery called", func() bool { return len(st.discoveriesSnapshot()) == 1 })
	if got := st.discoveriesSnapshot()[0]; got != "relay/us" {
		t.Fatalf("discover call = %q", got)
	}
	// The UI kept answering while discovery ran: the toast is recorded once the
	// goroutine hands its result back through s.ui.
	waitForUI(t, app, "discovery toast", func() bool { return connectLastToast(sh) == "Discovered 3 models \u00b7 relay / us" })
	waitForUI(t, app, "panel refreshed with the discovered models", func() bool {
		return sh.connectPanel != nil && strings.Contains(sh.connectPanel.sel.Items[2].Description, "3 models")
	})
	waitText(t, app, sim, "3 configured: m-1")

	// Error path: the raw error carries a sentinel key; the toast is the
	// user-facing (friendly) text and the sentinel appears nowhere rendered -
	// not even the redactor-recognisable tail, because the page drops the raw
	// error entirely.
	st.setDiscoverErr(errors.New(`GET https://us.relay.test/models: status 401: {"error":"bad key sk-sentinel-123"}`))
	selectRow(t, app, sh, "relay", "us")
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "second discovery called", func() bool { return len(st.discoveriesSnapshot()) == 2 })
	waitForUI(t, app, "failure toast", func() bool { return connectLastToast(sh) == "Discovery failed: Request failed. Please retry shortly" })
	toast := connectLastToast(sh)
	screen := uiText(t, app, sim)
	hint, status := uiEval(t, app, func() string { return sh.connectPanel.hint.Value }), uiEval(t, app, func() string { return sh.statusText.Value })
	for _, rendered := range []string{toast, screen, hint, status} {
		if strings.Contains(rendered, "sk-sentinel-123") || strings.Contains(rendered, "Raw error") {
			t.Fatalf("raw discovery error leaked into rendered text: %q", rendered)
		}
	}
	// An unsupported endpoint is refused with a toast. (A second press while a
	// discovery is in flight is pinned by TestConnectPanelDiscoveryPersistsOnTheUIGoroutine.)
	selectRow(t, app, sh, "deveco", "")
	uiEval(t, app, func() bool { return sh.connectPanel.cfg.OnKey(sh.connectPanel, keyRune('r')) })
	waitForUI(t, app, "unsupported toast", func() bool {
		return connectLastToast(sh) == "This endpoint does not support model discovery"
	})
}

// #6222 review (D5-3): "logged in" - what the host emits for a DevEco login -
// is a credential: filled glyph, and the key form offers to keep it.
func TestConnectGlyphFilledForLoggedIn(t *testing.T) {
	info := ConnectInfo{Vendor: "deveco", VendorName: "DevEco", Protocol: "anthropic", KeyStatus: "logged in", Deletable: false}
	if got := connectGlyph(info.KeyStatus); got != "\u25cf" {
		t.Fatalf("glyph for a logged-in row = %q, want filled", got)
	}
	if !connectHasKey(info) {
		t.Fatal("a logged-in row must count as having a credential (connectHasKey)")
	}
	item := (&Shell{}).connectItem(info)
	if !strings.HasPrefix(item.Label, "\u25cf deveco") || !strings.Contains(item.Description, "logged in") {
		t.Fatalf("logged-in row = %+v, want the filled glyph and the status", item)
	}
	req := (&Shell{}).connectFormRequestFor(info, 'k', []ConnectInfo{info})
	if !req.hasKey || req.keyEnvVar != "" {
		t.Fatalf("key form request for a logged-in row = %+v, want hasKey and no env var", req)
	}
	if connectHasKey(ConnectInfo{KeyStatus: "not logged in: enter to log in"}) {
		t.Fatal("a not-logged-in row must not count as having a credential")
	}
}

// #6222 review (D5-1): the host's config has no lock, so the panel lets the
// host touch it on the UI goroutine only - OnConnectDiscover resolves here,
// the returned listing runs on the discovery goroutine, OnConnectDiscovered
// persists back here through s.ui. The persist's goroutine is checked
// deterministically: the UI loop is single-threaded, so a post made from
// inside the callback can only run once the callback returns - a post that
// completes while the callback waits proves it is on another goroutine. (The
// race itself is pinned under -race on the real host in cmd/ggcode; here the
// live UI's allocation churn and the discovery goroutine's libc calls create
// happens-before edges that hide it from the race detector.) A key rotate
// during the window is driven through the real form, and the second press
// while in flight is pinned.
func TestConnectPanelDiscoveryPersistsOnTheUIGoroutine(t *testing.T) {
	sh, sim, app, _ := connectTestShell(t, "", nil)
	var onUI bool
	var persisted []string
	saved := make(chan string, 1)
	uiEval(t, app, func() bool {
		sh.opts.OnConnectDiscover = func(vendor, endpoint string) (func() ([]string, error), error) {
			return func() ([]string, error) {
				time.Sleep(1500 * time.Millisecond) // the network window
				return []string{"m-1", "m-2"}, nil
			}, nil
		}
		sh.opts.OnConnectDiscovered = func(vendor, endpoint string, models []string) error {
			posted := make(chan struct{})
			app.Post(func() { close(posted) })
			select {
			case <-posted:
				onUI = false
			case <-time.After(1500 * time.Millisecond):
				onUI = true
			}
			persisted = append([]string(nil), models...)
			return nil
		}
		sh.opts.OnConnectSave = func(in ConnectConfigInfo) error {
			saved <- in.APIKey
			return nil
		}
		return true
	})
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "discovering", func() bool { return sh.connectDiscoverBusy })
	// A second press while in flight is refused.
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "second press refused", func() bool { return connectLastToast(sh) == "Discovery already in progress" })
	// A key rotate during the window, on the UI goroutine (k -> typed -> save).
	sim.InjectKey(tcell.KeyRune, 'k', 0)
	waitForUI(t, app, "key form", func() bool { return sh.connectForm != nil && sh.connectForm.apiKey != nil })
	uiEval(t, app, func() bool { app.Focus(sh.connectForm.apiKey.Node); return true })
	sim.InjectKeyBytes([]byte("sk-rotated-KEY"))
	waitForUI(t, app, "typed", func() bool { return sh.connectForm.apiKey.Value() == "sk-rotated-KEY" })
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	select {
	case got := <-saved:
		if got != "sk-rotated-KEY" {
			t.Fatalf("save carried %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the key rotate never reached the host")
	}
	if !uiEval(t, app, func() bool { return sh.connectDiscoverBusy }) {
		t.Fatal("the save must land inside the discovery window (the listing still parked)")
	}
	// The discovery completes and persists after the save.
	waitForUI(t, app, "persisted", func() bool { return persisted != nil })
	waitForUI(t, app, "discovery toast", func() bool { return connectLastToast(sh) == "Discovered 2 models \u00b7 relay / eu" })
	if busy := uiEval(t, app, func() bool { return sh.connectDiscoverBusy }); busy {
		t.Fatal("discovery still marked busy after its result")
	}
	if got := uiEval(t, app, func() []string { return persisted }); strings.Join(got, ",") != "m-1,m-2" {
		t.Fatalf("persisted models = %q", got)
	}
	if !uiEval(t, app, func() bool { return onUI }) {
		t.Fatal("OnConnectDiscovered ran off the UI goroutine: a persist there races a UI-goroutine save (#6222 review)")
	}
}

// The single-key actions only fire when the filter is not focused: typing "k"
// into the filter must filter, not open the key form.
func TestConnectPanelKeysIgnoredWhileFilterFocused(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	uiEval(t, app, func() bool { app.Focus(sh.connectPanel.filter.Node); return true })
	sim.InjectKeyBytes([]byte("k"))
	waitForUI(t, app, "filter took the key", func() bool { return sh.connectPanel.query() == "k" })
	if sh.connectForm != nil || len(st.savesSnapshot()) != 0 {
		t.Fatal("typing k in the filter opened the key form")
	}
}

// The edit keys open the form for the selected row with the row's values; the
// form tests cover the form itself.
func TestConnectPanelEditKeysOpenTheRightForm(t *testing.T) {
	sh, _, app, _ := connectTestShell(t, "", nil)
	cases := []struct {
		key   rune
		mode  string
		title string
	}{
		{'k', connectModeKey, "Endpoint key"},
		{'K', connectModeKey, "Vendor key"},
		{'b', connectModeURL, "Base URL and protocol"},
		{'l', connectModeLimits, "Limits"},
		{'m', connectModeModels, "Models"},
		{'e', connectModeEndpoint, "New endpoint"},
		{'n', connectModeVendor, "New vendor"},
	}
	for _, tc := range cases {
		selectRow(t, app, sh, "openai", "default")
		uiEval(t, app, func() bool { return sh.connectPanel.cfg.OnKey(sh.connectPanel, keyRune(tc.key)) })
		waitForUI(t, app, string(tc.key)+" opened the form", func() bool { return sh.connectForm != nil })
		mode, title := uiEval(t, app, func() string { return sh.connectForm.req.mode }), uiEval(t, app, func() string { return sh.connectForm.dlg.Title.Value })
		if mode != tc.mode || title != tc.title {
			t.Fatalf("key %q opened mode %q / title %q, want %q / %q", string(tc.key), mode, title, tc.mode, tc.title)
		}
		uiEval(t, app, func() bool { sh.connectForm.dlg.Close(); return true })
		waitForUI(t, app, "form closed", func() bool { return sh.connectForm == nil })
		waitForUI(t, app, "panel back", func() bool { return sh.connectPanel != nil })
	}
}

// zh: every fixed string of the page has a zh entry and the panel renders the
// translated status / title (CJK rows are read from the widgets, not the
// screen, which interleaves stray glyphs between double-width cells).
func TestConnectPanelZhStrings(t *testing.T) {
	for _, key := range connectPanelStrings {
		sh := &Shell{}
		sh.SetLanguage("zh")
		if got := sh.trUI(key); got == key {
			t.Errorf("zh translation missing for %q", key)
		}
	}
	sh, _, app, _ := connectTestShell(t, "zh", nil)
	if got := uiEval(t, app, func() string { return sh.connectPanel.dlg.Title.Value }); got != "连接" {
		t.Fatalf("zh title = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.connectPanel.sel.Items[0].Description }); got != "openai · 密钥就绪 · 3 个模型 · （当前）" {
		t.Fatalf("zh row description = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.connectPanel.hint.Value }); !strings.HasPrefix(got, "6 个连接 · Tab 列表 · 回车启用") {
		t.Fatalf("zh hint = %q", got)
	}
}

// connectPanelStrings is every fixed string the list panel passes through trUI.
// "Base URL" is left out: its zh translation is deliberately the same string.
var connectPanelStrings = []string{
	"Connections", "Endpoints", "Filter vendors, endpoints or models\u2026", "Connections are not available here",
	"(no endpoint)", "(no protocol)", "no models", "%d models", "(current)", "Vendor", "Endpoint", "Protocol",
	"Auth", "env", "Models", "Limits", "context window %d \u00b7 max tokens %d", "0 = relay default", "Active selection",
	"(not set)", "none", "%d configured", "...", "no matching connections", "n new vendor", "esc close", "connections",
	"enter activate", "k key", "b url", "l limits", "m models", "r discover", "n new", "e endpoint", "d delete",
	"New vendor", "New endpoint", "Edit key", "Discover models", "Model switching is unavailable in this session",
	"Run in progress \u00b7 esc to cancel", "Switch failed: %s", "Switched to %s", "This vendor is built in or login based and cannot be deleted here",
	"This vendor has no endpoint to delete", "Model discovery is unavailable in this session",
	"This endpoint does not support model discovery", "Discovery already in progress", "Discovering models",
	"Discovery failed", "Discovered %d models", "Delete vendor", "Delete endpoint", "Remove vendor",
	"and every endpoint and key under it", "Remove endpoint", "and its key", "Deleting is unavailable in this session",
	"Delete failed: %s", "Deleted %s",
}

// selectRow moves the panel selection to the vendor/endpoint row and focuses
// the list (a reopened panel starts on its filter, where single keys are text).
func selectRow(t *testing.T, app *opentui.App, sh *Shell, vendor, endpoint string) {
	t.Helper()
	uiEval(t, app, func() bool {
		sh.connectPanel.selectByID(connectRowID(vendor, endpoint))
		app.Focus(sh.connectPanel.sel.Node)
		return true
	})
}

// keyRune builds a plain (no modifier) rune key event for OnKey dispatch.
func keyRune(r rune) *core.KeyEvent {
	return &core.KeyEvent{Key: core.KeyRune, Rune: r}
}

func connectLastToast(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

func (st *connectTestState) deletesSnapshot() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.deletes...)
}

func (st *connectTestState) switchesSnapshot() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.switches...)
}

func (st *connectTestState) discoveriesSnapshot() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.discoveries...)
}

func (st *connectTestState) savesSnapshot() []ConnectConfigInfo {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]ConnectConfigInfo(nil), st.saves...)
}

func (st *connectTestState) setDiscoverErr(err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.discoverErr = err
}

// D7 (#6232 A8b-1): the host's refusal sentence renders in the interface
// language - the ConnectRefusal carries the catalog key and its args - instead
// of "删除失败：<English>". With Key empty the Reason is shown as written (the
// pre-A8b contract non-UI callers still get from Error()).
func TestConnectDeleteRefusalLocalizedZh(t *testing.T) {
	sh, sim, app, _ := connectTestShell(t, "zh", nil)
	const key = "%s/%s is the endpoint of the current session - switch with /model first"
	uiEval(t, app, func() bool {
		sh.opts.OnConnectDelete = func(kind, vendor, endpoint string) error {
			return &ConnectRefusal{
				Reason: fmt.Sprintf(key, vendor, endpoint),
				Key:    key,
				Args:   []any{vendor, endpoint},
			}
		}
		return true
	})
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForUI(t, app, "delete confirmation open", func() bool { return sh.connectConfirm != nil })
	clickIMConfirm(t, app, sh.connectConfirm, "connect.delete.confirm")
	want := "删除失败：relay/eu 是当前会话的端点，请先用 /model 切换"
	waitForUI(t, app, "zh refusal toast", func() bool { return connectLastToast(sh) == want })
	if strings.Contains(connectLastToast(sh), "switch with /model first") {
		t.Fatalf("the refusal stayed English: %q", connectLastToast(sh))
	}

	// Key empty: the Reason is shown verbatim, still redacted.
	uiEval(t, app, func() bool {
		sh.opts.OnConnectDelete = func(kind, vendor, endpoint string) error {
			return &ConnectRefusal{Reason: vendor + "/" + endpoint + " is the active endpoint - switch with /model first"}
		}
		sh.OpenConnect()
		return true
	})
	waitForUI(t, app, "panel reopened", func() bool { return sh.connectPanel != nil && len(sh.connectPanel.sel.Items) > 0 })
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForUI(t, app, "delete confirmation reopen", func() bool { return sh.connectConfirm != nil })
	clickIMConfirm(t, app, sh.connectConfirm, "connect.delete.confirm")
	waitForUI(t, app, "verbatim refusal with the translated prefix", func() bool {
		return connectLastToast(sh) == "删除失败：relay/eu is the active endpoint - switch with /model first"
	})
}

// connectHostSentences are the seven non-refusal sentences the host hands the
// page as ConnectRefusal keys (L2b e1, cmd/ggcode/tui_connect.go hostSentence)
// with sample args.
var connectHostSentences = []struct {
	key  string
	args []any
}{
	{"config unavailable", nil},
	{"vendor and endpoint names are required", nil},
	{"vendor %s added, but writing the config failed: %s", []any{"newco", "config file path is empty"}},
	{"key saved, but the live provider could not be refreshed: %s", []any{"no api key configured"}},
	{"vendor %s is not configured", []any{"fakeco"}},
	{"endpoint %s is not configured for vendor %s", []any{"eu", "fakeco"}},
	{"endpoint %s has no base_url configured", []any{"eu"}},
}

// L2b e1 (#6252): the host's non-refusal sentences (a config that could not be
// written, a live provider that could not be refreshed, a vendor / endpoint
// that is not configured) are catalog keys like the refusals, so every path
// that shows a host error - the form's error line, the delete and discovery
// toasts - renders them in the interface language instead of
// "<op> failed: <English>". connectSafeError is the one funnel, pinned here
// in zh and fr; the discovery path is driven end to end in zh. (The host
// side - each site returning the key - is pinned in cmd/ggcode,
// TestConnectHostSentencesCarryCatalogKeys.)
func TestConnectHostSentencesLocalizedZh(t *testing.T) {
	for _, lang := range []string{"zh", "fr"} {
		sh, _, _, _ := connectTestShell(t, lang, nil)
		for _, tc := range connectHostSentences {
			refusal := &ConnectRefusal{Reason: fmt.Sprintf(tc.key, tc.args...), Key: tc.key, Args: tc.args}
			want := fmt.Sprintf(sh.trUI(tc.key), tc.args...)
			if want == refusal.Reason {
				t.Fatalf("%s: %q has no translation", lang, tc.key)
			}
			if got := sh.connectSafeError("discover", "fakeco", "eu", refusal); got != want {
				t.Errorf("%s: %q rendered as %q, want the catalog sentence %q", lang, tc.key, got, want)
			}
		}
	}
	// The discovery path, end to end: the host's resolve error for an
	// unknown vendor reaches the toast translated.
	sh, sim, app, st := connectTestShell(t, "zh", nil)
	uiEval(t, app, func() bool {
		sh.opts.OnConnectDiscover = func(vendor, endpoint string) (func() ([]string, error), error) {
			return nil, &ConnectRefusal{
				Reason: fmt.Sprintf("vendor %s is not configured", vendor),
				Key:    "vendor %s is not configured",
				Args:   []any{vendor},
			}
		}
		return true
	})
	selectRow(t, app, sh, "relay", "eu")
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "translated host sentence on the discovery toast", func() bool {
		return connectLastToast(sh) == "发现失败：服务商 relay 未配置"
	})
	if strings.Contains(connectLastToast(sh), "is not configured") {
		t.Fatalf("the host sentence stayed English: %q", connectLastToast(sh))
	}
	// The save path: the form's error line shows the translated sentence.
	sh, sim, app, st = connectTestShell(t, "zh", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(false))
	st.setSaveErr(&ConnectRefusal{Reason: "config unavailable", Key: "config unavailable"})
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "save attempted", func() bool { return len(st.savesSnapshot()) == 1 })
	if errLine := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() }); errLine != "配置不可用" {
		t.Fatalf("form error line = %q, want the translated host sentence", errLine)
	}
}

// panel regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// ---- from zz_connect_panel_test.go ----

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

// ---- from zz_inbox_panel_test.go ----

// inboxFooter reads the /inbox panel's footer hint on the UI goroutine. It
// counts pending items, never the kind headers or the placeholder row (N7).
func inboxFooter(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string {
		if sh.inboxPanel == nil || sh.inboxPanel.hint == nil {
			return ""
		}
		return sh.inboxPanel.hint.Value
	})
}

// /inbox through the real shell: the panel lists by priority with a group
// header per kind and the top kind in its title; m (with the list focused)
// marks the selected item read; enter opens the item's surface - the LAN
// reply prefill, the cron panel - and clears result items; esc closes.
func TestInboxPanelListsByPriorityAndOpensSurfaces(t *testing.T) {
	inbox := &fakeLANInbox{}
	jobs := []CronInfo{{ID: "oneshot-9", Prompt: "re-check", Recurring: false}}
	sh, app, sim := newInboxShell(t, func(o *Options, _ *fakeBackend) {
		o.LANChat = inbox
		o.CronProvider = func() []CronInfo { return jobs }
	})
	// Two pending items: a one-shot cron that finished while away, and an
	// unread LAN message (the higher-priority kind).
	uiEval(t, app, func() bool { sh.lastActivityAt = time.Now().Add(-10 * time.Minute); return true })
	sh.SubmitCronJob("re-check", false, CronTurnInfo{JobID: "oneshot-9", OneShot: true})
	waitForUI(t, app, "cron run finished", func() bool { return !sh.Running() })
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "is CI green?"})
	waitForUI(t, app, "two pending", func() bool { return sh.inbox.Len() == 2 })
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "2 pending (lan_dm)") {
		t.Fatalf("badge = %q, want the LAN count with the top kind", got)
	}
	// Rendered on the status bar (the header bar is no longer in the layout).
	waitText(t, app, sim, "2 pending (lan_dm)")

	typeAndEnter(sim, "/inbox")
	screen := waitText(t, app, sim, "Inbox · lan_dm first")
	for _, want := range []string{"── lan_dm (1) ──", "is CI green?", "── cron_result (1) ──", "Cron job oneshot-9 finished"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("panel missing %q:\n%s", want, screen)
		}
	}
	// The LAN row comes first: the list is priority sorted.
	if strings.Index(screen, "is CI green?") > strings.Index(screen, "Cron job oneshot-9 finished") {
		t.Fatalf("the LAN message must list before the cron result:\n%s", screen)
	}
	// The footer counts pending items, not rows: two items in two kinds are
	// "2 pending", not four (two items + two kind headers).
	if got := inboxFooter(t, app, sh); got != "2 pending · enter open · tab list · m mark read · esc close" {
		t.Fatalf("footer after open = %q, want the item count without the kind headers", got)
	}

	// m (list focused) marks the selected LAN item read: the badge drops to
	// the cron result and keeps it pending.
	uiEval(t, app, func() bool { app.Focus(sh.inboxPanel.sel.Node); return true })
	sim.InjectKey(tcell.KeyRune, 'm', 0)
	waitForUI(t, app, "lan item read", func() bool {
		it, ok := sh.inbox.Get("lan_dm:node-alice:1")
		return ok && it.Read
	})
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "1 pending (cron_result)") {
		t.Fatalf("badge after mark-read = %q", got)
	}

	// Enter on the LAN item: the panel closes, the reply is prefilled to that
	// sender, the item is resolved (replied) and the LAN counter with it.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.inboxPanel == nil })
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "@alice " {
		t.Fatalf("composer = %q, want the reply prefill", got)
	}
	if inboxHas(t, app, sh, "lan_dm:node-alice:1") || sh.lanChatUnread != 0 {
		t.Fatal("the replied LAN message must be resolved with the counter")
	}

	// Reopen: the cron result leads now; enter opens the cron panel and
	// clears the item (viewed = resolved for results). The composer holds the
	// reply prefill, so clear it before typing the command.
	uiEval(t, app, func() bool { sh.composer.SetValue(""); return true })
	typeAndEnter(sim, "/inbox")
	waitText(t, app, sim, "Inbox · cron_result first")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "cron panel open", func() bool { return sh.cronPanel != nil })
	if sh.inbox.Len() != 0 {
		t.Fatalf("the viewed cron result must be resolved; pending %v", ids(sh.inbox.List()))
	}
	if got := inboxBadgeText(t, app, sh); strings.Contains(got, "pending") {
		t.Fatalf("badge after everything cleared = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cron panel closed", func() bool { return sh.cronPanel == nil })

	// Empty inbox: the plain title and the empty row; esc closes. The footer
	// reads like an empty inbox, not "1 pending" for the placeholder row.
	typeAndEnter(sim, "/inbox")
	waitText(t, app, sim, "nothing pending")
	if got := inboxFooter(t, app, sh); got != "nothing pending · esc close" {
		t.Fatalf("footer on an empty inbox = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "inbox closed", func() bool { return sh.inboxPanel == nil })
}

// The unread count is a row of the right sidebar's dashboard (owner report
// 2027-01-02: the status bar badge, the fleet summary and the agents strip
// squeezed out the context meter). Its text keeps the kind at every width;
// the sidebar hides itself on a narrow terminal and comes back on widen -
// without touching the items - and the row's click target is /inbox.
func TestInboxSidebarRowVisibility(t *testing.T) {
	sh, app, sim := newInboxShell(t, nil)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "one lan item", func() bool { return sh.inbox.Len() == 1 })
	if got := inboxBadgeText(t, app, sh); got != "1 pending (lan_dm)" {
		t.Fatalf("row at 110 cols = %q", got)
	}
	if _, text := findDashRow(t, sh, "Inbox"); !strings.Contains(text, "1 pending (lan_dm)") {
		t.Fatalf("dashboard Inbox row = %q", text)
	}

	resizeInboxShell(t, app, sim, sh, 90)
	waitForUI(t, app, "row keeps its kind on a narrower terminal", func() bool { return badgeValue(sh) == "1 pending (lan_dm)" })
	resizeInboxShell(t, app, sim, sh, 60)
	waitForUI(t, app, "sidebar hidden when narrow", func() bool { return !sh.sidebarWrap.Visible })
	if n, _, ok := sh.inbox.Unread(); !ok || n != 1 {
		t.Fatalf("hiding the sidebar must not touch the items (unread %d, %v)", n, ok)
	}
	resizeInboxShell(t, app, sim, sh, 120)
	waitForUI(t, app, "sidebar back", func() bool { return sh.sidebarWrap.Visible && badgeValue(sh) == "1 pending (lan_dm)" })
	// The row's click target is the slash command's path: its action opens
	// /inbox like the former status bar segment did.
	var opened bool
	uiEval(t, app, func() bool {
		for _, row := range sh.sidebarDashboardRows() {
			if strings.HasPrefix(dashRowText(row), "Inbox") && row.Action != nil {
				row.Action()
				opened = true
			}
		}
		return true
	})
	if !opened {
		t.Fatal("the Inbox row must be a click target")
	}
	waitForUI(t, app, "inbox open", func() bool { return sh.inboxPanel != nil })
}

// The filter narrows by kind / title / detail and the list refreshes live
// while the panel is open (an item landing or resolving).
func TestInboxPanelFiltersAndRefreshesLive(t *testing.T) {
	sh, app, sim := newInboxShell(t, nil)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "lunch?"})
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "bob", FromNodeID: "node-bob", FromRole: "human", Content: "deploy now"})
	waitForUI(t, app, "two lan items", func() bool { return sh.inbox.Len() == 2 })
	typeAndEnter(sim, "/inbox")
	waitText(t, app, sim, "Inbox · lan_dm first")
	waitText(t, app, sim, "deploy now")

	// Live: a third message lands while the panel is open.
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "carol", FromNodeID: "node-carol", FromRole: "human", Content: "review please"})
	waitText(t, app, sim, "review please")
	if !strings.Contains(inboxBadgeText(t, app, sh), "3 pending (lan_dm)") {
		t.Fatalf("badge = %q", inboxBadgeText(t, app, sh))
	}
	// Filter by "deploy": only bob's row stays, the group header counts it.
	sim.InjectKeyBytes([]byte("deploy"))
	screen := waitText(t, app, sim, "── lan_dm (1) ──")
	if strings.Contains(screen, "lunch?") || strings.Contains(screen, "review please") {
		t.Fatalf("filter leaked other rows:\n%s", screen)
	}
	// The footer follows the filtered items: one row under its header is
	// "1 pending", and a filter that matches nothing reads like an empty
	// inbox (placeholder semantics) while the store keeps all three items.
	if got := inboxFooter(t, app, sh); got != "1 pending · enter open · tab list · m mark read · esc close" {
		t.Fatalf("footer with one matching row = %q", got)
	}
	sim.InjectKeyBytes([]byte("zzz"))
	waitForUI(t, app, "filter matches nothing", func() bool {
		return sh.inboxPanel.query() == "deployzzz" && len(sh.inboxPanel.sel.Items) == 1 && sh.inboxPanel.sel.Items[0].ID == "empty"
	})
	if got := inboxFooter(t, app, sh); got != "nothing pending · esc close" {
		t.Fatalf("footer with no matching row = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "inbox closed", func() bool { return sh.inboxPanel == nil })
	// Nothing was resolved by browsing: the items stay pending.
	inboxUnreadIs(t, app, sh, 3, InboxLANDM)
}

// The hooks see exactly one event per added item and one per resolution,
// on the UI thread, in order.
func TestInboxHooksFireOncePerAddAndResolve(t *testing.T) {
	var added []InboxItem
	var resolved []string
	sh, app, _ := newInboxShell(t, func(o *Options, _ *fakeBackend) {
		o.OnInboxAdded = func(it InboxItem) { added = append(added, it) }
		o.OnInboxResolved = func(it InboxItem) { resolved = append(resolved, it.ID) }
	})
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "item", func() bool { return sh.inbox.Len() == 1 })
	// A re-add of the same pending id is a no-op: no second event.
	uiEval(t, app, func() bool {
		sh.inboxAddNow(InboxItem{ID: "lan_dm:node-alice:1", Kind: InboxLANDM, Title: "dup"})
		sh.inboxResolveNow("lan_dm:node-alice:1")
		sh.inboxResolveNow("lan_dm:node-alice:1")
		return true
	})
	if len(added) != 1 || added[0].Title != "alice" {
		t.Fatalf("added events = %+v, want one", added)
	}
	if len(resolved) != 1 || resolved[0] != "lan_dm:node-alice:1" {
		t.Fatalf("resolved events = %v, want one", resolved)
	}
}

// ---- from zz_l1b_test.go ----

// D7 (#6235 L1 (2)): the update review's body ("Current version" / "Latest
// version") and the panel titles are translated - only the status line used
// to go through trUI, so zh users read a mixed screen.
func TestUpdatePanelLabelsLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "update-review-zh", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true, Notes: "bug fixes"}, nil
		},
		OnUpdateApply: func() (string, error) { return "updated", nil },
	})
	stop := startRun(t, app)
	defer stop()

	uiEval(t, app, func() bool {
		sh.OpenUpdateReview(UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true, Notes: "bug fixes"})
		return true
	})
	waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })

	var title, listTitle, detail string
	uiEval(t, app, func() bool {
		title = sh.updatePanel.cfg.Title
		listTitle = sh.updatePanel.cfg.ListTitle
		detail = sh.updatePanel.cfg.DetailMarkdown(nil, 0)
		return true
	})
	if title != "更新审查" || listTitle != "更新" {
		t.Fatalf("titles = %q / %q, want the zh labels", title, listTitle)
	}
	want := "## 有可用更新。\n\n当前版本：**v1.0.0**\n\n最新版本：**v1.1.0**\n\nbug fixes"
	if detail != want {
		t.Fatalf("detail = %q, want the zh body %q", detail, want)
	}
	for _, english := range []string{"Current version", "Latest version", "Update Review"} {
		if strings.Contains(detail, english) || title == english || listTitle == english {
			t.Fatalf("update review still carries the English label %q: title=%q list=%q detail=%q", english, title, listTitle, detail)
		}
	}
}

// D7 (#6235 second opinion (6), conditional on the sim): the approval
// dialog's risk line wraps to two rows in ko (77 cells) at the dialog's width
// and used to be forced into one row (Height = Px(1)), so the tail after
// "안전하게" never rendered. Both the head and the tail of the line must be on
// screen at 80x24 in ko and en, with the action rows still reachable.
func TestApprovalDialogRiskLineIsNotClipped(t *testing.T) {
	const risk = "Review the arguments before allowing. Esc denies and keeps the run safe."
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	for _, lang := range []string{"ko", "en"} {
		cat := langCatalog(lang)
		want := risk
		if lang != "en" {
			want = cat[risk]
		}
		sim := newSim(t, 80, 24)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
		backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
			_ = req.OnApproval(ctx, "write_file", `{"path":"a.txt","content":"x"}`)
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
			return nil
		}
		sh := New(Options{App: app, SessionName: "approval-clip-" + lang, Backend: backend, Language: lang})
		stop := startRun(t, app)
		defer stop()
		typeAndEnter(sim, "write files")
		waitForUI(t, app, lang+" approval opens", func() bool { return sh.approval != nil })
		waitStripped(t, app, sim, cat["esc deny · enter allow"])
		flat := squash(screenText(sim))
		runes := []rune(squash(want))
		// The sim reads double-width cells back with half-cell fragments between
		// Hangul words, so the check is on the head and the tail of the line:
		// the tail is what the second wrapped row carries - and what Px(1) used
		// to clip.
		head, tail := string(runes[:10]), string(runes[len(runes)-6:])
		if !strings.Contains(flat, head) || !strings.Contains(flat, tail) {
			t.Errorf("%s: the risk line is clipped at 80x24; head visible=%v tail %q visible=%v:\n%s",
				lang, strings.Contains(flat, head), tail, strings.Contains(flat, tail), screenText(sim))
		}
		if !strings.Contains(flat, squash(cat["esc deny · enter allow"])) {
			t.Errorf("%s: the action rows must stay on screen below the wrapped risk line:\n%s", lang, screenText(sim))
		}
	}
}

// TestNormalizeWizardLangAliasTable makes the wizard's spelling tolerance
// explicit (#6248 review item 4): normalizeWizardLang delegates to
// CanonicalLanguage (the shell's /lang rules), so the regional / underscored /
// upper-case spellings resolve to the offered codes, "zh" lands on the
// offered "zh-CN", and anything the shell cannot render is English - the
// wizard has no prose for it. Until now this was exercised only through the
// ko row of TestOnboardWizardOffersCatalogLanguages.
func TestNormalizeWizardLangAliasTable(t *testing.T) {
	cases := map[string]string{
		"":         "en",
		"   ":      "en",
		"en":       "en",
		"en_US":    "en",
		"EN-gb":    "en",
		"english":  "en",
		"zh":       "zh-CN",
		"zh-CN":    "zh-CN",
		"zh_CN":    "zh-CN",
		"zh_Hans":  "zh-CN",
		"ZH-cn":    "zh-CN",
		"chinese":  "zh-CN",
		"中文":       "zh-CN",
		"zh-TW":    "zh-TW",
		"zh_tw":    "zh-TW",
		"zh-HK":    "zh-TW",
		"zh-Hant":  "zh-TW",
		"ja":       "ja",
		"JA":       "ja",
		"japanese": "ja",
		"ko":       "ko",
		"ko-kr":    "ko",
		"KO_KR":    "ko",
		// L2 (#6252): every catalog language is offered, so its aliases land on
		// their row instead of English.
		"fr":         "fr",
		"de-DE":      "de",
		"pt-BR":      "pt",
		"vietnamese": "vi",
		"klingon":    "en",
		"  ja  ":     "ja",
	}
	for in, want := range cases {
		if got := normalizeWizardLang(in); got != want {
			t.Errorf("normalizeWizardLang(%q) = %q, want %q", in, got, want)
		}
	}
	// Every offered code normalizes to itself: the picker stores what it shows.
	for _, l := range onboardLanguages {
		if got := normalizeWizardLang(l.code); got != l.code {
			t.Errorf("offered code %q normalizes to %q, want itself", l.code, got)
		}
	}
}

// ---- from zz_l2b_mcp_test.go ----

// lastToastText returns the newest toast the shell recorded ("" when none).
func lastToastText(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

// L2b e3 (#6252): the /mcp panel's action toasts and status line are catalog
// keys with placeholders, so a zh shell reads "正在重连 web-reader" and
// "MCP：reconnect web-reader" with the server name in place. Before, the
// reconnect / refresh / disable / enable toasts, the failure toast and the
// status line were English-only concatenations next to translated chrome.
func TestMCPPanelToastsLocalizedZh(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	fail := false
	infos := []MCPInfo{{Name: "web-reader", Transport: "http", Connected: true, ToolNames: []string{"fetch"}}}
	sh := New(Options{
		App: app, SessionName: "mcp-zh", Backend: &fakeBackend{}, Language: "zh",
		MCPProvider: func() []MCPInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]MCPInfo(nil), infos...)
		},
		OnMCPAction: func(action, name string) error {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return errors.New("boom")
			}
			return nil
		},
	})
	startRun(t, app)
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	typeAndEnter(sim, "/mcp")
	waitForUI(t, app, "mcp panel", func() bool { return sh.mcpPanel != nil })
	waitStripped(t, app, sim, zhUIStrings["MCP servers"])

	// Reconnect through the real key path (Enter on the first row).
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	wantToast := fmt.Sprintf(zhUIStrings["Reconnecting %s"], "web-reader")
	waitForUI(t, app, "zh reconnect toast", func() bool { return lastToastText(sh) == wantToast })
	if wantStatus := fmt.Sprintf(zhUIStrings["MCP: %s %s"], "reconnect", "web-reader"); sh.statusRaw != wantStatus {
		t.Errorf("status after reconnect = %q, want %q", sh.statusRaw, wantStatus)
	}

	// A failing action names the action and the error in one zh sentence.
	mu.Lock()
	fail = true
	mu.Unlock()
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	wantFail := fmt.Sprintf(zhUIStrings["MCP %s failed: %s"], "reconnect", "boom")
	waitForUI(t, app, "zh failure toast", func() bool { return lastToastText(sh) == wantFail })
	if strings.Contains(wantFail, "failed:") || wantFail == "MCP reconnect failed: boom" {
		t.Fatalf("zh failure toast is the English concatenation: %q", wantFail)
	}
}

// L2b e3: the two unavailable notices (no MCP provider / no config editor in
// this session) are catalog keys too - transcript row and status line in zh.
func TestMCPUnavailableNoticesLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "mcp-unavailable-zh", Backend: &fakeBackend{}, Language: "zh"})
	startRun(t, app)
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	n := len(sh.entries)
	typeAndEnter(sim, "/mcp")
	if got := lastEntry(t, app, sh, n); got != zhUIStrings["MCP is unavailable in this session."] {
		t.Errorf("/mcp without a provider: transcript row = %q, want %q", got, zhUIStrings["MCP is unavailable in this session."])
	}
	if sh.statusRaw != "MCP unavailable" {
		t.Errorf("/mcp without a provider: status = %q", sh.statusRaw)
	}
	waitStripped(t, app, sim, zhUIStrings["MCP unavailable"])

	uiEval(t, app, func() bool { sh.OpenMCPForm(""); return true })
	last := sh.entries[len(sh.entries)-1].Text
	if last != zhUIStrings["MCP configuration editing is unavailable in this session."] {
		t.Errorf("OpenMCPForm without a provider: transcript row = %q", last)
	}
	if sh.statusRaw != "MCP editing unavailable" {
		t.Errorf("OpenMCPForm without a provider: status = %q", sh.statusRaw)
	}
	waitStripped(t, app, sim, zhUIStrings["MCP editing unavailable"])
}

// L2b f4 (#6252): the "Copy URL" button of the generic QR dialog and of the
// inline connection-panel QR view is a catalog key (zh "复制链接"); both used
// to be the English literal next to translated chrome.
func TestCopyURLButtonLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "copy-url-zh", Backend: &fakeBackend{}, Language: "zh",
		OnETunnelStatus: func() ETunnelStatus { return ETunnelStatus{Active: false} },
		OnETunnelStart: func() (ETunnelInvite, error) {
			return ETunnelInvite{URL: "https://public.example/#token=qr", QRCode: "QR-LINE"}, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	if zhUIStrings["Copy URL"] == "Copy URL" {
		t.Fatal("zh catalog has no translation for Copy URL")
	}

	// Generic QR dialog (qr_dialog.go): /pc invite, IM pairing, WeChat. The sim
	// garbles a CJK Button label drawn beside a footer hint (a go-opentui
	// rendering quirk, the same with the English label before this change), so
	// the button is located through the node tree ("qr.copy" in the dialog
	// footer) and exercised: the click copies the URL and the toast is the zh
	// "Copied URL" - and the key itself is translated in every catalog, so the
	// label the button draws is the catalog value.
	if trUILang("zh", "Copy URL") == "Copy URL" {
		t.Fatal("zh catalog has no translation for Copy URL")
	}
	opened := false
	uiEval(t, app, func() bool {
		opened = sh.OpenQRDialog("邀请", "https://share.example/#token=tok", "", "")
		return true
	})
	if !opened {
		t.Fatal("OpenQRDialog refused")
	}
	var btn *core.Node
	waitForUI(t, app, "qr.copy button in the dialog footer", func() bool {
		btn = findNode(sh.qrDlg.Footer, "qr.copy")
		return btn != nil && !btn.Bounds.Empty()
	})
	clickCell(t, sim, btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y)
	if want := zhUIStrings["Copied URL"]; want == "Copied URL" {
		t.Fatal("zh catalog has no translation for Copied URL")
	}
	waitForUI(t, app, "zh Copied URL toast", func() bool { return lastToastText(sh) == zhUIStrings["Copied URL"] })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })

	// Inline QR view of the connection panel (connection_panel.go): /et tunnel.
	typeAndEnter(sim, "/et")
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	clickText(t, sim, app, "Start tunnel [s]")
	waitForUI(t, app, "inline QR opened", func() bool {
		return sh.webuiPanel != nil && sh.webuiPanel.qrActive
	})
	waitStripped(t, app, sim, zhUIStrings["Copy URL"])
}

// ---- from zz_l2b_n5_test.go ----

// L2b N2 (#6263 cross-review): the QR dialog's Copy URL button label is the
// catalog value for the shell's language. The f4 test exercised the button
// through the node tree but never compared the label; OpenQRDialog now keeps
// the button (s.qrCopyBtn) so the label is pinned in zh and fr, and the
// handle clears with the dialog. Mutation: the label back to the English
// literal -> RED.
func TestCopyURLButtonLabelFollowsTheLanguage(t *testing.T) {
	for _, lang := range []string{"zh", "fr"} {
		want := langCatalog(lang)["Copy URL"]
		if want == "" || want == "Copy URL" {
			t.Fatalf("%s catalog has no translation for Copy URL", lang)
		}
		sim := newSim(t, 100, 36)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		sh := New(Options{App: app, SessionName: "copy-url-" + lang, Backend: &fakeBackend{}, Language: lang})
		stop := startRun(t, app)
		waitStripped(t, app, sim, trUILang(lang, "Ask a question or describe a task"))
		opened := false
		uiEval(t, app, func() bool {
			opened = sh.OpenQRDialog("QR", "https://share.example/#token=tok", "", "")
			return true
		})
		if !opened {
			t.Fatalf("%s: OpenQRDialog refused", lang)
		}
		if got := uiEval(t, app, func() string { return sh.qrCopyBtn.Label }); got != want {
			t.Errorf("%s: Copy URL label = %q, want the catalog value %q", lang, got, want)
		}
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })
		if !uiEval(t, app, func() bool { return sh.qrCopyBtn == nil }) {
			t.Errorf("%s: the Copy URL handle must clear with the dialog", lang)
		}
		// A dialog without a URL has no button and no handle.
		uiEval(t, app, func() bool {
			opened = sh.OpenQRDialog("QR only", "", "QR-LINE", "")
			return true
		})
		if !opened || !uiEval(t, app, func() bool { return sh.qrCopyBtn == nil }) {
			t.Fatalf("%s: a QR without a URL must not carry a Copy URL button", lang)
		}
		stop()
	}
}

// L2b N5 (#6263 cross-review): the status lines and toasts that still carried
// the English literal next to a catalogued sibling - the /update apply
// ("Preparing update", "Preparing update…", "Update failed"), the sub-agent
// end states ("Agent failed: %s", "Agent completed: %s") and the branch
// switch status ("Switched to %s") - go through trUI, so a zh shell reads
// them in Chinese. (cmd/ggcode's own "Switched to " status uses Shell.TrUI
// with the same key.) Mutation: any site back to the literal -> its row fails.
func TestBareLiteralsRoutedThroughCatalogZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "bare-zh", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateApply: func() (string, error) { return "", errors.New("download: 503") },
		OnSessionBranch: func(int, bool) (BranchResult, error) {
			return BranchResult{Summary: SessionSummary{ID: "fork-1", Title: "fork"}}, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	for _, key := range []string{"Preparing update", "Preparing update…", "Update failed", "Agent failed: %s", "Agent completed: %s", "Switched to %s"} {
		if sh.trUI(key) == key {
			t.Fatalf("zh catalog has no translation for %q", key)
		}
	}
	// /update without a review hook applies directly; the apply fails.
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update failure toast", func() bool { return lastToastText(sh) == sh.trUI("Update failed") })
	if got := uiEval(t, app, func() string { return sh.statusText.Value }); got != sh.trUI("Update failed") {
		t.Fatalf("status after a failed update = %q, want %q", got, sh.trUI("Update failed"))
	}
	if !strings.Contains(strings.Join(entriesText(sh), "\n"), sh.trUI("Preparing update…")) {
		t.Fatalf("the transcript lacks the translated preparing row:\n%s", strings.Join(entriesText(sh), "\n"))
	}
	// Sub-agent end states (the first update creates the entry; the end
	// state arrives on a later one, as in a real run).
	uiEval(t, app, func() bool {
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Name: "scout", Status: "working"})
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Name: "scout", Done: true, IsError: true})
		return true
	})
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), fmt.Sprintf(sh.trUI("Agent failed: %s"), "scout"); got != want {
		t.Fatalf("status after a failed agent = %q, want %q", got, want)
	}
	uiEval(t, app, func() bool {
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-2", Name: "mapper", Status: "working"})
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-2", Name: "mapper", Done: true})
		return true
	})
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), fmt.Sprintf(sh.trUI("Agent completed: %s"), "mapper"); got != want {
		t.Fatalf("status after a completed agent = %q, want %q", got, want)
	}
	// /branch: the switched status names the new session.
	uiEval(t, app, func() bool { sh.branchSession(false, ""); return true })
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), fmt.Sprintf(sh.trUI("Switched to %s"), "fork"); got != want {
		t.Fatalf("status after a branch = %q, want %q", got, want)
	}
}

// The exact-key /update status lines ("Preparing update", "Update failed") go
// through SetStatus's own trUI (F1 NB4): the inner s.trUI was a second lookup
// of an already-translated value - a no-op at set time in every catalog, which
// the first loop proves - and it left the OLD language's text in statusRaw, so
// a live /lang switch could not re-render the line (SetLanguage re-translates
// statusRaw). The fmt.Sprintf status sites (branches.go "Switched to %s",
// agents.go "Agent failed: %s", cmd/ggcode's TrUI "Switched to %s") keep their
// inner trUI: the catalog is an exact-key map and the formatted sentence is
// never a key, so there the inner call is what translates.
//
// Both lifecycle sites are pinned on the live switch (F2 #6274 note 1). The
// old test observed only "Update failed" after a switch, so the inner trUI
// re-added at "Preparing update" survived it. Slash dispatch and the apply
// hook run on the UI goroutine, so the hook is the switch seam: it reports
// the line it found (raw and rendered), waits for the test to read it, makes
// the switch itself (the SetLanguage call the old test posted from outside)
// and reports the line again - this is the in-flight "Preparing update" line
// re-rendered in the new language - before failing as before. Mutation: the
// inner trUI back at "Preparing update" -> statusRaw holds the zh text, which
// SetLanguage cannot re-translate -> the in-flight and ja assertions RED; back
// at "Update failed" -> statusRaw holds the ja text -> the key assertion RED.
func TestUpdateStatusFollowsALiveLanguageSwitch(t *testing.T) {
	for lang, cat := range catalogs {
		for _, key := range []string{"Preparing update", "Update failed"} {
			once := cat[key]
			if once == "" || once == key {
				t.Fatalf("%s catalog has no translation for %q", lang, key)
			}
			if twice := cat[once]; twice != "" {
				t.Errorf("%s: %q translates twice (%q is itself a key -> %q): dropping the inner trUI would not be byte-identical", lang, key, once, twice)
			}
		}
	}
	type line struct{ raw, text string }
	found := make(chan line, 1)    // the line the hook found when the apply began
	switched := make(chan line, 1) // the same line after the live switch
	release := make(chan struct{}) // the test reads, then lets the apply finish
	var releaseOnce sync.Once
	letFinish := func() { releaseOnce.Do(func() { close(release) }) }
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var sh *Shell
	sh = New(Options{
		App: app, SessionName: "status-lang", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateApply: func() (string, error) {
			found <- line{raw: sh.statusRaw, text: sh.statusText.Value}
			<-release
			sh.SetLanguage("ja")
			switched <- line{raw: sh.statusRaw, text: sh.statusText.Value}
			return "", errors.New("download: 503")
		},
	})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the hook must not
	// stay parked on the gate (the UI goroutine would never reach Quit).
	defer letFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	typeAndEnter(sim, "/update")
	read := func(ch chan line, what string) line {
		t.Helper()
		select {
		case l := <-ch:
			return l
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for the apply hook to report %s", what)
			return line{}
		}
	}
	// In flight: the zh line as set, and the catalog key behind it.
	if got := read(found, "the in-flight line"); got.raw != "Preparing update" || got.text != zhUIStrings["Preparing update"] {
		t.Fatalf("preparing line in flight = raw %q / text %q, want the key and the zh value %q", got.raw, got.text, zhUIStrings["Preparing update"])
	}
	letFinish()
	// The live switch re-renders the preparing line in the new language.
	if got := read(switched, "the switched line"); got.raw != "Preparing update" || got.text != jaUIStrings["Preparing update"] {
		t.Fatalf("preparing line after the switch to ja = raw %q / text %q, want the key and the ja value %q", got.raw, got.text, jaUIStrings["Preparing update"])
	}
	waitForUI(t, app, "update failure toast", func() bool { return lastToastText(sh) == sh.trUI("Update failed") })
	// The failure line follows the same rule in the switched language: the
	// rendered ja value over the raw key (what SetLanguage re-translates).
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), jaUIStrings["Update failed"]; got != want {
		t.Fatalf("status after a failed update in ja = %q, want %q", got, want)
	}
	if got := uiEval(t, app, func() string { return sh.statusRaw }); got != "Update failed" {
		t.Fatalf("statusRaw holds %q, want the catalog key (what SetLanguage re-translates)", got)
	}
	// And a later live switch re-renders that line too.
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), zhUIStrings["Update failed"]; got != want {
		t.Fatalf("status after the switch back to zh = %q, want %q", got, want)
	}
}

// The update *panel* path (OpenUpdateReview -> Confirm) sets the same kind of
// exact-key status lines - "Downloading update…" at the click, "Update prepared"
// or "Update failed" when the off-UI-thread apply lands (update_panel.go) - and
// passed them through an inner s.trUI as lifecycle.go used to (F3 #6280 note
// 2): in a non-English shell statusRaw then held the translated text, which
// SetLanguage cannot re-translate, so a live /lang switch during or after an
// update left the line in the old language. The two neighbours keep their trUI
// on purpose: the failure toast (toast() renders verbatim) and the
// "Update failed: %s" entry (formatted after translating).
//
// Pinned on the live switch. The apply hook runs off the UI thread here, so it
// only parks on a gate; the test switches the language on the UI goroutine
// while the download line is up and after each landing line, and reads raw and
// rendered text through uiEval. Mutation: the inner trUI back at "Downloading
// update…" -> RED "download line in flight" (raw "正在下载更新…"); at "Update
// prepared" -> RED "prepared line in ja" (raw "更新の準備ができました"); at
// "Update failed" -> RED "failed line in zh" (raw "更新失败") - each time the
// raw key is the translated text, which SetLanguage cannot re-translate.
func TestUpdatePanelStatusFollowsALiveLanguageSwitch(t *testing.T) {
	for lang, cat := range catalogs {
		for _, key := range []string{"Downloading update…", "Update prepared"} {
			once := cat[key]
			if once == "" || once == key {
				t.Fatalf("%s catalog has no translation for %q", lang, key)
			}
			if twice := cat[once]; twice != "" {
				t.Errorf("%s: %q translates twice (%q is itself a key -> %q): dropping the inner trUI would not be byte-identical", lang, key, once, twice)
			}
		}
	}
	type line struct{ raw, text string }
	begun := make(chan struct{}, 1) // the apply began (off the UI thread): the download line is up
	release := make(chan struct{})  // the test has read the line and switched: the apply may land
	var releaseOnce sync.Once
	letFinish := func() { releaseOnce.Do(func() { close(release) }) }
	var failApply atomic.Bool
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "panel-status-lang", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true}, nil
		},
		OnUpdateApply: func() (string, error) {
			begun <- struct{}{}
			<-release
			if failApply.Load() {
				return "", errors.New("download: 503")
			}
			return "updated to v1.1.0", nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the apply must not
	// stay parked on the gate (the UI goroutine would never reach Quit).
	defer letFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	readLine := func() line {
		return uiEval(t, app, func() line { return line{raw: sh.statusRaw, text: sh.statusText.Value} })
	}
	switchLang := func(lang string) { uiEval(t, app, func() bool { sh.SetLanguage(lang); return true }) }
	wantLine := func(what, raw, text string) {
		t.Helper()
		if got := readLine(); got.raw != raw || got.text != text {
			t.Fatalf("%s = raw %q / text %q, want raw %q and text %q", what, got.raw, got.text, raw, text)
		}
	}
	confirm := func() {
		t.Helper()
		typeAndEnter(sim, "/update")
		waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })
		// The action label is catalogued too: look it up in the shell's language.
		label := uiEval(t, app, func() string { return sh.trUI("Confirm") })
		if found, _ := clickPanelAction(t, app, sh.updatePanel, label); !found {
			t.Fatal("update panel has no Confirm action")
		}
	}

	// Round 1, zh -> ja while the download line is up: the click's
	// "Downloading update…" and the success landing's "Update prepared".
	confirm()
	select {
	case <-begun:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the apply to begin")
	}
	wantLine("download line in flight", "Downloading update…", zhUIStrings["Downloading update…"])
	switchLang("ja")
	wantLine("download line after the switch to ja", "Downloading update…", jaUIStrings["Downloading update…"])
	letFinish()
	waitForUI(t, app, "update prepared landing", func() bool { return sh.updatePanel == nil && lastEntryIs(sh, EntrySystem, "updated to v1.1.0") })
	wantLine("prepared line in ja", "Update prepared", jaUIStrings["Update prepared"])
	switchLang("zh")
	wantLine("prepared line after the switch back to zh", "Update prepared", zhUIStrings["Update prepared"])

	// Round 2, zh -> ja after the failure lands: the failure landing's
	// "Update failed" (the gate is already open, so this apply returns at once).
	failApply.Store(true)
	focusComposer(t, app, sim, sh)
	confirm()
	waitForUI(t, app, "update failed landing", func() bool { return sh.updatePanel == nil && lastEntryIs(sh, EntryError, "download: 503") })
	wantLine("failed line in zh", "Update failed", zhUIStrings["Update failed"])
	switchLang("ja")
	wantLine("failed line after the switch to ja", "Update failed", jaUIStrings["Update failed"])
}

// The two /branch guard toasts (branches.go) render through trUI (F1 NB6):
// toast() shows its text verbatim, so a revert to the bare English literal
// would read English in a zh shell - TestTrUILiteralsAreCatalogued only checks
// the key exists, nothing rendered these two. Mutation: either literal back to
// the bare English -> RED.
func TestBranchGuardToastsFollowTheLanguage(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "branch-guards-zh", Backend: &fakeBackend{}, Language: "zh"})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	for _, g := range []struct {
		name, key string
		guard     func(bool)
	}{
		{"run in progress", "Run in progress \u00b7 esc to cancel", func(v bool) { sh.running = v }},
		{"compacting", "Compacting context \u00b7 please wait", func(v bool) { sh.compacting = v }},
	} {
		want := zhUIStrings[g.key]
		if want == "" || want == g.key {
			t.Fatalf("zh catalog has no translation for %q", g.key)
		}
		before := len(sh.toastHistorySnapshot())
		uiEval(t, app, func() bool {
			g.guard(true)
			defer g.guard(false)
			sh.branchSession(false, "")
			return true
		})
		if got := len(uiEval(t, app, func() []toastRecord { return sh.toastHistorySnapshot() })); got != before+1 {
			t.Fatalf("%s: the guard toasted %d times, want exactly one", g.name, got-before)
		}
		if got := lastToastText(sh); got != want {
			t.Errorf("%s: guard toast = %q, want the zh catalog value %q", g.name, got, want)
		}
	}
}

// ---- from zz_lan_events_test.go ----

// Receipt and presence lines land in both places the legacy TUI had: the LAN
// chat panel's Events section and the main transcript as system rows (S4#34).
// They are never inbox items, and opening the panel still clears the unread
// count like the legacy TUI did.
func TestLANChatEventsInPanelAndTranscriptNotInbox(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "unread counted", func() bool { return sh.lanChatUnread == 1 })
	itemsBefore := uiEval(t, app, func() int { return len(sh.InboxItems()) })
	sh.InboundLANChatEvent("[LAN Chat] alice is online (from 10.0.0.5)")
	sh.InboundLANChatEvent("  [completed] abcd1234 from alice")
	waitForUI(t, app, "events recorded", func() bool { return len(sh.lanChatEvents) == 2 })
	waitForUI(t, app, "transcript rows added", func() bool {
		n := 0
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "is online") || strings.Contains(e.Text, "[completed]") {
				n++
			}
		}
		return n == 2
	})
	// Both rows are finished system rows, in order, with the panel's text.
	rows := uiEval(t, app, func() []Entry {
		var out []Entry
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "is online") || strings.Contains(e.Text, "[completed]") {
				out = append(out, *e)
			}
		}
		return out
	})
	if len(rows) != 2 || rows[0].Kind != EntrySystem || rows[1].Kind != EntrySystem || !rows[0].Done || !rows[1].Done {
		t.Fatalf("transcript rows = %+v, want two finished system rows", rows)
	}
	if rows[0].Text != "[LAN Chat] alice is online (from 10.0.0.5)" || rows[1].Text != "[completed] abcd1234 from alice" {
		t.Fatalf("transcript row texts = %q / %q (leading padding trimmed)", rows[0].Text, rows[1].Text)
	}
	if got := uiEval(t, app, func() int { return len(sh.InboxItems()) }); got != itemsBefore {
		t.Fatalf("inbox items after events = %d, want %d (receipts are not pending items)", got, itemsBefore)
	}
	if got := uiEval(t, app, func() int { return sh.lanChatUnread }); got != 1 {
		t.Fatalf("unread after events = %d, want unchanged 1", got)
	}

	// Panels push a route and touch render state: open it on the UI goroutine
	// like panel_keyboard_test.go does (review of #6187).
	uiEval(t, app, func() bool { sh.OpenLanChat(); return true })
	waitForUI(t, app, "panel open", func() bool { return sh.lanChatPanel != nil })
	if uiEval(t, app, func() int { return sh.lanChatUnread }) != 0 {
		t.Fatalf("unread after opening the panel = %d, want 0", sh.lanChatUnread)
	}
	waitText(t, app, sim, "Events (newest first)")
	waitText(t, app, sim, "[LAN Chat] alice is online (from")
}

// The panel's Events log stays capped while the transcript keeps every row.
func TestLANChatEventsPanelCappedTranscriptComplete(t *testing.T) {
	sh, app, _ := newLANInboxShell(t, &fakeLANInbox{})
	for i := 0; i < lanChatEventLimit+10; i++ {
		sh.InboundLANChatEvent(fmt.Sprintf("[LAN Chat] peer%d went offline", i))
	}
	waitForUI(t, app, "panel capped", func() bool { return len(sh.lanChatEvents) == lanChatEventLimit })
	got := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "went offline") {
				n++
			}
		}
		return n
	})
	if want := lanChatEventLimit + 10; got != want {
		t.Fatalf("transcript rows = %d, want %d", got, want)
	}
	// Newest-first panel: the oldest lines were dropped, the newest kept.
	first := uiEval(t, app, func() string { return sh.lanChatEvents[0] })
	last := uiEval(t, app, func() string { return sh.lanChatEvents[len(sh.lanChatEvents)-1] })
	if first == last || !strings.Contains(last, fmt.Sprintf("peer%d", lanChatEventLimit+9)) {
		t.Fatalf("panel ends = %q .. %q, want the newest kept", first, last)
	}
}

// A LAN event row never forces a scroll: the list keeps following while the
// view is at the bottom, and someone reading history is not yanked down.
func TestLANChatEventFollowsOnlyAtBottom(t *testing.T) {
	sh, app, _ := newLANInboxShell(t, &fakeLANInbox{})
	// Overflow the viewport on the UI thread.
	uiEval(t, app, func() bool {
		for i := 0; i < 40; i++ {
			s := fmt.Sprintf("line %d", i)
			sh.appendEntry(&Entry{Kind: EntrySystem, Text: s, Done: true}, true)
		}
		return true
	})
	waitForUI(t, app, "transcript overflows", func() bool { return sh.list.MaxOffset() > 0 })
	// Reading history: scrolled away from the bottom, a new row must not move
	// the view.
	uiEval(t, app, func() bool { sh.list.ScrollBy(-5); return true })
	before := uiEval(t, app, func() int { return sh.list.Offset() })
	maxBefore := uiEval(t, app, func() int { return sh.list.MaxOffset() })
	if before >= maxBefore {
		t.Fatalf("offset %d not scrolled away from the bottom (max %d)", before, maxBefore)
	}
	sh.InboundLANChatEvent("[LAN Chat] alice went offline")
	waitForUI(t, app, "row appended", func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "went offline") {
				return true
			}
		}
		return false
	})
	if after := uiEval(t, app, func() int { return sh.list.Offset() }); after != before {
		t.Fatalf("view moved from %d to %d on a new row while reading history", before, after)
	}
	// At the bottom: the view follows the new row.
	uiEval(t, app, func() bool { sh.list.ScrollToBottom(); return true })
	sh.InboundLANChatEvent("[LAN Chat] alice is online (from 10.0.0.5)")
	waitForUI(t, app, "second row appended", func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "is online") {
				return true
			}
		}
		return false
	})
	off, max := uiEval(t, app, func() int { return sh.list.Offset() }), uiEval(t, app, func() int { return sh.list.MaxOffset() })
	if off != max {
		t.Fatalf("view did not follow the new row at the bottom: offset %d, max %d", off, max)
	}
}

// The host's OnTurnStarted/OnTurnFinished hooks fire once per run with the
// outcome flags (LAN chat busy flag + completion receipts hang off them).
func TestOnTurnFinishedReportsOutcome(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if prompt == "fail" {
			return context.DeadlineExceeded
		}
		return nil
	}
	var started int
	var outcomes [][2]bool
	_ = New(Options{
		App: app, SessionName: "turn-finished", Backend: backend,
		OnTurnStart:    func() { started++ },
		OnTurnFinished: func(failed, canceled bool) { outcomes = append(outcomes, [2]bool{failed, canceled}) },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "fail")
	waitForUI(t, app, "first run finished", func() bool { return len(outcomes) == 1 })
	typeAndEnter(sim, "ok")
	waitForUI(t, app, "second run finished", func() bool { return len(outcomes) == 2 })
	if started != 2 {
		t.Fatalf("OnTurnStarted fired %d times, want 2", started)
	}
	if outcomes[0] != [2]bool{true, false} || outcomes[1] != [2]bool{false, false} {
		t.Fatalf("outcomes = %+v, want failed then ok", outcomes)
	}
}

// A host that composes a row from a template hands the template and its args
// to InboundLANChatEventf: the shell translates the template in its language
// (the zh catalog keys on the English wording) and fills it, so a zh shell
// renders zh receipt rows while the English shell renders the legacy text
// unchanged; an empty template records nothing (#6219 review). The presence
// rows (online / offline / rename) are no longer forwarded by the host and
// their catalog keys are gone: in a zh shell such a template now passes
// through in English, which pins the removal (owner decision, 2026-12-26).
func TestLANChatEventfTranslatesTheTemplate(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, _ := newLANInboxShell(t, inbox)
	sh.InboundLANChatEventf("  [delivered] %s from %s", "abcd1234", "alice")
	sh.InboundLANChatEventf("  [rejected] %s from %s: %s", "abcd1235", "bob", "busy")
	sh.InboundLANChatEventf("", "ignored")
	waitForUI(t, app, "en events recorded", func() bool { return len(sh.lanChatEvents) == 2 })
	events := uiEval(t, app, func() []string { return append([]string(nil), sh.lanChatEvents...) })
	if want := "[delivered] abcd1234 from alice|[rejected] abcd1235 from bob: busy"; strings.Join(events, "|") != want {
		t.Fatalf("en events = %q, want %q", events, want)
	}
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
	sh.InboundLANChatEventf("  [delivered] %s from %s", "abcd1234", "alice")
	sh.InboundLANChatEventf("[LAN Chat] %s is now known as %s", "alice", "alice2")
	sh.InboundLANChatEventf("[LAN Chat] %s went offline", "bob")
	sh.InboundLANChatEventf("[LAN Chat] %s is online (from %s)%s", "carol", "10.0.0.5", "")
	waitForUI(t, app, "zh events recorded", func() bool { return len(sh.lanChatEvents) == 6 })
	events = uiEval(t, app, func() []string { return append([]string(nil), sh.lanChatEvents...) })
	if want := "[已送达] abcd1234 来自 alice|[LAN Chat] alice is now known as alice2|[LAN Chat] bob went offline|[LAN Chat] carol is online (from 10.0.0.5)"; strings.Join(events[2:], "|") != want {
		t.Fatalf("zh events = %q, want %q", events[2:], want)
	}
}

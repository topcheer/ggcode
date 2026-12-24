package tui2

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

// connectFormErrorTextIn reads the form's error line (call on the UI goroutine).
func (sh *Shell) connectFormErrorTextIn() string {
	if sh.connectForm == nil || sh.connectForm.errText == nil {
		return ""
	}
	return sh.connectForm.errText.Value
}

// keyFacts is the key input's observable state read on the UI goroutine.
type keyFacts struct {
	present bool
	mask    rune
	value   string
}

func (sh *Shell) connectKeyFactsIn() keyFacts {
	if sh.connectForm == nil || sh.connectForm.apiKey == nil {
		return keyFacts{}
	}
	return keyFacts{present: true, mask: sh.connectForm.apiKey.Mask, value: sh.connectForm.apiKey.Value()}
}

// connectKeyReq is the request the panel builds for k on the openai/default
// row: a key that exists, coming from an env var.
func connectKeyReq(vendorScoped bool) connectFormReq {
	return connectFormReq{
		mode: connectModeKey, vendor: "openai", vendorName: "OpenAI", endpoint: "default", endpointName: "Default",
		keyEnvVar: "OPENAI_DEFAULT_API_KEY", hasKey: true, vendorScoped: vendorScoped, vendors: []string{"openai", "relay"},
	}
}

// openConnectFormIn opens a form on a running shell (UI thread).
func openConnectFormIn(t *testing.T, app *opentui.App, sh *Shell, req connectFormReq) {
	t.Helper()
	uiEval(t, app, func() bool {
		sh.openConnectForm(req, func(id string) { sh.ui(func() { sh.openConnectSelecting(id) }) })
		return true
	})
	waitForUI(t, app, "form open", func() bool { return sh.connectForm != nil })
}

// The key form never echoes a stored key: the input starts blank with the
// keep-current placeholder and the env var NAME hint; typing is masked on
// screen; blank + toggle off keeps (APIKey "" and ClearKey false), a typed value
// rotates, the toggle clears. The input is wiped when the dialog closes and
// the list reopens on the edited row.
func TestConnectFormKeyKeepRotateClear(t *testing.T) {
	cases := []struct {
		name      string
		typed     string
		toggle    bool
		wantKey   string
		wantClear bool
		wantToast string
	}{
		{"blank keeps", "", false, "", false, "Saved"},
		{"typed rotates", "sk-rotated-KEY-0000000000", false, "sk-rotated-KEY-0000000000", false, "Key updated - applies from the next request"},
		{"toggle clears", "", true, "", true, "Key removed - applies from the next request"},
	}
	for _, tc := range cases {
		sh, sim, app, st := connectTestShell(t, "", nil)
		waitText(t, app, sim, "Connections")
		openConnectFormIn(t, app, sh, connectKeyReq(false))
		// Masked, blank, keep-current placeholder, env NAME hint.
		facts := uiEval(t, app, func() keyFacts { return sh.connectKeyFactsIn() })
		present, mask, value := facts.present, facts.mask, facts.value
		if !present || mask != '\u2022' || value != "" {
			t.Fatalf("%s: key input present=%v mask=%q value=%q, want masked and blank", tc.name, present, mask, value)
		}
		if got := uiEval(t, app, func() string { return sh.connectForm.apiKey.Placeholder }); got != connectKeepPlaceholder {
			t.Fatalf("%s: placeholder = %q, want the keep-current hint", tc.name, got)
		}
		if got := uiText(t, app, sim); !strings.Contains(got, "OPENAI_DEFAULT_API_KEY") {
			t.Fatalf("%s: env NAME hint missing:\n%s", tc.name, got)
		}
		// Typing clears the toggle; the toggle clears the typed value.
		if tc.toggle {
			clickText(t, sim, app, "Clear key: off")
			waitForUI(t, app, tc.name+": toggle on", func() bool { return sh.connectForm.clearSelected && sh.connectForm.clearKey.Label == "Clear key: on" })
		}
		if tc.typed != "" {
			uiEval(t, app, func() bool { app.Focus(sh.connectForm.apiKey.Node); return true })
			sim.InjectKeyBytes([]byte(tc.typed))
			waitForUI(t, app, tc.name+": typed", func() bool { return sh.connectForm.apiKey.Value() == tc.typed })
			if screen := uiText(t, app, sim); strings.Contains(screen, tc.typed) {
				t.Fatalf("%s: typed key visible on screen:\n%s", tc.name, screen)
			}
			if !strings.Contains(uiText(t, app, sim), "\u2022\u2022\u2022\u2022\u2022\u2022") {
				t.Fatalf("%s: mask dots not rendered:\n%s", tc.name, uiText(t, app, sim))
			}
		}
		// Toggle then type: the toggle must drop.
		if tc.toggle && tc.typed != "" {
			sim.InjectKeyBytes([]byte("x"))
			if uiEval(t, app, func() bool { return sh.connectForm.clearSelected }) {
				t.Fatalf("%s: typing did not clear the toggle", tc.name)
			}
		}
		keyIn := uiEval(t, app, func() *widgets.Input { return sh.connectForm.apiKey })
		sim.InjectKey(tcell.KeyCtrlS, 0, 0)
		waitForUI(t, app, tc.name+": saved", func() bool { return len(st.savesSnapshot()) == 1 && sh.connectForm == nil })
		got := st.savesSnapshot()[0]
		if got.APIKey != tc.wantKey || got.ClearKey != tc.wantClear || got.Mode != connectModeKey || got.Vendor != "openai" || got.Endpoint != "default" {
			t.Fatalf("%s: host saw %+v, want key %q clear %v", tc.name, got, tc.wantKey, tc.wantClear)
		}
		if got := keyIn.Value(); got != "" {
			t.Fatalf("%s: key input still holds %q after close", tc.name, got)
		}
		if got := connectLastToast(sh); got != tc.wantToast {
			t.Fatalf("%s: toast = %q, want %q", tc.name, got, tc.wantToast)
		}
		waitForUI(t, app, tc.name+": list reopened on the row", func() bool {
			if sh.connectPanel == nil {
				return false
			}
			item, ok := sh.connectPanel.sel.SelectedItem()
			return ok && item.ID == connectRowID("openai", "default")
		})
		for _, rendered := range []string{uiText(t, app, sim), connectLastToast(sh)} {
			if strings.Contains(rendered, tc.typed) && tc.typed != "" {
				t.Fatalf("%s: key leaked after save: %q", tc.name, rendered)
			}
		}
	}
}

// The vendor-scoped key form (K) carries VendorScoped; a new endpoint's key
// field has the plain placeholder because nothing is stored yet.
func TestConnectFormKeyScopeAndNewKeyPlaceholder(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(true))
	if !uiEval(t, app, func() bool { return sh.connectForm.req.vendorScoped }) {
		t.Fatal("K must open the vendor-scoped key form")
	}
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "saved", func() bool { return len(st.savesSnapshot()) == 1 })
	if got := st.savesSnapshot()[0]; !got.VendorScoped {
		t.Fatalf("VendorScoped not passed to the host: %+v", got)
	}
	waitForUI(t, app, "panel back", func() bool { return sh.connectPanel != nil })

	// New endpoint under relay: no key stored -> plain placeholder.
	openConnectFormIn(t, app, sh, connectFormReq{mode: connectModeEndpoint, vendor: "relay", vendors: []string{"openai", "relay"}, endpoints: []string{"eu", "us"}})
	if got := uiEval(t, app, func() string { return sh.connectForm.apiKey.Placeholder }); got == connectKeepPlaceholder || got == "" {
		t.Fatalf("new endpoint key placeholder = %q, want the plain paste hint", got)
	}
	if facts := uiEval(t, app, func() keyFacts { return sh.connectKeyFactsIn() }); facts.mask != '\u2022' || facts.value != "" {
		t.Fatalf("new endpoint key input must be masked and blank, got %+v", facts)
	}
}

// Every field is validated: the first bad field gets the error line (in the
// UI language) and focus, nothing reaches the host.
func TestConnectFormValidation(t *testing.T) {
	cases := []struct {
		name    string
		req     connectFormReq
		fill    func(st *connectFormState)
		wantErr string
		focus   func(st *connectFormState) *core.Node
	}{
		{"vendor id required", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.endpoint.SetValue("default")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Vendor id is required.", func(st *connectFormState) *core.Node { return st.vendor.Node }},
		{"vendor exists", connectFormReq{mode: connectModeVendor, vendors: []string{"openai"}}, func(st *connectFormState) {
			st.vendor.SetValue("OpenAI")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Vendor already exists.", func(st *connectFormState) *core.Node { return st.vendor.Node }},
		{"endpoint required", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Endpoint name is required.", func(st *connectFormState) *core.Node { return st.endpoint.Node }},
		{"protocol invalid", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("grpc")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).", func(st *connectFormState) *core.Node { return st.protocol.Node }},
		{"base url invalid", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("anthropic")
			st.baseURL.SetValue("api.example.com/v1")
		}, "Base URL must be an http(s) URL.", func(st *connectFormState) *core.Node { return st.baseURL.Node }},
		{"base url scheme", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("ftp://api.example.com/v1")
		}, "Base URL must be an http(s) URL.", func(st *connectFormState) *core.Node { return st.baseURL.Node }},
		{"endpoint exists", connectFormReq{mode: connectModeEndpoint, vendor: "relay", endpoints: []string{"eu", "us"}}, func(st *connectFormState) {
			st.endpoint.SetValue("EU")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://eu.relay.test/v1")
		}, "Endpoint already exists.", func(st *connectFormState) *core.Node { return st.endpoint.Node }},
		{"ctx window negative", connectFormReq{mode: connectModeEndpoint, vendor: "relay", endpoints: []string{"eu"}}, func(st *connectFormState) {
			st.endpoint.SetValue("ap")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://ap.relay.test/v1")
			st.ctxWin.SetValue("-1")
		}, "Context window must be a non-negative integer.", func(st *connectFormState) *core.Node { return st.ctxWin.Node }},
		{"max tokens not a number", connectFormReq{mode: connectModeEndpoint, vendor: "relay", endpoints: []string{"eu"}}, func(st *connectFormState) {
			st.endpoint.SetValue("ap")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://ap.relay.test/v1")
			st.ctxWin.SetValue("1000")
			st.maxTok.SetValue("lots")
		}, "Max tokens must be a non-negative integer.", func(st *connectFormState) *core.Node { return st.maxTok.Node }},
		{"limits max tokens", connectFormReq{mode: connectModeLimits, vendor: "openai", endpoint: "default", contextWindow: 1000, maxTokens: 5}, func(st *connectFormState) {
			st.maxTok.SetValue("-5")
		}, "Max tokens must be a non-negative integer.", func(st *connectFormState) *core.Node { return st.maxTok.Node }},
		{"url protocol", connectFormReq{mode: connectModeURL, vendor: "openai", endpoint: "default", protocol: "openai", baseURL: "https://api.openai.com/v1"}, func(st *connectFormState) {
			st.protocol.SetValue("ws")
		}, "Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).", func(st *connectFormState) *core.Node { return st.protocol.Node }},
		{"models empty", connectFormReq{mode: connectModeModels, vendor: "openai", endpoint: "default", models: []string{"gpt-a"}}, func(st *connectFormState) {
			st.models.SetValue("  \n\n")
		}, "Enter at least one model id.", func(st *connectFormState) *core.Node { return st.models.Node }},
	}
	for _, tc := range cases {
		sh, _, app, st := connectTestShell(t, "", nil)
		openConnectFormIn(t, app, sh, tc.req)
		uiEval(t, app, func() bool { tc.fill(sh.connectForm); return true })
		uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
		if got := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() }); got != tc.wantErr {
			t.Errorf("%s: errText = %q, want %q", tc.name, got, tc.wantErr)
		}
		if got := uiEval(t, app, func() *core.Node { return app.Focused() }); got != tc.focus(sh.connectForm) {
			t.Errorf("%s: focus not on the bad field", tc.name)
		}
		if got := st.savesSnapshot(); len(got) != 0 {
			t.Errorf("%s: invalid form reached the host: %+v", tc.name, got)
		}
		if sh.connectForm == nil {
			t.Errorf("%s: form closed on a validation error", tc.name)
		}
	}
}

// Valid saves carry the typed values: a new vendor (lowercased ids), a new
// endpoint with limits, a URL change, limits, and models split per line.
func TestConnectFormValidSaves(t *testing.T) {
	sh, _, app, st := connectTestShell(t, "", nil)
	open := func(req connectFormReq, fill func(*connectFormState)) ConnectConfigInfo {
		openConnectFormIn(t, app, sh, req)
		uiEval(t, app, func() bool { fill(sh.connectForm); return true })
		before := len(st.savesSnapshot())
		uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
		waitForUI(t, app, "saved", func() bool { return len(st.savesSnapshot()) == before+1 })
		return st.savesSnapshot()[len(st.savesSnapshot())-1]
	}
	got := open(connectFormReq{mode: connectModeVendor, vendors: []string{"openai"}}, func(st *connectFormState) {
		st.vendor.SetValue("My-Relay")
		st.vname.SetValue("My Relay")
		st.endpoint.SetValue("Default")
		st.protocol.SetValue("Anthropic")
		st.baseURL.SetValue(" https://relay.example.com/v1 ")
		st.apiKey.SetValue("sk-new-vendor-KEY-000000000")
	})
	want := ConnectConfigInfo{Mode: "vendor", Vendor: "my-relay", VendorName: "My Relay", Endpoint: "default", EndpointName: "Default",
		Protocol: "anthropic", BaseURL: "https://relay.example.com/v1", APIKey: "sk-new-vendor-KEY-000000000"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("vendor save = %+v\nwant %+v", got, want)
	}
	got = open(connectFormReq{mode: connectModeEndpoint, vendor: "relay", vendors: []string{"openai", "relay"}, endpoints: []string{"eu"}, protocol: "openai"}, func(st *connectFormState) {
		st.endpoint.SetValue("AP")
		st.baseURL.SetValue("https://ap.relay.test/v1")
		st.ctxWin.SetValue("200000")
		st.maxTok.SetValue("0")
	})
	want = ConnectConfigInfo{Mode: "endpoint", Vendor: "relay", Endpoint: "ap", EndpointName: "AP", Protocol: "openai", BaseURL: "https://ap.relay.test/v1", ContextWindow: 200000}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("endpoint save = %+v\nwant %+v", got, want)
	}
	got = open(connectFormReq{mode: connectModeURL, vendor: "openai", endpoint: "default", protocol: "openai", baseURL: "https://api.openai.com/v1"}, func(st *connectFormState) {
		st.baseURL.SetValue("https://proxy.example.com/openai/v1")
	})
	if got.BaseURL != "https://proxy.example.com/openai/v1" || got.Protocol != "openai" || got.Mode != "url" {
		t.Fatalf("url save = %+v", got)
	}
	got = open(connectFormReq{mode: connectModeLimits, vendor: "openai", endpoint: "default", contextWindow: 1000, maxTokens: 5}, func(st *connectFormState) {
		st.ctxWin.SetValue("300000")
		st.maxTok.SetValue("64000")
	})
	if got.ContextWindow != 300000 || got.MaxTokens != 64000 || got.Mode != "limits" {
		t.Fatalf("limits save = %+v", got)
	}
	got = open(connectFormReq{mode: connectModeModels, vendor: "openai", endpoint: "default", models: []string{"gpt-a"}}, func(st *connectFormState) {
		st.models.SetValue("gpt-a\n  gpt-b  \n\ngpt-a\ngpt-c")
	})
	if strings.Join(got.Models, ",") != "gpt-a,gpt-b,gpt-c" {
		t.Fatalf("models save = %v (want trimmed, unique, in order)", got.Models)
	}
}

// A host error lands in the error line through the safe mapping (the raw
// error - with its sentinel key - never shows) and the form stays open; esc
// cancels without saving and wipes the typed key.
func TestConnectFormHostErrorRedactedAndEscCancels(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(false))
	st.setSaveErr(errors.New(`persisting API key for openai/default: POST https://relay.test/v1/keys: status 500 {"detail":"key sk-sentinel-123 rejected"}`))
	uiEval(t, app, func() bool { app.Focus(sh.connectForm.apiKey.Node); return true })
	sim.InjectKeyBytes([]byte("sk-typed-KEY-000000000000"))
	waitForUI(t, app, "typed", func() bool { return sh.connectForm.apiKey.Value() == "sk-typed-KEY-000000000000" })
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "save attempted", func() bool { return len(st.savesSnapshot()) == 1 })
	if sh.connectForm == nil {
		t.Fatal("form closed on a host error")
	}
	errLine := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() })
	if errLine == "" || !strings.HasPrefix(errLine, "Request failed. Please retry shortly") {
		t.Fatalf("errText = %q, want the friendly mapping", errLine)
	}
	screen := uiText(t, app, sim)
	status := uiEval(t, app, func() string { return sh.statusText.Value })
	for _, rendered := range []string{errLine, screen, connectLastToast(sh), status} {
		if strings.Contains(rendered, "sk-sentinel-123") || strings.Contains(rendered, "Raw error") || strings.Contains(rendered, "sk-typed-KEY") {
			t.Fatalf("a key leaked into rendered text: %q", rendered)
		}
	}
	// The host saw the typed key once (it is the host's to persist), then esc
	// wipes the input and reopens the list without a second save.
	if got := st.savesSnapshot()[0].APIKey; got != "sk-typed-KEY-000000000000" {
		t.Fatalf("host did not receive the typed key: %q", got)
	}
	keyIn := uiEval(t, app, func() *widgets.Input { return sh.connectForm.apiKey })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "form closed by esc", func() bool { return sh.connectForm == nil })
	if len(st.savesSnapshot()) != 1 {
		t.Fatalf("esc saved the form: %+v", st.savesSnapshot())
	}
	if got := keyIn.Value(); got != "" {
		t.Fatalf("typed key survived esc in the input: %q", got)
	}
	waitForUI(t, app, "list reopened", func() bool { return sh.connectPanel != nil })
	if strings.Contains(uiText(t, app, sim), "sk-typed-KEY") {
		t.Fatal("typed key visible after esc")
	}
}

// zh: every fixed string of the form has a zh entry and the rendered form
// shows them (title, labels, placeholder, hint, buttons, error line, toast).
func TestConnectFormZhStrings(t *testing.T) {
	for _, key := range connectFormStrings {
		sh := &Shell{}
		sh.SetLanguage("zh")
		if got := sh.trUI(key); got == key {
			t.Errorf("zh translation missing for %q", key)
		}
	}
	sh, _, app, _ := connectTestShell(t, "zh", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(false))
	if got := uiEval(t, app, func() string { return sh.connectForm.dlg.Title.Value }); got != "端点密钥" {
		t.Fatalf("zh title = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.connectForm.apiKey.Placeholder }); got != "••••（留空保留当前密钥）" {
		t.Fatalf("zh placeholder = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.connectForm.clearKey.Label }); got != "清除密钥：关" {
		t.Fatalf("zh toggle label = %q", got)
	}
	uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
	waitForUI(t, app, "saved", func() bool { return sh.connectForm == nil })
	if got := connectLastToast(sh); got != "已保存" {
		t.Fatalf("zh toast = %q", got)
	}
	// Validation message in zh.
	openConnectFormIn(t, app, sh, connectFormReq{mode: connectModeVendor, vendors: []string{"openai"}})
	uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
	if got := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() }); got != "服务商 ID 不能为空。" {
		t.Fatalf("zh validation = %q", got)
	}
}

// connectFormStrings is every fixed string the form passes through trUI
// (labels, hints, titles, buttons, validation messages, toasts).
var connectFormStrings = []string{
	"Editing connections is unavailable in this session", "Editing", "new vendor", "new endpoint under %s",
	"New vendor", "Vendor key", "Endpoint key", "Base URL and protocol", "Limits", "Models", "Connection",
	"Vendor id (lowercase, e.g. openai, my-relay)", "Display name", "First endpoint name", "Endpoint name", "Protocol",
	"API key (optional)", "paste the API key; empty to skip", "Context window (0 = relay default)", "Max tokens (0 = relay default)",
	"API key", "paste the API key", "•••• (leave blank to keep current)", "Current key env var: %s",
	"Clear key: off", "Clear key: on", "Leave the key blank to keep the current one; Clear key removes it.",
	"Models (one id per line)", "r on the list replaces these with the discovered models; one id per line.",
	"ctrl+s save · esc cancel", "Save", "Cancel",
	"Vendor id is required.", "Vendor already exists.", "Endpoint name is required.", "Endpoint already exists.",
	"Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).", "Base URL must be an http(s) URL.",
	"Context window must be a non-negative integer.", "Max tokens must be a non-negative integer.", "Enter at least one model id.",
	"Key removed - applies from the next request", "Key updated - applies from the next request", "Saved",
}

// connectFormState helpers used by the table: setSaveErr records the next
// host error.
func (st *connectTestState) setSaveErr(err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.saveErr = err
}

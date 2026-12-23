package tui2

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// connectProtocols is the protocol vocabulary the forms accept (the config
// layer's discovery / provider set; AddEndpoint itself validates nothing).
var connectProtocols = []string{"openai", "openai-responses", "anthropic", "gemini", "copilot", "ollama"}

// connectKeepPlaceholder is shown in the masked key input of an edit: the
// stored key is never echoed, a blank input keeps it, "Clear key" removes it.
const connectKeepPlaceholder = "\u2022\u2022\u2022\u2022 (leave blank to keep current)"

// connectFormReq is what the /connect panel knows when it opens a form: the
// mode, the row's current non-secret values, the known vendor / endpoint names
// (for the "already exists" validation) and how to reopen the list afterwards.
// It never carries a key: hasKey says whether one exists.
type connectFormReq struct {
	mode          string
	vendor        string
	vendorName    string
	endpoint      string
	endpointName  string
	protocol      string
	baseURL       string
	keyEnvVar     string
	hasKey        bool
	vendorScoped  bool
	models        []string
	contextWindow int
	maxTokens     int
	vendors       []string
	endpoints     []string
}

type connectFormState struct {
	req      connectFormReq
	dlg      *widgets.Dialog
	vendor   *widgets.Input
	vname    *widgets.Input
	endpoint *widgets.Input
	protocol *widgets.Input
	baseURL  *widgets.Input
	apiKey   *widgets.Input
	clearKey *widgets.Button
	models   *widgets.Textarea
	ctxWin   *widgets.Input
	maxTok   *widgets.Input
	errText  *widgets.Text
	// clearSelected is the "Clear key" toggle; typing a key clears it and the
	// toggle clears the typed value (they are mutually exclusive).
	clearSelected bool
	inputs        []*widgets.Input
	reopen        func(string)
}

// openConnectForm opens the single /connect edit dialog for req. The panel is
// closed first and reopened (on the edited row) after a successful save.
func (s *Shell) openConnectForm(req connectFormReq, reopen func(string)) {
	if s.connectForm != nil || s.approval != nil {
		return
	}
	if s.opts.OnConnectSave == nil {
		s.toast(s.trUI("Editing connections is unavailable in this session"), s.theme.Warning)
		return
	}
	if s.connectPanel != nil {
		s.connectPanel.close()
	}
	if reopen == nil {
		reopen = func(string) { s.ui(s.OpenConnect) }
	}
	th := s.theme
	st := &connectFormState{req: req, reopen: reopen}
	cleanup := func() {
		// Wipe every input, above all the masked key: the typed secret must not
		// outlive the dialog in a detached widget.
		for _, in := range st.inputs {
			in.SetValue("")
		}
		if st.models != nil {
			st.models.SetValue("")
		}
		s.connectForm = nil
		st.dlg = nil
		reopen(connectRowID(req.vendor, req.endpoint))
	}
	title := s.connectFormTitle(req)
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "connect.form",
		Title:       title,
		Width:       92,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Card.Style.Height = core.Percent(92)
	dlg.Body.Style.Gap = 1
	errText := widgets.NewText("connect.form.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	addLabel := func(id, text string) {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
	}
	addHint := func(id, text string) {
		h := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord})
		h.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(h.Node)
	}
	input := func(id, value, placeholder string) *widgets.Input {
		in := widgets.NewInput(id, widgets.InputOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: placeholder, Value: value,
			OnSubmit: func(string) { s.saveConnectForm(st) }, OnCancel: dlg.Close,
		})
		in.Node.Style.Width = core.Percent(100)
		dlg.Body.AddChild(in.Node)
		st.inputs = append(st.inputs, in)
		return in
	}
	// The protocol list stays in English (it is the config vocabulary); only
	// the word "Protocol" is translated.
	protocolLabel := s.trUI("Protocol") + " (" + strings.Join(connectProtocols, ", ") + ")"
	addLabel("connect.form.scope.label", s.trUI("Editing")+": "+s.connectFormScope(req))
	switch req.mode {
	case connectModeVendor:
		addLabel("connect.form.vendor.label", s.trUI("Vendor id (lowercase, e.g. openai, my-relay)"))
		st.vendor = input("connect.form.vendor", "", "openai")
		addLabel("connect.form.vname.label", s.trUI("Display name"))
		st.vname = input("connect.form.vname", "", "OpenAI")
		addLabel("connect.form.endpoint.label", s.trUI("First endpoint name"))
		st.endpoint = input("connect.form.endpoint", "", "default")
		addLabel("connect.form.protocol.label", protocolLabel)
		st.protocol = input("connect.form.protocol", "openai", "openai")
		addLabel("connect.form.baseurl.label", s.trUI("Base URL"))
		st.baseURL = input("connect.form.baseurl", "", "https://api.example.com/v1")
		addLabel("connect.form.apikey.label", s.trUI("API key (optional)"))
		st.apiKey = input("connect.form.apikey", "", s.trUI("paste the API key; empty to skip"))
	case connectModeEndpoint:
		addLabel("connect.form.endpoint.label", s.trUI("Endpoint name"))
		st.endpoint = input("connect.form.endpoint", "", "default")
		addLabel("connect.form.protocol.label", protocolLabel)
		st.protocol = input("connect.form.protocol", connectDefaultProtocol(req.protocol), "openai")
		addLabel("connect.form.baseurl.label", s.trUI("Base URL"))
		st.baseURL = input("connect.form.baseurl", req.baseURL, "https://api.example.com/v1")
		addLabel("connect.form.apikey.label", s.trUI("API key (optional)"))
		st.apiKey = input("connect.form.apikey", "", s.trUI("paste the API key; empty to skip"))
		addLabel("connect.form.ctxwin.label", s.trUI("Context window (0 = relay default)"))
		st.ctxWin = input("connect.form.ctxwin", "0", "0")
		addLabel("connect.form.maxtok.label", s.trUI("Max tokens (0 = relay default)"))
		st.maxTok = input("connect.form.maxtok", "0", "0")
	case connectModeKey:
		addLabel("connect.form.apikey.label", s.trUI("API key"))
		placeholder := s.trUI("paste the API key")
		if req.hasKey {
			placeholder = s.trUI(connectKeepPlaceholder)
		}
		st.apiKey = input("connect.form.apikey", "", placeholder)
		if req.keyEnvVar != "" {
			addHint("connect.form.apikey.envhint", s.trUI("Current key env var:")+" "+req.keyEnvVar)
		}
		toggle := widgets.NewButton("connect.form.clearkey", widgets.ButtonOptions{
			Label: s.trUI("Clear key: off"), Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
			OnClick: func() {
				st.clearSelected = !st.clearSelected
				if st.clearSelected && st.apiKey != nil {
					st.apiKey.SetValue("")
				}
				s.syncConnectClearToggle(st)
			},
		})
		st.clearKey = toggle
		dlg.Body.AddChild(toggle.Node)
		addHint("connect.form.clearkey.hint", s.trUI("Leave the key blank to keep the current one; Clear key removes it."))
	case connectModeURL:
		addLabel("connect.form.protocol.label", protocolLabel)
		st.protocol = input("connect.form.protocol", connectDefaultProtocol(req.protocol), "openai")
		addLabel("connect.form.baseurl.label", s.trUI("Base URL"))
		st.baseURL = input("connect.form.baseurl", req.baseURL, "https://api.example.com/v1")
	case connectModeLimits:
		addLabel("connect.form.ctxwin.label", s.trUI("Context window (0 = relay default)"))
		st.ctxWin = input("connect.form.ctxwin", strconv.Itoa(req.contextWindow), "0")
		addLabel("connect.form.maxtok.label", s.trUI("Max tokens (0 = relay default)"))
		st.maxTok = input("connect.form.maxtok", strconv.Itoa(req.maxTokens), "0")
	case connectModeModels:
		addLabel("connect.form.models.label", s.trUI("Models (one id per line)"))
		ta := widgets.NewTextarea("connect.form.models", widgets.TextareaOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Value: strings.Join(req.models, "\n"),
			MinLines: 4, MaxLines: 10, EnterSubmits: false, OnCancel: dlg.Close,
		})
		dlg.Body.AddChild(ta.Node)
		st.models = ta
		addHint("connect.form.models.hint", s.trUI("r on the list replaces these with the discovered models; one id per line."))
	}
	// The masked key: never prefilled, value "" always; typing clears "Clear key".
	if st.apiKey != nil {
		st.apiKey.Mask = '\u2022'
		st.apiKey.OnChange = func(string) {
			if st.clearSelected {
				st.clearSelected = false
				s.syncConnectClearToggle(st)
			}
		}
	}
	hint := widgets.NewText("connect.form.hint", widgets.TextOptions{Text: s.trUI("ctrl+s save \u00b7 esc cancel"), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	saveBtn := widgets.NewButton("connect.form.save", widgets.ButtonOptions{Label: s.trUI("Save"), Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1), OnClick: func() { s.saveConnectForm(st) }})
	cancelBtn := widgets.NewButton("connect.form.cancel", widgets.ButtonOptions{Label: s.trUI("Cancel"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	saveBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	bindDialogScrollKeys(dlg)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.saveConnectForm(st)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	st.dlg = dlg
	s.connectForm = st
	focus := dlg.Root
	for _, in := range []*widgets.Input{st.vendor, st.endpoint, st.apiKey, st.protocol, st.ctxWin} {
		if in != nil {
			focus = in.Node
			break
		}
	}
	if focus == dlg.Root && st.models != nil {
		focus = st.models.Node
	}
	r := route.Route{Kind: route.Dialog, ID: "connect.form"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: focus, Modal: true, Close: dlg.Close, OnClose: cleanup})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func connectDefaultProtocol(current string) string {
	if strings.TrimSpace(current) == "" {
		return "openai"
	}
	return current
}

func (s *Shell) connectFormTitle(req connectFormReq) string {
	switch req.mode {
	case connectModeVendor:
		return s.trUI("New vendor")
	case connectModeEndpoint:
		return s.trUI("New endpoint")
	case connectModeKey:
		if req.vendorScoped {
			return s.trUI("Vendor key")
		}
		return s.trUI("Endpoint key")
	case connectModeURL:
		return s.trUI("Base URL and protocol")
	case connectModeLimits:
		return s.trUI("Limits")
	case connectModeModels:
		return s.trUI("Models")
	}
	return s.trUI("Connection")
}

func (s *Shell) connectFormScope(req connectFormReq) string {
	switch req.mode {
	case connectModeVendor:
		return s.trUI("new vendor")
	case connectModeEndpoint:
		return s.trUI("new endpoint under") + " " + req.vendor
	default:
		return connectRowLabel(req.vendor, req.endpoint)
	}
}

func connectRowLabel(vendor, endpoint string) string {
	if endpoint == "" {
		return vendor
	}
	return vendor + " / " + endpoint
}

func (s *Shell) syncConnectClearToggle(st *connectFormState) {
	if st == nil || st.clearKey == nil {
		return
	}
	label := s.trUI("Clear key: off")
	if st.clearSelected {
		label = s.trUI("Clear key: on")
	}
	st.clearKey.SetLabel(label)
}

// connectFormFail shows msg in the error line and focuses the field.
func (s *Shell) connectFormFail(st *connectFormState, in *core.Node, msg string) {
	st.errText.SetText(s.trUI(msg))
	if in != nil {
		s.app.Focus(in)
	}
}

// connectValidBaseURL accepts an absolute http(s) URL (AddEndpoint validates
// nothing; a typo here only surfaces as "no base URL configured" on the first
// request).
func connectValidBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func connectProtocolValid(p string) bool {
	for _, want := range connectProtocols {
		if p == want {
			return true
		}
	}
	return false
}

func connectNameTaken(name string, taken []string) bool {
	for _, t := range taken {
		if strings.EqualFold(t, name) {
			return true
		}
	}
	return false
}

func connectParseLimit(raw string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// saveConnectForm validates the visible fields, then hands one
// ConnectConfigInfo to the host. Key semantics as the host sees them: blank +
// toggle off = keep (APIKey "" and ClearKey false); typed = rotate (APIKey
// set); toggle on = clear (ClearKey true, APIKey ""). A host error lands in the
// error line through userFacingError (redacted) and the form stays open.
func (s *Shell) saveConnectForm(st *connectFormState) {
	if st == nil {
		return
	}
	st.errText.SetText("")
	req := st.req
	in := ConnectConfigInfo{
		Mode: req.mode, Vendor: req.vendor, VendorName: req.vendorName, Endpoint: req.endpoint, EndpointName: req.endpointName,
		Protocol: strings.ToLower(strings.TrimSpace(s.connectInputValue(st.protocol))),
		BaseURL:  strings.TrimSpace(s.connectInputValue(st.baseURL)),
	}
	if !s.connectValidate(st, &in) {
		return
	}
	if st.apiKey != nil {
		in.APIKey = strings.TrimSpace(st.apiKey.Value())
		if in.APIKey != "" {
			in.ClearKey = false
		}
	}
	if err := s.opts.OnConnectSave(in); err != nil {
		st.errText.SetText(compactOneLine(s.connectSafeError("save", in.Vendor, in.Endpoint, err), 120))
		return
	}
	// The typed key has reached the host; drop it before the dialog closes.
	if st.apiKey != nil {
		st.apiKey.SetValue("")
	}
	st.dlg.Close()
	if req.mode == connectModeKey {
		switch {
		case in.ClearKey:
			s.toast(s.trUI("Key removed - applies from the next request"), s.theme.Success)
		case in.APIKey != "":
			s.toast(s.trUI("Key updated - applies from the next request"), s.theme.Success)
		default:
			s.toast(s.trUI("Saved"), s.theme.Success)
		}
		return
	}
	s.toast(s.trUI("Saved"), s.theme.Success)
}

// connectValidate fills in from the visible fields mode by mode and reports
// whether it is saveable; the first bad field gets the error line and focus.
func (s *Shell) connectValidate(st *connectFormState, in *ConnectConfigInfo) bool {
	req := st.req
	switch req.mode {
	case connectModeVendor:
		in.Vendor = strings.ToLower(strings.TrimSpace(s.connectInputValue(st.vendor)))
		in.VendorName = strings.TrimSpace(s.connectInputValue(st.vname))
		in.Endpoint = strings.ToLower(strings.TrimSpace(s.connectInputValue(st.endpoint)))
		in.EndpointName = strings.TrimSpace(s.connectInputValue(st.endpoint))
		if in.Vendor == "" {
			s.connectFormFail(st, st.vendor.Node, "Vendor id is required.")
			return false
		}
		if connectNameTaken(in.Vendor, req.vendors) {
			s.connectFormFail(st, st.vendor.Node, "Vendor already exists.")
			return false
		}
		if in.Endpoint == "" {
			s.connectFormFail(st, st.endpoint.Node, "Endpoint name is required.")
			return false
		}
		if !s.connectValidateURLFields(st, in) {
			return false
		}
	case connectModeEndpoint:
		in.Endpoint = strings.ToLower(strings.TrimSpace(s.connectInputValue(st.endpoint)))
		in.EndpointName = strings.TrimSpace(s.connectInputValue(st.endpoint))
		if in.Endpoint == "" {
			s.connectFormFail(st, st.endpoint.Node, "Endpoint name is required.")
			return false
		}
		if connectNameTaken(in.Endpoint, req.endpoints) {
			s.connectFormFail(st, st.endpoint.Node, "Endpoint already exists.")
			return false
		}
		if !s.connectValidateEndpointFields(st, in) {
			return false
		}
	case connectModeKey:
		in.VendorScoped = req.vendorScoped
		in.ClearKey = st.clearSelected
	case connectModeURL:
		if !s.connectValidateURLFields(st, in) {
			return false
		}
	case connectModeLimits:
		if !s.connectValidateLimits(st, in) {
			return false
		}
	case connectModeModels:
		in.Models = connectParseModels(st.models.Value())
		if len(in.Models) == 0 {
			s.connectFormFail(st, st.models.Node, "Enter at least one model id.")
			return false
		}
	}
	return true
}

func (s *Shell) connectValidateURLFields(st *connectFormState, in *ConnectConfigInfo) bool {
	if !connectProtocolValid(in.Protocol) {
		s.connectFormFail(st, st.protocol.Node, "Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).")
		return false
	}
	if !connectValidBaseURL(in.BaseURL) {
		s.connectFormFail(st, st.baseURL.Node, "Base URL must be an http(s) URL.")
		return false
	}
	return true
}

func (s *Shell) connectValidateLimits(st *connectFormState, in *ConnectConfigInfo) bool {
	n, ok := connectParseLimit(s.connectInputValue(st.ctxWin))
	if !ok {
		s.connectFormFail(st, st.ctxWin.Node, "Context window must be a non-negative integer.")
		return false
	}
	in.ContextWindow = n
	m, ok := connectParseLimit(s.connectInputValue(st.maxTok))
	if !ok {
		s.connectFormFail(st, st.maxTok.Node, "Max tokens must be a non-negative integer.")
		return false
	}
	in.MaxTokens = m
	return true
}

func (s *Shell) connectValidateEndpointFields(st *connectFormState, in *ConnectConfigInfo) bool {
	if !s.connectValidateURLFields(st, in) {
		return false
	}
	return s.connectValidateLimits(st, in)
}

// connectParseModels splits the textarea into unique, trimmed ids.
func connectParseModels(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(text, "\n") {
		id := strings.TrimSpace(line)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (s *Shell) connectInputValue(in *widgets.Input) string {
	if in == nil {
		return ""
	}
	return in.Value()
}

// connectFormErrorText reads the form's error line (used in tests).
func (s *Shell) connectFormErrorText() string {
	if s == nil || s.connectForm == nil || s.connectForm.errText == nil {
		return ""
	}
	return s.connectForm.errText.Value
}

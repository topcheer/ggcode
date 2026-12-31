package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/safego"
)

func (s *Shell) modelSummary() string {
	info := s.info()
	vendor := info.Vendor
	if vendor == "" {
		vendor = s.opts.Vendor
	}
	model := info.Model
	if model == "" {
		model = s.opts.Model
	}
	if model == "" && vendor == "" {
		return "not configured"
	}
	if vendor != "" && model != "" {
		return model + " \u00b7 " + vendor
	}
	if model != "" {
		return model
	}
	return vendor
}

func modelOptionVendorName(o ModelOption) string {
	if strings.TrimSpace(o.VendorName) != "" {
		return o.VendorName
	}
	return o.Vendor
}

func modelOptionEndpointName(o ModelOption) string {
	if strings.TrimSpace(o.EndpointName) != "" {
		return o.EndpointName
	}
	return o.Endpoint
}

func (s *Shell) modelOptionDetail(o ModelOption, current bool) string {
	vendor := modelOptionVendorName(o)
	endpoint := modelOptionEndpointName(o)
	detail := vendor
	if endpoint != "" {
		if detail != "" {
			detail += " / " + endpoint
		} else {
			detail = endpoint
		}
	}
	if o.KeyStatus != "" {
		if detail != "" {
			detail += " · " + s.trUI(o.KeyStatus)
		} else {
			detail = s.trUI(o.KeyStatus)
		}
	}
	if current {
		if detail != "" {
			detail += " · " + s.trUI("current")
		} else {
			detail = s.trUI("current")
		}
	}
	return detail
}

func (s *Shell) isCurrentModel(o ModelOption) bool {
	info := s.info()
	model := strings.TrimSpace(info.Model)
	if model == "" {
		model = strings.TrimSpace(s.opts.Model)
	}
	if model != "" && !strings.EqualFold(strings.TrimSpace(o.Model), model) {
		return false
	}
	if o.Vendor != "" {
		vendor := strings.TrimSpace(info.Vendor)
		if vendor == "" {
			vendor = strings.TrimSpace(s.opts.Vendor)
		}
		if vendor != "" && !strings.EqualFold(o.Vendor, vendor) {
			return false
		}
	}
	if o.Endpoint != "" {
		endpoint := strings.TrimSpace(info.Endpoint)
		if endpoint != "" && !strings.EqualFold(o.Endpoint, endpoint) {
			return false
		}
	}
	return true
}

// OpenModelPicker opens the model switcher modal.
func (s *Shell) OpenModelPicker() {
	s.openModelPicker("")
}

// handleModelSlash is /model (and /models, /provider) with the argument the
// dispatcher used to drop (audit follow-up 4). "/model <text>" switches
// straight to the first option whose model name or vendor/model contains the
// text (case-insensitive), through the picker's own switchModel; "/provider
// <vendor>" and a "/model <text>" that matches nothing open the picker
// pre-filtered to the text so the human picks from what it matches. Without an
// argument the picker opens unfiltered.
func (s *Shell) handleModelSlash(cmd, arg string) {
	text := strings.ToLower(strings.TrimSpace(arg))
	if text == "" {
		s.OpenModelPicker()
		return
	}
	if cmd != "/provider" {
		if opt, ok := s.findModelOption(text); ok && s.switchModel(opt) {
			return
		}
	}
	s.openModelPicker(text)
}

// findModelOption returns the first option whose model name, or vendor/model
// pair, contains text (already lower-cased).
func (s *Shell) findModelOption(text string) (ModelOption, bool) {
	for _, opt := range s.modelOptions {
		if strings.Contains(strings.ToLower(opt.Model), text) ||
			strings.Contains(strings.ToLower(opt.Vendor+"/"+opt.Model), text) {
			return opt, true
		}
	}
	return ModelOption{}, false
}

// openModelPicker opens the model switcher modal, filtered to query ("" for
// every option): the filter box shows the query so the human sees why the
// list is short and can widen it.
func (s *Shell) openModelPicker(query string) {
	// No running gate: the legacy TUI opens its model panel during a run
	// (internal/tui/commands.go /model -> openModelPanel, no guard) and the
	// switch reaches the agent through OnModelSwitch -> SetProvider under the
	// agent lock, so the running turn's next request already uses the new
	// model. Refusing with "Run in progress" left the human unable to switch
	// models from the local UI while the IM /model command could.
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	if s.modelOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if len(s.modelOptions) == 0 {
		s.toast("No configured models are available", s.theme.Warning)
		return
	}
	s.modelOpen = true
	th := s.theme
	cleanup := func() {
		s.modelOpen = false
		s.modelDLG = nil
		s.modelIn = nil
		s.modelSel = nil
		s.modelHint = nil
		s.modelHits = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "model-picker",
		Title:       s.trUI("Switch model"),
		Width:       68,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	filter := widgets.NewInput("model.filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Filter models, vendors or endpoints\u2026"),
		OnChange:    s.filterModels,
		OnSubmit:    func(string) { s.selectModelFromPicker() },
		OnCancel:    func() { dlg.Close() },
	})
	sel := widgets.NewSelect("model.list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    8,
		OnSelect: func(item widgets.SelectItem, index int) {
			s.selectModelFromPicker()
		},
	})
	origFilterKey := filter.Node.KeyFunc
	filter.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		switch ev.Key {
		case core.KeyUp, core.KeyDown, core.KeyHome, core.KeyEnd:
			if sel.Node.KeyFunc != nil && sel.Node.KeyFunc(sel.Node, ev) {
				s.updateModelPickerHint()
				return true
			}
		}
		// ctrl+x logs ggcode out of the highlighted login-based vendor.
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 'x' || ev.Rune == 'X') {
			if s.logoutHighlightedVendor() {
				return true
			}
		}
		// ctrl+d lists the models of the highlighted option's endpoint (the
		// /connect discovery; audit finding: /model could only pick configured
		// models). A chord like ctrl+x, not the bare "d" of /connect: the filter
		// box has the focus here and a bare "d" is the first letter of
		// "deepseek" - /connect fires its single keys only while its filter is
		// unfocused (connectPanelKey).
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 'd' || ev.Rune == 'D') {
			if s.discoverModelsFromPicker() {
				return true
			}
		}
		if origFilterKey != nil {
			return origFilterKey(n, ev)
		}
		return false
	}
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(filter.Node)
	dlg.Body.AddChild(sel.Node)
	hint := widgets.NewText("model.hint", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.modelDLG = dlg
	s.modelIn = filter
	s.modelSel = sel
	s.modelHint = hint
	if query != "" {
		// A pre-filtered open shows the query in the box (the slash command's
		// argument), so the short list explains itself.
		filter.SetValue(query)
	}
	s.filterModels(query)
	r := route.Route{Kind: route.Dialog, ID: "model.picker"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: filter.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) filterModels(query string) {
	if s.modelSel == nil {
		return
	}
	q := strings.ToLower(strings.TrimSpace(query))
	s.modelHits = nil
	items := make([]widgets.SelectItem, 0, len(s.modelOptions))
	currentIdx := -1
	for i, opt := range s.modelOptions {
		hay := strings.ToLower(strings.Join([]string{opt.Model, opt.Vendor, opt.VendorName, opt.Endpoint, opt.EndpointName}, " "))
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		cur := s.isCurrentModel(opt)
		if cur && currentIdx < 0 {
			currentIdx = len(s.modelHits)
		}
		s.modelHits = append(s.modelHits, i)
		items = append(items, widgets.SelectItem{
			ID:          fmt.Sprintf("model-%d", i),
			Label:       opt.Model,
			Description: s.modelOptionDetail(opt, cur),
		})
	}
	s.modelSel.SetItems(items)
	if currentIdx >= 0 {
		s.modelSel.SetSelected(currentIdx)
	}
	if s.modelHint != nil {
		s.modelHint.SetText(s.modelPickerHint(len(items)))
	}
}

// highlightedModelOption is the option under the picker's cursor, if any.
func (s *Shell) highlightedModelOption() (ModelOption, bool) {
	if s.modelSel == nil || len(s.modelHits) == 0 {
		return ModelOption{}, false
	}
	idx := s.modelSel.SelectedIndex()
	if idx < 0 || idx >= len(s.modelHits) {
		return ModelOption{}, false
	}
	return s.modelOptions[s.modelHits[idx]], true
}

// modelPickerHint is the picker's footer: the count and, for a vendor that
// takes a login instead of a key, what the highlighted entry offers - enter
// logs in, ctrl+x logs out.
func (s *Shell) modelPickerHint(count int) string {
	var hint string
	switch {
	case count == 0:
		hint = "No matching models \u00b7 esc close"
	case count == 1:
		hint = "1 model \u00b7 enter switch \u00b7 esc close"
	default:
		hint = fmt.Sprintf("%d models \u00b7 \u2191\u2193 navigate \u00b7 enter switch \u00b7 esc close", count)
	}
	if opt, ok := s.highlightedModelOption(); ok && opt.LoginBased {
		action := s.trUI("ctrl+x logs out")
		if opt.LoginNeeded {
			action = s.trUI("enter logs in (opens the browser)")
		}
		hint = strings.Replace(hint, " \u00b7 esc close", " \u00b7 "+action+" \u00b7 esc close", 1)
	}
	if s.opts.OnConnectDiscover != nil && count > 0 {
		hint = strings.Replace(hint, " \u00b7 esc close", " \u00b7 "+s.trUI("ctrl+d discover")+" \u00b7 esc close", 1)
	}
	return hint
}

// discoverModelsFromPicker runs the /connect discovery for the highlighted
// option's endpoint through the same host hooks (OnConnectDiscover resolves on
// the UI goroutine, the listing runs off it, OnConnectDiscovered persists - the
// host then refreshes the options, which re-filters the open picker). The
// filter is cleared so the freshly listed models are visible whatever the
// query was. It reports whether the key was consumed (true even when nothing
// can run: the toast says why).
func (s *Shell) discoverModelsFromPicker() bool {
	if s.opts.OnConnectDiscover == nil {
		s.toast(s.trUI("Model discovery is unavailable in this session"), s.theme.Warning)
		return true
	}
	opt, ok := s.highlightedModelOption()
	if !ok {
		return true
	}
	label := opt.Vendor
	if ep := modelOptionEndpointName(opt); ep != "" {
		label += " / " + ep
	}
	if s.connectDiscoverBusy {
		s.toast(s.trUI("Discovery already in progress"), s.theme.Warning)
		return true
	}
	fail := func(err error) {
		s.toast(fmt.Sprintf(s.trUI("Discovery failed: %s"), s.connectSafeError("discover", opt.Vendor, opt.Endpoint, err)), s.theme.Danger)
		s.SetStatus(s.trUI("Discovery failed") + " \u00b7 " + label)
	}
	if s.modelIn != nil {
		s.modelIn.SetValue("")
	}
	list, err := s.opts.OnConnectDiscover(opt.Vendor, opt.Endpoint)
	if err != nil {
		fail(err)
		return true
	}
	s.connectDiscoverBusy = true
	s.SetStatus(s.trUI("Discovering models") + " \u00b7 " + label)
	safego.Go("tui2-model-discover", func() {
		models, err := list()
		s.ui(func() {
			s.connectDiscoverBusy = false
			if err != nil {
				fail(err)
				return
			}
			if s.opts.OnConnectDiscovered != nil {
				if err := s.opts.OnConnectDiscovered(opt.Vendor, opt.Endpoint, models); err != nil {
					fail(err)
					return
				}
			}
			s.toast(fmt.Sprintf(s.trUI("Discovered %d models"), len(models))+" \u00b7 "+label, s.theme.Success)
			s.SetStatus(fmt.Sprintf(s.trUI("Discovered %d models"), len(models)) + " \u00b7 " + label)
			// The host's persist normally refreshes the options (SetModelOptions
			// re-filters); without it the cleared filter is applied here.
			if s.modelOpen && s.modelIn != nil && s.modelSel != nil {
				s.filterModels(s.modelIn.Value())
			}
		})
	})
	return true
}

// updateModelPickerHint refreshes the footer after the cursor moved.
func (s *Shell) updateModelPickerHint() {
	if s.modelHint != nil {
		s.modelHint.SetText(s.modelPickerHint(len(s.modelHits)))
	}
}

// SetModelOptions replaces the picker's option snapshot. modelOptions is read
// by the /model picker (filterModels / highlightedModelOption), the status-bar
// dropdown (OpenModelDropdown) and the onboarding summary, all of which take a
// copy in New() - a vendor or model added through /connect stayed invisible
// until restart. The host calls this after every connect save/delete; the call
// is marshalled onto the UI goroutine because the host's callbacks run on the
// UI thread already in practice, but a background save may not. An open picker
// is re-filtered around its current query (selection kept when the model still
// exists), and an open status dropdown has its rows rebuilt in place.
func (s *Shell) SetModelOptions(opts []ModelOption) {
	if s == nil {
		return
	}
	apply := func() {
		s.modelOptions = append([]ModelOption(nil), opts...)
		if s.modelOpen && s.modelIn != nil && s.modelSel != nil {
			// Re-run the filter: the cursor lands on the current model like a
			// fresh open does, so a newly added current model is selected.
			s.filterModels(s.modelIn.Value())
		}
		if s.modelDropdown != nil {
			items, selected := s.modelDropdownItems()
			s.modelDropdown.SetItems(items)
			s.modelDropdown.Select.SetSelected(selected)
		}
		if s.onboardPanel != nil {
			s.onboardPanel.refresh(true)
		}
	}
	s.ui(apply)
}

// logoutHighlightedVendor drops ggcode's login of the highlighted login-based
// vendor (ctrl+x). It reports whether the key was consumed: a vendor without
// a login to drop leaves the key alone.
func (s *Shell) logoutHighlightedVendor() bool {
	opt, ok := s.highlightedModelOption()
	if !ok || !opt.LoginBased || opt.LoginNeeded {
		return false
	}
	if s.opts.OnVendorLogout == nil {
		s.toast(s.trUI("Logout is unavailable in this session"), s.theme.Warning)
		return true
	}
	name := modelOptionVendorName(opt)
	stillLoggedIn, err := s.opts.OnVendorLogout(opt.Vendor)
	if err != nil {
		s.toast(fmt.Sprintf(s.trUI("Logout failed: %s"), err.Error()), s.theme.Danger)
		return true
	}
	s.markVendorLoggedOut(opt.Vendor, stillLoggedIn)
	switch {
	case stillLoggedIn:
		// Another login of the vendor (the DevEco Code CLI's) still works.
		s.toast(s.trUI("Logged out")+" \u00b7 "+s.trUI("another login remains"), s.theme.Success)
		s.SetStatus(name + ": " + s.trUI("logged in"))
	default:
		s.toast(fmt.Sprintf(s.trUI("Logged out of %s"), name), s.theme.Success)
		s.SetStatus(name + ": " + s.trUI("not logged in"))
	}
	if s.modelOpen && s.modelIn != nil {
		s.filterModels(s.modelIn.Value())
	}
	return true
}

// markVendorLoggedOut restates the vendor's options after ggcode's login was
// dropped: still a login (another one remains) or none (choose to log in).
func (s *Shell) markVendorLoggedOut(vendor string, stillLoggedIn bool) {
	for i := range s.modelOptions {
		if !strings.EqualFold(s.modelOptions[i].Vendor, vendor) || !s.modelOptions[i].LoginBased {
			continue
		}
		s.modelOptions[i].LoginNeeded = !stillLoggedIn
		s.modelOptions[i].KeyStatus = "not logged in: enter to log in"
		if stillLoggedIn {
			s.modelOptions[i].KeyStatus = "logged in"
		}
	}
}

func (s *Shell) selectModelFromPicker() {
	if s.modelSel == nil || s.modelDLG == nil || len(s.modelHits) == 0 {
		return
	}
	idx := s.modelSel.SelectedIndex()
	if idx < 0 || idx >= len(s.modelHits) {
		return
	}
	if s.switchModel(s.modelOptions[s.modelHits[idx]]) {
		s.modelDLG.Close()
	}
}

// switchModel applies opt through the host's OnModelSwitch. It reports whether
// the surface that asked (picker dialog or status-bar dropdown) should close;
// rejections keep it open with a toast.
func (s *Shell) switchModel(opt ModelOption) bool {
	if opt.KeyMissing {
		s.toast(fmt.Sprintf(s.trUI("API key missing for %s"), modelOptionVendorName(opt)), s.theme.Warning)
		return false
	}
	if opt.LoginNeeded {
		// The vendor takes a login, not a key: do it now; the switch is
		// applied once the session lands.
		s.startVendorLogin(opt)
		return false
	}
	if s.isCurrentModel(opt) {
		s.SetStatus("Already using " + opt.Model)
		return true
	}
	if s.opts.OnModelSwitch == nil {
		s.toast(s.trUI("Model switching is unavailable in this session"), s.theme.Warning)
		return false
	}
	if err := s.opts.OnModelSwitch(opt.Vendor, opt.Endpoint, opt.Model); err != nil {
		s.toast("Switch failed: "+err.Error(), s.theme.Danger)
		return false
	}
	s.updateInfo()
	s.SetStatus(fmt.Sprintf("Model: %s · %s", opt.Model, s.modelOptionDetail(opt, false)))
	// D4 (S4#54): the phone sees the same (translated) notice as the toast,
	// projected without a transcript row.
	if s.running {
		// The provider is swapped under the agent lock; the in-flight turn's
		// next request picks it up.
		msg := fmt.Sprintf(s.trUI("Switched model to %s"), opt.Model) + " · " + s.trUI("applies from the next request")
		s.toast(msg, s.theme.Success)
		s.ProjectSystemLine(msg)
		return true
	}
	msg := fmt.Sprintf(s.trUI("Switched model to %s"), opt.Model)
	s.toast(msg, s.theme.Success)
	s.ProjectSystemLine(msg)
	return true
}

// startVendorLogin logs into the vendor of opt when it takes a login instead
// of an API key (DevEco Code): the host starts the callback server and opens
// the browser, the page URL is shown while the answer is awaited, and the
// model switch that asked for it is applied once the session is stored.
func (s *Shell) startVendorLogin(opt ModelOption) {
	if s.vendorLoginBusy {
		s.toast(s.trUI("Login already in progress"), s.theme.Warning)
		return
	}
	if s.opts.OnVendorLogin == nil {
		s.toast(s.trUI("Login is unavailable in this session"), s.theme.Warning)
		return
	}
	name := modelOptionVendorName(opt)
	s.vendorLoginBusy = true
	s.SetStatus(name + ": " + s.trUI("waiting for the browser login"))
	s.toast(s.trUI("Opening the browser for the login")+" ("+name+")", s.theme.Warning)
	safego.Go("tui2-vendor-login", func() {
		who, err := s.opts.OnVendorLogin(opt.Vendor, func(url string, openErr error) {
			s.ui(func() {
				if openErr != nil {
					s.appendEntry(&Entry{Kind: EntrySystem, Text: name + ": " + s.trUI("the browser did not open; sign in at") + "\n" + url}, true)
				}
				s.SetStatus(name + ": " + s.trUI("waiting for the browser login"))
			})
		})
		s.ui(func() {
			s.vendorLoginBusy = false
			if err != nil {
				s.toast(fmt.Sprintf(s.trUI("Login failed: %s"), err.Error()), s.theme.Danger)
				s.SetStatus(name + ": " + s.trUI("login failed"))
				return
			}
			s.markVendorLoggedIn(opt.Vendor)
			if who = strings.TrimSpace(who); who != "" {
				s.SetStatus(name + ": " + fmt.Sprintf(s.trUI("logged in as %s"), who))
				s.toast(fmt.Sprintf(s.trUI("Connected to %s"), name)+" ("+who+")", s.theme.Success)
			} else {
				s.toast(fmt.Sprintf(s.trUI("Connected to %s"), name), s.theme.Success)
			}
			if s.modelOpen && s.modelIn != nil {
				s.filterModels(s.modelIn.Value())
			}
			// The switch the login was asked for; the picker closes on success
			// as it does for any other switch.
			loggedIn := opt
			loggedIn.LoginNeeded = false
			loggedIn.KeyStatus = "logged in"
			if s.switchModel(loggedIn) && s.modelDLG != nil {
				s.modelDLG.Close()
			}
		})
	})
}

// markVendorLoggedIn clears the login marker of the vendor's options now that
// the session is stored.
func (s *Shell) markVendorLoggedIn(vendor string) {
	for i := range s.modelOptions {
		if strings.EqualFold(s.modelOptions[i].Vendor, vendor) && s.modelOptions[i].LoginNeeded {
			s.modelOptions[i].LoginNeeded = false
			s.modelOptions[i].KeyStatus = "logged in"
		}
	}
}

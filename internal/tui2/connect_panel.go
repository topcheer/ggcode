package tui2

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/security"
)

// connectRawErrorMarks are the suffixes provider.UserFacingErrorLang appends
// when it has no specific mapping (" Raw error: ..." / "。原始错误：...").
var connectRawErrorMarks = []string{" Raw error: ", "。原始错误："}

// ConnectRefusal is a host's reasoned "no" to a /connect action - the active
// or session-scoped selection refuses a delete, and the reason says what to
// do instead. connectSafeError shows its text verbatim (redacted): the
// provider mapping would replace it with "Request failed. Please retry
// shortly" and the raw tail that carried the reason is dropped (#6222 review).
//
// Reason is the English sentence and stays what Error() returns. Key is that
// sentence as a catalog key with Args its placeholders, so the panel renders
// the refusal in the interface language (#6232 A8b-1: zh users used to get
// "删除失败：<English>"); with Key empty the Reason is shown as written.
type ConnectRefusal struct {
	Reason string
	Key    string
	Args   []any
}

func (e *ConnectRefusal) Error() string { return e.Reason }

// connectSafeError is the only way a host error of the /connect page reaches
// the screen. The page is where keys are typed, so a discovery / save error is
// the likeliest place for a gateway to echo a key back; the friendly mapping
// is shown and the raw tail is dropped (not merely masked: the display
// redactor only recognises key-shaped values of realistic length, and a relay
// may echo anything). The raw text is never logged either - only the fact.
// A *ConnectRefusal is the host's own sentence, not a relay's: it is shown
// as written, redacted.
func (s *Shell) connectSafeError(op, vendor, endpoint string, err error) string {
	if err == nil {
		return ""
	}
	var refusal *ConnectRefusal
	if errors.As(err, &refusal) && refusal != nil {
		debug.Log("tui2-connect", "%s refused for %s/%s", op, vendor, endpoint)
		text := refusal.Reason
		if refusal.Key != "" {
			text = fmt.Sprintf(s.trUI(refusal.Key), refusal.Args...)
		}
		return security.RedactForDisplay(strings.TrimSpace(text))
	}
	debug.Log("tui2-connect", "%s failed for %s/%s", op, vendor, endpoint)
	msg := s.userFacingError(err)
	for _, mark := range connectRawErrorMarks {
		if i := strings.Index(msg, mark); i >= 0 {
			msg = msg[:i]
			break
		}
	}
	return security.RedactForDisplay(strings.TrimSpace(msg))
}

// connectModes are the ConnectConfigInfo.Mode values the forms save as.
const (
	connectModeVendor   = "vendor"   // new vendor + its first endpoint
	connectModeEndpoint = "endpoint" // new endpoint under an existing vendor
	connectModeKey      = "key"      // rotate / clear the endpoint or vendor key
	connectModeURL      = "url"      // protocol + base URL
	connectModeLimits   = "limits"   // context window / max tokens
	connectModeModels   = "models"   // the endpoint's model list
)

// connectRowID identifies one row: the vendor and endpoint joined by a unit
// separator so a vendor-without-endpoint row (Endpoint "") is distinct from
// its "default" endpoint and from another vendor's same-named endpoint.
func connectRowID(vendor, endpoint string) string { return vendor + "\x1f" + endpoint }

// connectGlyph is the row marker by key status: filled for a usable credential
// (own key, vendor key, oauth, connected or logged in - the host emits "logged
// in" for a DevEco login, so a logged-in row must not read hollow, #6222
// review), hollow for key missing / not logged in / not connected. Unknown
// statuses (a host extending the vocabulary) read as hollow so they never
// claim a working credential.
func connectGlyph(keyStatus string) string {
	switch keyStatus {
	case "key ready", "vendor key", "oauth", "connected", "logged in":
		return "\u25cf"
	}
	return "\u25cb"
}

// connectModelsSuffix renders the model count and the current-selection marker
// of a row ("3 models · (current)"); a row without models says so instead of
// "0 models" so the user knows discovery (r) is the next step.
func (s *Shell) connectModelsSuffix(info ConnectInfo) string {
	var parts []string
	if n := len(info.Models); n > 0 {
		parts = append(parts, fmt.Sprintf(s.trUI("%d models"), n))
	} else {
		parts = append(parts, s.trUI("no models"))
	}
	if info.Active {
		parts = append(parts, s.trUI("(current)"))
	}
	return strings.Join(parts, " \u00b7 ")
}

// connectItem is one list row: "glyph vendor / endpoint" with the description
// "protocol · status · N models · (current)". Vendor and endpoint names come
// from the host (display names fall back to the ids); nothing here can carry a
// key value because ConnectInfo has no key field.
func (s *Shell) connectItem(info ConnectInfo) widgets.SelectItem {
	label := connectGlyph(info.KeyStatus) + " " + info.Vendor
	if info.Endpoint != "" {
		label += " / " + info.Endpoint
	} else {
		label += " / " + s.trUI("(no endpoint)")
	}
	desc := info.Protocol
	if desc == "" {
		desc = s.trUI("(no protocol)")
	}
	parts := []string{desc, s.trUI(info.KeyStatus), s.connectModelsSuffix(info)}
	return widgets.SelectItem{
		ID:          connectRowID(info.Vendor, info.Endpoint),
		Label:       label,
		Description: strings.Join(parts, " \u00b7 "),
	}
}

// connectHaystack is the lowercase filter text of a row: ids, display names,
// protocol, base URL and every model id.
func connectHaystack(info ConnectInfo) string {
	return strings.ToLower(strings.Join([]string{
		info.Vendor, info.VendorName, info.Endpoint, info.EndpointName, info.Protocol, info.BaseURL,
		strings.Join(info.Models, " "),
	}, " "))
}

// connectDetail renders the Markdown detail pane: vendor, endpoint, protocol,
// base URL, auth status (with the env var NAME when the key comes from one),
// the first models and the limits (0 = relay default). No key value can appear
// here: the only key-related inputs are the status string and the NAME.
func (s *Shell) connectDetail(info ConnectInfo) string {
	var b strings.Builder
	b.WriteString("**" + s.trUI("Vendor") + "**: " + info.Vendor + "\n")
	b.WriteString("**" + s.trUI("Endpoint") + "**: " + connectEndpointLabel(info, s.trUI("(no endpoint)")) + "\n")
	b.WriteString("**" + s.trUI("Protocol") + "**: " + connectOrUnset(info.Protocol, s.trUI("(not set)")) + "\n")
	b.WriteString("**" + s.trUI("Base URL") + "**: " + connectOrUnset(info.BaseURL, s.trUI("(not set)")) + "\n")
	auth := s.trUI(info.KeyStatus)
	if info.KeyEnvVar != "" {
		auth += " \u00b7 " + fmt.Sprintf(s.trUI("env %s"), info.KeyEnvVar)
	}
	if info.AuthType != "" {
		auth += " \u00b7 " + info.AuthType
	}
	b.WriteString("**" + s.trUI("Auth") + "**: " + auth + "\n")
	b.WriteString("**" + s.trUI("Models") + "**: " + s.connectModelsLine(info.Models) + "\n")
	b.WriteString("**" + s.trUI("Limits") + "**: " + fmt.Sprintf(s.trUI("context window %d \u00b7 max tokens %d"), info.ContextWindow, info.MaxTokens) +
		" \u00b7 " + s.trUI("0 = relay default") + "\n")
	// A row that offers a vendor login (S5#40 / S5#41) says which and how.
	if line := s.connectLoginDetail(info); line != "" {
		b.WriteString("**" + s.trUI("Login") + "**: " + line + "\n")
	}
	if info.Active {
		b.WriteString("**" + s.trUI("Active selection") + "**: " + s.trUI("(current)") + "\n")
	}
	return b.String()
}

func connectEndpointLabel(info ConnectInfo, fallback string) string {
	if info.Endpoint == "" {
		return fallback
	}
	if info.EndpointName != "" {
		return info.Endpoint + " (" + info.EndpointName + ")"
	}
	return info.Endpoint
}

func connectOrUnset(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// connectModelsLine is "N configured: first, eight, ids" (first 8 only).
func (s *Shell) connectModelsLine(models []string) string {
	if len(models) == 0 {
		return s.trUI("none")
	}
	head := models
	more := ""
	if len(models) > 8 {
		head = models[:8]
		more = " \u00b7 " + s.trUI("...")
	}
	return fmt.Sprintf(s.trUI("%d configured"), len(models)) + ": " + strings.Join(head, ", ") + more
}

// OpenConnect opens the /connect page: one row per vendor endpoint across every
// vendor, with key / URL / limits / models editing, discovery and deletion.
func (s *Shell) OpenConnect() {
	s.openConnectSelecting("")
}

// openConnectSelecting opens the page with one row selected (after a form save
// the list reopens on the row that was edited). When the panel is already open
// (a delete confirmation or a discovery ran on top of it) it is refreshed in
// place instead of torn down and rebuilt.
func (s *Shell) openConnectSelecting(selectID string) {
	if s.connectPanel != nil {
		if selectID != "" {
			s.connectPanel.selectByID(selectID)
		}
		s.connectPanel.refresh(true)
		return
	}
	if s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.ConnectProvider == nil {
		s.toast(s.trUI("Connections are not available here"), s.theme.Warning)
		return
	}
	// Rows are re-read from the host on every refresh (a delete, a discovery or
	// a save changes them while the panel is open); nothing is captured here.
	fresh := s.connectInfos
	reopen := func(id string) {
		s.ui(func() { s.openConnectSelecting(id) })
	}
	s.connectPanel = s.openListPanel(listPanelConfig{
		ID:          "connect.panel",
		Title:       s.trUI("Connections"),
		ListTitle:   s.trUI("Endpoints"),
		Placeholder: s.trUI("Filter vendors, endpoints or models\u2026"),
		Width:       96,
		LeftWidth:   &connectLeftWidth,
		SelectedID:  selectID,
		Items: func(q string) []widgets.SelectItem {
			return s.connectItems(fresh(), q)
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			info, ok := s.connectInfoFor(fresh(), pl)
			if !ok {
				return ""
			}
			return s.connectDetail(info)
		},
		Hint: s.connectHint,
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			if info, ok := s.connectInfoFor(fresh(), pl); ok {
				s.connectActivate(info)
			}
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			return s.connectPanelKey(fresh(), pl, ev, reopen)
		},
		OnClose: func() { s.connectPanel = nil },
		Actions: s.connectActions(reopen),
	})
}

// connectInfos is the current host snapshot (nil without a provider).
func (s *Shell) connectInfos() []ConnectInfo {
	if s.opts.ConnectProvider == nil {
		return nil
	}
	return s.opts.ConnectProvider()
}

// connectLeftWidth gives the list pane a little more room than the default
// 42% so a long vendor / endpoint pair and its status line stay readable.
var connectLeftWidth = core.Percent(46)

func (s *Shell) connectHint(n int) string {
	if n == 0 {
		return s.trUI("no matching connections") + " \u00b7 " + s.trUI("tab list") + " \u00b7 " + s.trUI("n new vendor") + " \u00b7 " + s.trUI("esc close")
	}
	// The footer is one row of the 96-col dialog: keep it to the keys a user
	// needs most (the letter keys need the list focused - Tab); e endpoint,
	// d delete and the rest stay in the panel's own help row on wide terms.
	parts := []string{
		fmt.Sprintf("%d %s", n, s.trUI("connections")), s.trUI("tab list"),
		s.trUI("enter activate"), s.trUI("k key"), s.trUI("n new"),
		s.trUI("e endpoint"), s.trUI("d delete"), s.trUI("esc close"),
	}
	return strings.Join(parts, " \u00b7 ")
}

func (s *Shell) connectItems(infos []ConnectInfo, q string) []widgets.SelectItem {
	q = strings.ToLower(strings.TrimSpace(q))
	items := make([]widgets.SelectItem, 0, len(infos))
	for _, info := range infos {
		if q != "" && !strings.Contains(connectHaystack(info), q) {
			continue
		}
		items = append(items, s.connectItem(info))
	}
	return items
}

// connectInfoFor resolves the selected row back to its ConnectInfo.
func (s *Shell) connectInfoFor(infos []ConnectInfo, pl *listPanelState) (ConnectInfo, bool) {
	item, ok := pl.selected()
	if !ok {
		return ConnectInfo{}, false
	}
	for _, info := range infos {
		if connectRowID(info.Vendor, info.Endpoint) == item.ID {
			return info, true
		}
	}
	return ConnectInfo{}, false
}

// connectVendorNames / connectEndpointNames list the known names for the form's
// "already exists" validation (the panel owns the host snapshot).
func connectVendorNames(infos []ConnectInfo) []string {
	seen := map[string]bool{}
	var out []string
	for _, info := range infos {
		if !seen[info.Vendor] {
			seen[info.Vendor] = true
			out = append(out, info.Vendor)
		}
	}
	sort.Strings(out)
	return out
}

func connectEndpointNames(infos []ConnectInfo, vendor string) []string {
	var out []string
	for _, info := range infos {
		if info.Vendor == vendor && info.Endpoint != "" {
			out = append(out, info.Endpoint)
		}
	}
	sort.Strings(out)
	return out
}

// connectActivate switches the active selection to the row through the host's
// OnModelSwitch (first configured model, or "" to let the host resolve one).
func (s *Shell) connectActivate(info ConnectInfo) {
	if s.opts.OnModelSwitch == nil {
		s.toast(s.trUI("Model switching is unavailable in this session"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	model := ""
	if len(info.Models) > 0 {
		model = info.Models[0]
	}
	if err := s.opts.OnModelSwitch(info.Vendor, info.Endpoint, model); err != nil {
		s.toast(fmt.Sprintf(s.trUI("Switch failed: %s"), s.connectSafeError("switch", info.Vendor, info.Endpoint, err)), s.theme.Danger)
		return
	}
	s.updateInfo()
	label := info.Vendor
	if info.Endpoint != "" {
		label += " / " + info.Endpoint
	}
	msg := fmt.Sprintf(s.trUI("Switched to %s"), label)
	s.toast(msg, s.theme.Success)
	// D4 (S4#54): the same notice reaches the mobile share, without a row.
	s.ProjectSystemLine(msg)
	if s.connectPanel != nil {
		s.connectPanel.refresh(true)
	}
}

// connectPanelKey handles the single-key actions of the /connect list. Like
// /mcp they only fire while the filter input is not focused (typing "k" into
// the filter must not open the key form).
func (s *Shell) connectPanelKey(infos []ConnectInfo, pl *listPanelState, ev *core.KeyEvent, reopen func(string)) bool {
	if ev.Key != core.KeyRune || ev.Mods != 0 || s.app.Focused() == pl.filter.Node {
		return false
	}
	if ev.Rune == 'n' || ev.Rune == 'N' {
		s.openConnectForm(connectFormReq{mode: connectModeVendor, vendors: connectVendorNames(infos)}, func(string) { reopen("") })
		return true
	}
	info, ok := s.connectInfoFor(infos, pl)
	if !ok {
		return false
	}
	rowID := connectRowID(info.Vendor, info.Endpoint)
	req := s.connectFormRequestFor(info, ev.Rune, infos)
	if req.mode != "" {
		s.openConnectForm(req, func(string) { reopen(rowID) })
		return true
	}
	switch ev.Rune {
	case 'r', 'R':
		s.connectDiscover(info, reopen)
	case 'd', 'D':
		s.connectDeleteKey(info, ev.Rune, reopen)
	case 'o', 'O':
		// The row's vendor login (S5#40 / S5#41); a row without one ignores it.
		s.connectLoginKey(info)
	case 'x', 'X':
		s.connectLogoutKey(info)
	default:
		return false
	}
	return true
}

// connectFormRequestFor maps an edit key to the form request it opens ("" mode
// when the key is not an edit).
func (s *Shell) connectFormRequestFor(info ConnectInfo, r rune, infos []ConnectInfo) connectFormReq {
	base := connectFormReq{
		vendor: info.Vendor, vendorName: info.VendorName, endpoint: info.Endpoint, endpointName: info.EndpointName,
		vendors: connectVendorNames(infos), endpoints: connectEndpointNames(infos, info.Vendor),
	}
	switch r {
	case 'e', 'E':
		base.mode = connectModeEndpoint
		// A new endpoint under the selected vendor starts from that vendor's
		// protocol / base URL so a second region only needs the name edited.
		base.protocol = info.Protocol
		base.baseURL = info.BaseURL
	case 'k', 'K':
		base.mode = connectModeKey
		base.vendorScoped = r == 'K'
		base.keyEnvVar = info.KeyEnvVar
		base.hasKey = connectHasKey(info)
	case 'b', 'B':
		base.mode = connectModeURL
		base.protocol = info.Protocol
		base.baseURL = info.BaseURL
	case 'l', 'L':
		base.mode = connectModeLimits
		base.contextWindow = info.ContextWindow
		base.maxTokens = info.MaxTokens
	case 'm', 'M':
		base.mode = connectModeModels
		base.models = append([]string(nil), info.Models...)
	}
	return base
}

// connectDeleteKey runs the d / D confirmations for the selected row: a vendor
// that is built in or login based (Deletable false) is refused with a toast,
// the active selection is protected by the host (it knows the selection).
func (s *Shell) connectDeleteKey(info ConnectInfo, r rune, reopen func(string)) {
	if !info.Deletable {
		s.toast(s.trUI("This vendor is built in or login based and cannot be deleted here"), s.theme.Warning)
		return
	}
	if r == 'd' {
		if info.Endpoint == "" {
			s.toast(s.trUI("This vendor has no endpoint to delete"), s.theme.Warning)
			return
		}
		s.connectConfirmDelete("endpoint", info.Vendor, info.Endpoint, reopen)
		return
	}
	s.connectConfirmDelete("vendor", info.Vendor, "", reopen)
}

// connectHasKey reports whether the row shows any credential (the key form's
// "leave blank to keep current" hint only makes sense when there is one). A
// login ("logged in") counts, like oauth (#6222 review).
func connectHasKey(info ConnectInfo) bool {
	switch info.KeyStatus {
	case "key ready", "vendor key", "oauth", "connected", "logged in":
		return true
	}
	return false
}

func (s *Shell) connectActions(reopen func(string)) []listPanelAction {
	selected := func(pl *listPanelState) (ConnectInfo, []ConnectInfo) {
		infos := s.connectInfos()
		info, _ := s.connectInfoFor(infos, pl)
		return info, infos
	}
	return []listPanelAction{
		{Label: func(*listPanelState) string { return "New vendor" }, OnClick: func(*listPanelState) {
			s.openConnectForm(connectFormReq{mode: connectModeVendor, vendors: connectVendorNames(s.connectInfos())}, func(string) { reopen("") })
		}},
		{Label: func(*listPanelState) string { return "New endpoint" }, OnClick: func(pl *listPanelState) {
			info, infos := selected(pl)
			s.openConnectForm(s.connectFormRequestFor(info, 'e', infos), func(string) { reopen(connectRowID(info.Vendor, info.Endpoint)) })
		}},
		{Label: func(*listPanelState) string { return "Edit key" }, OnClick: func(pl *listPanelState) {
			info, infos := selected(pl)
			s.openConnectForm(s.connectFormRequestFor(info, 'k', infos), func(string) { reopen(connectRowID(info.Vendor, info.Endpoint)) })
		}},
		{Label: func(*listPanelState) string { return "Discover models" }, OnClick: func(pl *listPanelState) {
			if info, ok := s.connectInfoFor(s.connectInfos(), pl); ok {
				s.connectDiscover(info, reopen)
			}
		}},
		// The vendor logins (S5#40 / S5#41): shown for a row that offers one; an
		// empty label hides the button (listPanelState.syncActions).
		{Label: func(pl *listPanelState) string {
			info, _ := s.connectInfoFor(s.connectInfos(), pl)
			if login, _ := connectLoginOffer(info); login {
				return "Log in"
			}
			return ""
		}, OnClick: func(pl *listPanelState) {
			if info, ok := s.connectInfoFor(s.connectInfos(), pl); ok {
				s.connectLoginKey(info)
			}
		}},
		{Label: func(pl *listPanelState) string {
			info, _ := s.connectInfoFor(s.connectInfos(), pl)
			if _, logout := connectLoginOffer(info); logout {
				return "Log out"
			}
			return ""
		}, OnClick: func(pl *listPanelState) {
			if info, ok := s.connectInfoFor(s.connectInfos(), pl); ok {
				s.connectLogoutKey(info)
			}
		}},
	}
}

// connectDiscover lists the endpoint's models off the UI thread and reports
// the count; errors reach the toast only through userFacingError (redacted,
// never the raw host error). The host's config has no lock, so the host may
// touch it on the UI goroutine only (#6222 review): OnConnectDiscover
// resolves the endpoint here and returns the network listing to run on the
// goroutine, and OnConnectDiscovered persists the result back here through
// s.ui - a persist on the discovery goroutine raced a UI-goroutine save. The
// list reopens on the same row so the detail pane shows the refreshed models.
func (s *Shell) connectDiscover(info ConnectInfo, reopen func(string)) {
	if s.opts.OnConnectDiscover == nil {
		s.toast(s.trUI("Model discovery is unavailable in this session"), s.theme.Warning)
		return
	}
	if !info.SupportsDiscovery {
		s.toast(s.trUI("This endpoint does not support model discovery"), s.theme.Warning)
		return
	}
	if s.connectDiscoverBusy {
		s.toast(s.trUI("Discovery already in progress"), s.theme.Warning)
		return
	}
	label := info.Vendor
	if info.Endpoint != "" {
		label += " / " + info.Endpoint
	}
	fail := func(err error) {
		s.toast(fmt.Sprintf(s.trUI("Discovery failed: %s"), s.connectSafeError("discover", info.Vendor, info.Endpoint, err)), s.theme.Danger)
		s.SetStatus(s.trUI("Discovery failed") + " \u00b7 " + label)
		reopen(connectRowID(info.Vendor, info.Endpoint))
	}
	// UI goroutine: the host reads the config here (the resolve); only the
	// listing it returns runs off the UI thread.
	list, err := s.opts.OnConnectDiscover(info.Vendor, info.Endpoint)
	if err != nil {
		fail(err)
		return
	}
	s.connectDiscoverBusy = true
	s.SetStatus(s.trUI("Discovering models") + " \u00b7 " + label)
	safego.Go("tui2-connect-discover", func() {
		models, err := list()
		s.ui(func() {
			s.connectDiscoverBusy = false
			if err != nil {
				fail(err)
				return
			}
			if s.opts.OnConnectDiscovered != nil {
				if err := s.opts.OnConnectDiscovered(info.Vendor, info.Endpoint, models); err != nil {
					fail(err)
					return
				}
			}
			s.toast(fmt.Sprintf(s.trUI("Discovered %d models"), len(models))+" \u00b7 "+label, s.theme.Success)
			s.SetStatus(fmt.Sprintf(s.trUI("Discovered %d models"), len(models)) + " \u00b7 " + label)
			reopen(connectRowID(info.Vendor, info.Endpoint))
		})
	})
}

// connectConfirmDelete asks before removing an endpoint (d) or a whole vendor
// (D); the host callback runs only on the confirm button.
func (s *Shell) connectConfirmDelete(kind, vendor, endpoint string, reopen func(string)) {
	if s.connectConfirm != nil {
		return
	}
	var title, body, label string
	if kind == "vendor" {
		title = s.trUI("Delete vendor")
		body = s.trUI("Remove vendor") + " \u201c" + vendor + "\u201d " + s.trUI("and every endpoint and key under it") + "?"
		label = s.trUI("Delete vendor")
	} else {
		title = s.trUI("Delete endpoint")
		body = s.trUI("Remove endpoint") + " \u201c" + vendor + " / " + endpoint + "\u201d " + s.trUI("and its key") + "?"
		label = s.trUI("Delete endpoint")
	}
	s.openIMConfirmDialog(&s.connectConfirm, imConfirmDialog{
		ID: "connect.delete", Title: title, Width: 72, Body: body,
		ConfirmLabel: label, ConfirmColor: s.theme.Danger,
		OnConfirm: func() { s.connectDelete(kind, vendor, endpoint, reopen) },
	})
}

func (s *Shell) connectDelete(kind, vendor, endpoint string, reopen func(string)) {
	if s.opts.OnConnectDelete == nil {
		s.toast(s.trUI("Deleting is unavailable in this session"), s.theme.Warning)
		return
	}
	if err := s.opts.OnConnectDelete(kind, vendor, endpoint); err != nil {
		s.toast(fmt.Sprintf(s.trUI("Delete failed: %s"), s.connectSafeError("delete", vendor, endpoint, err)), s.theme.Danger)
		return
	}
	removed := vendor
	if kind == "endpoint" {
		removed = vendor + " / " + endpoint
	}
	s.toast(fmt.Sprintf(s.trUI("Deleted %s"), removed), s.theme.Success)
	reopen("")
}

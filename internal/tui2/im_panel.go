package tui2

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/safego"
)

// imPanelKeybind is one keyboard action in the IM adapter list. The footer hint
// and the Enter handler are generated from this table, so the advertised keys
// cannot drift away from what the panel actually does (they used to be two
// hand-maintained lists).
type imPanelKeybind struct {
	key    string // "enter" or a single lowercase rune
	action string
	hint   string // i18n key / English fallback
}

var imPanelKeybinds = []imPanelKeybind{
	{key: "enter", action: "mute", hint: "enter mute/unmute"},
	{key: "n", action: "add", hint: "n add"},
	{key: "b", action: "bind", hint: "b bind/rebind"},
	{key: "q", action: "qr", hint: "q QR"},
	{key: "m", action: "mute", hint: "m mute"},
	{key: "o", action: "output-mode", hint: "o output mode"},
	{key: "O", action: "adapter-output-mode", hint: "O adapter output mode"},
}

// imPanelBatchKeybind is one batch key: it acts on every bound adapter at once
// (the legacy TUI's M/U/D/E, tui2-retirement S4#19) and is not bound to Enter or
// to the selected adapter. The footer hint is generated from this table for
// the same reason as imPanelKeybinds: advertised keys cannot drift away from
// what the panel does. mute-all and disable-all ask for confirmation first;
// unmute-all and enable-all are their undo and act at once.
type imPanelBatchKeybind struct {
	key    rune
	action string
	hint   string // i18n key / English fallback
}

var imPanelBatchKeybinds = []imPanelBatchKeybind{
	{key: 'M', action: "mute-all", hint: "M mute all"},
	{key: 'U', action: "unmute-all", hint: "U unmute all"},
	{key: 'D', action: "disable-all", hint: "D disable all"},
	{key: 'E', action: "enable-all", hint: "E enable all"},
}

// imPanelBatchActionForKey returns the batch action bound to key, or "" when
// unbound. Batch keys are case sensitive: lowercase m stays the per-adapter
// mute and lowercase e the edit form.
func imPanelBatchActionForKey(key rune) string {
	for _, kb := range imPanelBatchKeybinds {
		if kb.key == key {
			return kb.action
		}
	}
	return ""
}

// imPanelActionForKey returns the action bound to key, or "" when unbound.
func imPanelActionForKey(key string) string {
	for _, kb := range imPanelKeybinds {
		if kb.key == key {
			return kb.action
		}
	}
	return ""
}

// imPanelHintText renders the footer hint from imPanelKeybinds so the hint and
// the actual key bindings share one source of truth. extra hints (the WeChat
// login's `a`, only when it applies) go after the per-adapter keys.
func (s *Shell) imPanelHintText(count, total int, extra ...string) string {
	parts := make([]string, 0, len(imPanelKeybinds)+6)
	parts = append(parts, fmt.Sprintf("%d/%d", count, total), s.trUI("adapters"), s.imGlobalOutputModeHint(), s.trUI("tab list"))
	for _, kb := range imPanelKeybinds {
		parts = append(parts, s.trUI(kb.hint))
	}
	for _, key := range extra {
		if key != "" {
			parts = append(parts, key)
		}
	}
	for _, kb := range imPanelBatchKeybinds {
		parts = append(parts, s.trUI(kb.hint))
	}
	parts = append(parts, s.trUI("esc close"))
	return strings.Join(parts, " · ")
}

// imPanelDispatch runs the action bound to a key for the selected adapter.
func (s *Shell) imPanelDispatch(action, name string) {
	switch action {
	case "mute":
		s.imPanelAction("mute", name)
	case "add":
		s.imAddAdapter()
	case "bind":
		s.imBindSelected(name)
	case "qr":
		s.showIMQR(name)
	case "output-mode":
		s.imCycleOutputMode()
	case "adapter-output-mode":
		s.imCycleAdapterOutputMode(name)
	}
}

// imMuteToastText returns the toast for a mute toggle that left the adapter in
// the given state. Callers must pass the post-toggle state: passing the
// pre-toggle state reports the opposite of what happened.
func imMuteToastText(name string, muted bool) string {
	if muted {
		return "Muted " + name
	}
	return "Unmuted " + name
}

// imToggleToastText returns the toast for an enable/disable toggle that left
// the adapter in the given state.
func imToggleToastText(name string, enabled bool) string {
	if enabled {
		return "Enabled " + name
	}
	return "Disabled " + name
}

// imBulkToastText returns the toast for a batch action that changed count
// adapters. The format string is the i18n key, so zh users see the count in
// their language.
func (s *Shell) imBulkToastText(action string, count int) string {
	switch action {
	case "mute-all":
		return fmt.Sprintf(s.trUI("Muted %d adapters"), count)
	case "unmute-all":
		return fmt.Sprintf(s.trUI("Unmuted %d adapters"), count)
	case "disable-all":
		return fmt.Sprintf(s.trUI("Disabled %d adapters"), count)
	case "enable-all":
		return fmt.Sprintf(s.trUI("Enabled %d adapters"), count)
	}
	return "IM: " + action + " " + strconv.Itoa(count) + " adapters"
}

// imBulkStatusText is the status-bar line for a batch action.
func (s *Shell) imBulkStatusText(action string, count int) string {
	switch action {
	case "mute-all":
		return s.trUI("IM: all adapters muted")
	case "unmute-all":
		return s.trUI("IM: all adapters unmuted")
	case "disable-all":
		return s.trUI("IM: all adapters disabled")
	case "enable-all":
		return s.trUI("IM: all adapters enabled")
	}
	return "IM: " + action
}

func (s *Shell) imStatusSummary(info IMAdapterInfo) string {
	state := s.trUI("disabled")
	if info.Enabled {
		switch {
		case info.Disabled:
			state = s.trUI("disabled")
		case info.Muted:
			state = s.trUI("muted")
		case info.Healthy && info.Bound:
			state = s.trUI("connected")
		case info.Healthy:
			state = s.trUI("healthy")
		case info.Bound:
			state = s.trUI("bound")
		case strings.TrimSpace(info.Status) != "":
			state = info.Status
		default:
			state = s.trUI("configured")
		}
	}
	parts := []string{state}
	if info.Platform != "" {
		parts = append(parts, info.Platform)
	}
	if info.Bound && info.ChannelID != "" {
		parts = append(parts, fmt.Sprintf(s.trUI("channel %s"), compactOneLine(info.ChannelID, 28)))
	}
	return strings.Join(parts, " \u00b7 ")
}

func (s *Shell) imSelectItem(info IMAdapterInfo) widgets.SelectItem {
	icon := "\u25cb"
	if info.Enabled && info.Healthy && !info.Disabled && !info.Muted {
		icon = "\u25cf"
	} else if info.Enabled && !info.Disabled {
		icon = "\u25cc"
	}
	if info.Muted {
		icon = "\u2298"
	}
	label := icon + " " + info.Name
	desc := s.imStatusSummary(info)
	if imSectionOf(info, strings.TrimSpace(s.info().WorkingDir)) == imSectionOther {
		// Bound in another workspace: the dot says whether the agent that
		// owns the binding is running, and the row names that workspace.
		if info.OwnerActive {
			label = "\u25cf " + info.Name
		} else {
			label = "\u25cb " + info.Name
		}
		desc = s.imForeignSummary(info)
	}
	if info.Error != "" {
		desc += " \u00b7 " + compactOneLine(info.Error, 56)
	}
	return widgets.SelectItem{ID: info.Name, Label: label, Description: desc}
}

// imForeignSummary describes an adapter bound in another workspace: its
// state, platform, the owning workspace and whether that agent is live.
func (s *Shell) imForeignSummary(info IMAdapterInfo) string {
	state := info.Status
	if state == "" || state == "configured" {
		state = s.trUI("bound")
	}
	parts := []string{state}
	if info.Platform != "" {
		parts = append(parts, info.Platform)
	}
	if short := imShortWorkspace(info.Workspace); short != "" {
		parts = append(parts, short)
	}
	parts = append(parts, s.imOwnerState(info))
	return strings.Join(parts, " · ")
}

func (s *Shell) imOwnerState(info IMAdapterInfo) string {
	if info.OwnerActive {
		return s.trUI("agent active")
	}
	return s.trUI("agent idle")
}

// imOwnerActivity renders the owner line of the detail pane.
func (s *Shell) imOwnerActivity(info IMAdapterInfo) string {
	sid := strings.TrimSpace(info.OwnerSession)
	if sid == "" {
		return s.trUI("Owner session") + ": " + s.trUI("unassigned") + " · " + s.imOwnerState(info)
	}
	if len(sid) > 12 {
		sid = sid[:12] + "…"
	}
	return s.trUI("Owner session") + ": " + sid + " · " + s.imOwnerState(info)
}

// OpenIM opens the unified IM workbench for the current workspace. All
// adapters live in one place: create, edit, delete, bind/rebind, pairing code,
// mute and enable/disable. Per-platform slash commands are focused entry points
// into this same panel, not separate configuration islands.
// IsIMPanelCommand reports whether a slash command opens the IM adapters
// panel: /im or one of its platform aliases (the switch below). The fleet
// routes these to the agent whose composer typed them - the binding a panel
// makes belongs to that agent, so a seat's /im is the seat's own and from the
// Room it is the Room host's - instead of forwarding them to home.
func IsIMPanelCommand(cmd string) bool {
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "/im", "/qq", "/telegram", "/tg", "/discord", "/feishu", "/lark", "/slack",
		"/dingtalk", "/ding", "/wechat", "/wecom", "/matrix", "/mattermost", "/mm",
		"/signal", "/irc", "/nostr", "/twitch", "/whatsapp", "/wa":
		return true
	}
	return false
}

func (s *Shell) OpenIM() { s.openIMPanel("") }

// OpenIMFiltered opens the unified IM panel pre-filtered to one platform. It is
// the entry point for /qq, /telegram, /discord and friends.
func (s *Shell) OpenIMFiltered(platformID string) {
	spec, ok := imPlatformByID(platformID)
	if !ok {
		s.OpenIM()
		return
	}
	s.openIMPanel(strings.ToLower(spec.ID))
}

func (s *Shell) openIMPanel(initialQuery string) {
	if s.imPanel != nil || s.imPairing != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.IMProvider == nil && s.opts.IMConfigProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "IM is unavailable in this session."}, true)
		s.SetStatus("IM unavailable")
		return
	}
	s.imInfos = s.imWorkspaceInfos()
	p := s.openListPanel(listPanelConfig{
		ID:            "im.panel",
		Title:         "IM adapters",
		InitialQuery:  initialQuery,
		Placeholder:   "Filter adapters, platforms, channels…",
		Width:         98,
		FillList:      true,
		Items:         func(q string) []widgets.SelectItem { return s.imPanelItems(q) },
		DetailBuilder: func(p *listPanelState, idx int) *core.Node { return s.imDetailBuilder(p) },
		Hint: func(n int) string {
			if len(s.imInfos) == 0 {
				return s.trUI("no IM adapters configured for this workspace") + " · " + s.trUI("n add adapter") + " · " + s.trUI("esc close")
			}
			count := n
			if count > s.imVisibleAdapters {
				count = s.imVisibleAdapters
			}
			return s.imPanelHintText(count, len(s.imInfos), s.imWechatLoginHintKey(initialQuery))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			if imIsSectionHeader(item.ID) {
				return
			}
			s.imPanelDispatch(imPanelActionForKey("enter"), item.ID)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key != core.KeyRune {
				return false
			}
			if s.app.Focused() == pl.filter.Node && len(s.imInfos) > 0 && ev.Mods&(core.ModCtrl|core.ModAlt) == 0 {
				return false
			}
			item, ok := pl.selected()
			if ok && imIsSectionHeader(item.ID) {
				ok = false
			}
			if ev.Mods&core.ModCtrl != 0 {
				if !ok {
					return false
				}
				switch ev.Rune {
				case 'd', 'D':
					s.imPanelAction("toggle", item.ID)
					return true
				}
				return false
			}
			switch ev.Rune {
			case 'a', 'A':
				// WeChat QR login (legacy `a`, S4#12): the selected wechat adapter,
				// or a new one when the panel is scoped to wechat (/wechat).
				if name, ok := s.imWechatLoginTarget(pl, ok, item); ok {
					s.startIMWechatLogin(name)
					return true
				}
				return false
			case 'n', 'N':
				s.imAddAdapter()
				return true
			case 'e':
				if ok {
					s.OpenIMForm(item.ID)
				}
				return true
			case 'b', 'B':
				if ok {
					s.imBindSelected(item.ID)
				}
				return true
			case 'q', 'Q':
				if ok {
					s.showIMQR(item.ID)
				}
				return true
			case 'm':
				if ok {
					s.imPanelAction("mute", item.ID)
				}
				return true
			case 'o':
				s.imCycleOutputMode()
				return true
			case 'O':
				if ok {
					s.imCycleAdapterOutputMode(item.ID)
				}
				return true
			}
			// The uppercase batch keys (legacy M/U/D/E) act on every bound
			// adapter, not on the selected one, so they need no selection.
			switch imPanelBatchActionForKey(ev.Rune) {
			case "mute-all":
				s.OpenIMMuteAllConfirm()
				return true
			case "disable-all":
				s.OpenIMDisableAllConfirm()
				return true
			case "unmute-all", "enable-all":
				s.imPanelBulkAction(imPanelBatchActionForKey(ev.Rune))
				return true
			}
			return false
		},
		Poll: func(pl *listPanelState) bool {
			next := s.imWorkspaceInfos()
			pairing := s.imPairingSignature()
			changed := !reflect.DeepEqual(next, s.imInfos) || pairing != s.imLastPairingSignature
			if !changed {
				return false
			}
			s.imInfos = next
			s.imLastPairingSignature = pairing
			return true
		},
		PollInterval: 2 * time.Second,
		OnClose:      func() { s.imPanel = nil },
		Actions:      s.imPanelExtraActions(),
	})
	s.imPanel = p
	s.imLastPairingSignature = s.imPairingSignature()
	if pending := s.pendingIMPairingFor(""); pending != nil {
		s.ShowIMPairingUI(pending)
	}
}

// imPanelExtraActions is the unified /im panel's conditional footer actions,
// hidden (empty label) unless they apply to the selection: "Generate Nostr
// keys" while a nostr adapter without a private key is selected (S4#9) -
// the platform panel carries the same action.
func (s *Shell) imPanelExtraActions() []listPanelAction {
	return []listPanelAction{{
		Label: func(pl *listPanelState) string {
			if item, ok := pl.selected(); ok && !imIsSectionHeader(item.ID) && s.imAdapterMissingNostrKey(item.ID) {
				return s.trUI("Generate Nostr keys")
			}
			return ""
		},
		OnClick: func(pl *listPanelState) {
			if item, ok := pl.selected(); ok {
				s.imNostrKeygen(item.ID)
			}
		},
	}}
}

// imWorkspaceInfos merges the provider snapshot (config + live runtime, every
// workspace) with config-only entries of this workspace. Adapters bound in
// another workspace stay in the list so the user can see where a channel went;
// imPanelItems renders them as a separate group. Config entries with no
// workspace are unassigned and remain editable from here.
func (s *Shell) imWorkspaceInfos() []IMAdapterInfo {
	wd := strings.TrimSpace(s.info().WorkingDir)
	out := make([]IMAdapterInfo, 0, 8)
	index := make(map[string]int)
	if s.opts.IMProvider != nil {
		for _, info := range s.opts.IMProvider() {
			index[info.Name] = len(out)
			out = append(out, info)
		}
	}
	if s.opts.IMConfigProvider != nil {
		for _, cfg := range s.opts.IMConfigProvider() {
			if idx, ok := index[cfg.Name]; ok {
				if out[idx].Workspace == "" {
					out[idx].Workspace = cfg.Workspace
				}
				if out[idx].Platform == "" {
					out[idx].Platform = cfg.Platform
				}
				out[idx].Enabled = cfg.Enabled
				out[idx].OutputMode = cfg.OutputMode
				continue
			}
			// A config entry of another workspace that the provider did not
			// report belongs to that workspace's panel, not here.
			if !imWorkspaceMatches(cfg.Workspace, wd) {
				continue
			}
			index[cfg.Name] = len(out)
			out = append(out, IMAdapterInfo{
				Name: cfg.Name, Platform: cfg.Platform, Workspace: cfg.Workspace,
				Enabled: cfg.Enabled, OutputMode: cfg.OutputMode, Status: "configured",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		si, sj := imSectionOf(out[i], wd), imSectionOf(out[j], wd)
		if si != sj {
			return si < sj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// IM adapter groups in the /im list, in display order.
const (
	imSectionHere    = iota // bound here (the session's own binding) or assigned to this workspace
	imSectionUnbound        // configured, bound to no workspace
	imSectionOther          // bound in another workspace
)

// imSectionOf says which group an adapter is listed in. The session's own
// bindings always belong here; a configured adapter with no workspace is
// unbound (not "this workspace's"); an adapter assigned or bound elsewhere is
// foreign, but nothing is foreign while the active workspace is unknown.
func imSectionOf(info IMAdapterInfo, wd string) int {
	if info.Bound {
		return imSectionHere
	}
	ws := strings.TrimSpace(info.Workspace)
	wd = strings.TrimSpace(wd)
	if ws == "" {
		return imSectionUnbound
	}
	if wd != "" && !imWorkspaceMatches(ws, wd) {
		return imSectionOther
	}
	return imSectionHere
}

const imSectionHeaderPrefix = "im.section."

func imIsSectionHeader(id string) bool { return strings.HasPrefix(id, imSectionHeaderPrefix) }

// imPanelItems builds the filtered list in three groups under non-selectable
// header rows: adapters bound (or assigned) to this workspace, configured
// adapters that are bound nowhere, and adapters bound in other workspaces.
func (s *Shell) imPanelItems(query string) []widgets.SelectItem {
	q := strings.ToLower(strings.TrimSpace(query))
	wd := strings.TrimSpace(s.info().WorkingDir)
	groups := [3][]widgets.SelectItem{}
	for _, info := range s.imInfos {
		hay := strings.ToLower(info.Name + " " + info.Platform + " " + info.Status + " " + info.ChannelID + " " + info.Workspace + " " + info.OwnerSession)
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		sec := imSectionOf(info, wd)
		groups[sec] = append(groups[sec], s.imSelectItem(info))
	}
	s.imVisibleAdapters = len(groups[0]) + len(groups[1]) + len(groups[2])
	items := make([]widgets.SelectItem, 0, s.imVisibleAdapters+3)
	headers := [3]struct{ id, title string }{
		{"current", s.trUI("This workspace")},
		{"unbound", s.trUI("Not bound")},
		{"other", s.trUI("Other workspaces")},
	}
	for sec, rows := range groups {
		if len(rows) == 0 {
			continue
		}
		items = append(items, imSectionHeader(headers[sec].id, headers[sec].title, len(rows)))
		items = append(items, rows...)
	}
	return items
}

// imSectionHeader is a disabled row: drawn dim, skipped by the keyboard and
// ignored by the mouse, so it only labels the group beneath it.
func imSectionHeader(id, title string, n int) widgets.SelectItem {
	return widgets.SelectItem{
		ID:       imSectionHeaderPrefix + id,
		Label:    fmt.Sprintf("-- %s (%d) --", title, n),
		Disabled: true,
	}
}

// imShortWorkspace abbreviates a workspace path to its last two components so
// a foreign binding's owner fits on one row.
func imShortWorkspace(ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	parts := strings.FieldsFunc(ws, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) <= 2 {
		return ws
	}
	return "…/" + filepath.Join(parts[len(parts)-2], parts[len(parts)-1])
}

func imWorkspaceMatches(workspace, wd string) bool {
	workspace = strings.TrimSpace(workspace)
	wd = strings.TrimSpace(wd)
	if workspace == "" {
		return true
	}
	return wd != "" && strings.EqualFold(workspace, wd)
}

func (s *Shell) imPairingSignature() string {
	if s.opts.IMPairingProvider == nil {
		return ""
	}
	info := s.opts.IMPairingProvider()
	if info == nil {
		return ""
	}
	return info.Adapter + "|" + info.Platform + "|" + info.Code + "|" + info.Kind
}

func (s *Shell) imAddAdapter() {
	if s.imPanel == nil {
		return
	}
	if q := strings.ToLower(strings.TrimSpace(s.imPanel.query())); q != "" {
		if spec, ok := imPlatformByTitle(q); ok {
			s.openIMFormFor(spec, "", true, "")
			return
		}
	}
	s.OpenIMPlatformPicker()
}

func (s *Shell) imBindSelected(name string) {
	info := s.imInfoByName(name)
	if info != nil && info.Bound {
		s.imPanelAction("rebind", name)
		return
	}
	s.imPanelAction("bind", name)
}

func (s *Shell) imDetailBuilder(p *listPanelState) *core.Node {
	root := core.NewNode("im.detail")
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Gap = 0
	item, ok := p.selected()
	if !ok {
		s.imDetailText(root, "im.detail.empty", "Select an adapter to see its status and actions.", s.theme.Muted)
		s.imDetailButton(root, "im.detail.add", "Add adapter", s.theme.Accent, s.imAddAdapter)
		return root
	}
	info := s.imInfoByName(item.ID)
	if info == nil {
		info = &IMAdapterInfo{Name: item.ID}
	}
	heading := info.Name
	if info.Platform != "" {
		heading += " · " + info.Platform
	}
	// The pane title carries the adapter's own output mode (selection-driven,
	// so it is never stale) instead of a detail row: extra rows pushed the
	// action buttons under the fold on small terminals.
	heading += fmt.Sprintf(s.trUI(" · output: %s (O)"), s.imAdapterOutputModeLabel(*info))
	if p.rightTitle != nil {
		p.rightTitle.SetText(heading)
	}
	s.imDetailText(root, "im.detail.title", heading, s.theme.Accent)
	s.imDetailText(root, "im.detail.state", "State: "+s.imStatusSummary(*info), s.theme.Text)
	if info.Workspace != "" {
		s.imDetailText(root, "im.detail.workspace", "Workspace: "+info.Workspace, s.theme.Muted)
	}
	ownerColor := s.theme.Muted
	if info.OwnerActive {
		ownerColor = s.theme.Success
	}
	if imSectionOf(*info, strings.TrimSpace(s.info().WorkingDir)) == imSectionOther {
		s.imDetailText(root, "im.detail.owner", s.imOwnerActivity(*info), ownerColor)
		s.imDetailText(root, "im.detail.foreign", s.trUI("Bound in another workspace; binding it here moves the channel to this workspace."), s.theme.Muted)
	} else if info.OwnerSession != "" {
		s.imDetailText(root, "im.detail.owner", s.imOwnerActivity(*info), ownerColor)
	}
	if info.ChannelID != "" {
		s.imDetailText(root, "im.detail.channel", "Channel: "+info.ChannelID, s.theme.Muted)
	}
	if info.Error != "" {
		s.imDetailText(root, "im.detail.error", "Error: "+compactOneLine(info.Error, 140), s.theme.Danger)
	}
	if pending := s.pendingIMPairingFor(info.Name); pending != nil {
		s.imDetailText(root, "im.detail.pairing", "Pairing code: "+pending.Code, s.theme.Accent)
	}
	s.imDetailText(root, "im.detail.actions", "Actions", s.theme.Muted)
	row := core.NewNode("im.detail.actions.row")
	row.Style.Direction = core.Row
	row.Style.Width = core.Percent(100)
	row.Style.Gap = 1
	left := core.NewNode("im.detail.actions.left")
	left.Style.Direction = core.Column
	left.Style.Width = core.Percent(50)
	left.Style.FlexShrink = 0
	right := core.NewNode("im.detail.actions.right")
	right.Style.Direction = core.Column
	right.Style.Width = core.Percent(50)
	right.Style.FlexShrink = 0
	row.AddChild(left)
	row.AddChild(right)
	root.AddChild(row)
	s.imDetailButton(left, "im.detail.add", "Add adapter", s.theme.Accent, s.imAddAdapter)
	s.imDetailButton(right, "im.detail.edit", "Edit adapter", s.theme.Accent, func() { s.OpenIMForm(info.Name) })
	if info.Bound {
		s.imDetailButton(left, "im.detail.rebind", "Rebind workspace", s.theme.Accent, func() { s.imPanelAction("rebind", info.Name) })
	} else {
		s.imDetailButton(left, "im.detail.bind", "Bind workspace", s.theme.Accent, func() { s.imPanelAction("bind", info.Name) })
	}
	s.imDetailButton(right, "im.detail.qr", "Show QR", s.theme.Accent, func() { s.showIMQR(info.Name) })
	if info.Muted {
		s.imDetailButton(left, "im.detail.unmute", "Unmute", s.theme.Accent, func() { s.imPanelAction("mute", info.Name) })
	} else {
		s.imDetailButton(left, "im.detail.mute", "Mute", s.theme.Accent, func() { s.imPanelAction("mute", info.Name) })
	}
	if info.Enabled {
		s.imDetailButton(right, "im.detail.disable", "Disable", s.theme.Accent, func() { s.imPanelAction("toggle", info.Name) })
	} else {
		s.imDetailButton(right, "im.detail.enable", "Enable", s.theme.Accent, func() { s.imPanelAction("toggle", info.Name) })
	}
	if info.ChannelID != "" {
		s.imDetailButton(left, "im.detail.clear", "Clear channel", s.theme.Accent, func() { s.imPanelAction("clear", info.Name) })
	}
	if info.Bound {
		s.imDetailButton(right, "im.detail.unbind", "Unbind", s.theme.Warning, func() { s.imPanelAction("unbind", info.Name) })
	}
	s.imDetailButton(left, "im.detail.delete", "Delete adapter", s.theme.Danger, func() { s.OpenIMDeleteConfirm(info.Name) })
	return root
}

// imOutputModeDescriptions are the legacy panel.im.output_mode.* strings, shown
// in the toast when a mode is switched to; the mode names stay as the config
// values (verbose / quiet / summary).
var imOutputModeDescriptions = []string{
	"verbose - every tool result sent individually",
	"quiet - aggregated summary + errors",
	"summary - final LLM text only",
}

// imOutputModeDescription returns the description of mode ("" for unknown
// modes).
func imOutputModeDescription(mode string) string {
	for _, desc := range imOutputModeDescriptions {
		if strings.HasPrefix(desc, mode+" ") {
			return desc
		}
	}
	return ""
}

// imGlobalOutputMode is the global output mode the panel shows ("" = verbose).
func (s *Shell) imGlobalOutputMode() string {
	if s.opts.IMOutputModeProvider != nil {
		if mode := strings.TrimSpace(s.opts.IMOutputModeProvider()); mode != "" {
			return mode
		}
	}
	return "verbose"
}

// imGlobalOutputModeHint is the status-line view of the global output mode
// (tui2-retirement S4#18). It lives in the footer hint, which is re-read on
// every refresh, rather than in detail rows: those pushed the action buttons
// under the fold on small terminals. The selected adapter's own mode sits in
// the detail pane title (see imDetailBuilder).
func (s *Shell) imGlobalOutputModeHint() string {
	return fmt.Sprintf(s.trUI("output: %s (o)"), s.imGlobalOutputMode())
}

// imAdapterOutputModeLabel names the adapter's own override ("" = inherit).
func (s *Shell) imAdapterOutputModeLabel(info IMAdapterInfo) string {
	if mode := strings.TrimSpace(info.OutputMode); mode != "" {
		return mode
	}
	return s.trUI("inherit")
}

// cycleIMOutputMode is the o order: verbose -> quiet -> summary -> verbose.
func cycleIMOutputMode(mode string) string {
	switch mode {
	case "verbose", "":
		return "quiet"
	case "quiet":
		return "summary"
	}
	return "verbose"
}

// cycleIMAdapterOutputMode is the O order: inherit -> verbose -> quiet ->
// summary -> inherit. An unknown stored value counts as inherit.
func cycleIMAdapterOutputMode(mode string) string {
	switch mode {
	case "verbose":
		return "quiet"
	case "quiet":
		return "summary"
	case "summary":
		return ""
	}
	return "verbose"
}

// imCycleOutputMode advances the global output mode and persists it through
// OnIMOutputMode (config im.output_mode + the emitter).
func (s *Shell) imCycleOutputMode() {
	if s.running {
		s.toast(s.trUI("Run in progress · IM actions are read-only while running"), s.theme.Warning)
		return
	}
	if s.opts.OnIMOutputMode == nil {
		s.toast(s.trUI("IM output modes are unavailable"), s.theme.Warning)
		return
	}
	next := cycleIMOutputMode(s.imGlobalOutputMode())
	if err := s.opts.OnIMOutputMode(next); err != nil {
		s.toast("IM output mode failed: "+err.Error(), s.theme.Danger)
		s.SetStatus("IM output mode failed")
		return
	}
	s.toast(s.imOutputModeToastText(next), s.theme.Success)
	s.SetStatus(fmt.Sprintf(s.trUI("IM: output mode %s"), next))
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}

// imOutputModeToastText names the mode and, from the legacy descriptions, what
// it means.
func (s *Shell) imOutputModeToastText(mode string) string {
	if desc := imOutputModeDescription(mode); desc != "" {
		return fmt.Sprintf(s.trUI("Output mode: %s"), s.trUI(desc))
	}
	return fmt.Sprintf(s.trUI("Output mode: %s"), mode)
}

// imCycleAdapterOutputMode advances the selected adapter's own override and
// persists it through OnIMAdapterOutputMode (config im.adapters.<name>.
// output_mode + the runtime's delivery filter).
func (s *Shell) imCycleAdapterOutputMode(name string) {
	if strings.TrimSpace(name) == "" {
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · IM actions are read-only while running"), s.theme.Warning)
		return
	}
	if s.opts.OnIMAdapterOutputMode == nil {
		s.toast(s.trUI("IM output modes are unavailable"), s.theme.Warning)
		return
	}
	current := ""
	if info := s.imInfoByName(name); info != nil {
		current = strings.TrimSpace(info.OutputMode)
	}
	next := cycleIMAdapterOutputMode(current)
	if err := s.opts.OnIMAdapterOutputMode(name, next); err != nil {
		s.toast("IM adapter output mode failed: "+err.Error(), s.theme.Danger)
		s.SetStatus("IM adapter output mode failed")
		return
	}
	label := s.trUI("inherit")
	if next != "" {
		label = next
		if desc := imOutputModeDescription(next); desc != "" {
			label = s.trUI(desc)
		}
	}
	s.imInfos = s.imWorkspaceInfos()
	s.toast(fmt.Sprintf(s.trUI("%s output mode: %s"), name, label), s.theme.Success)
	s.SetStatus(fmt.Sprintf(s.trUI("IM: %s output mode %s"), name, label))
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}

func (s *Shell) imDetailText(root *core.Node, id, text string, fg core.Color) {
	t := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: fg}, Wrap: textutil.WrapWord})
	t.Node.Style.Width = core.Percent(100)
	root.AddChild(t.Node)
}

func (s *Shell) imDetailButton(root *core.Node, id, label string, fg core.Color, onClick func()) {
	b := widgets.NewButton(id, widgets.ButtonOptions{
		Label: label, Style: core.Style{Fg: fg, Bold: true}, Hover: core.Style{Fg: fg, Bold: true, Reverse: true},
		Padding: core.Symmetric(0, 1), OnClick: func() {
			onClick()
			if s.imPanel != nil {
				s.imPanel.refresh(true)
			}
		},
	})
	b.Node.Style.FlexShrink = 0
	root.AddChild(b.Node)
}

func (s *Shell) pendingIMPairingFor(adapter string) *IMPairingInfo {
	if s.opts.IMPairingProvider == nil {
		return nil
	}
	info := s.opts.IMPairingProvider()
	if info == nil || (adapter != "" && info.Adapter != adapter) {
		return nil
	}
	return info
}

// currentWorkspaceIMInfos keeps the /im panel focused on the active workspace:
// configured adapters for this workspace plus anything currently bound here.
func (s *Shell) currentWorkspaceIMInfos(all []IMAdapterInfo) []IMAdapterInfo {
	wd := strings.TrimSpace(s.info().WorkingDir)
	out := make([]IMAdapterInfo, 0, len(all))
	for _, info := range all {
		// The panel is scoped to the current workspace. A channel bound in
		// another workspace must not leak into this list; per-platform panels
		// are the place to inspect and edit the full adapter set.
		if strings.EqualFold(strings.TrimSpace(info.Workspace), wd) {
			out = append(out, info)
		}
	}
	return out
}

// OpenIMPlatformPanel opens one platform's configuration panel (for example
// /qq or /telegram). It lists that platform's adapters, their current binding
// state, and the create/edit/delete actions for that platform only.
func (s *Shell) OpenIMPlatformPanel(platformID string) {
	platformID = strings.ToLower(strings.TrimSpace(platformID))
	spec, ok := imPlatformByID(platformID)
	if !ok {
		spec, _ = imPlatformByID("custom")
	}
	if s.imPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.IMConfigProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "IM configuration is unavailable in this session."}, true)
		s.SetStatus("IM configuration unavailable")
		return
	}
	if s.opts.IMProvider != nil {
		s.imInfos = s.opts.IMProvider()
	}
	platformAdapters := func() []IMAdapterConfigInfo {
		all := s.opts.IMConfigProvider()
		out := make([]IMAdapterConfigInfo, 0, len(all))
		for _, cfg := range all {
			if strings.EqualFold(strings.TrimSpace(cfg.Platform), spec.ID) {
				out = append(out, cfg)
			}
		}
		return out
	}
	cfgs := platformAdapters()
	p := s.openListPanel(listPanelConfig{
		ID:          "im.platform." + spec.ID,
		Title:       spec.Title + " adapters",
		Placeholder: "Filter " + spec.Title + " adapters…",
		Width:       86,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(cfgs))
			for _, cfg := range cfgs {
				hay := strings.ToLower(cfg.Name + " " + cfg.Workspace + " " + cfg.Platform)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				info := IMAdapterInfo{Name: cfg.Name, Platform: cfg.Platform, Workspace: cfg.Workspace, Enabled: cfg.Enabled}
				if runtime := s.imInfoByName(cfg.Name); runtime != nil {
					info.Status = runtime.Status
					info.Error = runtime.Error
					info.ChannelID = runtime.ChannelID
					info.Healthy = runtime.Healthy
					info.Bound = runtime.Bound
					info.Muted = runtime.Muted
					info.Disabled = runtime.Disabled
				}
				items = append(items, s.imSelectItem(info))
			}
			return items
		},
		Detail: func(p *listPanelState, idx int) string {
			item, ok := p.sel.SelectedItem()
			if !ok {
				return ""
			}
			for _, cfg := range cfgs {
				if cfg.Name != item.ID {
					continue
				}
				lines := []string{spec.Title + " · " + cfg.Name}
				if cfg.Workspace != "" {
					lines = append(lines, fmt.Sprintf(s.trUI("workspace: %s"), cfg.Workspace))
				}
				if runtime := s.imInfoByName(cfg.Name); runtime != nil {
					lines = append(lines, s.trUI("state")+": "+s.imStatusSummary(*runtime))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		Hint: func(n int) string {
			keys := []string{s.trUI("n new")}
			if spec.ID == "wechat" {
				// The QR login needs no adapter: with none configured it creates the first one (S4#12).
				keys = append([]string{s.trUI("a scan QR to log in")}, keys...)
			}
			if spec.ID == "whatsapp" {
				// Legacy whatsapp panel's inline-create key, same as n (S4#14).
				keys = append([]string{s.trUI("i new")}, keys...)
			}
			if len(cfgs) == 0 {
				return s.trUI("no adapters configured for this platform") + " · " + strings.Join(keys, " · ") + " · " + s.trUI("esc close")
			}
			parts := []string{fmt.Sprintf("%d/%d", n, len(cfgs)), s.trUI("adapters"), s.trUI("tab list"), s.trUI("enter mute/unmute")}
			parts = append(parts, keys...)
			parts = append(parts, s.trUI("q QR"), s.trUI("esc close"))
			return strings.Join(parts, " · ")
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.imPanelAction("mute", item.ID)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key != core.KeyRune || ev.Mods != 0 {
				return false
			}
			if s.app.Focused() == pl.filter.Node && len(cfgs) > 0 {
				return false
			}
			switch ev.Rune {
			case 'a', 'A':
				if spec.ID != "wechat" {
					return false
				}
				// Legacy `a`: scan a login QR; with no adapter selected the host creates one (S4#12).
				name := ""
				if item, ok := pl.selected(); ok {
					name = item.ID
				}
				s.startIMWechatLogin(name)
				return true
			case 'i', 'I':
				// Legacy whatsapp panel's inline-create key; same as n (S4#14).
				if spec.ID != "whatsapp" {
					return false
				}
				s.openIMFormFor(spec, "", true, spec.ID)
				return true
			case 'n', 'N':
				s.openIMFormFor(spec, "", true, spec.ID)
				return true
			case 'e', 'E':
				if item, ok := pl.selected(); ok {
					s.OpenIMForm(item.ID)
				}
				return true
			case 'q', 'Q':
				if item, ok := pl.selected(); ok {
					s.showIMQR(item.ID)
				}
				return true
			}
			return false
		},
		Poll: func(pl *listPanelState) bool {
			next := platformAdapters()
			if reflect.DeepEqual(next, cfgs) {
				return false
			}
			cfgs = next
			return true
		},
		PollInterval: 4 * time.Second,
		OnClose:      func() { s.imPanel = nil },
		Actions: append([]listPanelAction{
			{
				Label:   func(pl *listPanelState) string { return "New " + spec.Title + " adapter" },
				OnClick: func(pl *listPanelState) { s.openIMFormFor(spec, "", true, spec.ID) },
			},
			{
				Label: func(pl *listPanelState) string { return "Edit" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.OpenIMForm(item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string { return "Delete" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.OpenIMDeleteConfirm(item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string { return "Show QR" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.showIMQR(item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string { return "Bind workspace" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("bind", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string { return "Unbind" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("unbind", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string { return "Clear channel" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("clear", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if info := s.imInfoByName(item.ID); info != nil && info.Muted {
							return "Unmute"
						}
					}
					return "Mute"
				},
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("mute", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if info := s.imInfoByName(item.ID); info != nil && info.Enabled {
							return "Disable"
						}
					}
					return "Enable"
				},
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("toggle", item.ID)
					}
				},
			},
		}, s.imPlatformExtraActions(spec)...),
	})
	s.imPanel = p
}

// imPlatformExtraActions lists the footer actions only one platform has, so
// the generic panel does not grow a button per platform: WeChat's QR login
// (legacy `a`, S4#12) and Nostr's keygen for an adapter without a key (S4#9).
// An empty label hides the button (list_panel.go).
func (s *Shell) imPlatformExtraActions(spec imPlatformSpec) []listPanelAction {
	var out []listPanelAction
	if spec.ID == "wechat" {
		out = append(out, listPanelAction{
			Label: func(*listPanelState) string { return s.trUI("Scan QR to log in") },
			OnClick: func(pl *listPanelState) {
				name := ""
				if item, ok := pl.selected(); ok {
					name = item.ID
				}
				s.startIMWechatLogin(name)
			},
		})
	}
	if spec.ID == "nostr" {
		out = append(out, listPanelAction{
			Label: func(pl *listPanelState) string {
				if item, ok := pl.selected(); ok && s.imAdapterMissingNostrKey(item.ID) {
					return s.trUI("Generate Nostr keys")
				}
				return ""
			},
			OnClick: func(pl *listPanelState) {
				if item, ok := pl.selected(); ok {
					s.imNostrKeygen(item.ID)
				}
			},
		})
	}
	return out
}

func (s *Shell) imInfoByName(name string) *IMAdapterInfo {
	for i := range s.imInfos {
		if s.imInfos[i].Name == name {
			return &s.imInfos[i]
		}
	}
	return nil
}

func (s *Shell) showIMQR(name string) {
	if s.opts.OnIMQR == nil {
		s.toast("IM pairing QR is unavailable", s.theme.Warning)
		return
	}
	if s.imQRPending == name {
		return
	}
	// A QQ share link and Signal's device-link QR are network round trips,
	// so the platform-specific QR is resolved off the UI goroutine and the
	// dialog opens on it (#6168).
	s.imQRPending = name
	s.SetStatus(fmt.Sprintf(s.trUI("Generating QR... %s"), name))
	onIMQR := s.opts.OnIMQR
	safego.Go("tui2-im-qr", func() {
		src, err := onIMQR(name)
		s.ui(func() { s.presentIMQR(src, err) })
	})
}

// imQRWhenReadyInterval and imQRWhenReadyAttempts bound the retries of the
// post-create QR open; the interval is a var so tests can shorten it.
var imQRWhenReadyInterval = time.Second

const imQRWhenReadyAttempts = 8

// showIMQRWhenReady is showIMQR for an adapter that has just been started:
// WhatsApp publishes its link-device QR only once whatsmeow is connected, so
// a "not yet" answer is retried for a few seconds before it is reported
// (S4#14). Any other error or a success ends the retries at once.
func (s *Shell) showIMQRWhenReady(name string) {
	if s.opts.OnIMQR == nil {
		s.showIMQR(name)
		return
	}
	if s.imQRPending == name {
		return
	}
	s.imQRPending = name
	s.SetStatus(fmt.Sprintf(s.trUI("Generating QR... %s"), name))
	onIMQR := s.opts.OnIMQR
	safego.Go("tui2-im-qr-ready", func() {
		var src IMQRSource
		var err error
		for attempt := 1; ; attempt++ {
			src, err = onIMQR(name)
			var notYet imQRNotYet
			if err == nil || attempt >= imQRWhenReadyAttempts || !errors.As(err, &notYet) {
				break
			}
			select {
			case <-s.closed:
				return
			case <-time.After(imQRWhenReadyInterval):
			}
		}
		s.ui(func() { s.presentIMQR(src, err) })
	})
}

// presentIMQR opens the dialog for a resolved QR, or reports the failure, on
// the UI goroutine.
func (s *Shell) presentIMQR(src IMQRSource, err error) {
	s.imQRPending = ""
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("IM pairing QR failed: %s"), s.imQRErrText(err))}, true)
		s.toast(s.trUI("IM pairing QR failed"), s.theme.Danger)
		return
	}
	title := s.imQRTitle(src)
	s.OpenQRDialog(title, src.URI, src.QR, s.trUI(src.Hint))
	s.SetStatus(title)
}

// imQRErrText is a QR resolver error in the active language: the "not yet"
// answers have zh templates, anything else is reported verbatim.
func (s *Shell) imQRErrText(err error) string {
	var notYet imQRNotYet
	if errors.As(err, &notYet) {
		return fmt.Sprintf(s.trUI(notYet.template()), notYet.name)
	}
	return err.Error()
}

// imQRTitle localizes the kind suffix of a QR dialog title; the platform
// name stays as the platform spells it.
func (s *Shell) imQRTitle(src IMQRSource) string {
	switch src.Kind {
	case IMQRShare:
		return src.Platform + " - " + s.trUI("add the bot")
	case IMQRLogin:
		return src.Platform + " - " + s.trUI("login QR")
	default:
		return src.Platform + " - " + s.trUI("contact QR")
	}
}

func (s *Shell) imPanelAction(action, name string) {
	if name == "" {
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · IM actions are read-only while running"), s.theme.Warning)
		return
	}
	before := s.imInfoByName(name)
	platform := ""
	if before != nil {
		platform = before.Platform
	}
	var err error
	switch action {
	case "bind":
		if before != nil && before.Bound {
			s.toast("Already bound · use Rebind to switch channels", s.theme.Warning)
			return
		}
		if s.opts.OnIMBind == nil {
			s.toast("IM binding is unavailable", s.theme.Warning)
			return
		}
		err = s.opts.OnIMBind(name)
		if err == nil {
			s.OpenIMPairingWait(name, platform, false)
			s.toast("Bind started · send \"bind\" in "+platform, s.theme.Success)
		}
	case "rebind":
		if s.opts.OnIMRebind == nil {
			s.toast("IM rebinding is unavailable", s.theme.Warning)
			return
		}
		err = s.opts.OnIMRebind(name)
		if err == nil {
			s.OpenIMPairingWait(name, platform, true)
			s.toast("Rebind started · send \"bind\" in the new "+platform+" channel", s.theme.Success)
		}
	case "unbind":
		if s.opts.OnIMUnbind == nil {
			s.toast("IM unbinding is unavailable", s.theme.Warning)
			return
		}
		err = s.opts.OnIMUnbind(name)
	case "clear":
		if s.opts.OnIMClearChannel == nil {
			s.toast("IM channel clearing is unavailable", s.theme.Warning)
			return
		}
		err = s.opts.OnIMClearChannel(name)
	case "toggle", "mute":
		if s.opts.OnIMAction == nil {
			s.toast("IM actions are unavailable", s.theme.Warning)
			return
		}
		_, err = s.opts.OnIMAction(action, name)
	default:
		s.toast("Unknown IM action "+action, s.theme.Warning)
		return
	}
	if err != nil {
		s.toast("IM "+action+" failed: "+err.Error(), s.theme.Danger)
		s.SetStatus("IM " + action + " failed")
		return
	}
	s.imInfos = s.imWorkspaceInfos()
	// The toast must describe the state after the toggle. Fall back to the
	// inverse of the pre-action state when the provider has no entry yet.
	after := s.imInfoByName(name)
	switch action {
	case "unbind":
		s.toast("Unbound "+name, s.theme.Success)
	case "clear":
		s.toast("Cleared channel for "+name, s.theme.Success)
	case "toggle":
		enabled := after != nil && after.Enabled
		if after == nil && before != nil {
			enabled = !before.Enabled
		}
		if enabled {
			s.toast(imToggleToastText(name, true), s.theme.Success)
		} else {
			s.toast(imToggleToastText(name, false), s.theme.Warning)
		}
	case "mute":
		muted := after != nil && after.Muted
		if after == nil && before != nil {
			muted = !before.Muted
		}
		if muted {
			s.toast(imMuteToastText(name, true), s.theme.Warning)
		} else {
			s.toast(imMuteToastText(name, false), s.theme.Success)
		}
	}
	s.SetStatus("IM: " + action + " " + name)
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}

// IMInfoSnapshot returns the currently loaded IM adapter infos (used in tests).
func (s *Shell) IMInfoSnapshot() []IMAdapterInfo { return append([]IMAdapterInfo(nil), s.imInfos...) }

func (s *Shell) deleteIMAdapter(name string) {
	if s.opts.OnIMDelete == nil {
		s.toast("IM deletion is unavailable", s.theme.Warning)
		return
	}
	if err := s.opts.OnIMDelete(name); err != nil {
		s.toast("IM delete failed: "+err.Error(), s.theme.Danger)
		return
	}
	if s.opts.IMProvider != nil {
		s.imInfos = s.opts.IMProvider()
	}
	s.toast("Deleted IM adapter "+name, s.theme.Success)
	s.SetStatus("IM adapter deleted")
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}

// OpenIMDeleteConfirm asks before removing an adapter configuration. The
// previous flow deleted immediately, which made a misclick destructive.
func (s *Shell) OpenIMDeleteConfirm(name string) {
	if s.imDeleteDlg != nil {
		return
	}
	s.openIMConfirmDialog(&s.imDeleteDlg, imConfirmDialog{
		ID: "im.delete", Title: "Delete IM adapter", Width: 62,
		Body:         "Remove " + name + "?\nThis deletes its configuration and unbinds the channel. This cannot be undone.",
		ConfirmLabel: "Delete permanently", ConfirmColor: s.theme.Danger,
		OnConfirm: func() { s.deleteIMAdapter(name) },
	})
}

// imConfirmDialog is the content of a destructive-action confirmation.
type imConfirmDialog struct {
	ID           string
	Title        string
	Width        int
	Body         string // one or two lines separated by \n
	ConfirmLabel string
	ConfirmColor core.Color
	OnConfirm    func()
}

// openIMConfirmDialog is the shared confirmation for IM actions that should
// not run on a misclick: a modal dialog with one body, a confirm button and
// Cancel. Cancel and Esc only close it; OnConfirm runs on the confirm button
// after the dialog is closed, so a follow-up dialog (none today) would not
// stack on top of this one. The dialog is tracked in *slot while open so a
// second request is ignored; *slot is cleared when it closes.
func (s *Shell) openIMConfirmDialog(slot **widgets.Dialog, o imConfirmDialog) {
	th := s.theme
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: o.ID, Title: o.Title, Width: o.Width,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: o.ConfirmColor},
		OnClose: func() { *slot = nil },
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	lines := imConfirmBodyLines(o.Body, o.Width)
	dlg.Card.Style.Height = core.Px(6 + lines)
	body := widgets.NewText(o.ID+".body", widgets.TextOptions{
		Text:  o.Body,
		Style: core.Style{Fg: th.Text}, Wrap: textutil.WrapWord,
	})
	body.Node.Style.Height = core.Px(lines)
	dlg.Body.AddChild(body.Node)
	confirm := widgets.NewButton(o.ID+".confirm", widgets.ButtonOptions{
		Label: o.ConfirmLabel, Style: core.Style{Fg: o.ConfirmColor, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() {
			dlg.Close()
			o.OnConfirm()
		},
	})
	cancel := widgets.NewButton(o.ID+".cancel", widgets.ButtonOptions{
		Label: s.trUI("Cancel"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	confirm.Node.Style.FlexShrink = 0
	cancel.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(confirm.Node)
	dlg.Footer.AddChild(cancel.Node)
	*slot = dlg
	r := route.Route{Kind: route.Dialog, ID: o.ID}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: cancel.Node, Modal: true, Close: dlg.Close, OnClose: dlg.Close})
	if !s.nav.Push(r) {
		*slot = nil
		dlg.Close()
	}
}

// imConfirmBodyLines estimates the rendered height of a confirmation body at
// the dialog width, counting wrapped lines, so no line is clipped. Lines are
// measured in terminal cells (displayWidth), not runes: a Chinese body is two
// cells per rune and used to be promised half the lines it needs (#6217).
func imConfirmBodyLines(body string, width int) int {
	usable := width - 8
	if usable < 20 {
		usable = 20
	}
	lines := 0
	for _, line := range strings.Split(body, "\n") {
		n := (displayWidth(line) + usable - 1) / usable
		if n < 1 {
			n = 1
		}
		lines += n
	}
	return lines
}

// OpenIMMuteAllConfirm asks before muting every bound adapter (legacy M).
func (s *Shell) OpenIMMuteAllConfirm() {
	if s.imConfirmDlg != nil {
		return
	}
	s.openIMConfirmDialog(&s.imConfirmDlg, imConfirmDialog{
		ID: "im.mute-all", Title: s.trUI("Mute all adapters"), Width: 72,
		Body:         s.trUI("Mute every bound adapter: connections drop, bindings stay.") + "\n" + s.trUI("U unmutes all"),
		ConfirmLabel: s.trUI("Mute all"), ConfirmColor: s.theme.Warning,
		OnConfirm: func() { s.imPanelBulkAction("mute-all") },
	})
}

// OpenIMDisableAllConfirm asks before disabling every bound adapter (legacy D).
func (s *Shell) OpenIMDisableAllConfirm() {
	if s.imConfirmDlg != nil {
		return
	}
	s.openIMConfirmDialog(&s.imConfirmDlg, imConfirmDialog{
		ID: "im.disable-all", Title: s.trUI("Disable all adapters"), Width: 72,
		Body:         s.trUI("Disable every bound adapter: bindings move to disabled and the adapters are switched off in the config.") + "\n" + s.trUI("E enables all"),
		ConfirmLabel: s.trUI("Disable all"), ConfirmColor: s.theme.Danger,
		OnConfirm: func() { s.imPanelBulkAction("disable-all") },
	})
}

// imPanelBulkAction runs a batch action (mute-all, unmute-all, disable-all,
// enable-all) through OnIMAction with no adapter name. The count comes from
// the manager, so the toast reports what the action did ("Muted 3 adapters"),
// not how many adapters happen to be muted afterwards.
func (s *Shell) imPanelBulkAction(action string) {
	if s.running {
		s.toast(s.trUI("Run in progress · IM actions are read-only while running"), s.theme.Warning)
		return
	}
	if s.opts.OnIMAction == nil {
		s.toast("IM actions are unavailable", s.theme.Warning)
		return
	}
	count, err := s.opts.OnIMAction(action, "")
	if err != nil {
		s.toast("IM "+action+" failed: "+err.Error(), s.theme.Danger)
		s.SetStatus("IM " + action + " failed")
		return
	}
	s.imInfos = s.imWorkspaceInfos()
	s.toast(s.imBulkToastText(action, count), s.imBulkToastColor(action))
	s.SetStatus(s.imBulkStatusText(action, count))
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}

// imBulkToastColor: muting and disabling are warnings, their undo is a success.
func (s *Shell) imBulkToastColor(action string) core.Color {
	switch action {
	case "mute-all", "disable-all":
		return s.theme.Warning
	}
	return s.theme.Success
}

package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// LSPServerState is what one language server row of the /lsp panel shows
// (tui2-retirement S5#12). The values are catalog keys, so trUI renders the
// state word in the interface language.
type LSPServerState string

const (
	// LSPReady: the binary resolves (and a process may already be running).
	LSPReady LSPServerState = "ready"
	// LSPConnecting: a live process exists but is still initializing.
	LSPConnecting LSPServerState = "connecting"
	// LSPNotInstalled: the binary is not on PATH, but an install command exists.
	LSPNotInstalled LSPServerState = "not installed"
	// LSPUnavailable: not found and no automatic install on this platform.
	LSPUnavailable LSPServerState = "unavailable"
	// LSPFailed: the configured server binary is missing, or the live
	// process exited.
	LSPFailed LSPServerState = "failed"
	// lspInstalling overlays a row while its install command runs.
	lspInstalling LSPServerState = "installing"
)

// LSPInstallOption is one way to install a language server: the engine's
// install option with the command the host runs for it.
type LSPInstallOption struct {
	ID          string
	Label       string
	Command     string
	Recommended bool
	Scope       string
}

// LSPServerInfo is one row of the /lsp panel: what the engine knows about a
// language server for the workspace. Binary is the resolved path when the
// state is ready and the binary name looked for otherwise; Evidence is what
// detected the language ("go.mod", ".go"); InstallOptions are the commands
// `i` can run (empty when the platform has none - InstallHint then says how
// to install manually); Override marks a server configured through
// lsp_servers.<id>; PID is the live process, 0 when none runs.
type LSPServerInfo struct {
	ID             string
	DisplayName    string
	State          LSPServerState
	Binary         string
	Evidence       []string
	InstallHint    string
	InstallOptions []LSPInstallOption
	Override       bool
	PID            int
}

// lspPanelState is the /lsp working set. It lives with the shell once created
// so an install that outlives the dialog still reports in the transcript.
type lspPanelState struct {
	panel      *listPanelState // the open status dialog, nil when closed
	rows       []LSPServerInfo
	loaded     bool // rows came from a probe (not the initial empty set)
	loading    bool
	quiet      bool              // the probe in flight is a background poll: it leaves the status line alone
	installing map[string]string // language id -> option label of a running install
	installRow map[string]*Entry // language id -> its $ shell row in the transcript
	chooser    *listPanelState   // the open install-options dialog
	chooserFor string            // language id the chooser lists options for
}

func (s *Shell) lspState() *lspPanelState {
	if s.lsp == nil {
		s.lsp = &lspPanelState{installing: map[string]string{}, installRow: map[string]*Entry{}}
	}
	return s.lsp
}

// OpenLSP opens the language servers panel: every language the engine detected
// for the workspace with its state, binary and install options. i (or enter)
// installs the selected server - one option runs right away, several open a
// chooser - r re-probes (dropping the engine's probe cache) and esc closes.
func (s *Shell) OpenLSP() {
	if s.approval != nil || s.liveTopLayer() != nil || (s.lsp != nil && (s.lsp.panel != nil || s.lsp.chooser != nil)) {
		return
	}
	if s.opts.LSPProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Language server status is unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Language servers unavailable"))
		return
	}
	st := s.lspState()
	st.panel = s.openListPanel(listPanelConfig{
		ID:          "lsp.panel",
		Title:       "Language servers",
		ListTitle:   "Servers",
		Placeholder: "Filter servers by language, state or path…",
		Width:       100,
		Items:       s.lspItems,
		Detail:      s.lspDetail,
		Hint:        s.lspHint,
		OnSelect:    func(pl *listPanelState, item widgets.SelectItem, _ int) { s.lspInstallSelected() },
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key != core.KeyRune || ev.Mods != 0 || s.app.Focused() == pl.filter.Node {
				return false
			}
			switch ev.Rune {
			case 'i', 'I':
				s.lspInstallSelected()
				return true
			case 'r', 'R':
				s.lspProbe(true)
				return true
			}
			return false
		},
		// A probe every few seconds shows a server that appeared in another
		// terminal or a live process that failed; a state change is summarized
		// in the transcript (lspProbeDone).
		Poll:         func(*listPanelState) bool { s.lspPoll(); return false },
		PollInterval: 4 * time.Second,
		Actions: []listPanelAction{
			{Label: func(*listPanelState) string { return s.lspInstallActionLabel() }, OnClick: func(*listPanelState) { s.lspInstallSelected() }},
			{Label: func(*listPanelState) string { return "Refresh" }, OnClick: func(*listPanelState) { s.lspProbe(true) }},
		},
		OnClose: func() {
			if s.lsp != nil {
				s.lsp.panel = nil
			}
		},
	})
	if st.panel == nil {
		return
	}
	s.lspProbe(false)
}

// lspWorkspace is the directory the rows describe: the active session's
// workspace (the host falls back to the process directory when empty).
func (s *Shell) lspWorkspace() string { return strings.TrimSpace(s.info().WorkingDir) }

func (s *Shell) lspRow(id string) *LSPServerInfo {
	if s.lsp == nil {
		return nil
	}
	for i := range s.lsp.rows {
		if s.lsp.rows[i].ID == id {
			return &s.lsp.rows[i]
		}
	}
	return nil
}

// lspRowState is the row's state with the installing overlay applied.
func (st *lspPanelState) lspRowState(row LSPServerInfo) LSPServerState {
	if _, running := st.installing[row.ID]; running {
		return lspInstalling
	}
	return row.State
}

func (s *Shell) lspStateLabel(state LSPServerState) string { return s.trUI(string(state)) }

// lspStateIcon is the leading glyph of a row.
func lspStateIcon(state LSPServerState) string {
	switch state {
	case LSPReady:
		return "\u2713"
	case LSPConnecting, lspInstalling:
		return "\u2026"
	case LSPNotInstalled:
		return "+"
	default:
		return "\u2717"
	}
}

// lspReason says why a row is not ready, in the interface language.
func (s *Shell) lspReason(row LSPServerInfo) string {
	switch row.State {
	case LSPNotInstalled:
		return s.trUI("not found on PATH or in the workspace tools")
	case LSPUnavailable:
		return s.trUI("no automatic install on this platform — install it manually")
	case LSPFailed:
		if row.Override {
			return fmt.Sprintf(s.trUI("configured server binary not found: %s"), row.Binary)
		}
		return s.trUI("the server process exited; it restarts on the next request")
	}
	return ""
}

func (s *Shell) lspItems(q string) []widgets.SelectItem {
	st := s.lsp
	if st == nil {
		return nil
	}
	q = strings.ToLower(strings.TrimSpace(q))
	items := make([]widgets.SelectItem, 0, len(st.rows))
	for _, row := range st.rows {
		state := st.lspRowState(row)
		stateLabel := s.lspStateLabel(state)
		desc := row.Binary
		if state != LSPReady && state != LSPConnecting {
			desc = strings.TrimSpace(row.Binary + " \u00b7 " + s.lspReason(row))
		}
		hay := strings.ToLower(row.DisplayName + " " + row.ID + " " + stateLabel + " " + desc)
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		items = append(items, widgets.SelectItem{
			ID:          row.ID,
			Label:       lspStateIcon(state) + " " + row.DisplayName + " \u00b7 " + stateLabel,
			Description: compactOneLine(desc, 60),
		})
	}
	return items
}

func (s *Shell) lspDetail(pl *listPanelState, _ int) string {
	st := s.lsp
	if st == nil {
		return ""
	}
	item, ok := pl.selected()
	if !ok {
		return ""
	}
	row := s.lspRow(item.ID)
	if row == nil {
		return ""
	}
	state := st.lspRowState(*row)
	lines := []string{
		fmt.Sprintf(s.trUI("language: %s"), row.ID),
		fmt.Sprintf(s.trUI("state: %s"), s.lspStateLabel(state)),
	}
	if row.Binary != "" {
		lines = append(lines, fmt.Sprintf(s.trUI("binary: %s"), row.Binary))
	}
	if row.PID > 0 {
		lines = append(lines, fmt.Sprintf(s.trUI("running (pid %d)"), row.PID))
	}
	if row.Override {
		lines = append(lines, fmt.Sprintf(s.trUI("configured by lsp_servers.%s"), row.ID))
	}
	if len(row.Evidence) > 0 {
		lines = append(lines, fmt.Sprintf(s.trUI("detected by: %s"), strings.Join(row.Evidence, ", ")))
	}
	if state == LSPReady || state == LSPConnecting {
		return strings.Join(lines, "\n")
	}
	if reason := s.lspReason(*row); reason != "" {
		lines = append(lines, "", reason)
	}
	switch {
	case len(row.InstallOptions) == 1:
		lines = append(lines, fmt.Sprintf(s.trUI("install: %s"), row.InstallOptions[0].Command))
	case len(row.InstallOptions) > 1:
		lines = append(lines, s.trUI("install options:"))
		for _, opt := range row.InstallOptions {
			entry := "- " + opt.Label + ": " + opt.Command
			if opt.Recommended {
				entry += " (" + s.trUI("recommended") + ")"
			}
			lines = append(lines, entry)
		}
	case row.InstallHint != "":
		lines = append(lines, fmt.Sprintf(s.trUI("install: %s"), row.InstallHint))
	}
	return strings.Join(lines, "\n")
}

func (s *Shell) lspHint(n int) string {
	st := s.lsp
	if st == nil || st.loading {
		return s.trUI("checking… · esc close")
	}
	if n == 0 {
		return s.trUI("no language servers detected for this workspace · esc close")
	}
	ready := 0
	for _, row := range st.rows {
		if st.lspRowState(row) == LSPReady {
			ready++
		}
	}
	return fmt.Sprintf(s.trUI("%d/%d ready · tab list · enter or i install · r refresh · esc close"), ready, n)
}

// lspInstallActionLabel hides the Install button on a ready row or one
// without an install command (an empty label takes no footer space).
func (s *Shell) lspInstallActionLabel() string {
	st := s.lsp
	if st == nil || st.panel == nil {
		return ""
	}
	item, ok := st.panel.selected()
	row := s.lspRow(item.ID)
	if !ok || row == nil {
		return ""
	}
	if st.lspRowState(*row) == LSPNotInstalled {
		return "Install"
	}
	return ""
}

// lspProbe re-queries the host off the UI goroutine (the engine's external
// probes can take seconds); the panel shows "checking…" until the rows land.
// refresh drops the engine's probe cache first.
func (s *Shell) lspProbe(refresh bool) {
	st := s.lsp
	if st == nil || st.loading || s.opts.LSPProvider == nil || (st.panel == nil && st.chooser == nil) {
		return
	}
	st.loading = true
	// The first probe and an explicit r (or the probe after an install) own
	// the status line; the 4-second background poll must not flicker it.
	st.quiet = st.loaded && !refresh
	if !st.quiet {
		s.SetStatus(s.trUI("Checking language servers…"))
	}
	s.lspRefresh()
	provider, workspace := s.opts.LSPProvider, s.lspWorkspace()
	safego.Go("tui2-lsp-probe", func() {
		var rows []LSPServerInfo
		// Runs on a normal return and on a panic alike (safego reports the
		// panic), so "checking…" never sticks.
		defer func() { s.ui(func() { s.lspProbeDone(rows) }) }()
		rows = provider(workspace, refresh)
	})
}

// lspPoll is the panel ticker: a cheap re-query (cached probes) when none is
// in flight, so a state change while the panel is open reaches the transcript.
func (s *Shell) lspPoll() {
	st := s.lsp
	if st == nil || st.loading || len(st.installing) > 0 {
		return
	}
	s.lspProbe(false)
}

func (s *Shell) lspProbeDone(rows []LSPServerInfo) {
	st := s.lsp
	if st == nil {
		return
	}
	st.loading = false
	quiet := st.quiet
	st.quiet = false
	open := st.panel != nil
	if open && st.loaded {
		for _, change := range lspStateChanges(st.rows, rows, st.installing) {
			if row := lspRowByID(rows, change.id); row != nil {
				s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf(s.trUI("Language server %s is now %s."), row.DisplayName, s.lspStateLabel(row.State)), Done: true}, true)
			}
		}
	}
	st.rows = rows
	st.loaded = true
	if open {
		st.panel.refreshLive()
	}
	ready := 0
	for _, row := range rows {
		if row.State == LSPReady {
			ready++
		}
	}
	if quiet {
		return
	}
	s.SetStatus(fmt.Sprintf(s.trUI("%d/%d language servers ready"), ready, len(rows)))
}

type lspStateChange struct{ id string }

// lspStateChanges lists the rows whose state differs between two probes.
func lspStateChanges(before, after []LSPServerInfo, installing map[string]string) []lspStateChange {
	var changes []lspStateChange
	for _, row := range after {
		if _, running := installing[row.ID]; running {
			continue
		}
		old := lspRowByID(before, row.ID)
		if old != nil && old.State == row.State {
			continue
		}
		changes = append(changes, lspStateChange{id: row.ID})
	}
	return changes
}

func lspRowByID(rows []LSPServerInfo, id string) *LSPServerInfo {
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}

func (s *Shell) lspRefresh() {
	if s.lsp != nil && s.lsp.panel != nil {
		s.lsp.panel.refresh(true)
	}
}

// lspInstallSelected runs the installer for the selected row: one option runs
// right away (the legacy inspector's Enter), several open the chooser, a
// ready or uninstallable row explains itself in the transcript.
func (s *Shell) lspInstallSelected() {
	st := s.lsp
	if st == nil || st.panel == nil {
		return
	}
	item, ok := st.panel.selected()
	if !ok {
		return
	}
	row := s.lspRow(item.ID)
	if row == nil {
		return
	}
	switch state := st.lspRowState(*row); {
	case state == LSPReady || state == LSPConnecting:
		s.toast(fmt.Sprintf(s.trUI("%s is ready."), row.DisplayName), s.theme.Muted)
	case len(row.InstallOptions) == 0:
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf(s.trUI("No install command is available for %s on this platform."), row.DisplayName)}, true)
	case len(row.InstallOptions) == 1:
		s.lspInstall(*row, row.InstallOptions[0])
	default:
		s.lspOpenChooser(*row)
	}
}

// lspInstall runs one install option through the host off the UI goroutine.
// The transcript gets the command as a $ shell row that fills with the
// installer's output; the row shows "installing" until it lands, then a fresh
// probe (cache dropped by the host) shows the new binary.
func (s *Shell) lspInstall(row LSPServerInfo, opt LSPInstallOption) {
	st := s.lspState()
	if s.opts.OnLSPInstall == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Language server install is unavailable in this session.")}, true)
		return
	}
	if _, running := st.installing[row.ID]; running {
		s.toast(fmt.Sprintf(s.trUI("An install is already running for %s."), row.DisplayName), s.theme.Warning)
		return
	}
	st.installing[row.ID] = opt.Label
	e := &Entry{Kind: EntryShell, ShellCommand: opt.Command, ShellStatus: "running"}
	st.installRow[row.ID] = e
	s.appendEntry(e, true)
	s.SetStatus(fmt.Sprintf(s.trUI("Installing %s…"), row.DisplayName))
	s.lspRefresh()
	install := s.opts.OnLSPInstall
	langID, optionID, workspace := row.ID, opt.ID, s.lspWorkspace()
	safego.Go("tui2-lsp-install", func() {
		var out string
		var err error
		finished := false
		defer func() {
			if !finished {
				err = fmt.Errorf("install did not finish")
			}
			s.ui(func() { s.lspInstallDone(langID, out, err) })
		}()
		out, err = install(workspace, langID, optionID)
		finished = true
	})
}

func (s *Shell) lspInstallDone(langID, out string, err error) {
	st := s.lsp
	if st == nil {
		return
	}
	delete(st.installing, langID)
	name := langID
	if row := s.lspRow(langID); row != nil {
		name = row.DisplayName
	}
	status := "success"
	if err != nil {
		status = "failed"
		if strings.TrimSpace(out) != "" {
			out += "\n" + err.Error()
		} else {
			out = err.Error()
		}
	}
	if e := st.installRow[langID]; e != nil {
		delete(st.installRow, langID)
		e.ShellOutput = out
		e.ShellStatus = status
		if idx := s.entryIndex(e); idx >= 0 {
			s.list.Refresh(idx)
			s.list.ScrollToBottom()
		}
	}
	if err != nil {
		debug.Log("lsp", "install %s failed: %v", langID, err)
		s.toast(fmt.Sprintf(s.trUI("Install failed for %s: %s"), name, compactOneLine(err.Error(), 160)), s.theme.Danger)
	} else {
		s.toast(fmt.Sprintf(s.trUI("%s installed."), name), s.theme.Success)
	}
	// The host dropped the probe cache: a forced probe shows the new binary.
	s.lspProbe(true)
}

// lspOpenChooser lists a server's install options (Python and C# have
// several); enter runs the chosen one, esc returns to the status panel - the
// legacy inspector flow.
func (s *Shell) lspOpenChooser(row LSPServerInfo) {
	st := s.lsp
	if st == nil || st.chooser != nil {
		return
	}
	if st.panel != nil {
		st.panel.close()
	}
	st.chooserFor = row.ID
	st.chooser = s.openListPanel(listPanelConfig{
		ID:          "lsp.install.panel",
		Title:       "Install options",
		ListTitle:   row.DisplayName,
		Placeholder: "Filter install options…",
		Width:       92,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := []widgets.SelectItem{}
			for _, opt := range row.InstallOptions {
				label := opt.Label
				if opt.Recommended {
					label += " \u00b7 " + s.trUI("recommended")
				}
				if q != "" && !strings.Contains(strings.ToLower(label+" "+opt.Command), q) {
					continue
				}
				items = append(items, widgets.SelectItem{ID: opt.ID, Label: label, Description: compactOneLine(opt.Command, 64)})
			}
			return items
		},
		Detail: func(pl *listPanelState, _ int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, opt := range row.InstallOptions {
				if opt.ID != item.ID {
					continue
				}
				return fmt.Sprintf(s.trUI("command: %s"), opt.Command)
			}
			return ""
		},
		Hint:     func(int) string { return s.trUI("enter run the selected command · esc back") },
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) { s.lspChooserRun(row, item.ID) },
		OnClose: func() {
			if s.lsp == nil {
				return
			}
			wasOpen := s.lsp.chooser != nil
			s.lsp.chooser = nil
			s.lsp.chooserFor = ""
			if wasOpen {
				// Back to the status list once the chooser's layer is gone.
				s.ui(func() { s.OpenLSP() })
			}
		},
	})
}

func (s *Shell) lspChooserRun(row LSPServerInfo, optionID string) {
	st := s.lsp
	if st == nil {
		return
	}
	for _, opt := range row.InstallOptions {
		if opt.ID != optionID {
			continue
		}
		s.lspInstall(row, opt)
		if st.chooser != nil {
			st.chooser.close()
		}
		return
	}
}

package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// The Signal form's "signal-cli Daemon" block (tui2-retirement S4#10, the
// legacy internal/tui/signal_panel.go d / r step): the status line (checking /
// reachable / not reachable with the install hint / installing / docker not on
// PATH), "Install via Docker (d)" - only when the host finds docker - and
// "Re-check (r)". The probe runs when the form opens and on every re-check,
// against the entered base_url, off the UI goroutine; saving is never blocked
// by its result (the legacy QR step said "Daemon not running. Install with 'd'
// first." - the adapter start reports the daemon on its own).

// imSignalDaemonSettle is how long a finished install waits before the
// re-probe: the legacy panel slept 3 s for the container's API to come up. A
// var so tests can shorten it.
var imSignalDaemonSettle = 3 * time.Second

// The daemon line's states.
const (
	imSignalDaemonChecking    = "checking"
	imSignalDaemonOK          = "ok"
	imSignalDaemonUnavailable = "unavailable"
	imSignalDaemonInstalling  = "installing"
)

type imSignalDaemonState struct {
	label   *widgets.Text
	status  *widgets.Text
	detail  *widgets.Text
	install *widgets.Button
	recheck *widgets.Button
	// docker is whether the host offers the install (docker on PATH).
	docker bool
	state  string
	// seq numbers probes and installs so the result of a superseded one (a
	// later re-check, the form closed) is dropped.
	seq uint64
}

// imSignalDaemonHintWidth is the hint row's budget in terminal cells (the
// dialog is 94 wide); a longer hint (one with a probe error) gets a second
// row.
const imSignalDaemonHintWidth = 86

// addIMSignalDaemonBlock builds the daemon block for a signal form and starts
// the first probe: the title, the status line, a one-row hint that grows to
// two rows when the hint wraps, and both controls on one row.
func (s *Shell) addIMSignalDaemonBlock(st *imFormState, dlg *widgets.Dialog) {
	th := s.theme
	d := &imSignalDaemonState{docker: s.opts.OnIMSignalDockerAvailable != nil && s.opts.OnIMSignalDockerAvailable()}
	st.daemon = d
	d.label = widgets.NewText("im.form.signal.daemon.label", widgets.TextOptions{Text: s.trUI("signal-cli Daemon"), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	d.label.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(d.label.Node)
	d.status = widgets.NewText("im.form.signal.daemon.status", widgets.TextOptions{Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	d.status.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(d.status.Node)
	d.detail = widgets.NewText("im.form.signal.daemon.detail", widgets.TextOptions{Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord})
	d.detail.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(d.detail.Node)
	row := core.NewNode("im.form.signal.daemon.buttons")
	row.Style.Direction = core.Row
	row.Style.Width = core.Percent(100)
	row.Style.Gap = 1
	if d.docker {
		d.install = widgets.NewButton("im.form.signal.daemon.install", widgets.ButtonOptions{
			Label: s.trUI("Install via Docker (d)"), Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
			OnClick: func() { s.installIMSignalDaemon(st) },
		})
		d.install.Node.Style.FlexShrink = 0
		row.AddChild(d.install.Node)
	}
	d.recheck = widgets.NewButton("im.form.signal.daemon.recheck", widgets.ButtonOptions{
		Label: s.trUI("Re-check (r)"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1),
		OnClick: func() { s.probeIMSignalDaemon(st) },
	})
	d.recheck.Node.Style.FlexShrink = 0
	row.AddChild(d.recheck.Node)
	dlg.Body.AddChild(row)
	// The block opens with "Checking..." and its first probe starts at once
	// (the form is still being built here; the result callback drops it when
	// the form did not open).
	s.renderIMSignalDaemon(st, imSignalDaemonChecking, "")
	s.probeIMSignalDaemon(st)
}

// imSignalDaemonKey handles the legacy bare keys on a signal form: d installs
// via Docker (only offered with docker), r re-checks. The keys reach the form
// only when no text field has the focus (a field takes the rune as input);
// the buttons work from anywhere.
func (s *Shell) imSignalDaemonKey(st *imFormState, ev *core.KeyEvent) bool {
	if st == nil || st.daemon == nil || !ev.IsText() {
		return false
	}
	switch ev.Rune {
	case 'd', 'D':
		s.installIMSignalDaemon(st)
		return true
	case 'r', 'R':
		s.probeIMSignalDaemon(st)
		return true
	}
	return false
}

// imSignalBaseURL is the entered base_url ("" = the adapter's default).
func (s *Shell) imSignalBaseURL(st *imFormState) string {
	for _, f := range st.fields {
		if f.spec.Key == "base_url" {
			return strings.TrimSpace(f.input.Value())
		}
	}
	return ""
}

// probeIMSignalDaemon re-probes the daemon at the entered base_url, off the
// UI goroutine; the result reaches the form through s.ui and is dropped when
// a newer probe, an install or the form's close superseded it.
func (s *Shell) probeIMSignalDaemon(st *imFormState) {
	d := st.daemon
	if d == nil || s.opts.OnIMSignalDaemonCheck == nil || d.state == imSignalDaemonInstalling {
		return
	}
	d.seq++
	seq := d.seq
	s.renderIMSignalDaemon(st, imSignalDaemonChecking, "")
	baseURL := s.imSignalBaseURL(st)
	check := s.opts.OnIMSignalDaemonCheck
	safego.Go("tui2-im-signal-check", func() {
		err := check(baseURL)
		s.ui(func() {
			if st.daemon != d || st.dlg == nil || d.seq != seq {
				return
			}
			if err != nil {
				s.renderIMSignalDaemon(st, imSignalDaemonUnavailable, compactOneLine(err.Error(), 160))
				return
			}
			s.renderIMSignalDaemon(st, imSignalDaemonOK, "")
		})
	})
}

// installIMSignalDaemon runs the host's Docker install (the legacy 120 s
// command) off the UI goroutine, shows "installing", records the combined
// output in the transcript and re-probes once the container had a moment -
// like the legacy panel. Only offered with docker on PATH.
func (s *Shell) installIMSignalDaemon(st *imFormState) {
	d := st.daemon
	if d == nil || !d.docker || s.opts.OnIMSignalDaemonInstall == nil || d.state == imSignalDaemonInstalling || st.dlg == nil {
		return
	}
	d.seq++
	seq := d.seq
	s.renderIMSignalDaemon(st, imSignalDaemonInstalling, "")
	install := s.opts.OnIMSignalDaemonInstall
	safego.Go("tui2-im-signal-install", func() {
		out, err := install()
		s.ui(func() {
			if st.daemon != d || st.dlg == nil || d.seq != seq {
				return
			}
			line := s.trUI("signal-cli-rest-api installed via Docker")
			if err != nil {
				line = fmt.Sprintf(s.trUI("signal-cli daemon install failed: %s"), compactOneLine(err.Error(), 200))
			}
			if o := compactOneLine(out, 200); o != "" {
				line += " · " + o
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: line, Done: true}, false)
			if err != nil {
				s.renderIMSignalDaemon(st, imSignalDaemonUnavailable, compactOneLine(err.Error(), 160))
				return
			}
			// Out of "installing" so the re-probe below is not refused; the
			// line says "Checking..." until it answers.
			s.renderIMSignalDaemon(st, imSignalDaemonChecking, "")
		})
		if err != nil {
			return
		}
		select {
		case <-s.closed:
			return
		case <-time.After(imSignalDaemonSettle):
		}
		s.ui(func() {
			if st.daemon == d && st.dlg != nil {
				s.probeIMSignalDaemon(st)
			}
		})
	})
}

// renderIMSignalDaemon sets the status line and the hint under it.
func (s *Shell) renderIMSignalDaemon(st *imFormState, state, detail string) {
	d := st.daemon
	if d == nil {
		return
	}
	d.state = state
	text, style := s.trUI("Checking..."), core.Style{Fg: s.theme.Muted}
	switch state {
	case imSignalDaemonInstalling:
		text, style = s.trUI("Installing signal-cli-rest-api via Docker (this may take a minute)..."), core.Style{Fg: s.theme.Warning}
	case imSignalDaemonOK:
		text, style = s.trUI("✓ signal-cli-rest-api is reachable"), core.Style{Fg: s.theme.Success}
	case imSignalDaemonUnavailable:
		text, style = s.trUI("✕ signal-cli-rest-api is NOT reachable"), core.Style{Fg: s.theme.Danger}
	}
	d.status.SetText(text)
	d.status.SetStyle(style)
	hint := ""
	switch {
	case state == imSignalDaemonUnavailable && d.docker:
		hint = s.trUI("Press d to install via Docker, r to re-check")
	case state == imSignalDaemonUnavailable:
		hint = s.trUI("docker was not found on PATH — install signal-cli-rest-api yourself, r to re-check")
	case state == imSignalDaemonOK:
		hint = s.trUI("r to re-check")
	}
	if detail != "" {
		if hint != "" {
			hint += " · "
		}
		hint += detail
	}
	d.detail.SetText(hint)
	// One row unless the hint (with a probe error) wraps past the dialog.
	if textutil.Width(hint) > imSignalDaemonHintWidth {
		d.detail.Node.Style.Height = core.Px(2)
	} else {
		d.detail.Node.Style.Height = core.Px(1)
	}
}

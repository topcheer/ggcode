package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
)

const sidebarUsageRefreshInterval = 60 * time.Second

// startSidebarUsage kicks off the ambient vendor usage probe and keeps it
// fresh while the shell runs. The usage service caches successful probes for
// three minutes, so the one-minute UI tick mostly reads the cache while still
// picking up Retry-After pacing and endpoint switches.
func (s *Shell) startSidebarUsage() {
	if (s.opts.UsageProvider == nil && s.opts.UsageResolver == nil) || s.sidebarUsageStop != nil {
		return
	}
	s.sidebarUsageStop = s.app.AddTicker(sidebarUsageRefreshInterval, func(time.Time) {
		s.refreshSidebarUsage()
	})
	// Kick off one probe as soon as the run loop ticks so the first usable
	// sidebar does not wait a full minute. Registering the ticker before Run
	// arms it with the loop, so there is no gate on App.Ready() or a blocking
	// Post from a helper goroutine.
	s.sidebarUsageKickStop = s.app.AddTicker(50*time.Millisecond, func(time.Time) {
		if stop := s.sidebarUsageKickStop; stop != nil {
			stop()
			s.sidebarUsageKickStop = nil
		}
		s.refreshSidebarUsage()
	})
}

func (s *Shell) stopSidebarUsage() {
	if s.sidebarUsageKickStop != nil {
		s.sidebarUsageKickStop()
		s.sidebarUsageKickStop = nil
	}
	if s.sidebarUsageStop != nil {
		s.sidebarUsageStop()
		s.sidebarUsageStop = nil
	}
}

// StartSidebarUsage starts the ambient usage probe for a shell that does not
// run its own event loop. Run starts it for the shell on the App root; a panel
// mounted on a FrameHost (a fleet seat) never goes through Run, so until this
// existed its sidebar carried no usage block at all (owner report 2027-01-02:
// home showed "Usage <vendor>" with its quota rows, every other seat's panel
// showed none while /usage on the same seat worked). The host calls it when it
// mounts the panel and again whenever it shows it (PanelShown). Idempotent: a
// probe that is already running - Run's, or an earlier call's - is left alone.
// The probe is the shell's own UsageResolver / UsageProvider, so a seat's row
// describes its own session's provider, never home's.
func (s *Shell) StartSidebarUsage() {
	if s == nil {
		return
	}
	s.startSidebarUsage()
}

// StopSidebarUsage stops the ambient probe when the panel is retired or its
// seat closed (Run's exit path stops its own). Idempotent.
func (s *Shell) StopSidebarUsage() {
	if s == nil {
		return
	}
	s.stopSidebarUsage()
}

// PanelShown tells a mounted panel (Options.FrameHost) that it just became the
// screen on display; the host calls it from its screen switch, next to the
// keymap and focus it rebinds there. The panel's sidebar then describes this
// seat from its first visible frame: the usage probe starts if it had not
// (StartSidebarUsage), and a panel that is already ticking but has no value
// yet - the selection was not usable when it mounted, or nothing landed -
// probes now instead of at the next tick. The token stat rows need no refresh:
// the dashboard is drawn from the backend's live counters on every frame.
func (s *Shell) PanelShown() {
	if s == nil {
		return
	}
	running := s.sidebarUsageStop != nil
	s.startSidebarUsage()
	if running && len(s.sidebarUsage) == 0 {
		s.refreshSidebarUsage()
	}
}

// RefreshUsage re-probes the vendor usage right away. The host calls it when
// the provider the row must describe changed (active session switched,
// /model re-run); an older probe still in flight is invalidated by the
// generation bump and its result is dropped when it lands.
func (s *Shell) RefreshUsage() {
	if s.opts.UsageProvider == nil && s.opts.UsageResolver == nil {
		return
	}
	s.sidebarUsageGen++
	s.refreshSidebarUsage()
}

// refreshSidebarUsage runs UsageProvider off the UI thread. It is called from
// the ticker, the startup kick, and tests through the UI event loop.
func (s *Shell) refreshSidebarUsage() {
	if s.opts.UsageProvider == nil && s.opts.UsageResolver == nil {
		return
	}
	if s.sidebarUsageInflight {
		return
	}
	// On the UI thread (ticker, startup kick, RefreshUsage): resolve the
	// selection here, run only the probe on the goroutine.
	provider := s.opts.UsageProvider
	if s.opts.UsageResolver != nil {
		provider = s.opts.UsageResolver()
	}
	if provider == nil {
		return
	}
	s.sidebarUsageInflight = true
	gen := s.sidebarUsageGen
	safego.Go("tui2-sidebar-usage", func() {
		returned := false
		defer func() {
			if !returned {
				s.ui(func() { s.sidebarUsageInflight = false })
			}
		}()
		res := provider()
		returned = true
		s.ui(func() {
			s.sidebarUsageInflight = false
			if gen != s.sidebarUsageGen {
				// The provider changed under this probe: show nothing of it and
				// start the one that describes the current selection.
				s.refreshSidebarUsage()
				return
			}
			if len(res) > 0 && res[0].Error == "" {
				s.sidebarUsageGood = res
			}
			s.sidebarUsage = keepLastGoodUsage(s.sidebarUsageGood, res)
			s.refreshSidebarDashboard()
		})
	})
}

// keepLastGoodUsage keeps the sidebar's last successful values when the latest
// probe failed: the balance and quota windows the human was looking at do not
// blink to "probe failed" on one bad probe - the row shows them flagged Stale
// (with the failure attached for the usage panel) until a probe succeeds again.
// A vendor that never had a good value, or a different vendor, shows the
// failure as before.
func keepLastGoodUsage(good, next []UsageInfo) []UsageInfo {
	if len(next) == 0 || next[0].Error == "" || len(good) == 0 {
		return next
	}
	last := good[0]
	if last.Vendor != next[0].Vendor || (last.Balance == "" && len(last.Windows) == 0) {
		return next
	}
	kept := last
	kept.Error = next[0].Error
	kept.Stale = true
	return append([]UsageInfo{kept}, next[1:]...)
}

func (s *Shell) sidebarUsageEntry() (UsageInfo, bool) {
	if len(s.sidebarUsage) == 0 {
		return UsageInfo{}, false
	}
	return s.sidebarUsage[0], true
}

// sidebarVendorUsageRows renders the active endpoint's balance and quota
// windows in the sidebar, mirroring the legacy Bubble Tea sidebar section.
func (s *Shell) sidebarVendorUsageRows(width int, th Theme) []sidebarDashRow {
	u, ok := s.sidebarUsageEntry()
	if !ok {
		return nil
	}
	rows := []sidebarDashRow{s.sidebarLinkRow(s.trUI("Usage"), u.Vendor, th, s.OpenUsage)}
	if u.Error != "" && !u.Stale {
		// A rate limit is the vendor's Retry-After at work, not a dead probe:
		// say so, the panel shows the error and the back-off details.
		label := s.trUI("probe failed")
		if strings.Contains(u.Error, "rate limited") {
			label = s.trUI("rate limited")
		}
		rows = append(rows, sidebarDashRow{
			Segments: []sidebarDashSeg{seg(label, th.Danger, false)},
			Action:   s.OpenUsage,
		})
		return rows
	}
	if u.Balance != "" {
		rows = append(rows, sidebarUsageTableRow(s.trUI("balance"), u.Balance, width, th, th.Text))
	}
	for _, w := range u.Windows {
		value := fmt.Sprintf("%.0f%%", w.UsedPercent)
		rows = append(rows, sidebarUsageTableRow(w.Label, value, width, th, sidebarUsagePercentColor(w.UsedPercent, th)))
	}
	if u.Stale {
		// Last successful values, kept through the failed probe; the panel has
		// the error.
		rows = append(rows, sidebarDashRow{
			Segments: []sidebarDashSeg{seg(s.trUI("last known value"), th.Muted, false)},
			Action:   s.OpenUsage,
		})
	}
	if len(rows) == 1 {
		rows = append(rows, sidebarDashRow{
			Segments: []sidebarDashSeg{seg(s.trUI("no usage data"), th.Muted, false)},
			Action:   s.OpenUsage,
		})
	}
	return rows
}

func sidebarUsageTableRow(label, value string, width int, th Theme, fg core.Color) sidebarDashRow {
	if width < 4 {
		return sidebarDashRow{Segments: []sidebarDashSeg{seg(label+" "+value, fg, false)}}
	}
	value = textutil.Truncate(value, max(1, width-textutil.Width(label)-1), "\u2026")
	pad := width - textutil.Width(label) - textutil.Width(value)
	if pad < 1 {
		pad = 1
	}
	return sidebarDashRow{Segments: []sidebarDashSeg{
		seg(label, th.Muted, false),
		seg(strings.Repeat(" ", pad), th.Muted, false),
		seg(value, fg, false),
	}}
}

func sidebarUsagePercentColor(pct float64, th Theme) core.Color {
	switch {
	case pct >= 95:
		return th.Danger
	case pct >= 80:
		return th.Warning
	default:
		return th.Success
	}
}

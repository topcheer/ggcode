package tui2

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

func sidebarDashRowText(row sidebarDashRow) string {
	var b strings.Builder
	for _, seg := range row.Segments {
		b.WriteString(seg.Text)
	}
	return b.String()
}

func findSidebarDashRow(rows []sidebarDashRow, prefix string) int {
	for i, row := range rows {
		if strings.HasPrefix(sidebarDashRowText(row), prefix) {
			return i
		}
	}
	return -1
}

func TestSidebarVendorUsageRowsRenderBalanceWindowsAndErrors(t *testing.T) {
	app := opentui.New(opentui.Options{})
	sh := New(Options{App: app, SessionName: "usage"})

	sh.sidebarUsage = []UsageInfo{{
		Vendor:  "zhipu",
		Balance: "\u00a512.50",
		Windows: []UsageWindowInfo{
			{Label: "5h", UsedPercent: 25},
			{Label: "weekly", UsedPercent: 95},
		},
	}}
	rows := sh.sidebarDashboardRows()
	usageIdx := findSidebarDashRow(rows, "Usage")
	if usageIdx < 0 {
		t.Fatalf("Usage row missing from %v", rows)
	}
	if rows[usageIdx].Action == nil {
		t.Fatal("Usage row should open the usage panel")
	}
	balanceIdx := findSidebarDashRow(rows, "balance")
	if balanceIdx < 0 || !strings.Contains(sidebarDashRowText(rows[balanceIdx]), "12.50") {
		t.Fatalf("balance row missing or wrong: %+v", rows)
	}
	if got := sidebarDashRowText(rows[balanceIdx]); !strings.Contains(got, "12.50") {
		t.Fatalf("balance row text = %q", got)
	}
	fiveHourIdx := findSidebarDashRow(rows, "5h")
	if fiveHourIdx < 0 || !strings.Contains(sidebarDashRowText(rows[fiveHourIdx]), "25%") {
		t.Fatalf("5h window row missing: %+v", rows)
	}
	weeklyIdx := findSidebarDashRow(rows, "weekly")
	if weeklyIdx < 0 || !strings.Contains(sidebarDashRowText(rows[weeklyIdx]), "95%") {
		t.Fatalf("weekly window row missing: %+v", rows)
	}
	if got := rows[weeklyIdx].Segments[len(rows[weeklyIdx].Segments)-1].Style.Fg; got != sh.theme.Danger {
		t.Fatalf("95%% window should use danger color, got %v", got)
	}

	sh.sidebarUsage = []UsageInfo{{Vendor: "volcengine", Error: "unauthorized"}}
	rows = sh.sidebarDashboardRows()
	errIdx := findSidebarDashRow(rows, "probe failed")
	if errIdx < 0 {
		t.Fatalf("probe failed row missing from %+v", rows)
	}
	if rows[errIdx].Action == nil {
		t.Fatal("probe failed row should open the usage panel for details")
	}
	// A 429 is back off, not a dead probe: the row says so.
	sh.sidebarUsage = []UsageInfo{{Vendor: "volcengine", Error: "rate limited (retry after 10m0s)"}}
	rows = sh.sidebarDashboardRows()
	if findSidebarDashRow(rows, "rate limited") < 0 || findSidebarDashRow(rows, "probe failed") >= 0 {
		t.Fatalf("rate-limited row should be labelled as back off: %+v", rows)
	}
	sh.sidebarUsage = []UsageInfo{{Vendor: "volcengine", Error: "unauthorized"}}

	// Chinese localization covers the new labels.
	sh.language = "zh"
	rows = sh.sidebarDashboardRows()
	if findSidebarDashRow(rows, "用量") < 0 {
		t.Fatalf("localized usage header missing from %+v", rows)
	}
}

func TestSidebarUsageRefreshesFromProvider(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var calls atomic.Int32
	provider := func() []UsageInfo {
		if calls.Add(1) == 1 {
			return []UsageInfo{{
				Vendor:  "zhipu",
				Balance: "\u00a512.50",
				Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 25}},
			}}
		}
		return []UsageInfo{{
			Vendor:  "zhipu",
			Balance: "\u00a542.00",
			Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 60}},
		}}
	}
	sh := New(Options{
		App:           app,
		SessionName:   "usage-refresh",
		Backend:       &fakeBackend{},
		UsageProvider: provider,
	})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.startSidebarUsage(); return true })
	t.Cleanup(func() { uiEval(t, app, func() bool { sh.stopSidebarUsage(); return true }) })
	waitText(t, app, sim, "12.50")
	waitText(t, app, sim, "25%")
	waitForUI(t, app, "sidebar usage populated", func() bool { return len(sh.sidebarUsage) == 1 })

	uiEval(t, app, func() bool { sh.refreshSidebarUsage(); return true })
	waitText(t, app, sim, "42.00")
	waitText(t, app, sim, "60%")
	waitForUI(t, app, "sidebar usage refreshed", func() bool {
		return len(sh.sidebarUsage) == 1 && sh.sidebarUsage[0].Balance == "\u00a542.00"
	})
}

// Switching the active session must re-probe the usage row at once (the host
// resolves the session's provider), and a probe still in flight for the
// previous session is dropped when it lands instead of being shown.
func TestSidebarUsageRefreshesOnSessionSwitchAndDropsStaleProbe(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseStale := func() { releaseOnce.Do(func() { close(release) }) }
	names := []string{"", "vendor-old", "vendor-new"}
	var calls atomic.Int32
	provider := func() []UsageInfo {
		n := int(calls.Add(1))
		if n == 1 {
			<-release // the previous session's probe is slow
		}
		return []UsageInfo{{Vendor: names[n]}}
	}
	sh := New(Options{App: app, SessionName: "usage-switch", Backend: &fakeBackend{}, UsageProvider: provider})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.startSidebarUsage(); return true })
	t.Cleanup(func() {
		uiEval(t, app, func() bool { sh.stopSidebarUsage(); return true })
		releaseStale()
	})
	waitForUI(t, app, "first probe in flight", func() bool { return calls.Load() == 1 && sh.sidebarUsageInflight })

	// The switch happens while that probe is still running: no second probe
	// can start yet, but the generation moved on.
	uiEval(t, app, func() bool { sh.SetSessions([]SessionSummary{{ID: "s2", Title: "second"}}, "s2"); return true })
	if sh.sidebarUsageGen != 1 || calls.Load() != 1 {
		t.Fatalf("switch: gen=%d calls=%d, want gen 1 and no second probe while one is in flight", sh.sidebarUsageGen, calls.Load())
	}
	releaseStale()
	waitForUI(t, app, "stale probe dropped, new one shown", func() bool {
		u, ok := sh.sidebarUsageEntry()
		return ok && u.Vendor == "vendor-new"
	})
	if u, _ := sh.sidebarUsageEntry(); u.Vendor != "vendor-old" && u.Vendor != "vendor-new" {
		t.Fatalf("sidebar usage = %+v", u)
	}

	// Re-publishing the same active session (a title update) does not re-probe.
	calls.Store(100)
	uiEval(t, app, func() bool { sh.SetSessions([]SessionSummary{{ID: "s2", Title: "renamed"}}, "s2"); return true })
	time.Sleep(50 * time.Millisecond)
	if calls.Load() != 100 {
		t.Fatalf("same-session SetSessions re-probed: calls=%d", calls.Load()-100)
	}
}

func TestSidebarCtrlBHintVisibleAndStableAcrossToggle(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "hint", Backend: &fakeBackend{}})
	startRun(t, app)
	resizeSim(t, sim, 120, 30)
	waitForUI(t, app, "terminal at 120 columns", func() bool { return app.Root().Bounds.W == 120 })
	waitText(t, app, sim, "ctrl+b sidebar")

	sim.InjectKey(tcell.KeyCtrlB, 0, 0)
	waitForUI(t, app, "sidebar hidden", func() bool { return !sh.sidebarShown && !sh.sidebarWrap.Visible })
	waitText(t, app, sim, "ctrl+b sidebar")

	// A long activity truncates inside its own segment; the resident segments
	// (hint, model, mode, ctx meter) keep their exact bounds.
	type seg struct{ x, w int }
	resident := func() [4]seg {
		return [4]seg{
			{sh.sidebarToggleHint.Node.Bounds.X, sh.sidebarToggleHint.Node.Bounds.W},
			{sh.modelText.Node.Bounds.X, sh.modelText.Node.Bounds.W},
			{sh.modeText.Node.Bounds.X, sh.modeText.Node.Bounds.W},
			{sh.meter.Node.Bounds.X, sh.meter.Node.Bounds.W},
		}
	}
	before := uiEval(t, app, resident)
	if before[3].w != statusMeterFullWidth {
		t.Fatalf("meter width = %d, want the full %d", before[3].w, statusMeterFullWidth)
	}
	uiEval(t, app, func() bool {
		sh.SetStatus("Agent deep research: market and cadence, review latency, release cadence, pricing model and demand signals, running a long tool call")
		return true
	})
	waitForUI(t, app, "long status rendered", func() bool { return sh.statusText.Node.Bounds.W > 0 })
	if got := uiEval(t, app, func() bool {
		return sh.statusText.Node.Bounds.Right() <= sh.sidebarToggleHint.Node.Bounds.X
	}); !got {
		t.Fatal("status segment overruns the resident hint")
	}
	text := waitText(t, app, sim, "Agent deep research")
	if !strings.Contains(text, "\u2026") {
		t.Fatalf("long status was not truncated inside its segment:\n%s", text)
	}
	if after := uiEval(t, app, resident); after != before {
		t.Fatalf("resident segments moved with a long status:\nbefore=%v\n after=%v", before, after)
	}
	if got := uiEval(t, app, func() int { return sh.meter.Node.Bounds.W }); got != statusMeterFullWidth {
		t.Fatalf("meter yielded to a long status: width = %d, want %d", got, statusMeterFullWidth)
	}
	waitText(t, app, sim, "ctrl+b sidebar")
	uiEval(t, app, func() bool { sh.SetStatus("Ready"); return true })
	waitForUI(t, app, "status back to Ready", func() bool { return sh.statusText.Value == "Ready" })
	if got := uiEval(t, app, resident); got != before {
		t.Fatalf("resident segments moved after Ready:\nbefore=%v\n after=%v", before, got)
	}

	// Narrow terminals hide the hint instead of starving the status message.
	uiEval(t, app, func() bool { sh.updateShortcutHint(60); return true })
	waitForUI(t, app, "hint hidden on narrow width", func() bool { return !sh.sidebarToggleHint.Node.Visible })
	uiEval(t, app, func() bool { sh.updateShortcutHint(100); return true })
	waitForUI(t, app, "hint returns on wide width", func() bool { return sh.sidebarToggleHint.Node.Visible })

	// Below the full-meter threshold the meter drops to its compact width -
	// width-driven, so it stays put across statuses there too.
	resizeSim(t, sim, 100, 30)
	waitForUI(t, app, "compact meter on a 100-column terminal", func() bool {
		return app.Root().Bounds.W == 100 && sh.meter.Node.Bounds.W == statusMeterCompactWidth && sh.sidebarToggleHint.Node.Visible
	})
	compact := uiEval(t, app, resident)
	uiEval(t, app, func() bool { sh.SetStatus("Renamed session to a fairly long title"); return true })
	waitForUI(t, app, "long status rendered on the narrower terminal", func() bool {
		return sh.statusText.Value == "Renamed session to a fairly long title"
	})
	if got := uiEval(t, app, resident); got != compact {
		t.Fatalf("resident segments moved with a long status at 100 columns:\nbefore=%v\n after=%v", compact, got)
	}
	waitText(t, app, sim, "Renamed session to a fairly long title")

	// Below the hint threshold the hint hides (width-driven) and the meter
	// keeps its label in compact mode.
	resizeSim(t, sim, 80, 30)
	waitForUI(t, app, "hint hidden at 80 columns", func() bool {
		return app.Root().Bounds.W == 80 && !sh.sidebarToggleHint.Node.Visible && sh.meter.Node.Bounds.W == statusMeterCompactWidth
	})
	waitText(t, app, sim, "ctx")

	sim.InjectKey(tcell.KeyCtrlB, 0, 0)
	waitForUI(t, app, "sidebar shown again", func() bool { return sh.sidebarShown && sh.sidebarWrap.Visible })
}

func TestRunStartsSidebarUsageRefresh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:         app,
		SessionName: "run-usage",
		Backend:     &fakeBackend{},
		UsageProvider: func() []UsageInfo {
			return []UsageInfo{{Vendor: "volcengine", Balance: "77.01", Source: "query/balance"}}
		},
	})
	done := make(chan error, 1)
	go func() { done <- sh.Run() }()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		app.Quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	select {
	case <-app.Ready():
	case err := <-done:
		stopped = true
		t.Fatalf("Run failed before ready: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Run not ready in time")
	}
	waitText(t, app, sim, "77.01")
	app.Quit()
	select {
	case err := <-done:
		stopped = true
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
		if sh.sidebarUsageKickStop != nil || sh.sidebarUsageStop != nil {
			t.Fatalf("usage tickers not stopped on exit: kick=%v refresh=%v", sh.sidebarUsageKickStop != nil, sh.sidebarUsageStop != nil)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after Quit")
	}
}

// seatPanel is one shell of seatPanelFixture.
type seatPanel struct {
	sh      *Shell
	frame   *core.Node
	backend *fakeBackend
}

// seatPanelFixture is the fleet's shape (cmd/ggcode peer seats): two shells on
// their own frames under one App and a screen switcher - home on a frame too,
// as the Room host mounts it - each with its own backend and usage probe,
// mounted the way the fleet mounts a panel (StartSidebarUsage from
// RegisterAgent) and shown the way it shows one (PanelShown from ShowAgent).
// The terminal is tall enough for the four-row token stats layout.
type seatPanelFixture struct {
	app     *opentui.App
	sim     tcell.SimulationScreen
	screens *Screens
	home    *seatPanel
	seat    *seatPanel
}

func newSeatPanelFixture(t *testing.T, homeUsage, seatUsage func() []UsageInfo) *seatPanelFixture {
	t.Helper()
	sim := newSim(t, 100, 44)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	f := &seatPanelFixture{app: app, sim: sim, screens: NewScreens(app)}
	f.home = f.mount(t, "home", homeUsage)
	f.seat = f.mount(t, "seat", seatUsage)
	startRun(t, app)
	resizeSim(t, sim, 100, 44)
	waitForUI(t, app, "terminal at 100x44", func() bool {
		b := app.Root().Bounds
		return b.W == 100 && b.H == 44
	})
	f.show(t, f.home)
	return f
}

func (f *seatPanelFixture) mount(t *testing.T, name string, usage func() []UsageInfo) *seatPanel {
	t.Helper()
	frame := core.NewNode("tui2.frame." + name)
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: name, Model: "m-" + name}}
	backend.runFn = func(_ context.Context, _ string, _ TurnRequest) error { return nil }
	p := &seatPanel{frame: frame, backend: backend, sh: New(Options{
		App: f.app, FrameHost: frame, NoFocus: true, SessionName: name, Backend: backend, UsageProvider: usage,
	})}
	f.screens.Register(frame)
	p.sh.StartSidebarUsage() // fleetUI.RegisterAgent
	return p
}

// show switches the screen to the panel on the UI goroutine, as ShowAgent does.
func (f *seatPanelFixture) show(t *testing.T, p *seatPanel) {
	t.Helper()
	uiEval(t, f.app, func() bool { f.screens.Show(p.frame); p.sh.PanelShown(); return true })
}

func (p *seatPanel) setInfo(t *testing.T, f *seatPanelFixture, info SessionInfo) {
	t.Helper()
	uiEval(t, f.app, func() bool {
		p.backend.mu.Lock()
		p.backend.info = info
		p.backend.mu.Unlock()
		return true
	})
}

// A seat's panel shows its own provider usage and home's keeps its own. The
// fleet mounts seat shells on hidden frames, which never run Shell.Run - where
// the ambient probe used to start alone - so before the mount wired
// StartSidebarUsage every seat's sidebar had no usage block while home's did
// (owner report 2027-01-02: /usage on the same seat worked).
func TestSeatPanelSidebarShowsItsOwnVendorUsage(t *testing.T) {
	f := newSeatPanelFixture(t,
		func() []UsageInfo { return []UsageInfo{{Vendor: "home-vendor", Balance: "1.00"}} },
		func() []UsageInfo {
			return []UsageInfo{{Vendor: "seat-vendor", Balance: "2.00", Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 25}}}}
		})
	waitText(t, f.app, f.sim, "home-vendor")

	f.show(t, f.seat)
	txt := waitText(t, f.app, f.sim, "seat-vendor")
	for _, want := range []string{"2.00", "25%"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("the seat's usage block lacks %q; screen:\n%s", want, txt)
		}
	}
	for _, homeOnly := range []string{"home-vendor", "1.00"} {
		if strings.Contains(txt, homeOnly) {
			t.Fatalf("the seat's panel shows home's %q; screen:\n%s", homeOnly, txt)
		}
	}
	vendors := uiEval(t, f.app, func() string {
		h, _ := f.home.sh.sidebarUsageEntry()
		s, _ := f.seat.sh.sidebarUsageEntry()
		return h.Vendor + "/" + s.Vendor
	})
	if vendors != "home-vendor/seat-vendor" {
		t.Fatalf("sidebar usage vendors = %q, want home's and the seat's own", vendors)
	}
	if idx := dashRowIndex(f.seat.sh, "Usage"); idx < 0 || f.seat.sh.sidebarDashboardRows()[idx].Action == nil {
		t.Fatalf("the seat's Usage row must open its own /usage panel: %v", f.seat.sh.sidebarDashboardRows())
	}

	// Back on home: its block still describes home's provider.
	f.show(t, f.home)
	txt = waitText(t, f.app, f.sim, "home-vendor")
	if strings.Contains(txt, "seat-vendor") || strings.Contains(txt, "2.00") {
		t.Fatalf("home's panel shows the seat's usage; screen:\n%s", txt)
	}
}

// A seat's token stat rows are its own session's counters, as fresh as home's:
// the dashboard is drawn from the backend's live Info on every frame, so usage
// the seat recorded while its panel was off screen shows on its first visible
// frame - the four-row layout (input / output / cached input / cache ratio),
// not blank and not home's numbers.
func TestSeatPanelTokenStatsFollowItsOwnCounters(t *testing.T) {
	f := newSeatPanelFixture(t, nil, nil)
	f.home.setInfo(t, f, SessionInfo{InputTokens: 7, OutputTokens: 8, CacheReadTokens: 3, PromptTokensTotal: 10})
	waitText(t, f.app, f.sim, "cached input") // the tall layout is up on home

	// The seat works while hidden: its backend's counters move (the agent's
	// usage handler records each call) with no panel-specific refresh.
	f.seat.setInfo(t, f, SessionInfo{InputTokens: 1234, OutputTokens: 567, CacheReadTokens: 900})
	f.show(t, f.seat)
	for _, want := range []string{"cached input", "1.2k", "567", "900", "72.93%"} {
		waitText(t, f.app, f.sim, want)
	}
	// Home's ratio (3 of 10 prompt tokens cached) must not be on the seat's.
	if txt := uiText(t, f.app, f.sim); strings.Contains(txt, "30.00%") {
		t.Fatalf("the seat's stats show home's cache ratio; screen:\n%s", txt)
	}

	// A counter that moves while the panel is shown is on the next frame -
	// the rows are computed at draw, nothing caches them.
	f.seat.setInfo(t, f, SessionInfo{InputTokens: 2500, OutputTokens: 600, CacheReadTokens: 1000})
	uiEval(t, f.app, func() bool { f.app.RenderFrame(); return true })
	for _, want := range []string{"2.5k", "600", "1k", "40.00%"} {
		waitText(t, f.app, f.sim, want)
	}
	rows := uiEval(t, f.app, func() string {
		var b strings.Builder
		for i, row := range f.seat.sh.sidebarDashboardRows() {
			if i > 3 {
				break
			}
			fmt.Fprintf(&b, "%s\n", sidebarDashRowText(row))
		}
		return b.String()
	})
	for _, want := range []string{"input", "2.5k", "output", "600", "cached input", "1k", "cache ratio", "40.00%"} {
		if !strings.Contains(rows, want) {
			t.Fatalf("the seat's stat rows lack %q:\n%s", want, rows)
		}
	}
}

// Mount, show and retire drive the probe idempotently: a second mount (or
// Run's own start on a shell that has one) adds no ticker, a double retire
// leaves nothing firing, and a remount after a retire starts it again.
func TestSeatPanelUsageStartStopIdempotent(t *testing.T) {
	var calls atomic.Int32
	f := newSeatPanelFixture(t, nil, func() []UsageInfo {
		calls.Add(1)
		return []UsageInfo{{Vendor: "seat-vendor"}}
	})
	waitForUI(t, f.app, "mount kick probed once", func() bool {
		return calls.Load() == 1 && !f.seat.sh.sidebarUsageInflight
	})

	// A second mount while it runs: still one probe, one ticker handle.
	uiEval(t, f.app, func() bool { f.seat.sh.StartSidebarUsage(); f.seat.sh.PanelShown(); return true })
	time.Sleep(150 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("a second mount/start probed again: calls=%d, want 1", got)
	}
	stops := uiEval(t, f.app, func() bool { return f.seat.sh.sidebarUsageStop != nil })
	if !stops {
		t.Fatal("the seat's probe must be running after mount")
	}

	// Retire twice: nothing fires afterwards, the handles are gone.
	uiEval(t, f.app, func() bool { f.seat.sh.StopSidebarUsage(); f.seat.sh.StopSidebarUsage(); return true })
	time.Sleep(150 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("a probe fired after retire: calls=%d, want 1", got)
	}
	if left := uiEval(t, f.app, func() bool {
		return f.seat.sh.sidebarUsageStop != nil || f.seat.sh.sidebarUsageKickStop != nil
	}); left {
		t.Fatal("ticker handles survive a double retire")
	}

	// Mount again after the retire: the startup kick runs like the first time.
	uiEval(t, f.app, func() bool { f.seat.sh.StartSidebarUsage(); return true })
	waitForUI(t, f.app, "remount kick probed", func() bool { return calls.Load() == 2 })
	uiEval(t, f.app, func() bool { f.seat.sh.StopSidebarUsage(); return true })
}

// A panel whose mount probe landed nothing (its selection was not usable yet)
// probes again when it comes on screen, instead of at the next minute tick;
// one that already shows a value does not re-probe on every show.
func TestSeatPanelShownProbesWhenTheMountProbeLandedNothing(t *testing.T) {
	var calls atomic.Int32
	f := newSeatPanelFixture(t, nil, func() []UsageInfo {
		if calls.Add(1) == 1 {
			return nil
		}
		return []UsageInfo{{Vendor: "seat-vendor", Balance: "2.00"}}
	})
	waitForUI(t, f.app, "mount kick landed nothing", func() bool {
		return calls.Load() == 1 && !f.seat.sh.sidebarUsageInflight && len(f.seat.sh.sidebarUsage) == 0
	})

	f.show(t, f.seat)
	waitForUI(t, f.app, "show kicked a probe", func() bool { return calls.Load() == 2 })
	waitText(t, f.app, f.sim, "seat-vendor")

	f.show(t, f.home)
	f.show(t, f.seat)
	time.Sleep(150 * time.Millisecond)
	if got := calls.Load(); got != 2 {
		t.Fatalf("a panel with a value re-probed on show: calls=%d, want 2", got)
	}
}

// Opening the usage panel or pressing refresh means "try again now": the
// UsageRetry hook runs before every provider call so a cached failure is
// dropped, and the sidebar keeps its own automatic refresh.
func TestUsagePanelRetriesOnOpenAndRefresh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var retries, calls atomic.Int32
	sh := New(Options{
		App:         app,
		SessionName: "usage-retry",
		Backend:     &fakeBackend{},
		UsageProvider: func() []UsageInfo {
			calls.Add(1)
			return []UsageInfo{{Vendor: "zai", Error: "boom"}}
		},
		UsageRetry: func() { retries.Add(1) },
	})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.OpenUsage(); return true })
	waitForUI(t, app, "usage panel fetched", func() bool {
		return sh.usagePanel != nil && sh.usageLoaded && calls.Load() == 1
	})
	if retries.Load() != 1 {
		t.Fatalf("retries = %d, want the hook before the fetch on open", retries.Load())
	}

	focusList(t, app, sh.usagePanel)
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "refresh re-fetched", func() bool { return calls.Load() == 2 && retries.Load() == 2 })
}

// focusList moves the focus to the list: only there the letter keys of a
// panel hint act (Tab in the UI).
func focusList(t *testing.T, app *opentui.App, pl *listPanelState) {
	t.Helper()
	uiEval(t, app, func() bool { app.Focus(pl.sel.Node); return true })
}

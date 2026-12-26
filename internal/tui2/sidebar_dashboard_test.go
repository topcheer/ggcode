package tui2

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

func dashRowText(row sidebarDashRow) string {
	var b strings.Builder
	for _, seg := range row.Segments {
		b.WriteString(seg.Text)
	}
	return b.String()
}

func findDashRow(t *testing.T, sh *Shell, prefix string) (int, string) {
	t.Helper()
	rows := sh.sidebarDashboardRows()
	for i, row := range rows {
		text := dashRowText(row)
		if strings.HasPrefix(text, prefix) {
			return i, text
		}
	}
	t.Fatalf("dashboard row %q not found in %v", prefix, dashTexts(rows))
	return -1, ""
}

func dashTexts(rows []sidebarDashRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, dashRowText(row))
	}
	return out
}

func dashRowIndex(sh *Shell, prefix string) int {
	for i, row := range sh.sidebarDashboardRows() {
		if strings.HasPrefix(dashRowText(row), prefix) {
			return i
		}
	}
	return -1
}

func TestSidebarDashboardStatsAndHotspots(t *testing.T) {
	sim := newSim(t, 80, 25)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{
		info: SessionInfo{
			InputTokens:       1234,
			OutputTokens:      567,
			CacheReadTokens:   900,
			CacheWriteTokens:  100,
			PromptTokensTotal: 2200,
		},
		skills: []SkillInfo{{Name: "alpha"}, {Name: "beta"}},
	}
	sh := New(Options{
		App:         app,
		SessionName: "dashboard",
		Backend:     backend,
		MCPProvider: func() []MCPInfo {
			return []MCPInfo{{Name: "m1", Connected: true}, {Name: "m2", Pending: true}, {Name: "m3", Error: "boom"}}
		},
		IMProvider: func() []IMAdapterInfo {
			return []IMAdapterInfo{{Name: "slack", Enabled: true, Healthy: true}, {Name: "tg", Enabled: true}}
		},
	})
	rows := sh.sidebarDashboardRows()
	texts := dashTexts(rows)
	joined := strings.Join(texts, "\n")
	for _, want := range []string{"input", "1.2k", "output", "567", "cached", "900", "40.91%", "Skills 2", "MCP 1 up 1 pend 1 fail", "IM 1/2 connected 1 off", "Swarm none"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("dashboard rows missing %q:\n%s", want, joined)
		}
	}
	if !strings.Contains(joined, "cached input") && !strings.Contains(joined, "cached 900 ratio") {
		t.Fatalf("dashboard rows missing cached-input label:\n%s", joined)
	}
	if !strings.Contains(joined, "cache ratio") && !strings.Contains(joined, "ratio 40.91%") {
		t.Fatalf("dashboard rows missing cache-ratio label:\n%s", joined)
	}
	for _, row := range rows {
		text := dashRowText(row)
		if strings.HasPrefix(text, "Subagents") {
			t.Fatalf("Subagents row should be hidden without active subagents: %q", text)
		}
	}

	sh.agents = map[string]*AgentState{
		"sub-1": {ID: "sub-1", Name: "researcher", Kind: "subagent", Status: "running"},
		"tm-1":  {ID: "tm-1", Name: "coder", Kind: "teammate", TeamID: "team-a", Status: "running"},
		"tm-2":  {ID: "tm-2", Name: "tester", Kind: "teammate", TeamID: "team-a", Status: "idle", Done: true},
	}
	sh.agentOrder = []string{"sub-1", "tm-1", "tm-2"}
	rows = sh.sidebarDashboardRows()
	texts = dashTexts(rows)
	joined = strings.Join(texts, "\n")
	for _, want := range []string{"Swarm 1 working 1 idle", "Subagents 1 active"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("dashboard rows missing %q:\n%s", want, joined)
		}
	}
	// Skills/MCP/IM/Swarm/Subagents rows are clickable; stats rows are not.
	for _, prefix := range []string{"Skills", "MCP", "IM", "Swarm", "Subagents"} {
		idx, _ := findDashRow(t, sh, prefix)
		if rows[idx].Action == nil {
			t.Fatalf("%s row is not clickable", prefix)
		}
	}
	if rows[0].Action != nil || rows[1].Action != nil {
		t.Fatal("stats rows should not be clickable")
	}
}

func TestSidebarSpaciousLayoutAddsWhitespace(t *testing.T) {
	sim := newSim(t, 80, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	now := time.Now()
	sessions := []SessionSummary{
		{ID: "t1", Title: "Today One", Detail: "today detail", UpdatedAt: now.Add(-time.Hour)},
		{ID: "t2", Title: "Today Two", Detail: "second detail", UpdatedAt: now.Add(-2 * time.Hour)},
	}
	for i := 1; i <= 7; i++ {
		sessions = append(sessions, SessionSummary{
			ID:        "h" + string(rune('0'+i)),
			Title:     "Hist " + string(rune('0'+i)),
			Detail:    "glm-5.4 \u00b7 11-28 04:00",
			UpdatedAt: now.Add(-time.Duration(48+24*i) * time.Hour),
		})
	}
	sh := New(Options{
		App:             app,
		SessionName:     "Today One",
		Backend:         &fakeBackend{info: SessionInfo{WorkingDir: "/Volumes/new/ggai/ggcode"}},
		Sessions:        sessions,
		ActiveSessionID: "t1",
	})
	gapCount := func() int {
		n := 0
		for _, g := range []*core.Node{sh.sidebarGapLogo, sh.sidebarGapLists, sh.sidebarGapTodayHistory, sh.sidebarGapHistoryDash, sh.sidebarGapFooter, sh.sidebarGapFooterSplit} {
			if g != nil && g.Visible && g.Style.Height.Value > 0 {
				n++
			}
		}
		return n
	}

	// A medium-tall terminal keeps the one-row History trigger and spends the
	// freed rows on visible blank lines between sections.
	sh.sidebarTerminalH = 38
	sh.sidebarCompact = false
	sh.rebuildSidebar()
	if sh.sidebarHistoryCompact {
		t.Fatal("collapsed history has no inline rows to compact")
	}
	if !sh.sidebarDashSpaced {
		t.Fatal("expected a gap between stats and hotspot rows")
	}
	if got := gapCount(); got < 5 {
		t.Fatalf("visible sidebar gaps = %d, want >= 5", got)
	}
	for _, node := range []*core.Node{sh.sidebarGapLogo, sh.sidebarGapLists, sh.sidebarGapHistoryDash, sh.sidebarGapFooter} {
		if node == nil || !node.Visible {
			t.Fatalf("key sidebar spacer not visible at h=38")
		}
	}
	if sh.sidebarList.Node.Style.Height.Value != 1 {
		t.Fatalf("history trigger height = %v, want 1", sh.sidebarList.Node.Style.Height.Value)
	}
	if len(sh.sidebarHistoryAll) != 7 || sh.sidebarHistorySessionCount() != 7 {
		t.Fatalf("history sessions behind the trigger = %d/%d, want 7", len(sh.sidebarHistoryAll), sh.sidebarHistorySessionCount())
	}

	// Very tall terminals keep the trigger and show the shortcut hint while
	// keeping section gaps.
	sh.sidebarTerminalH = 48
	sh.rebuildSidebar()
	if sh.sidebarList.Node.Style.Height.Value != 1 {
		t.Fatalf("history trigger height on a tall terminal = %v, want 1", sh.sidebarList.Node.Style.Height.Value)
	}
	if !sh.sidebarHint.Node.Visible {
		t.Fatal("expected shortcut hint when extra space is available")
	}
	if got := gapCount(); got < 5 {
		t.Fatalf("very tall sidebar gaps = %d, want >= 5", got)
	}

	// Compact terminals stay dense with no spacer rows.
	sh.sidebarTerminalH = 25
	sh.sidebarCompact = true
	sh.rebuildSidebar()
	if gapCount() != 0 || sh.sidebarDashSpaced {
		t.Fatalf("compact layout should not spend rows on gaps: gaps=%d spaced=%v", gapCount(), sh.sidebarDashSpaced)
	}
}

func TestAgentPanelsStreamAndNavigate(t *testing.T) {
	sim := newSim(t, 80, 25)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agent-streams", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sh.HandleAgentUpdate(AgentUpdate{ID: "sub-1", Name: "researcher", Kind: "subagent", Status: "streaming", StreamKind: "text", Text: "alpha stream"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "sub-2", Name: "planner", Kind: "subagent", Status: "streaming", StreamKind: "text", Text: "beta stream"})
	waitText(t, app, sim, "Subagents 2 active")

	openDash := func(prefix, panelTitle string) {
		t.Helper()
		x, y := 0, 0
		waitForUI(t, app, prefix+" row", func() bool {
			idx, _ := findDashRow(t, sh, prefix)
			if sh.sidebarDash == nil || idx >= sh.sidebarDash.Bounds.H {
				return false
			}
			x = sh.sidebarDash.Bounds.X + 2
			y = sh.sidebarDash.Bounds.Y + idx
			return true
		})
		clickCell(t, sim, x, y)
		waitText(t, app, sim, panelTitle)
	}

	openDash("Subagents", "Active subagents")
	waitText(t, app, sim, "alpha stream")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitText(t, app, sim, "beta stream")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "subagents panel closed", func() bool { return sh.subagentsPanel == nil })

	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-1", Name: "coder", Kind: "teammate", TeamID: "team-a", Status: "working", StreamKind: "text", Text: "mate one stream"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-2", Name: "tester", Kind: "teammate", TeamID: "team-a", Status: "working", StreamKind: "text", Text: "mate two stream"})
	waitText(t, app, sim, "Swarm 2 working")

	openDash("Swarm", "Swarm teammates")
	waitText(t, app, sim, "team team-a")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitText(t, app, sim, "mate one stream")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitText(t, app, sim, "mate two stream")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "swarm panel closed", func() bool { return sh.swarmPanel == nil })
}

func TestSidebarDashboardHotspotClicksOpenPanels(t *testing.T) {
	sim := newSim(t, 80, 25)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:         app,
		SessionName: "hotspots",
		Backend:     &fakeBackend{skills: []SkillInfo{{Name: "alpha"}}},
		MCPProvider: func() []MCPInfo { return []MCPInfo{{Name: "m1", Connected: true}} },
		IMProvider:  func() []IMAdapterInfo { return []IMAdapterInfo{{Name: "slack", Enabled: true, Healthy: true}} },
	})
	startRun(t, app)
	waitText(t, app, sim, "Swarm none")

	sh.HandleAgentUpdate(AgentUpdate{ID: "tm-1", Name: "coder", Kind: "teammate", TeamID: "team-a", Status: "running", Text: "working"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "sub-1", Name: "researcher", Kind: "subagent", Status: "running", Text: "searching"})
	waitText(t, app, sim, "Subagents 1 active")

	clickDash := func(prefix, panelTitle string, opened func() bool) {
		t.Helper()
		x, y := 0, 0
		waitForUI(t, app, prefix+" dashboard row", func() bool {
			idx, _ := findDashRow(t, sh, prefix)
			if sh.sidebarDash == nil || sh.sidebarDash.Bounds.H == 0 {
				return false
			}
			if idx >= sh.sidebarDash.Bounds.H {
				return false
			}
			x = sh.sidebarDash.Bounds.X + 2
			y = sh.sidebarDash.Bounds.Y + idx
			return true
		})
		clickCell(t, sim, x, y)
		waitText(t, app, sim, panelTitle)
		waitForUI(t, app, prefix+" panel opened", opened)
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, prefix+" panel closed", func() bool { return !opened() })
	}

	clickDash("Skills", "Skills (1)", func() bool { return sh.skillsPanel != nil })
	clickDash("MCP", "MCP servers", func() bool { return sh.mcpPanel != nil })
	clickDash("IM", "IM adapters", func() bool { return sh.imPanel != nil })
	clickDash("Swarm", "Swarm teammates", func() bool { return sh.swarmPanel != nil })
	clickDash("Subagents", "Active subagents", func() bool { return sh.subagentsPanel != nil })
}

func TestSidebarHidesHistoryWhenHeightTightButFilterFindsOldSessions(t *testing.T) {
	sim := newSim(t, 80, 25)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	now := time.Now()
	sessions := []SessionSummary{
		{ID: "t1", Title: "Today One", Detail: "today detail", UpdatedAt: now.Add(-time.Hour)},
		{ID: "t2", Title: "Today Two", Detail: "second detail", UpdatedAt: now.Add(-2 * time.Hour)},
	}
	for i := 1; i <= 7; i++ {
		sessions = append(sessions, SessionSummary{
			ID:        "h" + string(rune('0'+i)),
			Title:     "Hist " + string(rune('0'+i)),
			Detail:    "old detail",
			UpdatedAt: now.Add(-time.Duration(48+24*i) * time.Hour),
		})
	}
	sh := New(Options{
		App:             app,
		SessionName:     "Today One",
		Backend:         &fakeBackend{},
		Sessions:        sessions,
		ActiveSessionID: "t1",
	})
	startRun(t, app)
	text := waitText(t, app, sim, "SESSIONS")
	if !strings.Contains(text, "Today One") || !strings.Contains(text, "today detail") {
		t.Fatalf("today section should keep two-line session rows; screen:\n%s", text)
	}
	// The collapsed History trigger survives short terminals; only its rows
	// stay hidden until opened.
	if !strings.Contains(text, "History ▾") || strings.Contains(text, "Hist 1") {
		t.Fatalf("history trigger should stay reachable when the sidebar is short; screen:\n%s", text)
	}

	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModAlt)
	waitForUI(t, app, "filter focused", func() bool { return app.Focused() == sh.sidebarFilter.Node })
	sim.InjectKeyBytes([]byte("hist 7"))
	waitForUI(t, app, "filter finds hidden history session", func() bool {
		return sh.sidebarFilterText == "hist 7" && len(sh.sidebarSessions) == 1 && sh.sidebarSessions[0].ID == "h7"
	})
	waitText(t, app, sim, "Hist 7")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "enter selects filtered history session", func() bool {
		return sh.activeSess == "h7" && sh.sidebarFilterText == "" && app.Focused() == sh.composer.Node
	})
}

func TestSidebarConnectionsRowsOpenPanels(t *testing.T) {
	sim := newSim(t, 100, 55)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:         app,
		SessionName: "connections",
		Backend:     &fakeBackend{},
		OnWebUIURL:  func() string { return "http://127.0.0.1:7777" },
		OnETunnelStatus: func() ETunnelStatus {
			return ETunnelStatus{Active: true, URL: "https://gg.example"}
		},
		OnShareStatus: func() string { return "https://share.example/#token=tok" },
		OnShareStart: func() (ShareInvite, error) {
			return ShareInvite{URL: "https://share.example/#token=tok"}, nil
		},
	})
	for _, prefix := range []string{"WebUI", "Mobile Connection"} {
		idx, text := findDashRow(t, sh, prefix)
		if sh.sidebarDashboardRows()[idx].Action == nil {
			t.Fatalf("%s row is not clickable: %q", prefix, text)
		}
	}
	if idx := dashRowIndex(sh, "etunnel"); idx >= 0 {
		t.Fatalf("etunnel should be merged into the WebUI row, still found at index %d: %v", idx, dashTexts(sh.sidebarDashboardRows()))
	}
	webuiIdx, webuiText := findDashRow(t, sh, "WebUI")
	if !strings.Contains(webuiText, "local + public") {
		t.Fatalf("WebUI row should summarize local and public status, got %q", webuiText)
	}
	shareIdx, _ := findDashRow(t, sh, "Mobile Connection")

	stop := startRun(t, app)
	defer stop()

	webuiIdx = uiEval(t, app, func() int { return dashRowIndex(sh, "WebUI") })
	shareIdx = uiEval(t, app, func() int { return dashRowIndex(sh, "Mobile Connection") })
	if webuiIdx < 0 || shareIdx < 0 {
		t.Fatalf("connection rows missing after layout: webui=%d share=%d", webuiIdx, shareIdx)
	}

	uiEval(t, app, func() bool { sh.sidebarDashboardRows()[webuiIdx].Action(); return true })
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	waitText(t, app, sim, "Public etunnel")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "webui panel closed", func() bool { return sh.webuiPanel == nil })

	uiEval(t, app, func() bool { sh.sidebarDashboardRows()[shareIdx].Action(); return true })
	waitForUI(t, app, "share panel", func() bool { return sh.sharePanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "share panel closed", func() bool { return sh.sharePanel == nil })
}

func TestAgentBackendRecordUsageAccumulatesOnSession(t *testing.T) {
	backend := NewAgentBackend(nil, nil)
	ses := &session.Session{ID: "sess-usage", Vendor: "v", Endpoint: "e", Model: "m"}
	backend.AttachSession(nil, ses)
	backend.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 50, CacheRead: 60, PromptTokensTotal: 260}, "stream")
	backend.RecordUsage(provider.TokenUsage{InputTokens: 800, OutputTokens: 150, CacheRead: 520, PromptTokensTotal: 1320}, "stream")
	info := backend.Info()
	if info.InputTokens != 1000 || info.OutputTokens != 200 || info.CacheReadTokens != 580 {
		t.Fatalf("session usage accumulators = %+v", info)
	}
	if info.PromptTokensTotal != 1580 {
		t.Fatalf("PromptTokensTotal = %d want 1580", info.PromptTokensTotal)
	}
	got := cacheRatioPercent(sidebarTokenUsage(info))
	want := float64(580) * 100 / float64(1580)
	if diff := got - want; diff > 0.0001 || diff < -0.0001 {
		t.Fatalf("cache ratio = %v want %v", got, want)
	}
	if len(ses.UsageHistory) != 2 {
		t.Fatalf("usage history entries = %d want 2", len(ses.UsageHistory))
	}
}

func TestSidebarSkillCountIsCachedAcrossFrames(t *testing.T) {
	sim := newSim(t, 80, 25)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{skills: []SkillInfo{{Name: "alpha"}, {Name: "beta"}}}
	sh := New(Options{App: app, SessionName: "dashboard-cache", Backend: backend})

	// The dashboard is drawn once per frame; scrolling must not enumerate the
	// skill catalog (which walks MCP/command state) hundreds of times.
	for i := 0; i < 200; i++ {
		if got := sh.sidebarSkillCount(); got != 2 {
			t.Fatalf("skill count = %d, want 2", got)
		}
	}
	backend.mu.Lock()
	calls := backend.skillsCalls
	backend.mu.Unlock()
	if calls > 2 {
		t.Fatalf("skill catalog enumerated %d times for 200 frames", calls)
	}
}

// TestSidebarIMValueCached pins the IM row's 1-s cache, the same bound the
// MCP row has: the provider re-reads the binding store from disk on every
// call and the dashboard is redrawn on every MarkDirty frame (~30/s on the
// surveyed seat), so 100 frames within a second must cost one provider call,
// and a frame after the second must refresh.
func TestSidebarIMValueCached(t *testing.T) {
	sim := newSim(t, 80, 25)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var calls atomic.Int32
	sh := New(Options{
		App:         app,
		SessionName: "im-cache",
		Backend:     &fakeBackend{},
		IMProvider: func() []IMAdapterInfo {
			calls.Add(1)
			return []IMAdapterInfo{{Name: "slack", Enabled: true, Healthy: true}}
		},
	})
	sh.sidebarIMValueAt = time.Time{} // force a miss whatever New() already computed
	base := calls.Load()
	for i := 0; i < 100; i++ {
		_, text := findDashRow(t, sh, "IM")
		if !strings.Contains(text, "1/1 connected") {
			t.Fatalf("IM row = %q, want 1/1 connected", text)
		}
	}
	if got, want := int(calls.Load()-base), 1; got != want {
		t.Fatalf("IM provider called %d times for 100 dashboard frames within a second, want %d", got, want)
	}
	// Advance the clock the way the package's other time-based pins do
	// (zz_inbox_shell_test.go rewinds lastActivityAt): age the cache stamp.
	sh.sidebarIMValueAt = time.Now().Add(-2 * time.Second)
	sh.sidebarDashboardRows()
	if got, want := int(calls.Load()-base), 2; got != want {
		t.Fatalf("IM provider called %d times after the cache expired, want %d", got, want)
	}
}

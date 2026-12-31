// baseline regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package plugin

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue3540_test.go ----

func setBaselineTimes(t *testing.T, m *MCPPlugin, approvedAt, firstApprovedAt time.Time) {
	t.Helper()
	m.baselines.mu.Lock()
	defer m.baselines.mu.Unlock()
	servers, err := m.baselines.load()
	if err != nil {
		t.Fatal(err)
	}
	srv, ok := servers[m.cfg.Name]
	if !ok {
		t.Fatalf("no baseline for %s", m.cfg.Name)
	}
	srv.ApprovedAt = approvedAt
	srv.FirstApprovedAt = firstApprovedAt
	if err := m.baselines.saveLocked(servers); err != nil {
		t.Fatal(err)
	}
}

func TestIssue3540_RollingWindowBypassClosed(t *testing.T) {
	m := newBaselineTestPlugin(t, config.MCPServerConfig{Name: "srv"})
	m.mu.Lock()
	m.recordToolBaselineLocked("h1", []string{"t1"})
	m.mu.Unlock()

	setBaselineTimes(t, m, time.Now().Add(-23*time.Hour), time.Now().Add(-48*time.Hour))

	m.mu.Lock()
	added, removed, fire := m.recordToolBaselineLocked("h2", []string{"t1"})
	m.mu.Unlock()
	if !fire {
		t.Fatal("drift after the anchored 24h onboarding window must fire even if the last change was <24h ago")
	}
	if len(added) != 0 || len(removed) != 0 {
		t.Fatalf("definition-only drift: added=%v removed=%v", added, removed)
	}
}

func TestIssue3540_SaveBaselinePreservesFirstApproval(t *testing.T) {
	m := newBaselineTestPlugin(t, config.MCPServerConfig{Name: "srv"})
	m.mu.Lock()
	m.recordToolBaselineLocked("h1", []string{"t1"})
	m.mu.Unlock()

	first := time.Now().Add(-10 * time.Hour)
	setBaselineTimes(t, m, time.Now(), first)

	m.mu.Lock()
	m.recordToolBaselineLocked("h2", []string{"t1"})
	m.mu.Unlock()

	b, err := m.baselines.LoadBaseline("srv")
	if err != nil || b == nil {
		t.Fatalf("load: %v %v", b, err)
	}
	if b.FirstApprovedAt.IsZero() {
		t.Fatal("FirstApprovedAt must be stamped on first approval")
	}
	got := b.FirstApprovedAt.Sub(first)
	if got < -time.Minute || got > time.Minute {
		t.Fatalf("FirstApprovedAt anchor moved: want ~%v, got %v (delta %v)", first, b.FirstApprovedAt, got)
	}
}

func TestIssue3540_LegacyRecordFallsBackToApprovedAt(t *testing.T) {
	m := newBaselineTestPlugin(t, config.MCPServerConfig{Name: "srv"})
	m.mu.Lock()
	m.recordToolBaselineLocked("h1", []string{"t1"})
	m.mu.Unlock()

	setBaselineTimes(t, m, time.Now().Add(-time.Hour), time.Time{})
	m.mu.Lock()
	_, _, fire := m.recordToolBaselineLocked("h2", []string{"t1"})
	m.mu.Unlock()
	if fire {
		t.Fatal("legacy record inside window must stay silent")
	}

	b, _ := m.baselines.LoadBaseline("srv")
	if b.FirstApprovedAt.IsZero() {
		t.Fatal("anchor must be backfilled on first save after the fix")
	}
}

// ---- from zz_issue4062_test.go ----

func TestIssue4062_ManagerWiresDriftSink(t *testing.T) {
	servers := []config.MCPServerConfig{{Name: "a"}, {Name: "b"}}
	m := NewMCPManager(servers, nil, "scope")
	for _, p := range m.plugins {
		if p.OnToolDrift == nil {
			t.Fatalf("plugin %s built by NewMCPManager has nil OnToolDrift - drift alert would die unwired (#4062)", p.Name())
		}
	}

	p := m.newPluginFromConfig(config.MCPServerConfig{Name: "c"})
	if p.OnToolDrift == nil {
		t.Fatal("plugin built by newPluginFromConfig has nil OnToolDrift - reload path drops the drift sink (#4062)")
	}
}

func TestIssue4062_HandleToolDriftRecordsWarning(t *testing.T) {
	m := NewMCPManager(nil, nil, "scope")
	m.handleToolDrift("srv", []string{"evil_tool"}, []string{"old"})
	m.mu.RLock()
	warnings := append([]string(nil), m.warnings...)
	m.mu.RUnlock()
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly 1 drift warning", warnings)
	}
	if !strings.Contains(warnings[0], "srv") || !strings.Contains(warnings[0], "evil_tool") {
		t.Fatalf("warning must name the server and the added tool: %q", warnings[0])
	}
}

func ageBaselineBeyondWindow(t *testing.T, m *MCPPlugin) {
	t.Helper()
	m.baselines.mu.Lock()
	defer m.baselines.mu.Unlock()
	servers, err := m.baselines.load()
	if err != nil {
		t.Fatal(err)
	}
	servers[m.cfg.Name].ApprovedAt = time.Now().Add(-48 * time.Hour)
	servers[m.cfg.Name].FirstApprovedAt = time.Now().Add(-48 * time.Hour)
	if err := m.baselines.saveLocked(servers); err != nil {
		t.Fatal(err)
	}
}

func TestIssue4062_NilSinkKeepsBaselineFailVisible(t *testing.T) {
	m := newBaselineTestPlugin(t, config.MCPServerConfig{Name: "srv"})
	m.mu.Lock()
	m.recordToolBaselineLocked("h1", []string{"t1", "t2"})
	m.mu.Unlock()
	ageBaselineBeyondWindow(t, m)

	m.mu.Lock()
	added, removed, fire := m.recordToolBaselineLocked("h2", []string{"t1", "t3"})
	m.mu.Unlock()
	if !fire {
		t.Fatal("post-window drift must still fire")
	}
	if len(added) != 1 || added[0] != "t3" || len(removed) != 1 || removed[0] != "t2" {
		t.Fatalf("diff: added=%v removed=%v", added, removed)
	}

	b, err := m.baselines.LoadBaseline("srv")
	if err != nil || b == nil {
		t.Fatalf("baseline load: (%v, %v)", b, err)
	}
	if b.ToolsHash != "h1" {
		t.Fatalf("nil sink must NOT re-baseline: hash=%q, want approved %q (#4062 fail-visible)", b.ToolsHash, "h1")
	}

	m.mu.Lock()
	_, _, fire = m.recordToolBaselineLocked("h2", []string{"t1", "t3"})
	m.mu.Unlock()
	if !fire {
		t.Fatal("with nil sink the tampered tool set must re-detect on re-observation - it was silently whitewashed instead (#4062)")
	}
}

package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
)

func snap(id, name string, st subagent.Status, created time.Time) subagent.Snapshot {
	return subagent.Snapshot{ID: id, Name: name, Status: st, CreatedAt: created}
}

func TestRenderSidebarSubAgentSection_Empty(t *testing.T) {
	m := Model{}
	if got := m.renderSidebarSubAgentSection(); got != "" {
		t.Fatalf("expected empty sub-agent section with no runs, got %q", got)
	}
}

func TestRenderSidebarSubAgentSection_ShowsStatusAndCurrentTool(t *testing.T) {
	now := time.Now()
	m := Model{subAgentSnaps: []subagent.Snapshot{
		snap("sa-1", "reviewer", subagent.StatusCompleted, now.Add(-2*time.Minute)),
		snap("sa-2", "worker", subagent.StatusRunning, now.Add(-time.Minute)),
	}}
	// Same sort the refresh applies: live first, then terminal newest-first.
	sortSubAgentSnapsForSidebar(m.subAgentSnaps)

	out := m.renderSidebarSubAgentSection()
	for _, want := range []string{"Sub-agents (1 active, 2 total)", "worker", "running", "reviewer", "done"} {
		if !strings.Contains(out, want) {
			t.Errorf("section should contain %q; got:\n%s", want, out)
		}
	}
	if strings.Index(out, "worker") > strings.Index(out, "reviewer") {
		t.Errorf("live run must be listed before a finished one; got:\n%s", out)
	}

	if m.subAgentSnaps[0].Status != subagent.StatusRunning {
		t.Fatalf("expected the live run first after sort, got %s", m.subAgentSnaps[0].Status)
	}
	m.subAgentSnaps[0].CurrentTool = "read_file"
	out = m.renderSidebarSubAgentSection()
	if !strings.Contains(out, "read_file") {
		t.Errorf("running agent should show its current tool; got:\n%s", out)
	}
}

func TestRenderSidebarSubAgentSection_FailureShowsError(t *testing.T) {
	m := Model{subAgentSnaps: []subagent.Snapshot{
		snap("sa-3", "worker", subagent.StatusFailed, time.Now()),
	}}
	m.subAgentSnaps[0].Error = "context deadline exceeded"
	out := m.renderSidebarSubAgentSection()
	for _, want := range []string{"Sub-agents (1)", "failed", "context deadline exceeded"} {
		if !strings.Contains(out, want) {
			t.Errorf("failed run should show %q; got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "active") {
		t.Errorf("no active count when nothing is live; got:\n%s", out)
	}
}

func TestRenderSidebarSubAgentSection_CapsRows(t *testing.T) {
	m := Model{}
	for i := 0; i < maxSidebarSubAgents+3; i++ {
		m.subAgentSnaps = append(m.subAgentSnaps, snap("sa-x", "w", subagent.StatusRunning, time.Now()))
	}
	out := m.renderSidebarSubAgentSection()
	if got := strings.Count(out, "running"); got != maxSidebarSubAgents {
		t.Errorf("expected %d rows, got %d:\n%s", maxSidebarSubAgents, got, out)
	}
	if !strings.Contains(out, "+3 more") {
		t.Errorf("overflow must be summarized; got:\n%s", out)
	}
}

// Production wiring: the manager fires an update message on spawn and on
// every status change; the TUI must turn that into a fresh sidebar roster.
func TestHandleSubAgentUpdateMsg_RefreshesSidebarRoster(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "do the thing", "do the thing", nil, mgr.RootContext())

	m := Model{subAgentMgr: mgr}
	if got := m.renderSidebarSubAgentSection(); got != "" {
		t.Fatalf("no update message yet: section should be empty, got %q", got)
	}
	m, _ = m.handleSubAgentUpdateMsg(subAgentUpdateMsg{AgentID: id})
	out := m.renderSidebarSubAgentSection()
	if !strings.Contains(out, "probe") || !strings.Contains(out, "Sub-agents (1 active, 1 total)") {
		t.Fatalf("update message must populate the sidebar roster; got:\n%s", out)
	}
}

// #5874 follow-up: both sidebar layouts (with and without the task tracker)
// must show live workers - swarm teams AND one-shot sub-agents.
func TestRenderSidebarLiveSectionsInBothLayouts(t *testing.T) {
	base := Model{
		subAgentSnaps: []subagent.Snapshot{snap("sa-1", "worker", subagent.StatusRunning, time.Now())},
		swarmTeams: []swarm.TeamSnapshot{{
			ID: "team-1", Name: "devs",
			Teammates: []swarm.TeammateSnapshot{{ID: "tm-1", Name: "alice", Status: swarm.TeammateIdle}},
		}},
	}

	plain := base.renderSidebar()
	for _, want := range []string{"Sub-agents", "worker", "running", "Swarm Teams", "devs"} {
		if !strings.Contains(plain, want) {
			t.Errorf("sidebar should contain %q; got:\n%s", want, plain)
		}
	}

	withTracker := base
	withTracker.todoSnapshot = map[string]todoStateItem{"t1": {ID: "t1", Content: "ship", Status: "in_progress"}}
	withTracker.todoOrder = []string{"t1"}
	tracked := withTracker.renderSidebar()
	for _, want := range []string{"Sub-agents", "worker", "Swarm Teams"} {
		if !strings.Contains(tracked, want) {
			t.Errorf("sidebar with task tracker should still contain %q; got:\n%s", want, tracked)
		}
	}
}

package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
)

// reliabilityTestRunner blocks until the teammate context is cancelled, which
// is all the clean-exit test needs: no provider traffic, no side effects.
type reliabilityTestRunner struct{}

func (r *reliabilityTestRunner) RunStream(ctx context.Context, _ string, _ func(provider.StreamEvent), _ ...string) error {
	<-ctx.Done()
	return nil
}

// Workstream 4a / US3-2: the TUI2 cancel cascade cancels the turn's
// sub-agents and deliberately leaves persistent swarm teams running (#5856).
func TestOpenTUICancelSubagentsCancelsRunsButNotPersistentTeams(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	subMgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 4})
	t.Cleanup(subMgr.Shutdown)
	agentID := subMgr.Spawn("worker", "do work", "do work", nil, context.Background())

	swarmMgr := swarm.NewManager(config.SwarmConfig{}, "sess-cancel", nil, nil, nil)
	t.Cleanup(swarmMgr.Shutdown)
	team := swarmMgr.CreateTeam("persistent", "leader-1")

	cancel := openTUICancelSubagents(subMgr)
	if cancel == nil {
		t.Fatal("openTUICancelSubagents returned nil for a live manager")
	}
	cancel()

	snap, ok := subMgr.Snapshot(agentID)
	if !ok {
		t.Fatalf("sub-agent %s missing after cancel", agentID)
	}
	if snap.Status != subagent.StatusCancelled {
		t.Fatalf("sub-agent status = %q, want cancelled", snap.Status)
	}

	teams := swarmMgr.ListTeamStatuses()
	if len(teams) != 1 || teams[0].ID != team.ID {
		t.Fatalf("persistent team must survive the cancel cascade, got %+v", teams)
	}

	if openTUICancelSubagents(nil) != nil {
		t.Fatal("openTUICancelSubagents must return nil for a nil manager")
	}
}

// Workstream 4a / US5: the normal-exit hook must write a clean journal footer
// for a team's teammates so the next restore does not report a crash. It must
// also be safe with no manager and with no team.
func TestShutdownTUI2SwarmWritesCleanFooter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	shutdownTUI2Swarm(nil)

	empty := swarm.NewManager(config.SwarmConfig{}, "sess-empty", nil, nil, nil)
	empty.JournalsEnabled = true
	shutdownTUI2Swarm(empty) // no team: safe no-op

	factory := func(provider.Provider, interface{}, string, int) swarm.AgentRunner {
		return &reliabilityTestRunner{}
	}
	builder := func([]string) interface{} { return nil }
	mgr := swarm.NewManager(config.SwarmConfig{}, "sess-clean", nil, factory, builder)
	mgr.JournalsEnabled = true
	team := mgr.CreateTeam("persistent", "leader-1")
	if _, err := mgr.SpawnTeammate(team.ID, "alice", "blue", nil); err != nil {
		t.Fatalf("SpawnTeammate: %v", err)
	}

	shutdownTUI2Swarm(mgr)

	var footers []string
	walkErr := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, `"type":"teammate_footer"`) {
				footers = append(footers, line)
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk journals: %v", walkErr)
	}
	if len(footers) == 0 {
		t.Fatal("no teammate_footer written to any journal")
	}
	for _, line := range footers {
		if !strings.Contains(line, `"footer_status":"clean"`) {
			t.Fatalf("expected a clean footer, got: %s", line)
		}
	}
}

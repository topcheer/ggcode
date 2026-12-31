// shutdown_teammate_wait regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_shutdown_teammate_wait_test.go ----

// slowExitAgent mimics an LLM call that only returns once the test releases
// it, well after its context was cancelled: the teammate loop is provably still
// unwinding when the leader's teammate_shutdown call wants to stamp the journal.
type slowExitAgent struct {
	started   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func (a *slowExitAgent) RunStream(ctx context.Context, _ string, _ func(provider.StreamEvent), _ ...string) error {
	close(a.started)
	<-ctx.Done()
	close(a.cancelled)
	<-a.release
	return ctx.Err()
}

func newSlowExitManager(t *testing.T) (*Manager, *slowExitAgent) {
	t.Helper()
	agent := &slowExitAgent{started: make(chan struct{}), cancelled: make(chan struct{}), release: make(chan struct{})}
	factory := func(_ provider.Provider, _ interface{}, _ string, _ int) AgentRunner { return agent }
	m := NewManager(config.SwarmConfig{PollInterval: 30 * time.Millisecond}, "sess-t", nil, factory, nil)
	m.BoardRoot = t.TempDir()
	m.SessionRoot = t.TempDir()
	m.JournalsEnabled = true
	t.Cleanup(func() {
		select {
		case <-agent.release:
		default:
			close(agent.release)
		}
		m.Shutdown()
	})
	return m, agent
}

func spawnBusyTeammate(t *testing.T, m *Manager, agent *slowExitAgent, team, name string) (TeamSnapshot, string, string) {
	t.Helper()
	s := m.CreateTeam(team, "leader-1")
	tm, err := m.SpawnTeammate(s.ID, name, "", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if err := m.SendToTeammate(s.ID, tm.ID, MailMessage{Content: "slow task", Type: "task"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	<-agent.started
	mf, err := m.loadManifest(s.ID)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	return s, tm.ID, mf.Teammates[0].SessionFile
}

// ShutdownTeammate used to write the "clean" footer right after cancelling
// the loop, so a loop still flushing its last task appended events behind the
// clean marker. It must wait for the loop to exit first (bounded).
func TestShutdownTeammateWaitsForLoopBeforeCleanFooter(t *testing.T) {
	m, agent := newSlowExitManager(t)
	s, tmID, sessionFile := spawnBusyTeammate(t, m, agent, "waitteam", "alice")

	const unwind = 300 * time.Millisecond
	go func() {
		<-agent.cancelled
		time.Sleep(unwind)
		close(agent.release)
	}()

	start := time.Now()
	if err := m.ShutdownTeammate(s.ID, tmID); err != nil {
		t.Fatalf("ShutdownTeammate: %v", err)
	}
	if elapsed := time.Since(start); elapsed < unwind-100*time.Millisecond {
		t.Fatalf("ShutdownTeammate returned %s after cancel; the footer was written while the loop was still running", elapsed)
	}
	if f := m.journalLastFooter(sessionFile); f == nil || f.Status != "clean" {
		t.Fatalf("a loop that exits within the deadline must get a clean footer, got %+v", f)
	}
}

// A loop that ignores cancellation past the deadline cannot be vouched for:
// the footer must say "crashed" so RestoreTeam WARNs instead of trusting it.
func TestShutdownTeammateStampsCrashedWhenLoopIgnoresCancel(t *testing.T) {
	oldWait := swarmTeardownLoopWait
	swarmTeardownLoopWait = 150 * time.Millisecond
	defer func() { swarmTeardownLoopWait = oldWait }()

	m, agent := newSlowExitManager(t)
	s, tmID, sessionFile := spawnBusyTeammate(t, m, agent, "stuckteam", "bob")

	start := time.Now()
	if err := m.ShutdownTeammate(s.ID, tmID); err != nil {
		t.Fatalf("ShutdownTeammate: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("ShutdownTeammate returned after %s without waiting for the loop", elapsed)
	}
	if f := m.journalLastFooter(sessionFile); f == nil || f.Status != "crashed" {
		t.Fatalf("a loop still running at the deadline must get a crashed footer, got %+v", f)
	}
}

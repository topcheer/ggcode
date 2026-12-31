// watchdog_no_false_kill regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_watchdog_no_false_kill_test.go ----

// The inactivity watchdog must never stop a started run: a reasoning model
// thinking silently, a non-streaming proxy, a rate-limit backoff or a long
// tool call are all normal work. Only an entry whose goroutine never
// registered as started is a contract breach.
func TestWatchdog_NeverStopsAStartedRun(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.inactivityTimeout = 100 * time.Millisecond

	id := m.Spawn("silent", "task", "task", nil, context.Background())
	sa, ok := m.Get(id)
	if !ok {
		t.Fatal("expected sub-agent to exist")
	}
	sa.mu.Lock()
	sa.Status = StatusRunning
	sa.goroutineStarted = true
	sa.busy = true
	sa.lastActivity = time.Now().Add(-time.Hour)
	sa.mu.Unlock()

	m.reapInactiveAgents()

	sa.mu.Lock()
	status := sa.Status
	sa.mu.Unlock()
	if status != StatusRunning {
		t.Fatalf("a started run with no events for an hour was stopped (%s); the watchdog must leave started runs alone", status)
	}
}

// When the watchdog does stop an entry (goroutine never started), the error
// says so instead of looking like a user cancel.
func TestWatchdog_StopCarriesDistinctError(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.inactivityTimeout = 100 * time.Millisecond

	id := m.Spawn("test", "test", "do something", nil, context.Background())
	sa, ok := m.Get(id)
	if !ok {
		t.Fatal("expected sub-agent to exist")
	}
	sa.mu.Lock()
	sa.Status = StatusRunning
	sa.goroutineStarted = true
	sa.lastActivity = time.Now().Add(-200 * time.Millisecond)
	sa.mu.Unlock()

	m.reapInactiveAgents()

	sa.mu.Lock()
	status, err := sa.Status, sa.Error
	sa.mu.Unlock()
	if status != StatusCancelled {
		t.Fatalf("expected the stale entry to be cancelled, got %s", status)
	}
	if err == nil || !strings.Contains(err.Error(), "inactivity watchdog") {
		t.Fatalf("watchdog stop must be distinguishable from a user cancel, got %v", err)
	}
}

// A spawn queued behind max_concurrent is waiting for a slot, not broken: the
// pending watchdog leaves it alone, while a pending entry whose Run was never
// invoked still fails visibly (TestIssue2119_StalePendingReclaimed).
func TestWatchdog_SkipsSlotQueuedSpawn(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	m.inactivityTimeout = 100 * time.Millisecond

	id := m.Spawn("queued", "task", "task", nil, context.Background())
	sa, ok := m.Get(id)
	if !ok {
		t.Fatal("expected sub-agent to exist")
	}
	sa.mu.Lock()
	sa.CreatedAt = time.Now().Add(-time.Hour)
	sa.mu.Unlock()
	m.MarkSlotWaiting(id, true)

	m.reapInactiveAgents()

	sa.mu.Lock()
	status := sa.Status
	sa.mu.Unlock()
	if status != StatusPending {
		t.Fatalf("a spawn queued for a slot for an hour was failed (%s); queued spawns must keep waiting", status)
	}
}

// End to end through Run: a run whose model emits nothing for longer than the
// inactivity window still completes with its result.
type silentRunner struct {
	silence time.Duration
}

func (r *silentRunner) RunStream(ctx context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	select {
	case <-time.After(r.silence):
	case <-ctx.Done():
		return ctx.Err()
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done after thinking"})
	return nil
}

func TestRun_SilentModelIsNotStoppedByWatchdog(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 10 * time.Second})
	defer mgr.Shutdown()
	mgr.inactivityTimeout = 50 * time.Millisecond
	id := mgr.Spawn("silent", "task", "task", nil, context.Background())

	go Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return &silentRunner{silence: 300 * time.Millisecond}
		},
	})
	// Two watchdog scans fall inside the silent window.
	time.Sleep(120 * time.Millisecond)
	mgr.reapInactiveAgents()
	time.Sleep(120 * time.Millisecond)
	mgr.reapInactiveAgents()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := mgr.Snapshot(id)
		if ok && (snap.Status == StatusCompleted || snap.Status == StatusCancelled || snap.Status == StatusFailed) {
			if snap.Status != StatusCompleted {
				t.Fatalf("silent run ended as %s (%v); the watchdog must not stop a model that is thinking", snap.Status, snap.Error)
			}
			if !strings.Contains(snap.Result, "done after thinking") {
				t.Fatalf("run result missing: %q", snap.Result)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("run never finished")
}

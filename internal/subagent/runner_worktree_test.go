package subagent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// worktreeHookRunner is a deterministic AgentRunner for the delivery hook:
// it can succeed, fail, or block until the run context is cancelled.
type worktreeHookRunner struct {
	err             error
	blockTillCancel bool
}

func (r *worktreeHookRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	if r.blockTillCancel {
		<-ctx.Done()
		return ctx.Err()
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	return r.err
}

type worktreeHookCall struct {
	agentID      string
	worktreePath string
	task         string
}

func runWithWorktreeHook(t *testing.T, runner AgentRunner, worktreePath string, timeout time.Duration, hook func(ctx context.Context, agentID, worktreePath, task string) error) (Snapshot, []worktreeHookCall) {
	t.Helper()
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: timeout})
	t.Cleanup(mgr.Shutdown)
	id := mgr.Spawn("worker", "do the thing", "do the thing", nil, context.Background())

	var mu sync.Mutex
	var calls []worktreeHookCall
	wrapped := hook
	if wrapped != nil {
		wrapped = func(ctx context.Context, agentID, wt, task string) error {
			mu.Lock()
			calls = append(calls, worktreeHookCall{agentID: agentID, worktreePath: wt, task: task})
			mu.Unlock()
			return hook(ctx, agentID, wt, task)
		}
	}

	Run(context.Background(), RunnerConfig{
		Task:               "do the thing",
		Manager:            mgr,
		SubAgentID:         id,
		WorktreePath:       worktreePath,
		OnWorktreeComplete: wrapped,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return runner
		},
	})

	snap, ok := mgr.SnapshotByID(id)
	if !ok {
		t.Fatalf("snapshot for %s not found", id)
	}
	mu.Lock()
	defer mu.Unlock()
	return snap, calls
}

func TestRunWorktreeHookRunsBeforeCompletionOnSuccess(t *testing.T) {
	var hookAt time.Time
	snap, calls := runWithWorktreeHook(t, &worktreeHookRunner{}, "/tmp/wt", 5*time.Second,
		func(ctx context.Context, agentID, wt, task string) error {
			hookAt = time.Now()
			return nil
		})
	if len(calls) != 1 {
		t.Fatalf("hook calls = %d, want 1", len(calls))
	}
	if calls[0].agentID != snap.ID || calls[0].worktreePath != "/tmp/wt" || calls[0].task != "do the thing" {
		t.Fatalf("hook args = %+v, snapshot id %s", calls[0], snap.ID)
	}
	if snap.Status != StatusCompleted {
		t.Fatalf("run status = %s, want completed", snap.Status)
	}
	// The hook must run before the terminal transition: a wait_agent that
	// observes Completed has to see the delivery result, not a dirty tree.
	if snap.EndedAt.Before(hookAt) {
		t.Fatalf("completion (%v) preceded the delivery hook (%v)", snap.EndedAt, hookAt)
	}
}

func TestRunWorktreeHookRunsOnFailureWithoutChangingResult(t *testing.T) {
	snap, calls := runWithWorktreeHook(t, &worktreeHookRunner{err: errors.New("provider exploded")}, "/tmp/wt", 5*time.Second,
		func(ctx context.Context, agentID, wt, task string) error { return nil })
	if len(calls) != 1 {
		t.Fatalf("hook calls = %d, want 1 on the failure path", len(calls))
	}
	if snap.Status != StatusFailed || !strings.Contains(snap.Error, "provider exploded") {
		t.Fatalf("failure must survive the hook: status=%s error=%q", snap.Status, snap.Error)
	}
}

func TestRunWorktreeHookRunsOnTimeout(t *testing.T) {
	snap, calls := runWithWorktreeHook(t, &worktreeHookRunner{blockTillCancel: true}, "/tmp/wt", 150*time.Millisecond,
		func(ctx context.Context, agentID, wt, task string) error { return nil })
	if len(calls) != 1 {
		t.Fatalf("hook calls = %d, want 1 on the timeout path", len(calls))
	}
	if snap.Status != StatusFailed || !strings.Contains(snap.Error, "timed out") {
		t.Fatalf("timeout status = %s error = %q", snap.Status, snap.Error)
	}
}

func TestRunWorktreeHookErrorDoesNotFailRun(t *testing.T) {
	snap, calls := runWithWorktreeHook(t, &worktreeHookRunner{}, "/tmp/wt", 5*time.Second,
		func(ctx context.Context, agentID, wt, task string) error {
			return errors.New("identity missing")
		})
	if len(calls) != 1 {
		t.Fatalf("hook calls = %d, want 1", len(calls))
	}
	if snap.Status != StatusCompleted || snap.Error != "" {
		t.Fatalf("a delivery failure must not fail the run: status=%s error=%q", snap.Status, snap.Error)
	}
	if !strings.Contains(snap.WorktreeNote, "auto-commit failed: identity missing") {
		t.Fatalf("worktree note = %q, want the delivery failure", snap.WorktreeNote)
	}
}

func TestRunWorktreeHookNotCalledWithoutWorktree(t *testing.T) {
	_, calls := runWithWorktreeHook(t, &worktreeHookRunner{}, "", 5*time.Second,
		func(ctx context.Context, agentID, wt, task string) error { return nil })
	if len(calls) != 0 {
		t.Fatalf("hook calls = %d, want 0 for a shared-cwd run", len(calls))
	}
}

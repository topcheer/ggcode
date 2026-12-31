// complete regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue4358_test.go ----

func TestIssue4358WaitPostSignalGraceCoversCancelThenComplete(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	ctx := context.Background()
	id := m.Spawn("grace-probe", "task", "display", nil, ctx)

	if !m.Cancel(id) {
		t.Fatal("Cancel returned false")
	}

	go func() {
		time.Sleep(30 * time.Millisecond)
		m.Complete(id, "salvaged result", nil)
	}()

	res, _ := Wait(ctx, m, id)
	if res != "salvaged result" {
		t.Fatalf("Wait result = %q, want %q (post-signal grace dropped the backfill)", res, "salvaged result")
	}
}

func TestIssue4358WaitGraceBoundedByContext(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := m.Spawn("ctx-probe", "task", "display", nil, ctx)

	if !m.Cancel(id) {
		t.Fatal("Cancel returned false")
	}

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	if _, err := Wait(ctx, m, id); err == nil {
		t.Fatal("expected context error from Wait")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Wait blocked %v, expected ctx-bounded return well under 500ms", elapsed)
	}
}

// ---- from zz_issue551_test.go ----

func TestIssue551A_SetStatusTerminalGuard(t *testing.T) {
	for _, terminal := range []Status{StatusCancelled, StatusCompleted, StatusFailed} {
		sa := &SubAgent{
			ID:     "sa-issue551-a",
			Status: terminal,
			done:   make(chan struct{}),
		}
		sa.setStatus(StatusRunning)
		if got := sa.getStatus(); got != terminal {
			t.Fatalf("setStatus overwrote terminal status %s -> %s", terminal, got)
		}

		sa2 := &SubAgent{Status: StatusPending, done: make(chan struct{})}
		sa2.setStatus(StatusRunning)
		if sa2.getStatus() != StatusRunning {
			t.Fatalf("pending -> running transition blocked, got %s", sa2.getStatus())
		}
	}
}

func TestIssue551B_CompleteBackfillsResultOnTerminalRace(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{})
	id := mgr.Spawn("probe", "task", "task", nil, context.Background())

	if sa, ok := mgr.Get(id); !ok {
		t.Fatal("agent not found after Spawn")
	} else {
		sa.mu.Lock()
		sa.Status = StatusCancelled
		sa.Error = context.Canceled
		sa.mu.Unlock()
	}

	partial := strings.Repeat("partial output line\n", 50)
	mgr.Complete(id, partial, context.Canceled)

	snap, ok := mgr.Snapshot(id)
	if !ok {
		t.Fatal("snapshot not found")
	}
	if snap.Status != StatusCancelled {
		t.Fatalf("terminal status overwritten: %s", snap.Status)
	}
	if snap.Result != partial {
		t.Fatalf("partial result lost on terminal race: got %d bytes, want %d", len(snap.Result), len(partial))
	}

	mgr.Complete(id, "second-result", nil)
	snap2, _ := mgr.Snapshot(id)
	if snap2.Result != partial {
		t.Fatalf("existing result overwritten by later Complete: got %q", snap2.Result[:min(40, len(snap2.Result))])
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := Wait(ctx, mgr, id)
	if res != partial {
		t.Fatalf("Wait returned lost result: %d bytes", len(res))
	}
	if err == nil {
		t.Fatal("expected cancellation error from Wait")
	}
}

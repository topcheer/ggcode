// timeout_park regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_timeout_park_test.go ----

// A teammate task that hits teammate_timeout is parked for the leader, not
// re-run: the transient retry ladder used to send it back to pending and re-run
// it maxTransientTaskRetries times, each run spending the same tokens to hit
// the same wall.

type timingOutAgent struct {
	mu    sync.Mutex
	calls int
}

func (a *timingOutAgent) RunStream(ctx context.Context, _ string, _ func(provider.StreamEvent), origin ...string) error {
	a.mu.Lock()
	a.calls++
	a.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

func (a *timingOutAgent) getCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func TestTeammateTaskTimeoutParksWithoutRetry(t *testing.T) {
	agent := &timingOutAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     task.NewManager(),
	}

	tk := team.Tasks.Create("slow", "takes longer than the timeout", "", nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 50*time.Millisecond)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := team.Tasks.Get(tk.ID)
		if ok && got.Status == task.StatusCompleted {
			if got.Metadata["permanent_error"] != "timeout" {
				t.Fatalf("parked without the timeout marker: metadata=%v", got.Metadata)
			}
			// Give a re-claim a chance to show itself before judging.
			time.Sleep(200 * time.Millisecond)
			if calls := agent.getCalls(); calls != 1 {
				t.Fatalf("agent ran %d times, want exactly 1 (then parked)", calls)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed-out task never parked; agent calls=%d", agent.getCalls())
}

package agentruntime

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// fakeTextStreamProvider answers every ChatStream with one text block and a
// Done event, so a run ends normally and the reflection epilogue fires.
type fakeTextStreamProvider struct {
	fakeCuratorProvider
}

func (f *fakeTextStreamProvider) Name() string { return "fake-text-stream" }

func (f *fakeTextStreamProvider) ChatStream(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 2)
	ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "nothing to do"}
	ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	close(ch)
	return ch, nil
}

// TestSetupReflectionReportsCronOutcomeFromAgentRun runs a real agent turn
// with SetupReflection installed, the way tui2 and the legacy TUI install it:
// the cron prompt arrives with the doc-sync reminder appended, and the
// reflection callback that ends the run must strip it and record the idle
// no-op round against the originating job (#5530) before the ShouldReflect
// gate - the gate itself rejects a run with no tool calls, which is exactly
// the shape the no-diff guard exists to detect.
func TestSetupReflectionReportsCronOutcomeFromAgentRun(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	job, err := s.Create("0 * * * *", "sentinel: patrol the backlog", true, false)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.NewAgent(&fakeTextStreamProvider{}, tool.NewRegistry(), "", 10)
	SetupReflection(a, func() *cron.Scheduler { return s })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.RunStream(ctx, WithDocSyncReminder(job.Prompt), func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	// The reflection callback runs on its own goroutine once the turn ends.
	if !curatorWaitFor(t, 10*time.Second, func() bool { j, _ := s.Get(job.ID); return j.NoDiffStreak == 1 }) {
		j, _ := s.Get(job.ID)
		t.Fatalf("idle cron run must be recorded against its job, got %+v", j)
	}

	// A run no cron prompt started leaves the job alone (give the async
	// reflection goroutine time to misbehave before checking).
	if err := a.RunStream(ctx, "unrelated user turn", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if j, _ := s.Get(job.ID); j.NoDiffStreak != 1 {
		t.Fatalf("an unrelated run must not touch the job, got %+v", j)
	}
}

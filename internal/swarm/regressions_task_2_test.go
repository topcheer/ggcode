// task regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
)

// ---- from zz_issue4474_test.go ----

type streamErrAgent struct{}

func (a *streamErrAgent) RunStream(_ context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "partial work"})

	onEvent(provider.StreamEvent{Type: provider.StreamEventError, Error: errors.New("upstream 429, degraded")})
	return nil
}

func TestIssue4474_StreamErrorEventPromotesToTaskError(t *testing.T) {
	agent := &streamErrAgent{}
	tm := &Teammate{ID: "tm-1", Name: "worker"}
	team := &Team{ID: "team-1"}

	out, err := executeTask(context.Background(), agent, MailMessage{Content: "do work"}, tm, nil, team, 0)
	if err == nil {
		t.Fatalf("executeTask must surface the in-stream error, got nil (output: %q)", out)
	}
	if !strings.Contains(err.Error(), "upstream 429") {
		t.Errorf("promoted error should carry the stream error text, got %v", err)
	}

	if n := strings.Count(out, "[error: upstream 429, degraded]"); n != 1 {
		t.Errorf("output should contain exactly one [error: ...] line, got %d in %q", n, out)
	}
}

type okAgent struct{}

func (a *okAgent) RunStream(_ context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "all good"})
	return nil
}

func TestIssue4474_CleanStreamStillSucceeds(t *testing.T) {
	out, err := executeTask(context.Background(), &okAgent{}, MailMessage{Content: "hi"}, &Teammate{ID: "tm-2"}, nil, &Team{ID: "team-2"}, 0)
	if err != nil {
		t.Fatalf("clean stream must not error, got %v", err)
	}
	if !strings.Contains(out, "all good") {
		t.Errorf("output should keep streamed text, got %q", out)
	}
	if strings.Contains(out, "[error:") {
		t.Errorf("clean stream output must not contain error markers, got %q", out)
	}
}

// ---- from zz_issue4541_test.go ----

func TestIssue4541_CtxCancelSparesTerminalTask(t *testing.T) {
	team := &Team{
		ID:        "team-4541",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{},
		Tasks:     task.NewManager(),
	}
	tk := team.Tasks.Create("approved-task", "externally approved mid-run", "", nil)

	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: strPtr(task.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: strPtr(task.StatusCompleted)}); err != nil {
		t.Fatal(err)
	}

	claimed, _ := team.Tasks.Get(tk.ID)
	tm := &Teammate{ID: "tm-4541", Name: "worker"}

	ctxCancelRollbackTask(team.Tasks, claimed, tm)

	got, ok := team.Tasks.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusCompleted {
		t.Fatalf("#4541: externally-completed task flipped to %v by unguarded ctx-cancel rollback (revive-and-rerun bug)", got.Status)
	}
	if _, injected := got.Metadata["retry_attempts"]; injected {
		t.Fatalf("#4541: retry_attempts injected into completed task metadata: %v", got.Metadata)
	}
}

func TestIssue4541_CtxCancelRollsBackRunningTask(t *testing.T) {
	team := &Team{
		ID:        "team-4541b",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{},
		Tasks:     task.NewManager(),
	}
	tk := team.Tasks.Create("running-task", "interrupted by shutdown", "", nil)
	if _, err := team.Tasks.Update(tk.ID, task.UpdateOptions{Status: strPtr(task.StatusInProgress), Metadata: map[string]string{"retry_attempts": "1"}}); err != nil {
		t.Fatal(err)
	}
	claimed, _ := team.Tasks.Get(tk.ID)
	tm := &Teammate{ID: "tm-4541b", Name: "worker"}

	ctxCancelRollbackTask(team.Tasks, claimed, tm)

	got, ok := team.Tasks.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusPending {
		t.Fatalf("#4541: in_progress task must roll back to pending on ctx cancel, got %v", got.Status)
	}
	if got.Owner != "" {
		t.Fatalf("#4541: rollback must clear owner, got %q", got.Owner)
	}
	if got.Metadata["retry_attempts"] != "2" {
		t.Fatalf("#4541: retry_attempts must increment (1->2), got %q", got.Metadata["retry_attempts"])
	}
}

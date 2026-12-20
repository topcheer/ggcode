package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
)

// hookACPRegistry hands out one scripted client so the tests can drive the
// exact stream shape (text, then hold/error/timeout) without a real agent.
type hookACPRegistry struct {
	client ACPAgentClient
}

func (r *hookACPRegistry) Available() []string { return []string{"copilot"} }

func (r *hookACPRegistry) AgentInfo(name string) (string, string, bool) {
	if name != "copilot" {
		return "", "", false
	}
	return "GitHub Copilot", "AI assistant", true
}

func (r *hookACPRegistry) SetWorkingDir(string) {}

func (r *hookACPRegistry) Get(context.Context, string) (ACPAgentClient, error) {
	return r.client, nil
}

type hookACPClient struct {
	stream func(ctx context.Context, onEvent func(ACPPromptEvent)) (*ACPPromptResult, error)
}

func (c *hookACPClient) Prompt(context.Context, string) (*ACPPromptResult, error) {
	return nil, errors.New("Prompt is not used by these tests")
}

func (c *hookACPClient) PromptStream(ctx context.Context, _ string, onEvent func(ACPPromptEvent)) (*ACPPromptResult, error) {
	return c.stream(ctx, onEvent)
}

func (c *hookACPClient) Close() error { return nil }

func delegateInput(t *testing.T, prompt string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"agent": "copilot", "prompt": prompt})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func singleDelegateID(t *testing.T, mgr *subagent.Manager) string {
	t.Helper()
	agents := mgr.List()
	if len(agents) != 1 {
		t.Fatalf("expected exactly one delegated agent, got %d", len(agents))
	}
	return agents[0].ID
}

// US6-2: external-agent text is progress. The run context carries the manager
// timeout, and text events refresh the activity timestamp (no watchdog kill
// while the external agent is actively answering).
func TestDelegateAsyncRefreshesActivityOnTextAndUsesManagerTimeout(t *testing.T) {
	const timeout = 3 * time.Minute
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2, Timeout: timeout})
	t.Cleanup(mgr.Shutdown)

	checkPhase := make(chan struct{})
	phaseCh := make(chan string, 1)
	hold := make(chan struct{})
	deadlineCh := make(chan time.Time, 1)
	client := &hookACPClient{stream: func(ctx context.Context, onEvent func(ACPPromptEvent)) (*ACPPromptResult, error) {
		if deadline, ok := ctx.Deadline(); ok {
			deadlineCh <- deadline
		}
		onEvent(ACPPromptEvent{Type: ACPPromptEventText, Text: "working on it"})
		// Let the test inspect the activity the text event just refreshed.
		<-checkPhase
		phase := ""
		if agents := mgr.List(); len(agents) == 1 {
			if snap, ok := mgr.Snapshot(agents[0].ID); ok {
				phase = snap.CurrentPhase
			}
		}
		phaseCh <- phase
		<-hold
		return &ACPPromptResult{Text: "finished"}, nil
	}}
	tl := DelegateTool{Manager: &hookACPRegistry{client: client}, SubAgentManager: mgr}

	res, err := tl.Execute(context.Background(), delegateInput(t, "do the work"))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("async delegate start should not be an error: %s", res.Content)
	}

	close(checkPhase)
	select {
	case phase := <-phaseCh:
		if phase != "streaming" {
			t.Fatalf("activity phase after text = %q, want streaming (text stream must refresh activity)", phase)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("text stream never refreshed the sub-agent activity")
	}
	close(hold)

	id := singleDelegateID(t, mgr)
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, waitErr := waitForSnapshotTestHelper(waitCtx, mgr, id, 5*time.Second)
	if waitErr != nil {
		t.Fatalf("wait: %v", waitErr)
	}
	if snap.Status != subagent.StatusCompleted {
		t.Fatalf("status = %q, want completed", snap.Status)
	}

	select {
	case deadline := <-deadlineCh:
		remaining := time.Until(deadline)
		if remaining < timeout/2 || remaining > timeout+30*time.Second {
			t.Fatalf("delegate context deadline %v away, want about %v (manager timeout)", remaining, timeout)
		}
	default:
		t.Fatal("delegate PromptStream context has no deadline; manager timeout not applied")
	}
}

// US6-3: a failing external agent keeps the text it already streamed - as the
// run result (task_output) and, bounded, inside the error.
func TestDelegateAsyncPreservesPartialTextOnFailure(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2, Timeout: 3 * time.Minute})
	t.Cleanup(mgr.Shutdown)

	client := &hookACPClient{stream: func(_ context.Context, onEvent func(ACPPromptEvent)) (*ACPPromptResult, error) {
		onEvent(ACPPromptEvent{Type: ACPPromptEventText, Text: "first half of the answer"})
		return nil, errors.New("connection reset by peer")
	}}
	tl := DelegateTool{Manager: &hookACPRegistry{client: client}, SubAgentManager: mgr}

	if res, err := tl.Execute(context.Background(), delegateInput(t, "do the work")); err != nil || res.IsError {
		t.Fatalf("async delegate start failed: err=%v result=%+v", err, res)
	}

	id := singleDelegateID(t, mgr)
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, waitErr := waitForSnapshotTestHelper(waitCtx, mgr, id, 5*time.Second)
	if waitErr != nil {
		t.Fatalf("wait: %v", waitErr)
	}
	if snap.Status != subagent.StatusFailed {
		t.Fatalf("status = %q, want failed", snap.Status)
	}
	if !strings.Contains(snap.Result, "first half of the answer") {
		t.Fatalf("partial text not kept as the run result: %q", snap.Result)
	}
	if !strings.Contains(snap.Error, "connection reset by peer") {
		t.Fatalf("error lost its cause: %q", snap.Error)
	}
	if !strings.Contains(snap.Error, "partial output received") || !strings.Contains(snap.Error, "first half of the answer") {
		t.Fatalf("error must report the received partial text: %q", snap.Error)
	}
	if out, ok := mgr.GetTaskOutput(id); !ok || !strings.Contains(out, "first half of the answer") {
		t.Fatalf("task_output must return the partial text, got (%q, %v)", out, ok)
	}
}

// US6-1: a delegation that produces no output still ends at the manager
// timeout instead of hanging forever.
func TestDelegateAsyncHonorsManagerTimeout(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2, Timeout: 150 * time.Millisecond})
	t.Cleanup(mgr.Shutdown)

	client := &hookACPClient{stream: func(ctx context.Context, _ func(ACPPromptEvent)) (*ACPPromptResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	tl := DelegateTool{Manager: &hookACPRegistry{client: client}, SubAgentManager: mgr}

	if res, err := tl.Execute(context.Background(), delegateInput(t, "never answers")); err != nil || res.IsError {
		t.Fatalf("async delegate start failed: err=%v result=%+v", err, res)
	}

	id := singleDelegateID(t, mgr)
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, waitErr := waitForSnapshotTestHelper(waitCtx, mgr, id, 5*time.Second)
	if waitErr != nil {
		t.Fatalf("wait: %v", waitErr)
	}
	if snap.Status != subagent.StatusFailed {
		t.Fatalf("status = %q, want failed after timeout", snap.Status)
	}
	if !strings.Contains(snap.Error, "deadline exceeded") {
		t.Fatalf("error should be the manager-timeout deadline, got: %q", snap.Error)
	}
}

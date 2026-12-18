package tui2

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// Token usage and metric events must land on the attached session: /cost,
// /stats and /export-trace read the session fields, so keeping them only in
// the backend's memory made them empty after a restart.
func TestAgentBackendRecordsTurnUsageIntoSession(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &session.Session{
		ID:        "tui2-usage",
		Title:     "Usage",
		Workspace: "/tmp",
		Vendor:    "zai",
		Endpoint:  "default",
		Model:     "glm",
		CreatedAt: time.Now(),
		// A session only persists once it has user interaction.
		Messages: []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}},
	}
	b := NewAgentBackend(nil, nil)
	b.AttachSession(st, ses)
	b.mu.Lock()
	b.usage = provider.TokenUsage{InputTokens: 120, OutputTokens: 30, CacheRead: 40}
	b.liveMetrics = []metrics.MetricEvent{{Type: "llm", Vendor: "zai", Endpoint: "default", TurnIndex: 1}}
	b.mu.Unlock()

	b.recordTurnUsage()

	if got := ses.TokenUsage; got != (provider.TokenUsage{InputTokens: 120, OutputTokens: 30, CacheRead: 40}) {
		t.Fatalf("session token usage = %+v", got)
	}
	if len(ses.UsageHistory) != 1 || ses.UsageHistory[0].Usage.InputTokens != 120 {
		t.Fatalf("usage history = %+v", ses.UsageHistory)
	}
	if len(ses.Metrics) != 1 {
		t.Fatalf("session metrics = %+v", ses.Metrics)
	}
	if got := ses.UsageForEndpoint("zai", "default"); got.InputTokens != 120 {
		t.Fatalf("endpoint usage = %+v", got)
	}

	// A second turn accumulates instead of replacing, and the metrics it
	// produced are cleared from the live buffer so /stats does not double count.
	b.mu.Lock()
	b.usage = provider.TokenUsage{InputTokens: 5, OutputTokens: 7}
	b.turnRecorded = false
	b.liveMetrics = []metrics.MetricEvent{{Type: "llm", Vendor: "zai", Endpoint: "default", TurnIndex: 2}}
	b.mu.Unlock()
	b.recordTurnUsage()
	// Saving again outside a turn (quit, session switch) must not add the same
	// usage once more.
	b.recordTurnUsage()
	if got := ses.TokenUsage.InputTokens; got != 125 {
		t.Fatalf("accumulated input tokens = %d, want 125", got)
	}
	if len(ses.UsageHistory) != 2 || len(ses.Metrics) != 2 {
		t.Fatalf("history/metrics after repeated save: %d / %d", len(ses.UsageHistory), len(ses.Metrics))
	}
	b.mu.Lock()
	live := len(b.liveMetrics)
	b.mu.Unlock()
	if live != 0 {
		t.Fatalf("live metrics kept %d events after they were persisted", live)
	}

	// The written session reloads with the same numbers (/cost after restart).
	if err := st.AppendMetaToDisk(ses); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.TokenUsage.InputTokens != 125 || len(loaded.UsageHistory) != 2 || len(loaded.Metrics) != 2 {
		t.Fatalf("reloaded usage: tokens=%+v history=%d metrics=%d",
			loaded.TokenUsage, len(loaded.UsageHistory), len(loaded.Metrics))
	}
}

func TestAgentBackendConcurrentUsagePersistsOnce(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &session.Session{
		ID:        "tui2-usage-concurrent",
		Title:     "Concurrent usage",
		Workspace: "/tmp",
		Vendor:    "zai",
		Endpoint:  "default",
		Model:     "glm",
		CreatedAt: time.Now(),
		Messages:  []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}},
	}
	b := NewAgentBackend(nil, nil)
	b.AttachSession(st, ses)

	const calls = 16
	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.RecordUsage(provider.TokenUsage{InputTokens: 1}, "concurrent")
		}()
	}
	wg.Wait()

	loaded, err := st.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.UsageHistory) != calls {
		t.Fatalf("persisted usage history = %d, want %d (duplicate or missing writes)", len(loaded.UsageHistory), calls)
	}
}

// End to end through the real save path: a turn's usage event must reach the
// JSONL session file so a restarted process still sees it in /cost.
func TestAgentBackendRunTurnPersistsUsageAcrossRestart(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	usage := provider.TokenUsage{InputTokens: 321, OutputTokens: 45, CacheRead: 10}
	sp := &scriptedProvider{streams: [][]provider.StreamEvent{{
		{Type: provider.StreamEventText, Text: "hello"},
		{Type: provider.StreamEventDone, Usage: &usage},
	}}}
	registry := tool.NewRegistry()
	ag := agent.NewAgent(sp, registry, "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	ses := &session.Session{
		ID:        "tui2-e2e-usage",
		Title:     "E2E",
		Workspace: "/tmp",
		Vendor:    "zai",
		Endpoint:  "default",
		Model:     "glm",
		CreatedAt: time.Now(),
	}
	backend.AttachSession(st, ses)

	if err := backend.RunTurn(context.Background(), "hi", TurnRequest{}); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	loaded, err := st.Load(ses.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.TokenUsage.InputTokens != 321 || loaded.TokenUsage.OutputTokens != 45 {
		t.Fatalf("persisted token usage = %+v, want input 321 / output 45", loaded.TokenUsage)
	}
	if len(loaded.UsageHistory) != 1 || loaded.UsageHistory[0].Usage.InputTokens != 321 {
		t.Fatalf("persisted usage history = %+v", loaded.UsageHistory)
	}
}

// Parallel tool calls can request approval at the same time. The second
// request must wait its turn instead of replacing the modal: replacing it
// orphaned the first request (its buttons resolved an id that was no longer
// current), so the first tool call blocked until the run was cancelled.
func TestApprovalDialogQueuesConcurrentRequests(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	editDecision := make(chan permission.Decision, 1)
	bashDecision := make(chan permission.Decision, 1)
	firstShown := make(chan struct{})
	release := make(chan struct{})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		go func() { editDecision <- req.OnApproval(ctx, "edit_file", `{"file_path":"a.go"}`) }()
		<-firstShown
		go func() { bashDecision <- req.OnApproval(ctx, "bash", `{"command":"ls"}`) }()
		<-release
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	New(Options{App: app, SessionName: "approval-queue", Backend: backend})
	startRun(t, app)
	typeAndEnter(sim, "do both")
	waitText(t, app, sim, "Allow edit_file to run?")
	close(firstShown)
	// Let the queued request arrive; it must not take over the modal.
	time.Sleep(200 * time.Millisecond)

	// The first dialog is still the one on screen and resolves first.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case d := <-editDecision:
		if d != permission.Deny {
			t.Fatalf("first decision = %v, want deny", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second approval request orphaned the first (Esc did not resolve it)")
	}

	// The queued request takes the freed slot and can be answered.
	waitText(t, app, sim, "Allow bash to run?")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	select {
	case d := <-bashDecision:
		if d != permission.Allow {
			t.Fatalf("queued decision = %v, want allow", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued approval was never shown or resolved")
	}
	close(release)
}

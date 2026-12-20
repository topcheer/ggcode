package swarm

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/util"
)

type countingAgent struct {
	mu      sync.Mutex
	calls   int
	prompts []string
}

func (a *countingAgent) RunStream(_ context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	a.mu.Lock()
	a.calls++
	a.prompts = append(a.prompts, prompt)
	a.mu.Unlock()

	if onEvent != nil {
		onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "result for: " + prompt})
	}
	return nil
}

func (a *countingAgent) getCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func (a *countingAgent) getPrompts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, len(a.prompts))
	copy(out, a.prompts)
	return out
}

func newTestManager() *Manager {
	return NewManager(config.SwarmConfig{
		MaxTeammatesPerTeam: 10,
		InboxSize:           16,
		TeammateTimeout:     5 * time.Second,
		PollInterval:        50 * time.Millisecond,
	}, "sess-t", nil, nil, nil)
}

func TestIdleRunner_ReceivesTask(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "researcher",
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

	var events []Event
	var mu sync.Mutex
	onEvent := func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	go runTeammateLoop(ctx, tm, team, agent, mgr, onEvent, 30*time.Minute)

	tm.Inbox <- MailMessage{
		From:    "leader",
		Content: "Research the API",
		Type:    "task",
	}

	time.Sleep(200 * time.Millisecond)

	if agent.getCalls() != 1 {
		t.Errorf("expected 1 agent call, got %d", agent.getCalls())
	}

	mu.Lock()
	defer mu.Unlock()
	hasWorking := false
	hasIdle := false
	for _, ev := range events {
		if ev.Type == "teammate_working" {
			hasWorking = true
		}
		if ev.Type == "teammate_idle" {
			hasIdle = true
		}
	}
	if !hasWorking {
		t.Error("expected teammate_working event")
	}
	if !hasIdle {
		t.Error("expected teammate_idle event after task completion")
	}
}

func TestIdleRunner_MultipleTasks(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "coder",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	for i := 0; i < 3; i++ {
		tm.Inbox <- MailMessage{
			Content: "task-" + string(rune('A'+i)),
			Type:    "task",
		}
		time.Sleep(100 * time.Millisecond)
	}

	if agent.getCalls() != 3 {
		t.Errorf("expected 3 agent calls, got %d", agent.getCalls())
	}
}

func TestIdleRunner_ContextCancel(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "coder",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
	}

	ctx, cancel := context.WithCancel(context.Background())
	tm.ctx = ctx

	mgr := newTestManager()
	done := make(chan struct{})
	go func() {
		runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)
		close(done)
	}()

	cancel()

	select {
	case <-done:

	case <-time.After(1 * time.Second):
		t.Error("idle loop should exit on context cancel")
	}
}

func TestIdleRunner_ShutdownMessage(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "coder",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
	}

	ctx := context.Background()
	tm.ctx = ctx

	mgr := newTestManager()
	done := make(chan struct{})
	go func() {
		runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)
		close(done)
	}()

	tm.Inbox <- MailMessage{Type: "shutdown"}

	select {
	case <-done:

	case <-time.After(1 * time.Second):
		t.Error("idle loop should exit on shutdown message")
	}

	if agent.getCalls() != 0 {
		t.Error("shutdown message should not trigger agent call")
	}
}

func TestIdleRunner_NilAgent(t *testing.T) {
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "coder",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
	}

	ctx := context.Background()
	tm.ctx = ctx

	var evMu sync.Mutex
	events := make([]Event, 0, 2)
	onEvent := func(ev Event) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	}

	mgr := newTestManager()
	done := make(chan struct{})
	go func() {
		runTeammateLoop(ctx, tm, team, nil, mgr, onEvent, 30*time.Minute)
		close(done)
	}()

	tm.Inbox <- MailMessage{Content: "do something", Type: "task"}

	time.Sleep(100 * time.Millisecond)

	select {
	case <-done:
		t.Error("idle loop should NOT exit when agent is nil - it should continue")
	default:

	}

	evMu.Lock()
	evCount := len(events)
	firstType := ""
	if evCount > 0 {
		firstType = events[0].Type
	}
	evMu.Unlock()
	if evCount == 0 || firstType != "teammate_error" {
		t.Fatalf("expected teammate_error event, got %v", events)
	}

	tm.Inbox <- MailMessage{Type: "shutdown"}

	select {
	case <-done:

	case <-time.After(1 * time.Second):
		t.Error("idle loop should exit on shutdown message")
	}
}

func TestIdleRunner_InboxClose(t *testing.T) {
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "coder",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
	}

	ctx := context.Background()
	tm.ctx = ctx

	mgr := newTestManager()
	done := make(chan struct{})
	go func() {
		runTeammateLoop(ctx, tm, team, &countingAgent{}, mgr, nil, 30*time.Minute)
		close(done)
	}()

	close(tm.Inbox)

	select {
	case <-done:

	case <-time.After(1 * time.Second):
		t.Error("idle loop should exit when inbox is closed")
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		input  string
		maxLen int
		want   string
	}{
		{"short", 10, "short"},
		{"exactly8", 8, "exactly8"},
		{"too long string here", 10, "too lon..."},
		{"ab", 2, "ab"},
		{"abc", 2, "ab"},
		{"中文测试字符串", 4, "中..."},
	}

	for _, tt := range tests {
		got := util.Truncate(tt.input, tt.maxLen)
		if got != tt.want {
			t.Errorf("util.Truncate(%q, %d) = %q, want %q", tt.input, tt.maxLen, got, tt.want)
		}
	}
}

func TestIdleRunner_PollsTaskBoardAndClaims(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()

	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	taskMgr.Create("Write tests", "Add unit tests for the module", "", nil)

	time.Sleep(300 * time.Millisecond)

	calls := agent.getCalls()
	if calls != 1 {
		t.Errorf("expected agent to be called 1 time via task board polling, got %d", calls)
	}

	tasks := taskMgr.List()
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	if tasks[0].Status != task.StatusPendingReview {
		t.Errorf("task status = %s, want pending_review", tasks[0].Status)
	}
	if tasks[0].Owner != "tm-1" {
		t.Errorf("task owner = %q, want tm-1", tasks[0].Owner)
	}

	prompts := agent.getPrompts()
	if len(prompts) == 0 {
		t.Fatal("expected at least one prompt")
	}
	if !contains(prompts[0], "Write tests") {
		t.Errorf("prompt should contain task subject, got: %s", prompts[0])
	}
}

func TestIdleRunner_MultiplePendingTasks(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	taskMgr.Create("Task A", "First", "", nil)
	taskMgr.Create("Task B", "Second", "", nil)
	taskMgr.Create("Task C", "Third", "", nil)

	time.Sleep(500 * time.Millisecond)

	calls := agent.getCalls()
	if calls != 3 {
		t.Errorf("expected 3 agent calls, got %d", calls)
	}

	for _, tk := range taskMgr.List() {
		if tk.Status != task.StatusPendingReview {
			t.Errorf("task %q status = %s, want pending_review", tk.Subject, tk.Status)
		}
	}
}

func TestIdleRunner_NoPollWhenWorking(t *testing.T) {

	slowAgent := &blockingAgent{unblock: make(chan struct{})}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, slowAgent, mgr, nil, 30*time.Minute)

	tm.Inbox <- MailMessage{Content: "inbox task", Type: "task"}
	time.Sleep(50 * time.Millisecond)

	if tm.getStatus() != TeammateWorking {
		t.Fatal("expected teammate to be working")
	}

	taskMgr.Create("Pending A", "", "", nil)
	taskMgr.Create("Pending B", "", "", nil)

	time.Sleep(200 * time.Millisecond)

	for _, tk := range taskMgr.List() {
		if tk.Status != task.StatusPending {
			t.Errorf("task %q should still be pending while teammate is working, got %s", tk.Subject, tk.Status)
		}
	}

	close(slowAgent.unblock)
	time.Sleep(300 * time.Millisecond)

	picked := false
	for _, tk := range taskMgr.List() {
		if tk.Status == task.StatusPendingReview {
			picked = true
		}
	}
	if !picked {
		t.Error("expected at least one task to be picked up after teammate returned to idle")
	}
}

type blockingAgent struct {
	unblock chan struct{}
}

func (a *blockingAgent) RunStream(ctx context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	if onEvent != nil {
		onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "working..."})
	}
	select {
	case <-a.unblock:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestIdleRunnerDoesNotStartQueuedWorkAfterCancel(t *testing.T) {
	agent := &countingAgent{}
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
	}
	mgr := newTestManager()

	ctx, cancel := context.WithCancel(context.Background())
	tm.ctx = ctx
	tm.cancel = cancel
	tm.Inbox <- MailMessage{Type: "task", Content: "should-not-run"}
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)
	}()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected teammate loop to exit after cancel")
	}
	if agent.getCalls() != 0 {
		t.Fatalf("expected 0 agent calls after cancel, got %d", agent.getCalls())
	}
}

func TestIdleRunner_SkipsAssignedToOtherTeammate(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	taskMgr.Create("Assigned task", "For someone else", "", map[string]string{"assignee": "tm-2"})

	time.Sleep(300 * time.Millisecond)

	if agent.getCalls() != 0 {
		t.Errorf("expected 0 agent calls (task assigned to other teammate), got %d", agent.getCalls())
	}

	tasks := taskMgr.List()
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	if tasks[0].Status != task.StatusPending {
		t.Errorf("task should still be pending, got %s", tasks[0].Status)
	}
}

func TestIdleRunner_ClaimsUnassignedTask(t *testing.T) {
	agent := &countingAgent{}
	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	taskMgr.Create("Open task", "Anyone can do this", "", nil)

	time.Sleep(300 * time.Millisecond)

	if agent.getCalls() != 1 {
		t.Errorf("expected 1 agent call, got %d", agent.getCalls())
	}
	tasks := taskMgr.List()
	if tasks[0].Status != task.StatusPendingReview {
		t.Errorf("task should be pending review, got %s", tasks[0].Status)
	}
}

func TestIdleRunner_SkipsTaskWithUnmetDependency(t *testing.T) {

	agent := &blockingAgent{}
	agent.unblock = make(chan struct{})
	defer close(agent.unblock)

	tm := &Teammate{
		ID:     "tm-1",
		Name:   "worker",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}

	taskMgr := task.NewManager()
	team := &Team{
		ID:        "team-1",
		Name:      "test",
		LeaderID:  "leader",
		Teammates: map[string]*Teammate{"tm-1": tm},
		Tasks:     taskMgr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx

	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams["team-1"] = team
	mgr.mu.Unlock()

	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	taskA := taskMgr.Create("Task A", "Do first", "", nil)
	taskB := taskMgr.Create("Task B", "Do after A", "", nil)
	taskMgr.Update(taskB.ID, task.UpdateOptions{AddBlockedBy: []string{taskA.ID}})

	time.Sleep(300 * time.Millisecond)

	taskAGot, _ := taskMgr.Get(taskA.ID)
	if taskAGot.Status != task.StatusInProgress {
		t.Errorf("task A should be in_progress, got %s", taskAGot.Status)
	}

	taskBGot, _ := taskMgr.Get(taskB.ID)
	if taskBGot.Status != task.StatusPending {
		t.Errorf("task B should be pending while A is in_progress (unmet dependency), got %s", taskBGot.Status)
	}
}

type panicAgent struct{}

func TestRollbackClaimedTask(t *testing.T) {
	mgr := newTestManager()
	snap := mgr.CreateTeam("rollback-unit", "leader")
	defer func() { _ = mgr.DeleteTeam(snap.ID) }()
	mgr.mu.Lock()
	team := mgr.teams[snap.ID]
	mgr.mu.Unlock()

	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}
	created := board.Create("claimed", "d", "", nil)
	pending := task.StatusPending
	inProgress := task.StatusInProgress
	owner := "owner-1"
	if _, err := board.Update(created.ID, task.UpdateOptions{Status: &inProgress, Owner: &owner}); err != nil {
		t.Fatalf("claim: %v", err)
	}

	tm := &Teammate{ID: "owner-1"}
	tm.mu.Lock()
	tm.CurrentTaskID = created.ID
	tm.mu.Unlock()
	rollbackClaimedTask(mgr, team, tm)

	got, ok := board.Get(created.ID)
	if !ok || got.Status != pending {
		t.Fatalf("task must be back to pending, got %+v", got)
	}

	rollbackClaimedTask(mgr, team, &Teammate{ID: "x"})
}

// A teammate's reasoning stream arrives per token. Text was already
// coalesced per segment; reasoning was appended one event per delta, so one
// ordinary answer flooded the 200-entry ring (live probe: 1581 dropped) and
// evicted the tool call/result lines the leader needs to judge "is it stuck?".
type reasoningAgent struct{}

func (a *reasoningAgent) RunStream(_ context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	for _, t := range []string{"is", " ", "implicitly", " ", "in"} {
		onEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: t})
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "run_command", ID: "c1", Arguments: json.RawMessage(`{"command":"echo x"}`)}})
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "run_command", ID: "c1"}, Result: "x"})
	for _, t := range []string{"Final", " ", "answer", ":"} {
		onEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: t})
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "DONE"})
	return nil
}

func TestIdleRunner_CoalescesReasoningDeltas(t *testing.T) {
	tm := &Teammate{ID: "tm-1", Name: "docs-web", Status: TeammateIdle, Inbox: make(chan MailMessage, 16)}
	team := &Team{ID: "team-1", Name: "test", LeaderID: "leader", Teammates: map[string]*Teammate{"tm-1": tm}, Tasks: task.NewManager()}

	var streamReasoning int
	var mu sync.Mutex
	onEvent := func(ev Event) {
		if ev.Type != "teammate_reasoning" {
			return
		}
		mu.Lock()
		streamReasoning++
		mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx
	go runTeammateLoop(ctx, tm, team, &reasoningAgent{}, newTestManager(), onEvent, 30*time.Minute)
	tm.Inbox <- MailMessage{From: "leader", Content: "probe", Type: "task"}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, total := tm.EventsSince(0); total >= 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	events, _ := tm.EventsSince(0)
	var kinds []string
	var reasoning []string
	for _, ev := range events {
		switch ev.Type {
		case TeammateEventReasoning:
			kinds = append(kinds, "reasoning")
			reasoning = append(reasoning, ev.Text)
		case TeammateEventToolCall:
			kinds = append(kinds, "tool")
		case TeammateEventToolResult:
			kinds = append(kinds, "result")
		case TeammateEventText:
			kinds = append(kinds, "text")
		}
	}
	if got := strings.Join(kinds, ","); got != "reasoning,tool,result,reasoning,text" {
		t.Fatalf("unexpected ring order: %s (%+v)", got, events)
	}
	if reasoning[0] != "is implicitly in" || reasoning[1] != "Final answer:" {
		t.Fatalf("reasoning segments not coalesced per segment: %q", reasoning)
	}

	// the live TUI stream still gets every delta (passthrough unchanged)
	mu.Lock()
	defer mu.Unlock()
	if streamReasoning != 6 {
		t.Fatalf("expected 6 non-blank per-delta teammate_reasoning stream events, got %d", streamReasoning)
	}
}

// A long thinking phase must still surface as progress: with the segment
// flush window shortened, deltas arriving after the window are cut into a
// new ring event instead of sitting in the buffer (live: working 70s, empty ring).
type slowReasoningAgent struct{}

func (a *slowReasoningAgent) RunStream(_ context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	onEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "thinking"})
	time.Sleep(3 * teammateSegmentFlush)
	onEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: " still thinking"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "DONE"})
	return nil
}

func TestIdleRunner_FlushesStaleSegmentByTime(t *testing.T) {
	old := teammateSegmentFlush
	teammateSegmentFlush = 40 * time.Millisecond
	defer func() { teammateSegmentFlush = old }()

	tm := &Teammate{ID: "tm-1", Name: "docs-web", Status: TeammateIdle, Inbox: make(chan MailMessage, 16)}
	team := &Team{ID: "team-1", Name: "test", LeaderID: "leader", Teammates: map[string]*Teammate{"tm-1": tm}, Tasks: task.NewManager()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx
	go runTeammateLoop(ctx, tm, team, &slowReasoningAgent{}, newTestManager(), nil, 30*time.Minute)
	tm.Inbox <- MailMessage{From: "leader", Content: "probe", Type: "task"}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, total := tm.EventsSince(0); total >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	events, _ := tm.EventsSince(0)
	var kinds []string
	for _, ev := range events {
		switch ev.Type {
		case TeammateEventReasoning:
			kinds = append(kinds, "reasoning")
		case TeammateEventText:
			kinds = append(kinds, "text")
		}
	}
	if got := strings.Join(kinds, ","); got != "reasoning,reasoning,text" {
		t.Fatalf("expected the stale segment to be cut by time, got: %s (%+v)", got, events)
	}
	if events[0].Text != "thinking" || events[1].Text != " still thinking" {
		t.Fatalf("unexpected segment texts: %q", []string{events[0].Text, events[1].Text})
	}
}

// Parallel tool calls: both calls are announced before any result arrives, so
// results must be attributed by call ID, not by the most recent call.
type parallelToolsAgent struct{}

func (a *parallelToolsAgent) RunStream(_ context.Context, _ string, onEvent func(provider.StreamEvent), origin ...string) error {
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "run_command", ID: "c1", Arguments: json.RawMessage(`{}`)}})
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{Name: "read_file", ID: "c2", Arguments: json.RawMessage(`{}`)}})
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "read_file", ID: "c2"}, Result: "readme"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{Name: "run_command", ID: "c1"}, Result: "docs-web-probe-2"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "DONE"})
	return nil
}

func TestIdleRunner_AttributesResultsByToolCallID(t *testing.T) {
	tm := &Teammate{ID: "tm-1", Name: "docs-web", Status: TeammateIdle, Inbox: make(chan MailMessage, 16)}
	team := &Team{ID: "team-1", Name: "test", LeaderID: "leader", Teammates: map[string]*Teammate{"tm-1": tm}, Tasks: task.NewManager()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx
	go runTeammateLoop(ctx, tm, team, &parallelToolsAgent{}, newTestManager(), nil, 30*time.Minute)
	tm.Inbox <- MailMessage{From: "leader", Content: "probe", Type: "task"}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, total := tm.EventsSince(0); total >= 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	events, _ := tm.EventsSince(0)
	var got []string
	for _, ev := range events {
		if ev.Type == TeammateEventToolResult {
			got = append(got, ev.ToolName+": "+ev.Result)
		}
	}
	if strings.Join(got, " | ") != "read_file: readme | run_command: docs-web-probe-2" {
		t.Fatalf("results misattributed: %q", got)
	}
}

// FR-006: a completion note from a teammate whose team leader is not a
// teammate (the default team: leader = session agent) must reach the
// host sink instead of being silently dropped.
func TestDoneSummaryFallsBackToSinkWhenLeaderIsNotTeammate(t *testing.T) {
	m := newTestManager()
	defer m.Shutdown()
	type note struct {
		teamID, teammateID, taskID, summary string
	}
	var notes []note
	m.SetDoneSummarySink(func(teamID, teammateID, taskID, summary string) {
		notes = append(notes, note{teamID, teammateID, taskID, summary})
	})
	tm := &Teammate{ID: "tm-1", Name: "worker", Inbox: make(chan MailMessage, 8)}
	team := &Team{ID: "team-1", Name: "default", LeaderID: "main", Teammates: map[string]*Teammate{"tm-1": tm}}

	sendDoneSummaryToLeader(m, team, tm, "task-7", "first line\nsecond line", false)

	if len(notes) != 1 {
		t.Fatalf("sink calls = %d, want 1 (leader is not a teammate)", len(notes))
	}
	n := notes[0]
	if n.teamID != "team-1" || n.teammateID != "tm-1" || n.taskID != "task-7" {
		t.Fatalf("sink note ids = %+v", n)
	}
	if !strings.Contains(n.summary, "[done worker] task task-7") || !strings.Contains(n.summary, "first line") {
		t.Fatalf("sink summary = %q", n.summary)
	}
	if strings.Contains(n.summary, "second line") {
		t.Fatalf("sink summary must carry only the first result line: %q", n.summary)
	}
}

// A leaderless team falls back the same way.
func TestDoneSummaryFallsBackToSinkWhenLeaderEmpty(t *testing.T) {
	m := newTestManager()
	defer m.Shutdown()
	var got string
	m.SetDoneSummarySink(func(_, _, _, summary string) { got = summary })
	tm := &Teammate{ID: "tm-2", Name: "worker", Inbox: make(chan MailMessage, 8)}
	team := &Team{ID: "team-2", Name: "empty", Teammates: map[string]*Teammate{"tm-2": tm}}

	sendDoneSummaryToLeader(m, team, tm, "", "ad-hoc result", false)

	if !strings.Contains(got, "[done worker]") || !strings.Contains(got, "ad-hoc result") {
		t.Fatalf("sink summary = %q", got)
	}
}

// When the leader IS a teammate the existing inbox path wins and the sink
// must not fire (no duplicate delivery).
func TestDoneSummaryToTeammateLeaderDoesNotUseSink(t *testing.T) {
	m := newTestManager()
	defer m.Shutdown()
	sinkCalls := 0
	m.SetDoneSummarySink(func(_, _, _, _ string) { sinkCalls++ })
	leader := &Teammate{ID: "tm-9", Name: "lead", Inbox: make(chan MailMessage, 8)}
	worker := &Teammate{ID: "tm-1", Name: "worker", Inbox: make(chan MailMessage, 8)}
	team := &Team{ID: "team-3", Name: "t", LeaderID: "tm-9", Teammates: map[string]*Teammate{"tm-1": worker, "tm-9": leader}}
	// SendToTeammate resolves the team through the manager's map.
	m.mu.Lock()
	m.teams[team.ID] = team
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.teams, team.ID)
		m.mu.Unlock()
	}()

	sendDoneSummaryToLeader(m, team, worker, "task-1", "ok", false)

	if sinkCalls != 0 {
		t.Fatalf("sink called %d times for a teammate leader; want 0 (no duplicate)", sinkCalls)
	}
	select {
	case got := <-leader.Inbox:
		if !strings.HasPrefix(got.Summary, "[done worker]") || got.From != "tm-1" {
			t.Fatalf("leader inbox = %+v", got)
		}
	default:
		t.Fatal("teammate leader inbox received no done-summary")
	}
}

// A teammate that is its own leader is never messaged; the sink stays idle.
func TestDoneSummarySelfLeaderNoop(t *testing.T) {
	m := newTestManager()
	defer m.Shutdown()
	sinkCalls := 0
	m.SetDoneSummarySink(func(_, _, _, _ string) { sinkCalls++ })
	tm := &Teammate{ID: "tm-1", Name: "solo", Inbox: make(chan MailMessage, 8)}
	team := &Team{ID: "team-4", Name: "solo", LeaderID: "tm-1", Teammates: map[string]*Teammate{"tm-1": tm}}

	sendDoneSummaryToLeader(m, team, tm, "task-1", "ok", false)
	if sinkCalls != 0 {
		t.Fatalf("self-addressed summary hit the sink %d times", sinkCalls)
	}
}

// emptyAgent finishes successfully but produces no output - the "nothing to
// review" delivery the gate must not queue.
type emptyAgent struct{}

func (a *emptyAgent) RunStream(ctx context.Context, _ string, _ func(provider.StreamEvent), _ ...string) error {
	return nil
}

func TestParkEmptyDeliveryNeverEntersReview(t *testing.T) {
	board := task.NewManager()
	claimed := board.Create("empty claimed task", "", "", map[string]string{"retry_attempts": "2"})
	inProgress := task.StatusInProgress
	if _, err := board.Update(claimed.ID, task.UpdateOptions{Status: &inProgress}); err != nil {
		t.Fatal(err)
	}
	cur, _ := board.Get(claimed.ID)

	parkEmptyDelivery(board, &Teammate{ID: "tm-1"}, cur)

	got, ok := board.Get(claimed.ID)
	if !ok {
		t.Fatal("task vanished")
	}
	if got.Status != task.StatusPending {
		t.Fatalf("empty delivery status = %q, want pending (never pending_review/completed)", got.Status)
	}
	if got.Metadata["empty_result"] != "true" || got.Metadata["error"] != emptyDeliveryError {
		t.Fatalf("empty delivery reason not recorded: %v", got.Metadata)
	}
	if got.Metadata["retry_attempts"] != "3" {
		t.Fatalf("retry_attempts = %q, want 3", got.Metadata["retry_attempts"])
	}
	if got.Metadata["permanent_error"] != "empty_result" {
		t.Fatalf("retry-cap empty delivery must park: %v", got.Metadata)
	}
}

// An empty result from a direct-inbox board task must not enter review; it
// returns to pending with the reason recorded so it can be retried.
func TestDirectTaskEmptyResultDoesNotEnterReview(t *testing.T) {
	mgr := newTestManager()
	snap := mgr.CreateTeam("direct-empty", "")
	team := &Team{ID: snap.ID, Name: "direct-empty", LeaderID: "leader"}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}
	tk := board.Create("collect", "desc", "", map[string]string{"assignee": "tm-7"})
	tm := &Teammate{ID: "tm-7", Name: "ops", Status: TeammateIdle, Inbox: make(chan MailMessage, 4)}

	handleMessage(context.Background(), tm, team, &emptyAgent{}, mgr, nil, time.Minute,
		MailMessage{From: "leader", Type: "task", TaskID: tk.ID, Content: "collect"})

	after, ok := board.Get(tk.ID)
	if !ok {
		t.Fatal("task vanished from board")
	}
	if after.Status != task.StatusPending {
		t.Fatalf("empty direct delivery status = %q, want pending", after.Status)
	}
	if after.Metadata["empty_result"] != "true" {
		t.Fatalf("empty direct delivery reason not recorded: %v", after.Metadata)
	}
	if after.Owner != "" {
		t.Fatalf("empty delivery must return to the pool, owner = %q", after.Owner)
	}
}

// The retry-cap park for empty output keeps the task visible but must keep it
// off the claim queue (idle poller skips permanent_error tasks).
func TestEmptyDeliveryParkedTaskIsNotClaimed(t *testing.T) {
	taskMgr := task.NewManager()
	parked := taskMgr.Create("parked empty", "", "", map[string]string{
		"empty_result":    "true",
		"permanent_error": "empty_result",
	})
	agent := &countingAgent{}
	tm := &Teammate{ID: "tm-1", Name: "worker", Status: TeammateIdle, Inbox: make(chan MailMessage, 16)}
	team := &Team{ID: "team-1", Name: "test", LeaderID: "leader", Teammates: map[string]*Teammate{"tm-1": tm}, Tasks: taskMgr}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tm.ctx = ctx
	mgr := newTestManager()
	mgr.mu.Lock()
	mgr.teams[team.ID] = team
	mgr.mu.Unlock()
	go runTeammateLoop(ctx, tm, team, agent, mgr, nil, 30*time.Minute)

	time.Sleep(300 * time.Millisecond)

	if agent.getCalls() != 0 {
		t.Fatalf("parked empty delivery was re-claimed %d time(s)", agent.getCalls())
	}
	got, _ := taskMgr.Get(parked.ID)
	if got.Status != task.StatusPending {
		t.Fatalf("parked empty task status = %q, want pending", got.Status)
	}
}

func TestBuildDoneSummaryMarksPendingReview(t *testing.T) {
	got := buildDoneSummary("worker", "task-7", "first line\nsecond line", true)
	want := "[done worker] task task-7 pending review: first line"
	if got != want {
		t.Fatalf("done summary = %q, want %q", got, want)
	}
	adHoc := buildDoneSummary("worker", "", "ad-hoc result", false)
	if adHoc != "[done worker]: ad-hoc result" {
		t.Fatalf("ad-hoc done summary = %q", adHoc)
	}
}

// Direct-inbox board tasks must carry the task ID and "pending review" in the
// done summary even though CurrentTaskID is only set by the claim path.
func TestDirectTaskDoneSummaryCarriesTaskIDAndPendingReview(t *testing.T) {
	mgr := newTestManager()
	defer mgr.Shutdown()
	var summaries []string
	mgr.SetDoneSummarySink(func(_, _, _, summary string) {
		summaries = append(summaries, summary)
	})
	snap := mgr.CreateTeam("direct-summary", "")
	team := &Team{ID: snap.ID, Name: "direct-summary", LeaderID: ""}
	board, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatalf("ensure board: %v", err)
	}
	tk := board.Create("collect", "desc", "", map[string]string{"assignee": "tm-7"})
	tm := &Teammate{ID: "tm-7", Name: "ops", Status: TeammateIdle, Inbox: make(chan MailMessage, 4)}

	handleMessage(context.Background(), tm, team, &countingAgent{}, mgr, nil, time.Minute,
		MailMessage{From: "leader", Type: "task", TaskID: tk.ID, Content: "collect"})

	if len(summaries) != 1 {
		t.Fatalf("done summaries = %d, want 1", len(summaries))
	}
	want := "[done ops] task " + tk.ID + " pending review: "
	if !strings.HasPrefix(summaries[0], want) {
		t.Fatalf("done summary = %q, want prefix %q", summaries[0], want)
	}
}

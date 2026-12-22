package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// PR-K1 session continuity: the tui2 activation hook (activateTUISession)
// must port the legacy switchToSession notices, the crash-replay guard
// seeding and the per-session cron store, and the exit cleanup must mirror
// the legacy REPL (tui2-retirement S2#88/#99/#104/#109).

// isolateContinuityHome points HOME and the run-journal directory (os.
// UserConfigDir()/ggcode/journals) at a temp dir and returns the journal dir.
func isolateContinuityHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(configDir, "ggcode", "journals")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

type continuitySidecarCall struct {
	Name string    `json:"n"`
	Args string    `json:"a"`
	At   time.Time `json:"t"`
}

// continuityCrashJournal writes a run journal whose owner process is gone
// (the crash case) plus the side-effect sidecar of its interrupted run.
func continuityCrashJournal(t *testing.T, journalDir, sessionID, prompt string) {
	t.Helper()
	agent.MarkRunning(sessionID, prompt, 999999) // dead PID: never this process
	line, err := json.Marshal(continuitySidecarCall{Name: "git_commit", Args: `{"message":"x"}`, At: time.Now().Add(-2 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(journalDir, sessionID+"_mutating.jsonl"), append(line, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func continuitySession(id string) *session.Session {
	ses := session.NewSession("vendor", "endpoint", "model")
	ses.ID = id
	return ses
}

type fakeCommitTool struct{ runs int32 }

func (f *fakeCommitTool) Name() string                { return "git_commit" }
func (f *fakeCommitTool) Description() string         { return "recorded commit" }
func (f *fakeCommitTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeCommitTool) Execute(context.Context, json.RawMessage) (toolpkg.Result, error) {
	atomic.AddInt32(&f.runs, 1)
	return toolpkg.Result{Content: "committed"}, nil
}

// crashReplayProvider scripts one turn like a provider that just crashed
// would: it retries the side-effecting call first, then answers.
type crashReplayProvider struct{ calls int }

func (p *crashReplayProvider) Name() string { return "crash-replay" }
func (p *crashReplayProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, errors.New("chat not scripted")
}
func (p *crashReplayProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}
func (p *crashReplayProvider) ChatStream(_ context.Context, _ []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.calls++
	var events []provider.StreamEvent
	if p.calls == 1 {
		events = []provider.StreamEvent{
			{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "call-1", Index: 0, Name: "git_commit", Arguments: json.RawMessage(`{"message":"x"}`)}},
			{Type: provider.StreamEventDone},
		}
	} else {
		events = []provider.StreamEvent{{Type: provider.StreamEventText, Text: "done"}, {Type: provider.StreamEventDone}}
	}
	ch := make(chan provider.StreamEvent, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

// A session whose last run crashed gets the recovery notice once, the model
// sees it in context, and the crash-replay guard is seeded so the identical
// side-effecting call is refused on the next run (S2#88 + #6179).
func TestActivateTUISessionCrashRecoveryNoticeOnceAndSeedsReplayGuard(t *testing.T) {
	journalDir := isolateContinuityHome(t)
	const sid = "sess-crashed"
	continuityCrashJournal(t, journalDir, sid, "fix the login flow")

	prov := &crashReplayProvider{}
	registry := toolpkg.NewRegistry()
	fake := &fakeCommitTool{}
	if err := registry.Register(fake); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(prov, registry, "", 3)
	notices := activateTUISession(ag, nil, nil, continuitySession(sid), nil, nil, &config.Config{}, nil, nil)

	if len(notices) != 1 || !strings.Contains(notices[0], "[Crash Recovery]") || !strings.Contains(notices[0], "fix the login flow") {
		t.Fatalf("crash notices = %q, want one recovery notice naming the task", notices)
	}
	var inContext bool
	for _, m := range ag.ContextManager().Messages() {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "[Crash Recovery]") {
				inContext = true
			}
		}
	}
	if !inContext {
		t.Fatal("recovery notice was not added to the agent context")
	}
	if _, err := os.Stat(filepath.Join(journalDir, sid+"_mutating.jsonl")); !os.IsNotExist(err) {
		t.Fatal("crash sidecar not consumed: the replay guard was not seeded")
	}

	// The replayed call is refused by the real run loop: the tool never runs.
	var results []string
	if err := ag.RunStream(context.Background(), "continue", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventToolResult {
			results = append(results, ev.Result)
		}
	}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := atomic.LoadInt32(&fake.runs); got != 0 {
		t.Fatalf("replayed side-effecting call ran %d time(s); the seeded guard must refuse it", got)
	}
	if len(results) != 1 || !strings.Contains(results[0], "[crash-window dedup]") {
		t.Fatalf("tool results = %q, want the crash-window refusal", results)
	}

	// Dedup: the journal was consumed, so activating the session again is quiet
	// and a clean run is no longer refused.
	ag2 := agent.NewAgent(prov, registry, "", 3)
	if again := activateTUISession(ag2, nil, nil, continuitySession(sid), nil, nil, &config.Config{}, nil, nil); len(again) != 0 {
		t.Fatalf("second activation notices = %q, want none", again)
	}
}

// An interrupted (cancelled) run yields the continuation notice once.
func TestActivateTUISessionContinuationNoticeOnce(t *testing.T) {
	journalDir := isolateContinuityHome(t)
	const sid = "sess-interrupted"
	agent.MarkRunning(sid, "refactor the parser", 999999)
	agent.MarkCompleted(sid, false, 3, 2)
	agent.MarkInterrupted(sid, agent.InterruptSnapshot{Timestamp: time.Now(), LastTool: "write_file", Iterations: 3, FilesTouched: 2})

	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	notices := activateTUISession(ag, nil, nil, continuitySession(sid), nil, nil, &config.Config{}, nil, nil)
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "Continuation point:") || !strings.Contains(notices[0], "write_file") {
		t.Fatalf("continuation notices = %q, want one continuation notice naming the tool in flight", notices)
	}
	if again := activateTUISession(ag, nil, nil, continuitySession(sid), nil, nil, &config.Config{}, nil, nil); len(again) != 0 {
		t.Fatalf("second activation notices = %q, want none (marker consumed)", again)
	}
	if _, err := os.Stat(filepath.Join(journalDir, sid+"_run_journal.json")); err != nil {
		t.Fatalf("completed journal should be kept, stat err: %v", err)
	}
}

// A clean session (no journal) shows nothing and touches no context.
func TestActivateTUISessionCleanSessionIsQuiet(t *testing.T) {
	isolateContinuityHome(t)
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	if notices := activateTUISession(ag, nil, nil, continuitySession("sess-clean"), nil, nil, &config.Config{}, nil, nil); len(notices) != 0 {
		t.Fatalf("clean session notices = %q, want none", notices)
	}
	if got := len(ag.ContextManager().Messages()); got != 0 {
		t.Fatalf("clean session context has %d messages, want 0", got)
	}
}

// Cron follows the active session: after a switch /cron lists the new
// session's jobs only, and switching back restores the first session's jobs
// (legacy CronStorePaths + SwitchSession; S2#104/S6#35).
func TestActivateTUISessionRebindsCronToActiveSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	scheduler := agentruntime.NewSessionCronScheduler("sess-a", workspace, nil)
	t.Cleanup(scheduler.Shutdown)
	if _, err := scheduler.Create("0 9 * * *", "job of session a", true, false); err != nil {
		t.Fatal(err)
	}
	other := agentruntime.NewSessionCronScheduler("sess-b", workspace, nil)
	if _, err := other.Create("0 8 * * *", "job of session b", true, false); err != nil {
		t.Fatal(err)
	}
	other.Shutdown()

	prompts := func() string {
		var out []string
		for _, j := range scheduler.List() {
			out = append(out, j.Prompt)
		}
		return strings.Join(out, "|")
	}
	if got := prompts(); got != "job of session a" {
		t.Fatalf("initial jobs = %q, want session a's", got)
	}

	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	activateTUISession(ag, nil, nil, continuitySession("sess-b"), nil, nil, &config.Config{}, nil, scheduler)
	if got := prompts(); got != "job of session b" {
		t.Fatalf("after switching to b, jobs = %q, want session b's only", got)
	}
	activateTUISession(ag, nil, nil, continuitySession("sess-a"), nil, nil, &config.Config{}, nil, scheduler)
	if got := prompts(); got != "job of session a" {
		t.Fatalf("after switching back to a, jobs = %q, want session a's only", got)
	}
	// A fresh session gets its own (empty) store instead of inheriting a's jobs.
	activateTUISession(ag, nil, nil, continuitySession("sess-fresh"), nil, nil, &config.Config{}, nil, scheduler)
	if got := prompts(); got != "" {
		t.Fatalf("fresh session jobs = %q, want none", got)
	}
	if _, err := scheduler.Create("0 7 * * *", "fresh job", true, false); err != nil {
		t.Fatal(err)
	}
	freshPath, _ := agentruntime.CronStorePaths("sess-fresh")
	if data, err := os.ReadFile(freshPath); err != nil || !strings.Contains(string(data), "fresh job") {
		t.Fatalf("fresh session job was not persisted to its own store %s: %v", freshPath, err)
	}
}

func newContinuityJSONLStore(t *testing.T) *session.JSONLStore {
	t.Helper()
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// Exit cleanup rule: a session without any user message is deleted and its
// IM channel bindings released; a used session is kept (S2#99/S6#70/#73).
func TestCleanupOpenTUIEmptySessionDeletesEmptyKeepsUsedAndClearsBindings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := newContinuityJSONLStore(t)
	workspace := t.TempDir()
	empty := newOpenTUISession(&config.Config{}, workspace)
	if err := store.Save(empty); err != nil {
		t.Fatal(err)
	}
	used := newOpenTUISession(&config.Config{}, workspace)
	userMsg := provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}
	if err := store.Save(used); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(used, userMsg); err != nil {
		t.Fatal(err)
	}

	bindings, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := im.NewManager()
	if err := mgr.SetBindingStore(bindings); err != nil {
		t.Fatal(err)
	}
	mgr.BindSession(im.SessionBinding{SessionID: empty.ID, Workspace: workspace})
	if _, err := mgr.BindChannel(im.ChannelBinding{Adapter: "dummy", ChannelID: "C-empty", Platform: "dummy"}); err != nil {
		t.Fatal(err)
	}
	mgr.BindSession(im.SessionBinding{SessionID: used.ID, Workspace: workspace})
	if _, err := mgr.BindChannel(im.ChannelBinding{Adapter: "dummy", ChannelID: "C-used", Platform: "dummy"}); err != nil {
		t.Fatal(err)
	}

	cleanupOpenTUIEmptySession(store, used, mgr)
	if _, err := store.Load(used.ID); err != nil {
		t.Fatalf("used session must be kept: %v", err)
	}

	cleanupOpenTUIEmptySession(store, empty, mgr)
	if _, err := store.Load(empty.ID); err == nil {
		t.Fatal("empty session still exists after exit cleanup")
	}
	all, err := bindings.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range all {
		if b.LastSessionID == empty.ID {
			t.Fatalf("binding %s still pinned to the deleted session %s", b.Adapter, empty.ID)
		}
		if b.ChannelID == "C-used" && b.LastSessionID != used.ID {
			t.Fatalf("used session binding = %+v, want it untouched", b)
		}
	}
	// Non-JSONL stores and nil sessions are a no-op.
	cleanupOpenTUIEmptySession(nil, nil, nil)
}

// With no shell in flight the exit path persists the attached session and
// applies the empty-session rule; every dependency is optional.
func TestCleanupOpenTUIExitSyncsAndDeletesEmptySession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := newContinuityJSONLStore(t)
	empty := newOpenTUISession(&config.Config{}, t.TempDir())
	if err := store.Save(empty); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	backend := tui2.NewAgentBackend(ag, nil)
	backend.AttachSession(store, empty)
	cleanupOpenTUIExit(tui2ExitCleanup{backend: backend, store: store})
	if _, err := store.Load(empty.ID); err == nil {
		t.Fatal("empty session still exists after exit cleanup")
	}
	cleanupOpenTUIExit(tui2ExitCleanup{})
}

// The single-sourced post-activation chain follows the session (swarm
// namespace) and tolerates the late-bound pieces being absent, as on the
// startup path.
func TestAfterActivateSessionFollowsSessionAndIsNilSafe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mgr := swarm.NewManager(config.SwarmConfig{}, "", nil, nil, nil)
	defer mgr.Shutdown()
	afterActivateSession(tui2AfterActivateDeps{SwarmMgr: mgr, ShareHost: agentruntime.NewTunnelHost()}, continuitySession("sess-after"))
	if got := mgr.SessionNamespace(); got != "sess-after" {
		t.Fatalf("namespace = %q, want sess-after", got)
	}
	afterActivateSession(tui2AfterActivateDeps{SwarmMgr: mgr}, nil)
	if got := mgr.SessionNamespace(); got != "sess-after" {
		t.Fatalf("nil session must be a no-op, namespace = %q", got)
	}
	afterActivateSession(tui2AfterActivateDeps{}, continuitySession("sess-bare"))
}

// Every activation path restores the entered session's task board and
// recomputes the resume-reconciliation note (#6188 review: the delete-active
// replacement used to inherit the deleted session's board); a nil holder or
// task manager is a no-op, not a panic.
func TestAfterActivateSessionRestoresTaskBoardAndReconcilesNote(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	boardMgr := task.NewManager()
	boardMgr.Create("stale task from the deleted session", "", "", nil)
	ses := continuitySession("sess-board")
	// One task on the entered session's board.
	other := task.NewManager()
	other.Create("task carried by the session", "", "", nil)
	snap, err := other.SnapshotJSON()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	ses.TasksJSON = snap

	notes := &resumeNoteHolder{}
	notes.set("stale note from the deleted session")
	afterActivateSession(tui2AfterActivateDeps{TaskMgr: boardMgr, ResumeNotes: notes}, ses)
	if got := boardMgr.List(); len(got) != 1 || got[0].Subject != "task carried by the session" {
		t.Fatalf("board after activation = %+v, want the session's single task", got)
	}
	// The note is recomputed for the entered session: outside a git tree there
	// is no environment to compare, so it must be empty - not the deleted
	// session's stale note.
	if got := notes.get(); got != "" {
		t.Fatalf("resume-reconciliation note = %q, want recomputed (empty outside a git tree)", got)
	}

	// Nil holder / manager are fine.
	afterActivateSession(tui2AfterActivateDeps{}, continuitySession("sess-bare2"))
}

// The SIGHUP loop acts on the first signal only and exits when told to stop.
func TestTUI2SignalQuitLoopFiresOnce(t *testing.T) {
	signals := make(chan os.Signal, 2)
	done := make(chan struct{})
	var fired int32
	finished := make(chan struct{})
	go func() {
		tui2SignalQuitLoop(signals, done, func() { atomic.AddInt32(&fired, 1) })
		close(finished)
	}()
	signals <- syscall.SIGHUP
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not return after the signal")
	}
	close(done)
	if got := atomic.LoadInt32(&fired); got != 1 {
		t.Fatalf("quit fired %d time(s), want exactly once", got)
	}

	// Stopping without a signal leaves quit untouched.
	fired = 0
	signals = make(chan os.Signal, 1)
	done = make(chan struct{})
	close(done)
	tui2SignalQuitLoop(signals, done, func() { atomic.AddInt32(&fired, 1) })
	if got := atomic.LoadInt32(&fired); got != 0 {
		t.Fatalf("quit fired %d time(s) after stop, want 0", got)
	}
}

package peers

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

type fakeRunner struct {
	mu        sync.Mutex
	submitted []string
	images    [][]string // per SubmitImages: the image paths of that turn
	busy      bool
	cancelled bool
	closed    bool
}

func (r *fakeRunner) Submit(text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submitted = append(r.submitted, text)
	r.busy = true // a real runner turns busy synchronously in Submit
	return nil
}

func (r *fakeRunner) Busy() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.busy }
func (r *fakeRunner) setBusy(b bool) {
	r.mu.Lock()
	r.busy = b
	r.mu.Unlock()
}
func (r *fakeRunner) Cancel() error { r.mu.Lock(); r.cancelled = true; r.mu.Unlock(); return nil }
func (r *fakeRunner) Close() error  { r.mu.Lock(); r.closed = true; r.mu.Unlock(); return nil }
func (r *fakeRunner) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.submitted...)
}

// fakeBuild hands out runners by agent name and fails for missing workspaces.
func fakeBuild(runners map[string]*fakeRunner, missing map[string]bool) Builder {
	return func(spec AgentSpec) (Runner, error) {
		if missing[spec.Workspace] {
			return nil, errors.New("workspace missing: " + spec.Workspace)
		}
		r := &fakeRunner{}
		runners[spec.Name] = r
		return r, nil
	}
}

func newTestFleet(t *testing.T, talkGuard int) (*Fleet, map[string]*fakeRunner, map[string]bool) {
	t.Helper()
	dir := t.TempDir()
	runners := map[string]*fakeRunner{}
	missing := map[string]bool{}
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: fakeBuild(runners, missing), TalkGuard: talkGuard})
	if err != nil {
		t.Fatal(err)
	}
	return f, runners, missing
}

func waitSubmitted(t *testing.T, r *fakeRunner, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.texts(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("runner did not receive %d submissions (got %v)", n, r.texts())
	return nil
}

// finishedTimers captures the finished-rows window's flush (Fleet.after) so a
// test settles a batch by hand instead of waiting for the window.
type finishedTimers struct {
	mu    sync.Mutex
	queue []func()
}

func (ft *finishedTimers) after(_ time.Duration, fn func()) *time.Timer {
	ft.mu.Lock()
	ft.queue = append(ft.queue, fn)
	ft.mu.Unlock()
	return time.NewTimer(time.Hour) // never fires; the test runs fn itself
}

// settle closes every open window and returns how many batches it flushed.
func (ft *finishedTimers) settle() int {
	ft.mu.Lock()
	fns := ft.queue
	ft.queue = nil
	ft.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	return len(fns)
}

// useFinishedTimers hands the fleet's finished-rows window to a fake the test
// drives: nothing fires on its own.
func useFinishedTimers(f *Fleet) *finishedTimers {
	ft := &finishedTimers{}
	f.mu.Lock()
	f.after = ft.after
	f.mu.Unlock()
	return ft
}

func TestFleetSingleAgentGetsPlainHumanMessages(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "glm-5.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.HumanSay("fix the bug"); err != nil {
		t.Fatal(err)
	}
	got := waitSubmitted(t, runners["dev"], 1)
	if got[0] != "fix the bug" {
		t.Fatalf("single agent must get the verbatim message, got %q", got[0])
	}
	// With a single agent the Room agent is not created.
	if a, err := f.EnsureHost(); err != nil || a != nil {
		t.Fatalf("EnsureHost with one agent = %v, %v", a, err)
	}
}

func TestFleetBareMessageGoesToRoomAgentMentionsToTheAgent(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "glm-5.3")
	rv, _ := f.Build(AgentSpec{Name: "reviewer"})
	f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv", SpawnedBy: "dev"}, rv, "glm-5.3")
	host, err := f.EnsureHost()
	if err != nil || host == nil || host.Role != RoleRoom {
		t.Fatalf("EnsureHost = %v, %v", host, err)
	}
	// Idempotent.
	if again, _ := f.EnsureHost(); again != host {
		t.Fatal("EnsureHost must be idempotent")
	}
	f.HumanSay("帮我拉个人看锁顺序")
	if got := waitSubmitted(t, runners[NameRoom], 1); !strings.Contains(got[0], "帮我拉个人看锁顺序") {
		t.Fatalf("bare message must reach the Room agent, got %q", got[0])
	}
	if len(runners["dev"].texts()) != 0 || len(runners["reviewer"].texts()) != 0 {
		t.Fatal("a bare message must not wake the other agents")
	}
	f.HumanSay("@reviewer 帮我看 agent_tool.go 的锁顺序")
	got := waitSubmitted(t, runners["reviewer"], 1)
	if !strings.HasPrefix(got[0], "[Room] reviewer was woken") || !strings.Contains(got[0], "> human: @reviewer 帮我看 agent_tool.go 的锁顺序") {
		t.Fatalf("mention wake must carry the Room digest, got %q", got[0])
	}
	if len(runners["dev"].texts()) != 0 {
		t.Fatal("a mention of reviewer must not wake dev")
	}
	// The digest was marked read: the next wake carries only newer messages.
	f.room.SetSubscription("reviewer", SubAll)
	f.HumanSay("@reviewer second")
	got = waitSubmitted(t, runners["reviewer"], 2)
	if strings.Contains(got[1], "锁顺序") || !strings.Contains(got[1], "second") {
		t.Fatalf("second digest must carry only unread messages, got %q", got[1])
	}
	// @all wakes everyone but the speaker.
	f.HumanSay("@all standup")
	devGot := waitSubmitted(t, runners["dev"], 1)
	rvGot := waitSubmitted(t, runners["reviewer"], 3)
	if !strings.Contains(devGot[0], "@all standup") || !strings.Contains(rvGot[2], "@all standup") {
		t.Fatalf("@all must wake everyone: dev=%q reviewer=%q", devGot[0], rvGot[2])
	}
}

func TestFleetBusyAgentGetsTheMessageThroughTheSameSubmit(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "")
	f.Build(AgentSpec{Name: "reviewer"})
	rv := runners["reviewer"]
	f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv"}, rv, "")
	f.EnsureHost()
	rv.setBusy(true) // reviewer is mid-turn: the runner must receive the text (it inserts it)
	f.HumanSay("@reviewer urgent-ish note")
	got := waitSubmitted(t, rv, 1)
	if !strings.Contains(got[0], "urgent-ish note") {
		t.Fatalf("busy agent must still receive the message via Submit: %q", got[0])
	}
	if !rv.Busy() {
		t.Fatal("busy state must be untouched by the wake")
	}
	// Direct (no Room) delivery is verbatim.
	f.Direct("dev", "run the tests")
	if got := waitSubmitted(t, runners["dev"], 1); got[0] != "run the tests" {
		t.Fatalf("Direct must be verbatim, got %q", got[0])
	}
}

func TestFleetRestoreAndUnavailable(t *testing.T) {
	dir := t.TempDir()
	roster := filepath.Join(dir, "agents.json")
	if err := PersistRoster(roster, []*Agent{
		{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true},
		{Name: "bad name", Role: "reviewer", Workspace: "/host/ws"},
		{Name: "reviewer", Role: "reviewer", Workspace: "/gone", Model: "glm-5.3", SessionID: "s-1"},
	}); err != nil {
		t.Fatal(err)
	}
	runners := map[string]*fakeRunner{}
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: fakeBuild(runners, map[string]bool{"/gone": true})})
	if err != nil {
		t.Fatal(err)
	}
	// Like startFleet: the process's own agent is registered live before the
	// restore; the roster's home entry must not build a second runtime for it.
	if err := f.Add(&Agent{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true, Status: StatusIdle}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	// The invalid record is reported, but it does not stop the restore.
	if err := f.Restore(); err == nil || !strings.Contains(err.Error(), "bad name") {
		t.Fatalf("Restore must report the record it could not add, got %v", err)
	}
	if f.Count() != 2 {
		t.Fatalf("Count = %d, want 2 (live home + reviewer)", f.Count())
	}
	if runners["dev"] != nil {
		t.Fatal("the home agent must not be rebuilt by the restore")
	}
	rv, _ := f.Agent("reviewer")
	if rv == nil || rv.Status != StatusUnavailable || !strings.Contains(rv.Reason, "/gone") || rv.Busy() {
		t.Fatalf("missing workspace must be unavailable: %+v", rv)
	}
	if rv.SessionID != "s-1" || rv.Model != "glm-5.3" {
		t.Fatalf("identity must be restored: %+v", rv)
	}
	// Nothing auto-runs on restore.
	for name, r := range runners {
		if len(r.texts()) != 0 {
			t.Fatalf("restore must not start turns (%s)", name)
		}
	}
	// The roster survives a round trip with the room agent added later.
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	loaded, _ := LoadRoster(roster)
	if len(loaded) != 3 || loaded[2].Role != RoleRoom {
		t.Fatalf("roster after EnsureHost = %+v", loaded)
	}
}

func TestFleetCloseSemantics(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "")
	f.Build(AgentSpec{Name: "reviewer"})
	rv := runners["reviewer"]
	f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv", SpawnedBy: "dev"}, rv, "")
	f.EnsureHost()
	if _, err := f.Close("dev", Human, true); err == nil {
		t.Fatal("the home agent cannot be closed")
	}
	// A busy non-spawner gets a Room question and pending=true.
	rv.setBusy(true)
	pending, err := f.Close("reviewer", "room", false)
	rv.mu.Lock()
	cancelled := rv.cancelled
	rv.mu.Unlock()
	if err != nil || !pending || cancelled {
		t.Fatalf("close by a non-spawner: pending=%v err=%v cancelled=%v", pending, err, cancelled)
	}
	if !strings.Contains(f.room.Messages()[len(f.room.Messages())-1].Text, "asks to close the working") {
		t.Fatal("the Room must carry the close question")
	}
	if _, ok := f.Agent("reviewer"); !ok {
		t.Fatal("a pending close must keep the agent")
	}
	// The spawner may close a busy agent (cancel + close).
	pending, err = f.Close("reviewer", "dev", false)
	if err != nil || pending {
		t.Fatalf("close by spawner: pending=%v err=%v", pending, err)
	}
	rv.mu.Lock()
	cancelled, closed := rv.cancelled, rv.closed
	rv.mu.Unlock()
	if !cancelled || !closed {
		t.Fatal("closing a busy agent must cancel and release its runtime")
	}
	if _, ok := f.Agent("reviewer"); ok {
		t.Fatal("closed agent must leave the roster")
	}
	loaded, _ := LoadRoster(f.rosterPath)
	for _, a := range loaded {
		if a.Name == "reviewer" {
			t.Fatal("closed agent must leave agents.json")
		}
	}
}

func TestFleetGuardRefusesIdleChatterAndResetsOnHuman(t *testing.T) {
	f, _, _ := newTestFleet(t, 3)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "")
	rv, _ := f.Build(AgentSpec{Name: "reviewer"})
	f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv"}, rv, "")
	for i := 0; i < 3; i++ {
		if _, err := f.Say("dev", "@reviewer ping"); err != nil {
			t.Fatalf("post %d refused: %v", i, err)
		}
	}
	if _, err := f.Say("dev", "@reviewer ping again"); err == nil || !strings.Contains(err.Error(), "guard") {
		t.Fatalf("idle ping-pong must be refused: %v", err)
	}
	if _, err := f.HumanSay("/continue"); err != nil {
		t.Fatal(err)
	}
	if f.Guard().Tripped() {
		t.Fatal("a human message must reset the guard")
	}
	if _, err := f.Say("dev", "@reviewer back to work"); err != nil {
		t.Fatalf("refused after reset: %v", err)
	}
	// Activity keeps the conversation going.
	for i := 0; i < 10; i++ {
		f.NoteActivity("edit_file")
		if _, err := f.Say("dev", "@reviewer working"); err != nil {
			t.Fatalf("productive post %d refused: %v", i, err)
		}
	}
	// Disabled guard never refuses.
	off, _, _ := newTestFleet(t, 0)
	h2, _ := off.Build(AgentSpec{Name: "dev"})
	off.Spawn(AgentSpec{Name: "dev", Workspace: "/w", Home: true}, h2, "")
	r2, _ := off.Build(AgentSpec{Name: "reviewer"})
	off.Spawn(AgentSpec{Name: "reviewer", Workspace: "/r"}, r2, "")
	for i := 0; i < 20; i++ {
		if _, err := off.Say("dev", "@reviewer talk"); err != nil {
			t.Fatalf("guard disabled but refused: %v", err)
		}
	}
}

func TestFleetStatusBadgesAndFail(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "")
	f.SetStatus("dev", true)
	a, _ := f.Agent("dev")
	if a.Status != StatusWorking {
		t.Fatalf("status = %s", a.Status)
	}
	f.SetUnread("dev", 2)
	f.SetApprovals("dev", 1)
	a, _ = f.Agent("dev")
	if a.Unread != 2 || a.Approvals != 1 {
		t.Fatalf("badges = %d/%d", a.Unread, a.Approvals)
	}
	f.Fail("dev", "boom")
	a, _ = f.Agent("dev")
	if a.Status != StatusFailed || a.Reason != "boom" {
		t.Fatalf("failed = %+v", a)
	}
	f.SetStatus("dev", false)
	a, _ = f.Agent("dev")
	if a.Status != StatusFailed {
		t.Fatal("a failed agent stays failed until a new prompt or close")
	}
}

// A join notice reads the workspace the way the human does: the host's
// FormatWorkspace hook ("." / "./.ggcode/worktrees/x") is applied, and
// without the hook the path prints as it is (UX journey 2026-12-29: the
// Room stream wrapped on absolute temp paths while the agents column next
// to it said "./.ggcode/worktrees/dev").
func TestFleetJoinNoticeFormatsWorkspace(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	var notices []string
	f.Notice = func(text string) { notices = append(notices, text) }
	f.FormatWorkspace = func(ws string) string { return "./" + filepath.Base(ws) }
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws/.ggcode/worktrees/dev"}, &fakeRunner{}, "m"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range notices {
		if strings.Contains(n, "dev joined: ./dev ·") {
			found = true
		}
		if strings.Contains(n, "/host/ws/.ggcode") {
			t.Fatalf("join notice prints the raw path: %q", n)
		}
	}
	if !found {
		t.Fatalf("no formatted join notice in %v", notices)
	}
	// Without the hook the path is printed as it is.
	f.FormatWorkspace = nil
	notices = nil
	if _, err := f.Spawn(AgentSpec{Name: "qa", Role: "tester", Workspace: "/host/ws/.ggcode/worktrees/qa"}, &fakeRunner{}, "m"); err != nil {
		t.Fatal(err)
	}
	joined := false
	for _, n := range notices {
		if strings.Contains(n, "qa joined: /host/ws/.ggcode/worktrees/qa ·") {
			joined = true
		}
	}
	if !joined {
		t.Fatalf("raw join notice missing in %v", notices)
	}
}

// The focus is the fleet's, not the WebUI/phone clients' sink's: without a
// sink (nobody connected) the shown panel's own stream must not count as
// unread (UX journey 2026-12-29: the home panel open, its badge growing).
func TestFleetFocusHoldsWithoutClientsAndStopsTheBadge(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws"}, &fakeRunner{}, "m"); err != nil {
		t.Fatal(err)
	}
	a, _ := f.Agent("dev")
	a.Ring = NewRing(64)
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "hidden"})
	if got := a.Unread; got != 1 {
		t.Fatalf("hidden output counts once, got %d", got)
	}
	if err := f.SetFocus("dev"); err != nil {
		t.Fatal(err)
	}
	if got := f.Focus(); got != "dev" {
		t.Fatalf("Focus without a sink: %q", got)
	}
	if got := a.Unread; got != 0 {
		t.Fatalf("looking at the agent reads it, unread %d", got)
	}
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "seen"})
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventToolResult})
	if got := a.Unread; got != 0 {
		t.Fatalf("output while the panel is shown is not unread, got %d", got)
	}
	if err := f.SetFocus(""); err != nil {
		t.Fatal(err)
	}
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "hidden again"})
	if got := a.Unread; got != 1 {
		t.Fatalf("back on the Room the badge counts again, got %d", got)
	}
	if err := f.SetFocus("nobody"); err == nil {
		t.Fatal("an unknown name must be refused")
	}
}

// TestFleetTranslateLocalizesNotices pins the Translate hook (owner question
// 2026-12-29: the fleet's notices were hardcoded Chinese): every fixed
// notice the human reads goes through it, and nil keeps the English keys.
func TestFleetTranslateLocalizesNotices(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	seen := map[string]bool{}
	f.Translate = func(s string) string {
		seen[s] = true
		return "«" + s + "»"
	}
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws/.ggcode/worktrees/dev"}, &fakeRunner{}, "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Close("dev", "human", true); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"%s joined: %s · %s", "%s left (by %s)"} {
		if !seen[key] {
			t.Errorf("notice %q never went through Translate", key)
		}
	}
	if n := countNotices(f, "«dev left (by human)»"); n != 1 {
		t.Fatalf("the translated close notice must reach the Room, got %d", n)
	}
	// nil keeps the English keys.
	f.Translate = nil
	if _, err := f.Spawn(AgentSpec{Name: "qa", Role: "tester", Workspace: "/host/ws/.ggcode/worktrees/qa"}, &fakeRunner{}, "m"); err != nil {
		t.Fatal(err)
	}
	if n := countNotices(f, "qa joined: "); n != 1 {
		t.Fatalf("without Translate the notice is the English key, got %d", n)
	}
}

// The add-agents picker joins several sessions at once; while the host's
// batch runs the per-agent "joined" rows are silenced (one summary card
// replaces them) and restored afterwards - other notices keep flowing.
func TestFleetJoinNoticesQuietDuringABatch(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	var notices []string
	f.Notice = func(text string) { notices = append(notices, text) }
	spawn := func(name string) {
		if _, err := f.Spawn(AgentSpec{Name: name, Role: "main", Workspace: "/ws/" + name}, &fakeRunner{}, "m"); err != nil {
			t.Fatal(err)
		}
	}
	spawn("a")
	if len(notices) != 1 || !strings.Contains(notices[0], "a joined") {
		t.Fatalf("outside a batch the join notice flows: %v", notices)
	}
	f.SetJoinNoticesQuiet(true)
	spawn("b")
	if len(notices) != 1 {
		t.Fatalf("a quiet batch must not post join rows: %v", notices)
	}
	f.Notice("room on")
	if len(notices) != 2 || notices[1] != "room on" {
		t.Fatalf("other notices must keep flowing during a batch: %v", notices)
	}
	f.SetJoinNoticesQuiet(false)
	spawn("c")
	if len(notices) != 3 || !strings.Contains(notices[2], "c joined") {
		t.Fatalf("after the batch the join notice returns: %v", notices)
	}
}

// A thinking model streams a reply as hundreds of reasoning chunks: a run of
// them is one item, the way the text chunks are (owner report 2026-12-29:
// "(unread 14)" after one reply - the badge counted LLM deltas).
func TestFleetUnreadCountsReasoningRunsAsOneItem(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws"}, &fakeRunner{}, "m"); err != nil {
		t.Fatal(err)
	}
	a, _ := f.Agent("dev")
	a.Ring = NewRing(64)
	for i := 0; i < 5; i++ {
		f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "think "})
	}
	for i := 0; i < 3; i++ {
		f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventText, Text: "answer "})
	}
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "t1", Name: "read_file", Arguments: []byte(`{"path":"a"}`)}})
	f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "t1", Name: "read_file"}, Result: "ok"})
	for i := 0; i < 2; i++ {
		f.RecordStream("dev", provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "more "})
	}
	// reasoning run + text run + tool call + result + a new reasoning run.
	if got := a.Unread; got != 5 {
		t.Fatalf("unread = %d, want 5 (one per run/item, not 12 chunks)", got)
	}
}

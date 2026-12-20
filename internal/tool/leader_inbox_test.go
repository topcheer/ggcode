package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func jsonInput(t *testing.T, v map[string]string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	return b
}

func newWiredPair(sessionID string) (*LeaderInboxStore, ReportToLeaderTool, LeaderInboxTool) {
	store := NewLeaderInboxStore()
	leader := LeaderInboxTool{Inbox: store, SessionID: func() string { return sessionID }, leader: true}
	// Worker instances are what clone-bearing worker toolsets hold
	// (Registry.Clone flips the role) - construct them directly here.
	worker := ReportToLeaderTool{Inbox: store, SessionID: func() string { return sessionID }, worker: true}
	return store, worker, leader
}

// TestLeaderInboxSessionIsolation is the core property: a worker of session
// A pushes; the leader of session B sees NOTHING; the leader of session A
// sees the message; the pull consumes (second drain is empty).
func TestLeaderInboxSessionIsolation(t *testing.T) {
	store, workerA, _ := newWiredPair("session-A")

	res, err := workerA.Execute(context.Background(), jsonInput(t, map[string]string{
		"message": "blocked on missing spec",
		"from":    "agent-1",
	}))
	if err != nil || res.IsError {
		t.Fatalf("worker A push failed: err=%v res=%+v", err, res)
	}

	// Cross-session read must see nothing.
	leaderB := LeaderInboxTool{Inbox: store, SessionID: func() string { return "session-B" }, leader: true}
	resB, err := leaderB.Execute(context.Background(), jsonInput(t, nil))
	if err != nil {
		t.Fatalf("leader B drain error: %v", err)
	}
	if resB.IsError {
		t.Fatalf("leader B drain must not error: %+v", resB)
	}
	if !strings.Contains(resB.Content, "No pending") {
		t.Fatalf("leader B must see zero messages, got: %s", resB.Content)
	}
	if got := store.Len("session-B"); got != 0 {
		t.Fatalf("session B queue must stay empty, got %d", got)
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("session A queue must hold the push, got %d", got)
	}

	// Same-session leader sees exactly the pushed message.
	leaderA := LeaderInboxTool{Inbox: store, SessionID: func() string { return "session-A" }, leader: true}
	resA, err := leaderA.Execute(context.Background(), jsonInput(t, nil))
	if err != nil || resA.IsError {
		t.Fatalf("leader A drain failed: err=%v res=%+v", err, resA)
	}
	if !strings.Contains(resA.Content, "blocked on missing spec") || !strings.Contains(resA.Content, "agent-1") {
		t.Fatalf("leader A must see worker A's report, got: %s", resA.Content)
	}

	// Read-on-consume: second drain is empty and the queue is gone.
	resA2, _ := leaderA.Execute(context.Background(), jsonInput(t, nil))
	if !strings.Contains(resA2.Content, "No pending") {
		t.Fatalf("drain must consume: second drain got: %s", resA2.Content)
	}
	if got := store.Len("session-A"); got != 0 {
		t.Fatalf("session A queue must be empty after drain, got %d", got)
	}
}

// TestReportToLeaderSessionKeyNeverCallerSupplied pins that the session key
// comes from the wired getter, never from tool input: a caller cannot spoof
// another session by adding a session field to the arguments.
func TestReportToLeaderSessionKeyNeverCallerSupplied(t *testing.T) {
	store, workerA, _ := newWiredPair("session-A")
	// Attempt to smuggle a different session id through the input.
	res, err := workerA.Execute(context.Background(), json.RawMessage(`{"message":"x","from":"tm-9","session":"session-Z"}`))
	if err != nil || res.IsError {
		t.Fatalf("push failed: err=%v res=%+v", err, res)
	}
	if store.Len("session-Z") != 0 {
		t.Fatalf("caller-supplied session key must be ignored")
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("report must land in the resolved session, got %d in session-A", got)
	}
}

// TestReportToLeaderRejectsLeaderInstance: the leader's own registered
// instance (not a clone) must error - the leader cannot report to itself.
func TestReportToLeaderRejectsLeaderInstance(t *testing.T) {
	store := NewLeaderInboxStore()
	// The instance registered on the leader's own registry: worker=false.
	leaderPush := ReportToLeaderTool{Inbox: store, SessionID: func() string { return "session-A" }}
	res, err := leaderPush.Execute(context.Background(), jsonInput(t, map[string]string{"message": "hi"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("leader instance must refuse to push, got: %+v", res)
	}
	if !strings.Contains(res.Content, "worker-only") {
		t.Fatalf("error must explain the role rule, got: %s", res.Content)
	}
}

// TestLeaderInboxRejectsWorkerClone: a worker clone must not be able to
// drain the leader's inbox.
func TestLeaderInboxRejectsWorkerClone(t *testing.T) {
	store, workerA, _ := newWiredPair("session-A")
	if _, err := workerA.Execute(context.Background(), jsonInput(t, map[string]string{"message": "m", "from": "tm-1"})); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	// The clone the swarm toolBuilder hands a teammate must refuse to drain.
	leader := LeaderInboxTool{Inbox: store, SessionID: func() string { return "session-A" }, leader: true}
	cloned := leader.Clone().(LeaderInboxTool)
	res, err := cloned.Execute(context.Background(), jsonInput(t, nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("worker clone must refuse to drain, got: %+v", res)
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("refused drain must not consume, queue len %d", got)
	}
}

// TestCloneFreezesSessionID: worker clones keep the session they were
// spawned in even after the leader's live getter rebinds to a new session.
func TestCloneFreezesSessionID(t *testing.T) {
	store := NewLeaderInboxStore()
	current := "session-A"
	leaderGetter := func() string { return current }
	push := ReportToLeaderTool{Inbox: store, SessionID: leaderGetter}
	cloned := push.Clone().(ReportToLeaderTool)

	// Leader rebinds (TUI session switch) AFTER the clone was handed out.
	current = "session-B"

	res, err := cloned.Execute(context.Background(), jsonInput(t, map[string]string{"message": "still session A", "from": "agent-7"}))
	if err != nil || res.IsError {
		t.Fatalf("clone push failed: err=%v res=%+v", err, res)
	}
	if got := store.Len("session-B"); got != 0 {
		t.Fatalf("clone must NOT report into the rebound session, got %d", got)
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("clone must report into its frozen session, got %d", got)
	}
}

// TestLeaderInboxQueueCap: a session whose leader never drains gets a
// deterministic rejection instead of unbounded growth.
func TestLeaderInboxQueueCap(t *testing.T) {
	_, workerA, _ := newWiredPair("session-A")
	for i := 0; i < maxLeaderInboxPerSession; i++ {
		if _, err := workerA.Execute(context.Background(), jsonInput(t, map[string]string{"message": "m"})); err != nil {
			t.Fatalf("push %d failed: %v", i, err)
		}
	}
	res, err := workerA.Execute(context.Background(), jsonInput(t, map[string]string{"message": "overflow"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "full") {
		t.Fatalf("cap overflow must error clearly, got: %+v", res)
	}
}

// TestDropSessionRemovesQueue: session-switch cleanup discards stale
// queues so the next session's leader can never inherit them.
func TestDropSessionRemovesQueue(t *testing.T) {
	store, workerA, _ := newWiredPair("session-A")
	if _, err := workerA.Execute(context.Background(), jsonInput(t, map[string]string{"message": "m", "from": "tm-3"})); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	store.DropSession("session-A")
	if got := store.Len("session-A"); got != 0 {
		t.Fatalf("dropped session queue must be empty, got %d", got)
	}
	leaderA := LeaderInboxTool{Inbox: store, SessionID: func() string { return "session-A" }, leader: true}
	res, _ := leaderA.Execute(context.Background(), jsonInput(t, nil))
	if !strings.Contains(res.Content, "No pending") {
		t.Fatalf("dropped session must drain nothing, got: %s", res.Content)
	}
}

// TestPushRejectsUnscopedSession: without a resolvable session id the push
// is rejected - session scoping is mandatory, never defaulted.
func TestPushRejectsUnscopedSession(t *testing.T) {
	store := NewLeaderInboxStore()
	push := ReportToLeaderTool{Inbox: store, SessionID: func() string { return "" }}
	res, err := push.Execute(context.Background(), jsonInput(t, map[string]string{"message": "m"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "session") {
		t.Fatalf("unscoped push must be rejected, got: %+v", res)
	}
}

// TestLeaderInboxRegistryCloneWiring pins the integration property the
// runtime relies on: after Registry.Clone() (how sub-agent/teammate
// toolsets are built), report_to_leader becomes worker-enabled and
// leader_inbox becomes worker-disabled.
func TestLeaderInboxRegistryCloneWiring(t *testing.T) {
	store, workerA, leader := newWiredPair("session-A")
	_ = workerA
	reg := NewRegistry()
	if err := reg.Register(leader); err != nil {
		t.Fatalf("register leader_inbox: %v", err)
	}
	if err := reg.Register(ReportToLeaderTool{Inbox: store, SessionID: func() string { return "session-A" }}); err != nil {
		t.Fatalf("register report_to_leader: %v", err)
	}

	clonedReg := reg.Clone()

	clonedPush, ok := clonedReg.Get("report_to_leader")
	if !ok {
		t.Fatalf("worker toolset must keep report_to_leader")
	}
	res, err := clonedPush.Execute(context.Background(), jsonInput(t, map[string]string{"message": "worker via clone", "from": "agent-2"}))
	if err != nil || res.IsError {
		t.Fatalf("cloned report_to_leader must work for workers: err=%v res=%+v", err, res)
	}

	clonedPull, ok := clonedReg.Get("leader_inbox")
	if !ok {
		t.Fatalf("worker toolset still contains leader_inbox (blocked lists remove it upstream); clone must still refuse")
	}
	res, err = clonedPull.Execute(context.Background(), jsonInput(t, nil))
	if err != nil || !res.IsError {
		t.Fatalf("cloned leader_inbox must refuse workers: err=%v res=%+v", err, res)
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("refused clone drain must not consume, queue len %d", got)
	}
}

// TestNewLeaderInboxToolExecutesOnLeader pins the constructor fix: a leader
// registered through NewLeaderInboxTool must be able to drain. The old
// zero-value registration left the identity flag false, so every call -
// including the leader's own - returned the "leader-only" error.
func TestNewLeaderInboxToolExecutesOnLeader(t *testing.T) {
	store := NewLeaderInboxStore()
	if _, err := store.Push("session-A", "agent-1", "subagent", "blocked", "need the spec"); err != nil {
		t.Fatalf("push: %v", err)
	}
	leader := NewLeaderInboxTool(store, func() string { return "session-A" })
	res, err := leader.Execute(context.Background(), jsonInput(t, map[string]string{"description": "drain"}))
	if err != nil {
		t.Fatalf("leader_inbox execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("leader_inbox refused its own leader instance: %+v", res)
	}
	if !strings.Contains(res.Content, "need the spec") {
		t.Fatalf("drain did not return the pending report: %s", res.Content)
	}
	if got := store.Len("session-A"); got != 0 {
		t.Fatalf("drain must consume (pull = ack), queue len %d", got)
	}
	// A worker clone of the constructor-built leader still refuses.
	clone := leader.Clone()
	res, err = clone.Execute(context.Background(), jsonInput(t, nil))
	if err != nil || !res.IsError {
		t.Fatalf("worker clone must refuse: err=%v res=%+v", err, res)
	}
}

// TestNewReportToLeaderToolIsLeaderInstance pins the push-half constructor:
// the registered leader instance refuses to report to itself, while its
// clone (the worker toolset) pushes into the shared store.
func TestNewReportToLeaderToolIsLeaderInstance(t *testing.T) {
	store := NewLeaderInboxStore()
	leaderSide := NewReportToLeaderTool(store, func() string { return "session-A" })
	res, err := leaderSide.Execute(context.Background(), jsonInput(t, map[string]string{"message": "self"}))
	if err != nil || !res.IsError {
		t.Fatalf("leader instance must refuse report_to_leader: err=%v res=%+v", err, res)
	}
	worker := leaderSide.Clone()
	res, err = worker.Execute(context.Background(), jsonInput(t, map[string]string{"message": "from worker", "from": "tm-1"}))
	if err != nil || res.IsError {
		t.Fatalf("worker clone push failed: err=%v res=%+v", err, res)
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("worker push must land in the shared store, len %d", got)
	}
}

// US3: Push is the wake edge. It is capacity-1 and non-blocking (a burst
// coalesces into one pending token) and Drain does not fabricate a wake.
func TestLeaderInboxPushSignalsWakeCoalesced(t *testing.T) {
	store := NewLeaderInboxStore()
	wake := store.WakeCh()
	select {
	case <-wake:
		t.Fatal("new store must not have a pending wake")
	default:
	}

	for i := 0; i < 3; i++ {
		if _, err := store.Push("session-A", "tm-1", "teammate", "", "report"); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	// Exactly one buffered token, however many pushes landed.
	select {
	case <-wake:
	default:
		t.Fatal("Push did not signal the wake channel")
	}
	select {
	case <-wake:
		t.Fatal("a burst must coalesce into one wake token")
	default:
	}

	if msgs := store.Drain("session-A"); len(msgs) != 3 {
		t.Fatalf("drain = %d messages, want 3", len(msgs))
	}
	select {
	case <-wake:
		t.Fatal("Drain must not fabricate a wake edge")
	default:
	}
}

// US3-5: cancel silences the wake without dropping reports; the next
// submission's ArmWake re-enables it.
func TestLeaderInboxSilenceAndArmWake(t *testing.T) {
	store := NewLeaderInboxStore()
	wake := store.WakeCh()

	store.SilenceWake()
	if _, err := store.Push("session-A", "tm-1", "teammate", "", "during cancel"); err != nil {
		t.Fatalf("push while silenced: %v", err)
	}
	select {
	case <-wake:
		t.Fatal("a silenced store must not signal the wake")
	default:
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("silenced push must still enqueue, len = %d", got)
	}

	store.ArmWake()
	if _, err := store.Push("session-A", "tm-1", "teammate", "", "after arm"); err != nil {
		t.Fatalf("push after arm: %v", err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("ArmWake did not re-enable the wake signal")
	}
	if got := store.Len("session-A"); got != 2 {
		t.Fatalf("reports before and after arm must both be queued, len = %d", got)
	}
}

// ConsumeWake clears a pending edge without touching queued reports.
func TestLeaderInboxConsumeWakeKeepsQueue(t *testing.T) {
	store := NewLeaderInboxStore()
	if _, err := store.Push("session-A", "tm-1", "teammate", "", "queued"); err != nil {
		t.Fatalf("push: %v", err)
	}
	store.ConsumeWake()
	select {
	case <-store.WakeCh():
		t.Fatal("ConsumeWake left a pending edge")
	default:
	}
	if got := store.Len("session-A"); got != 1 {
		t.Fatalf("ConsumeWake must not drop reports, len = %d", got)
	}
}

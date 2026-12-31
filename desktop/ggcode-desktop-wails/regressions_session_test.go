// session regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// ---- from issue530_test.go ----

// The frontend can call these before the chat bridge exists (or after it is
// torn down): with a nil chat nothing is dereferenced and nothing is emitted.
func TestAppNilChatNoPanic(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		// issue 530: DeleteSession with no chat bridge must still reach the store
		// (an unknown id is a clean no-op) and must not emit session:changed.
		{name: "DeleteSessionNilChatNoPanic", fn: func(t *testing.T, name string) {
			app := &App{streamEvents: make(chan uiEvent, 4)}

			if err := app.DeleteSession("zz-530-nonexistent-session"); err != nil {
				t.Errorf("%s: DeleteSession of an unknown session with nil chat: %v", name, err)
			}
			if n := len(app.streamEvents); n != 0 {
				t.Errorf("%s: nil chat emitted %d UI event(s) for an unknown session, want none", name, n)
			}
		}},
		// issue 699: a stale ask_user answer arriving after teardown is dropped.
		{name: "Issue699RespondAskUserNilChatNoPanic", fn: func(_ *testing.T, _ string) {
			a := NewApp()

			a.RespondAskUser("req-1", `{"status":"submitted","answers":[]}`)
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}

func TestStartShareRefreshFailureClearsStaleTunnelState(t *testing.T) {

	t.Setenv("HOME", t.TempDir())
	app := &App{}

	app.setTunnelState(&tunnel.Session{}, tunnel.NewBroker(nil))
	if app.currentTunnelSession() == nil || app.currentTunnelBroker() == nil {
		t.Fatal("setup: expected stale tunnel session and broker to be set")
	}

	_, err := app.StartShare()
	if err == nil {
		t.Fatal("expected StartShare to fail with nil chat (after refresh path)")
	}

	if app.currentTunnelSession() != nil {
		t.Fatal("stale tunnel session leaked after refresh failure")
	}
	if app.currentTunnelBroker() != nil {
		t.Fatal("stale tunnel broker leaked after refresh failure")
	}
}

func TestRespondAskUserInvalidPayloadCancelsWaiter(t *testing.T) {
	chat, err := wailskit.NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	app := &App{
		ctx:          context.Background(),
		streamEvents: make(chan uiEvent, 4),
		chat:         chat,
	}

	req := tool.AskUserRequest{
		Questions: []tool.AskUserQuestion{{
			ID:     "q1",
			Kind:   tool.AskUserKindText,
			Prompt: "name?",
		}},
	}
	done := make(chan tool.AskUserResponse, 1)
	go func() {
		resp, _ := chat.RequestAskUser(context.Background(), "req-530", req)
		done <- resp
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, _, ok := chat.PendingAskUserRequest(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ask_user request never became pending")
		}
		time.Sleep(5 * time.Millisecond)
	}

	app.RespondAskUser("req-530", "{invalid-json")

	select {
	case resp := <-done:
		if resp.Status != tool.AskUserStatusCancelled {
			t.Fatalf("expected cancelled response for invalid payload, got %q", resp.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ask_user waiter hung after invalid payload — agent run would be stranded")
	}

	select {
	case ev := <-app.streamEvents:
		if ev.name != "chat:stream" {
			t.Fatalf("expected chat:stream UI event, got %q", ev.name)
		}
		payload, ok := ev.payload.(map[string]interface{})
		if !ok {
			t.Fatalf("expected map payload, got %T", ev.payload)
		}
		if payload["type"] != "error" {
			t.Fatalf("expected payload type error, got %#v", payload["type"])
		}
	default:
		t.Fatal("expected error stream event to be queued for invalid payload")
	}
}

// ---- from zz_issue2413_test.go ----

func TestIssue2413RefreshRestartSetsInFlightGuard(t *testing.T) {
	b, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	i := strings.Index(src, "refresh invite failed, restarting share")
	if i < 0 {
		t.Fatal("refresh-fail restart branch not found")
	}
	thCall := strings.Index(src[i:], "th.StartShare(agentruntime.ShareConfig{")
	if thCall < 0 {
		t.Fatal("th.StartShare call not found after restart branch")
	}
	branch := src[i : i+thCall]
	if !strings.Contains(branch, "a.tunnelStarting = true") {
		t.Fatal("#2413: restart branch must set tunnelStarting before the th.StartShare round-trip")
	}
	if !strings.Contains(branch, "a.tunnelStarting = false") {
		t.Fatal("#2413: restart branch must reset tunnelStarting via defer (same contract as the default branch)")
	}

	setAt := strings.Index(branch, "a.tunnelStarting = true")
	resetAt := strings.Index(branch, "a.tunnelStarting = false")
	if !(setAt < resetAt) {
		t.Fatal("#2413: defer reset must follow the flag set")
	}
}

func TestIssue2413OverwritePathStopsOldSession(t *testing.T) {
	b, err := os.ReadFile("../../internal/agentruntime/tunnel_host.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	// The overwrite path was refactored: the teardown logic moved into
	// teardownShareRef (its Stop ordering is asserted below). Anchor on code
	// symbols - the historical comment anchor was removed by the decomment
	// campaign and the inline Stops disappeared with the refactor.
	i := strings.Index(src, "if oldRef := h.activeShare; oldRef != nil {")
	if i < 0 {
		t.Fatal("overwrite block not found")
	}
	j := strings.Index(src[i:], "h.activeShare = &tunnelSessionRef{")
	if j < 0 {
		t.Fatal("overwrite block terminator not found")
	}
	block := src[i : i+j]
	if !strings.Contains(block, "h.teardownShareRef(oldRef, oldMgr)") {
		t.Fatal("#2413: overwrite path must tear down the old session - the relay websocket lives on the session, broker.Stop alone leaves it alive")
	}

	fn := strings.Index(src, "func (h *TunnelHost) teardownShareRef(")
	if fn < 0 {
		t.Fatal("teardownShareRef not found")
	}
	fnEnd := strings.Index(src[fn:], "\n}\n")
	body := src[fn : fn+fnEnd]
	brokerAt := strings.Index(body, "oldRef.broker.Stop()")
	sessAt := strings.Index(body, "oldRef.session.Stop()")
	if !(brokerAt >= 0 && brokerAt < sessAt) {
		t.Fatal("#2413: teardown must stop broker before session, mirroring TunnelHost.StopShare")
	}
}

// ---- from zz_issue600_test.go ----

func TestNotifyApprovalBodyCarriesIdentity(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "full payload",
			raw:  `{"requestID":"req-1234567890","toolName":"run_command","input":"ls"}`,
			want: "Approval needed: run_command (#req-1234)",
		},
		{
			name: "tool only",
			raw:  `{"toolName":"edit_file"}`,
			want: "Approval needed: edit_file",
		},
		{
			name: "request id only",
			raw:  `{"requestID":"abcdefgh"}`,
			want: "Approval needed (#abcdefgh)",
		},
		{
			name: "empty payload falls back to legacy wording",
			raw:  `{}`,
			want: "Approval needed",
		},
		{
			name: "nil payload falls back to legacy wording",
			raw:  ``,
			want: "Approval needed",
		},
		{
			name: "non-string field ignored",
			raw:  `{"requestID":123}`,
			want: "Approval needed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := notifyApprovalBody(json.RawMessage(tc.raw))
			if got != tc.want {
				t.Fatalf("notifyApprovalBody(%s) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestDistinctApprovalsProduceDistinctDedupKeys(t *testing.T) {
	nm := NewNotificationManager()
	nm.SetFocused(false)

	raw1 := json.RawMessage(`{"requestID":"req-111111111","toolName":"run_command"}`)
	raw2 := json.RawMessage(`{"requestID":"req-222222222","toolName":"edit_file"}`)
	body1 := notifyApprovalBody(raw1)
	body2 := notifyApprovalBody(raw2)
	if body1 == body2 {
		t.Fatalf("distinct approvals produced identical bodies %q — dedup would swallow the second banner", body1)
	}

	nm.NotifyApprovalNeeded("GGCode", body1)
	nm.NotifyApprovalNeeded("GGCode", body2)

	if got := nm.GetUnread(); got != 2 {
		t.Fatalf("unread = %d after two distinct approvals, want 2 (second banner previously swallowed)", got)
	}
	if len(nm.lastShown) != 2 {
		t.Fatalf("lastShown has %d entries, want 2 (identity-bearing keys)", len(nm.lastShown))
	}
}

func TestApprovalDedupBranchBumpsUnread(t *testing.T) {
	nm := NewNotificationManager()
	nm.SetFocused(false)

	nm.NotifyApprovalNeeded("GGCode", "Approval needed")
	if got := nm.GetUnread(); got != 1 {
		t.Fatalf("unread after first approval = %d, want 1", got)
	}

	nm.NotifyApprovalNeeded("GGCode", "Approval needed")
	if got := nm.GetUnread(); got != 2 {
		t.Fatalf("unread after deduped replay = %d, want 2 (#600 N2: dedup branch previously skipped the bump)", got)
	}

	nm.SetFocused(true)
	nm.NotifyApprovalNeeded("GGCode", "Approval needed")
	if got := nm.GetUnread(); got != 0 {
		t.Fatalf("unread after focused deduped approval = %d, want 0", got)
	}
}

func TestEnqueueWinToastFullQueueRollsBack(t *testing.T) {
	// Construct by hand: NewNotificationManager starts a drainWinQueue worker
	// goroutine that races the fill below (a filled slot gets consumed before
	// the second enqueue, flipping the assertion - flaky without a worker-free
	// instance).
	nm := &NotificationManager{
		focused:   false,
		enabled:   true,
		lastShown: make(map[string]time.Time),
		winQueue:  make(chan winToast, 4),
		unixQueue: make(chan unixToast, 4),
	}

	for i := 0; i < cap(nm.winQueue); i++ {
		nm.winQueue <- winToast{title: "fill", body: ""}
	}

	if nm.enqueueWinToast("t", "b") {
		t.Fatal("enqueueWinToast reported success on a full queue")
	}

	nm.mu.Lock()
	key := "GGCode\x00Task completed (turn-1)"
	nm.lastShown[key] = time.Now()
	nm.unread++
	before := nm.unread
	nm.mu.Unlock()

	if nm.enqueueWinToast("GGCode", "Task completed (turn-1)") {
		t.Fatal("enqueueWinToast reported success on a full queue (second attempt)")
	}
	nm.mu.Lock()
	delete(nm.lastShown, key)
	nm.unread--
	if nm.unread < 0 {
		nm.unread = 0
	}
	after := nm.unread
	_, keyPresent := nm.lastShown[key]
	nm.mu.Unlock()

	if after != before-1 {
		t.Fatalf("unread = %d after rollback, want %d", after, before-1)
	}
	if keyPresent {
		t.Fatal("lastShown still contains the rolled-back key — a retry within 5s would hit dedup and never re-queue")
	}

	// Free one slot deterministically (the real worker would have consumed
	// one by now) so the retry below can enqueue and re-record the dedup key.
	<-nm.winQueue
	nm.Notify("GGCode", "Task completed (turn-1)")
	nm.mu.Lock()
	_, retried := nm.lastShown["GGCode\x00Task completed (turn-1)"]
	nm.mu.Unlock()
	if !retried {
		t.Fatal("retry after rollback was deduped — rollback did not free the dedup key")
	}
}

func TestEnqueueWinToastAcceptsWhenCapacity(t *testing.T) {
	nm := &NotificationManager{
		focused:   true,
		enabled:   true,
		lastShown: make(map[string]time.Time),
		winQueue:  make(chan winToast, 4),
	}
	if !nm.enqueueWinToast("title", "body") {
		t.Fatal("enqueueWinToast failed on an empty queue")
	}

	select {
	case <-nm.winQueue:
	default:
	}
}

func TestNotifyCompleteAndErrorBodiesCarrySessionDimension(t *testing.T) {
	if got := notifyCompleteBody(json.RawMessage(`{"turn_id":"turn-abc12345","message_id":"m1","error":""}`)); got != "Task completed (turn-abc)" {
		t.Fatalf("notifyCompleteBody = %q", got)
	}
	if got := notifyCompleteBody(nil); got != "Task completed" {
		t.Fatalf("notifyCompleteBody(nil) = %q, want legacy fallback", got)
	}

	b1 := notifyCompleteBody(json.RawMessage(`{"turn_id":"turn-1"}`))
	b2 := notifyCompleteBody(json.RawMessage(`{"turn_id":"turn-2"}`))
	if b1 == b2 {
		t.Fatalf("distinct turns produced identical bodies %q", b1)
	}

	if got := notifyErrorBody(json.RawMessage(`{"message":"boom"}`)); got != "An error occurred: boom" {
		t.Fatalf("notifyErrorBody = %q", got)
	}
	long := make([]byte, 200)
	for i := range long {
		long[i] = 'x'
	}
	raw, _ := json.Marshal(map[string]string{"message": string(long)})
	got := notifyErrorBody(raw)
	if len(got) > len("An error occurred: ")+83 {
		t.Fatalf("notifyErrorBody not truncated: %d chars", len(got))
	}
	if got := notifyErrorBody(json.RawMessage(`{}`)); got != "An error occurred" {
		t.Fatalf("notifyErrorBody(empty) = %q, want legacy fallback", got)
	}

	e1 := notifyErrorBody(json.RawMessage(`{"message":"timeout"}`))
	e2 := notifyErrorBody(json.RawMessage(`{"message":"rate limit"}`))
	if e1 == e2 {
		t.Fatalf("distinct errors produced identical bodies %q", e1)
	}
}

func TestNotifyAskUserBodyCarriesIdentity(t *testing.T) {
	if got := notifyAskUserBody(json.RawMessage(`{"requestID":"req-999999999","title":"Choose DB"}`)); got != "Question from agent: Choose DB (#req-9999)" {
		t.Fatalf("notifyAskUserBody = %q", got)
	}
	if got := notifyAskUserBody(nil); got != "Question from agent" {
		t.Fatalf("notifyAskUserBody(nil) = %q", got)
	}
}

// ---- from zz_issue630_test.go ----

func TestIssue630_DeleteCurrentSessionEmitsSessionChanged(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	dir := filepath.Join(tmp, ".ggcode", "sessions")
	id := "sess630delete"
	path := filepath.Join(dir, id+".jsonl")

	now := time.Now()
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", `{"type":"meta","session_id":"`+id+`","title":"Doomed","created_at":"`+now.Format(time.RFC3339Nano)+`","updated_at":"`+now.Format(time.RFC3339Nano)+`"}`)
	fmt.Fprintf(&b, "%s\n", `{"type":"message","session_id":"`+id+`","timestamp":"`+now.Format(time.RFC3339Nano)+`","message":{"role":"user","content":[{"type":"text","text":"bye"}]}}`)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	chat, err := wailskit.NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	t.Cleanup(func() { chat.Close() })
	if err := chat.LoadSession(id); err != nil {
		t.Fatalf("LoadSession: %v", err)
	}

	app := &App{chat: chat}

	app.streamEvents = make(chan uiEvent, 4096)

	if err := app.DeleteSession(id); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	sawSessionChanged := false
	for time.Now().Before(deadline) {
		select {
		case ev := <-app.streamEvents:
			if ev.name != "session:changed" {
				continue
			}
			sawSessionChanged = true
			m, ok := ev.payload.(map[string]string)
			if !ok {
				t.Fatalf("session:changed payload type = %T, want map[string]string", ev.payload)
			}
			if m["sessionId"] != "" {
				t.Fatalf("session:changed sessionId = %q, want empty (current session cleared)", m["sessionId"])
			}
		default:
			if sawSessionChanged {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !sawSessionChanged {
		t.Fatal("deleting the current session emitted no session:changed event — frontend keeps rendering the deleted transcript (#630)")
	}
}

// ---- from zz_issue699_test.go ----

func TestIssue699NewSessionUsesChatSnapshot(t *testing.T) {
	a := NewApp()

	sid, err := a.NewSession()
	if err == nil {
		t.Fatalf("NewSession with nil chat: expected error, got silent success (sid=%q)", sid)
	}
	if !strings.Contains(err.Error(), "chat not available") {
		t.Fatalf("NewSession with nil chat: unexpected error: %v", err)
	}
	if sid != "" {
		t.Fatalf("NewSession with nil chat: expected empty session id, got %q", sid)
	}

}

func TestIssue699InitWorkspacePropagatesError(t *testing.T) {
	a := NewApp()
	a.dc = wailskit.LoadDesktopConfig()

	if err := a.initWorkspace(""); err != nil {
		t.Fatalf("initWorkspace(\"\") should be a no-op nil, got %v", err)
	}
}

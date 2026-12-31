// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// ---- from issue_1233_1239_test.go ----

type recordingBridge1236 struct {
	mu    sync.Mutex
	count int
	last  InboundMessage
}

func TestSlackSendInteractiveRetriesRateLimitedBody(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			_, _ = io.WriteString(w, `{"ok":false,"error":"ratelimited"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"ts":"1700000000.000999"}`)
	}))
	defer srv.Close()

	a := &slackAdapter{
		name:       "slack",
		httpClient: srv.Client(),
		apiBase:    srv.URL,
		connected:  true,
		botToken:   "xoxb-test",
	}
	ts, err := a.SendInteractive(context.Background(), ChannelBinding{ChannelID: "ch-1"}, InteractiveMessage{
		ID:   "q1",
		Text: "approve?",
		Buttons: []InteractiveButton{
			{Label: "Yes", Value: "y"},
			{Label: "No", Value: "n"},
		},
	})
	if err != nil {
		t.Fatalf("SendInteractive must survive a 200-body ratelimited response: %v", err)
	}
	if ts != "1700000000.000999" {
		t.Fatalf("unexpected ts: %q", ts)
	}
	if requests != 2 {
		t.Fatalf("expected exactly 2 requests (1 rate-limited + 1 success), got %d", requests)
	}
}

func TestSignalTriggerTypingGroupRecipientForm(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	a := &signalAdapter{
		baseURL:   srv.URL,
		account:   "+15550001111",
		conn:      srv.Client(),
		connected: true,
	}
	if err := a.TriggerTyping(context.Background(), ChannelBinding{ChannelID: "group:abc123"}); err != nil {
		t.Fatalf("TriggerTyping: %v", err)
	}
	if body == nil {
		t.Fatal("no typing request captured")
	}
	if _, has := body["groupId"]; has {
		t.Fatal("#1239: groupId field does not exist in the typing API and must not be sent")
	}
	recipient, _ := body["recipient"].(string)

	want := "group." + base64.StdEncoding.EncodeToString([]byte("abc123"))
	if recipient != want {
		t.Fatalf("recipient = %q, want %q", recipient, want)
	}
}

func TestSlackSkipsOwnBotFileShareLoopback(t *testing.T) {
	a, bridge := newSlackSelfFilterAdapter1236(t)

	a.handleMessage(context.Background(), map[string]any{
		"channel": "ch-1",
		"ts":      "1700000000.000100",
		"subtype": "file_share",
		"bot_id":  "B-me",
		"text":    "here is your image",
	})
	if bridge.count != 0 {
		t.Fatalf("own bot file_share must be dropped, got %d inbound", bridge.count)
	}

	a.handleMessage(context.Background(), map[string]any{
		"channel": "ch-1",
		"ts":      "1700000000.000200",
		"user":    "U-other",
		"text":    "hello agent",
	})
	if bridge.count != 1 || bridge.last.Text != "hello agent" {
		t.Fatalf("user message must reach the bridge once, got %d msgs, last=%+v", bridge.count, bridge.last)
	}

	a.handleMessage(context.Background(), map[string]any{
		"channel": "ch-1",
		"ts":      "1700000000.000300",
		"bot_id":  "B-other",
		"text":    "from another bot",
	})
	if bridge.count != 2 {
		t.Fatalf("foreign bot message must not be filtered by our bot_id, got %d", bridge.count)
	}
}

func (r *recordingBridge1236) SubmitInboundMessage(_ context.Context, msg InboundMessage) error {
	r.mu.Lock()
	r.count++
	r.last = msg
	r.mu.Unlock()
	return nil
}

func newSlackSelfFilterAdapter1236(t *testing.T) (*slackAdapter, *recordingBridge1236) {
	t.Helper()
	bridge := &recordingBridge1236{}
	m := NewManager()
	m.bridge = bridge
	m.bindingStore = mustTestBindingStore(t)
	m.BindSession(SessionBinding{Workspace: "/tmp/ws-1236", SessionID: "sess-1"})
	m.currentBindings["slack"] = &ChannelBinding{Workspace: "/tmp/ws-1236", Adapter: "slack", ChannelID: "ch-1"}
	return &slackAdapter{
		name:      "slack",
		manager:   m,
		botUserID: "U-me",
		botID:     "B-me",
		seen:      map[string]time.Time{},
	}, bridge
}

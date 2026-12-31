// token regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

// ---- from zz_issue2959_test.go ----

func TestIssue2959ShutdownEndpointCancelsContext(t *testing.T) {
	s := newHTTPServer(&dummyAdapter{})
	portFile := filepath.Join(t.TempDir(), "port")
	ctx, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	s.start(ctx, "127.0.0.1:0", portFile)

	raw, err := os.ReadFile(portFile)
	if err != nil || len(strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)) != 2 {
		t.Fatalf("#2959: port file must carry addr+token, got err=%v content=%q", err, string(raw))
	}
	parts := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)
	addr, token := parts[0], strings.TrimSpace(parts[1])

	client := util.NewInsecureAwareClient(5 * time.Second)
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/shutdown", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("#2959: POST /shutdown: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("#2959: status = %d, want 200", resp.StatusCode)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		probe, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/shutdown", nil)
		probe.Header.Set("Authorization", "Bearer "+token)
		if _, err := client.Do(probe); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("#2959: listener still serving 3s after shutdown POST - cancel was a no-op")
}

func TestIssue2959WrongTokenDoesNotStop(t *testing.T) {
	s := newHTTPServer(&dummyAdapter{})
	portFile := filepath.Join(t.TempDir(), "port")
	ctx, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	s.start(ctx, "127.0.0.1:0", portFile)

	raw, _ := os.ReadFile(portFile)
	parts := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)
	addr := parts[0]

	client := util.NewInsecureAwareClient(5 * time.Second)
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/shutdown", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("#2959: probe POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("#2959: wrong token status = %d, want 401", resp.StatusCode)
	}

	probe, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/shutdown", nil)
	probe.Header.Set("Authorization", "Bearer wrong-token")
	if resp2, err := client.Do(probe); err != nil || resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("#2959: server must keep serving after a rejected shutdown (err=%v)", err)
	} else {
		resp2.Body.Close()
	}
}

// ---- from zz_issue955_test.go ----

func newFeishu955Adapter(mgr *Manager, token string) *feishuAdapter {
	return &feishuAdapter{
		name:        "feishu",
		manager:     mgr,
		verifyToken: token,
		seenEvents:  make(map[string]time.Time),
		seenNonces:  make(map[string]time.Time),
	}
}

func TestFeishuCardActionParsesNestedEventFields(t *testing.T) {
	mgr := NewManager()
	got := make(chan InteractiveCallback, 1)
	mgr.SetInteractiveCallback(func(cb InteractiveCallback) {
		select {
		case got <- cb:
		default:
		}
	})
	a := newFeishu955Adapter(mgr, "")

	a.handleCardAction(t.Context(), map[string]any{
		"event": map[string]any{
			"operator": map[string]any{"open_id": "ou_955"},
			"action":   map[string]any{"value": map[string]any{"choice": "2"}, "tag": "button"},
			"context": map[string]any{
				"open_message_id": "om_955",
				"open_chat_id":    "oc_955",
			},
		},
	})

	select {
	case cb := <-got:
		if cb.Envelope.MessageID != "om_955" {
			t.Errorf("MessageID = %q, want om_955", cb.Envelope.MessageID)
		}
		if len(cb.Values) != 1 || cb.Values[0] != "2" {
			t.Errorf("Values = %v, want [2]", cb.Values)
		}
		if cb.Envelope.SenderID != "ou_955" {
			t.Errorf("SenderID = %q, want ou_955", cb.Envelope.SenderID)
		}
		if cb.Envelope.ChannelID != "oc_955" {
			t.Errorf("ChannelID = %q, want oc_955", cb.Envelope.ChannelID)
		}
		if cb.Envelope.Platform != PlatformFeishu {
			t.Errorf("Platform = %q, want %q", cb.Envelope.Platform, PlatformFeishu)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("card action callback not delivered — parsing dropped it (#955)")
	}
}

func TestFeishuCardActionToleratesTopLevelFallback(t *testing.T) {
	mgr := NewManager()
	got := make(chan InteractiveCallback, 1)
	mgr.SetInteractiveCallback(func(cb InteractiveCallback) {
		select {
		case got <- cb:
		default:
		}
	})
	a := newFeishu955Adapter(mgr, "")

	a.handleCardAction(t.Context(), map[string]any{
		"action":   map[string]any{"value": map[string]any{"choice": "1"}},
		"operator": map[string]any{"open_id": "ou_top"},
		"context":  map[string]any{"open_message_id": "om_top"},
	})

	select {
	case cb := <-got:
		if cb.Envelope.MessageID != "om_top" || cb.Envelope.SenderID != "ou_top" {
			t.Errorf("fallback parse: MessageID=%q SenderID=%q", cb.Envelope.MessageID, cb.Envelope.SenderID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("top-level fallback card action not delivered")
	}
}

func TestFeishuWebhookVerificationTokenEnforced(t *testing.T) {
	mgr := NewManager()
	calls := make(chan InteractiveCallback, 4)
	mgr.SetInteractiveCallback(func(cb InteractiveCallback) {
		select {
		case calls <- cb:
		default:
		}
	})
	a := newFeishu955Adapter(mgr, "tok-955")

	body := map[string]any{
		"header": map[string]any{
			"event_type": "card.action.trigger",
			"event_id":   "evt-token-1",
			"token":      "WRONG-TOKEN",
		},
		"event": map[string]any{
			"operator": map[string]any{"open_id": "ou_1"},
			"action":   map[string]any{"value": map[string]any{"choice": "1"}},
			"context":  map[string]any{"open_message_id": "om_1"},
		},
	}
	raw, _ := json.Marshal(body)

	rec := httptest.NewRecorder()
	a.handleWebhook(rec, httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(raw)))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	body["header"].(map[string]any)["token"] = "tok-955"
	body["header"].(map[string]any)["event_id"] = "evt-token-2"
	raw, _ = json.Marshal(body)
	rec = httptest.NewRecorder()
	a.handleWebhook(rec, httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("correct token: status = %d, want 200", rec.Code)
	}
	select {
	case cb := <-calls:
		if cb.Envelope.MessageID != "om_1" {
			t.Errorf("MessageID = %q, want om_1", cb.Envelope.MessageID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("card callback not dispatched after token verification")
	}

	a2 := newFeishu955Adapter(mgr, "")
	body["header"].(map[string]any)["event_id"] = "evt-token-3"
	raw, _ = json.Marshal(body)
	rec = httptest.NewRecorder()
	a2.handleWebhook(rec, httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Errorf("no verifyToken configured: status = %d, want 200", rec.Code)
	}
}

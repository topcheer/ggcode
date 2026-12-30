// send regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/config"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/event"
)

// ---- from wechat_adapter_issue973_test.go ----

type stubInboundBridge struct {
	mu        sync.Mutex
	messages  []InboundMessage
	submitErr error
}

func TestWechatSeenMessageID_ZeroIDPasses(t *testing.T) {
	a, _ := newWechatAdapter("wc", config.IMConfig{}, config.IMAdapterConfig{}, nil)
	for i := 0; i < 3; i++ {
		if a.seenMessageID(0) {
			t.Fatal("zero ID must never be treated as duplicate")
		}
	}
}

func TestWechatSeenMessageID_CapacityBounded(t *testing.T) {
	a, _ := newWechatAdapter("wc", config.IMConfig{}, config.IMAdapterConfig{}, nil)
	for i := 1; i <= wechatSeenMsgCapacity*3; i++ {
		a.seenMessageID(int64(i))
	}
	a.mu.RLock()
	size := len(a.seen)
	a.mu.RUnlock()
	if size > wechatSeenMsgCapacity {
		t.Fatalf("dedup map grew past capacity: %d > %d", size, wechatSeenMsgCapacity)
	}
}

func newWechatTestAdapter(t *testing.T, mgr *Manager, handler http.HandlerFunc) (*WechatAdapter, *[]ilinkSendMessageRequest) {
	t.Helper()
	var mu sync.Mutex
	sent := []ilinkSendMessageRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler != nil {
			handler(w, r)
			return
		}
		var body ilinkSendMessageRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		sent = append(sent, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"ret":0}`)
	}))
	t.Cleanup(srv.Close)
	a, err := newWechatAdapter("wc", config.IMConfig{}, config.IMAdapterConfig{
		Extra: map[string]any{
			"base_url":  srv.URL,
			"bot_token": "test-token",
		},
	}, mgr)
	if err != nil {
		t.Fatalf("newWechatAdapter: %v", err)
	}
	return a, &sent
}

func wechatInboundMsg(fromUserID, text, contextToken string, messageID int64) ilinkMessage {
	return ilinkMessage{
		MessageID:    messageID,
		FromUserID:   fromUserID,
		ToUserID:     "bot",
		MessageType:  ilinkMsgTypeUser,
		ContextToken: contextToken,
		ItemList:     []ilinkItem{{Type: ilinkItemText, TextItem: &ilinkTextItem{Text: text}}},
	}
}

func TestWechatSendTextToUser_EmptyTokenReturnsError(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)
	a.mu.Lock()
	a.botToken = ""
	a.mu.Unlock()

	err := a.sendTextToUser(context.Background(), "user-1", "hi", "tok")
	if err == nil {
		t.Fatal("expected error for empty bot_token, got nil")
	}
	if !strings.Contains(err.Error(), "no bot_token") {
		t.Errorf("error should mention no bot_token, got: %v", err)
	}
}

func TestWechatSendTextToUser_EmptyContentReturnsError(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	err := a.sendTextToUser(context.Background(), "user-1", "   ", "tok")
	if err == nil {
		t.Fatal("expected error for empty content, got nil")
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Errorf("error should mention empty, got: %v", err)
	}
}

func TestWechatSend_StaleContextTokenFails(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	err := a.Send(context.Background(), ChannelBinding{
		ChannelID:             "user-1",
		ContextToken:          "stale",
		ContextTokenUpdatedAt: time.Now().Add(-25 * time.Hour),
	}, OutboundEvent{Kind: OutboundEventText, Text: "hi"})
	if err == nil {
		t.Fatal("expected error for stale context_token")
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Errorf("error should mention expiry, got: %v", err)
	}
}

func TestWechatSend_FreshOrUnknownAgeTokenPasses(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	for name, updated := range map[string]time.Time{
		"fresh":  time.Now(),
		"legacy": {},
	} {
		err := a.Send(context.Background(), ChannelBinding{
			ChannelID:             "user-1",
			ContextToken:          "tok",
			ContextTokenUpdatedAt: updated,
		}, OutboundEvent{Kind: OutboundEventText, Text: "hi"})
		if err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
	}
}

func newWechatTestManager(t *testing.T, channelID string) (*Manager, *stubInboundBridge) {
	t.Helper()
	mgr := NewManager()
	bridge := &stubInboundBridge{}
	mgr.SetBridge(bridge)
	store, err := NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatalf("NewJSONFileBindingStore: %v", err)
	}
	mgr.SetBindingStore(store)
	mgr.BindSession(SessionBinding{Workspace: "/ws"})
	mgr.currentBindings["wc"] = &ChannelBinding{
		Workspace: "/ws",
		Platform:  PlatformWechat,
		Adapter:   "wc",
		ChannelID: channelID,
	}
	return mgr, bridge
}

func TestWechatHandleMessage_UnauthorizedUserDoesNotOverwriteContextToken(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "user-authorized")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	mgr.currentBindings["wc"].ContextToken = "authorized-token"
	mgr.currentBindings["wc"].ContextTokenUpdatedAt = time.Now()

	a.handleMessage(context.Background(), wechatInboundMsg("stranger-1", "hello", "stranger-token", 101))

	if got := mgr.GetBindingContextToken("wc"); got != "authorized-token" {
		t.Fatalf("pre-auth poisoning: binding token = %q, want %q (stranger overwrote it)", got, "authorized-token")
	}

	if bridge.count() != 0 {
		t.Fatalf("unauthorized message reached the bridge: %+v", bridge.last())
	}
}

func TestWechatHandleMessage_AuthorizedUserRefreshesContextToken(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "user-authorized")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	mgr.currentBindings["wc"].ContextToken = "stale-token"

	a.handleMessage(context.Background(), wechatInboundMsg("user-authorized", "hello", "fresh-token", 102))

	if got := mgr.GetBindingContextToken("wc"); got != "fresh-token" {
		t.Fatalf("authorized refresh broken: binding token = %q, want %q", got, "fresh-token")
	}
	if bridge.count() != 1 {
		t.Fatalf("authorized message should reach the bridge once, got %d", bridge.count())
	}
}

func TestWechatSeenMessageID_Dedup(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	msg := wechatInboundMsg("user-1", "hello", "tok", 301)
	a.handleMessage(context.Background(), msg)
	a.handleMessage(context.Background(), msg)
	a.handleMessage(context.Background(), msg)

	if bridge.count() != 1 {
		t.Fatalf("duplicate redeliveries were not deduped: bridge got %d", bridge.count())
	}
}

func TestWechatSeenMessageID_DifferentIDsPass(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	a.handleMessage(context.Background(), wechatInboundMsg("user-1", "a", "t", 401))
	a.handleMessage(context.Background(), wechatInboundMsg("user-1", "b", "t", 402))

	if bridge.count() != 2 {
		t.Fatalf("distinct message IDs must both pass, got %d", bridge.count())
	}
}

func TestWechatHandleMessage_ConcurrentNoRace(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "user-1")
	a, _ := newWechatTestAdapter(t, mgr, nil)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			a.handleMessage(context.Background(), wechatInboundMsg("user-1", "msg", "tok", id))
		}(int64(1000 + i))
	}
	wg.Wait()
	if bridge.count() != 16 {
		t.Fatalf("expected 16 inbounds, got %d", bridge.count())
	}
}

func (b *stubInboundBridge) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.messages)
}

func (b *stubInboundBridge) last() InboundMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.messages) == 0 {
		return InboundMessage{}
	}
	return b.messages[len(b.messages)-1]
}

func TestWechatHandleMessage_UnauthorizedReplyUsesStrangerToken(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-authorized")
	a, sent := newWechatTestAdapter(t, mgr, nil)
	mgr.currentBindings["wc"].ContextToken = "authorized-token"

	a.handleMessage(context.Background(), wechatInboundMsg("stranger-9", "let me in", "stranger-token", 203))

	if len(*sent) == 0 {
		t.Fatal("expected unauthorized-rejection reply")
	}
	if (*sent)[0].Msg.ToUserID != "stranger-9" {
		t.Fatalf("rejection sent to %q, want stranger-9", (*sent)[0].Msg.ToUserID)
	}
	if (*sent)[0].Msg.ContextToken != "stranger-token" {
		t.Fatalf("rejection reply token = %q, want stranger-token (per-conversation tokens)", (*sent)[0].Msg.ContextToken)
	}
	if got := mgr.GetBindingContextToken("wc"); got != "authorized-token" {
		t.Fatalf("binding token must be untouched: got %q", got)
	}
}

func TestWechatSendTextToUser_Success(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, sent := newWechatTestAdapter(t, mgr, nil)

	if err := a.sendTextToUser(context.Background(), "user-1", "hello", "ctx-tok"); err != nil {
		t.Fatalf("sendTextToUser: %v", err)
	}
	if len(*sent) != 1 {
		t.Fatalf("expected 1 send, got %d", len(*sent))
	}
	if (*sent)[0].Msg.ContextToken != "ctx-tok" {
		t.Errorf("ContextToken = %q, want ctx-tok", (*sent)[0].Msg.ContextToken)
	}
}

func TestWechatSend_ChunkCapWithTruncationNotice(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, sent := newWechatTestAdapter(t, mgr, nil)

	block := strings.Repeat("ggcode 测试内容块。", 200)
	long := strings.Repeat(block+"\n", 12)

	if err := a.Send(context.Background(), ChannelBinding{
		ChannelID:             "user-1",
		ContextToken:          "tok",
		ContextTokenUpdatedAt: time.Now(),
	}, OutboundEvent{Kind: OutboundEventText, Text: long}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if len(*sent) != wechatMaxChunksPerSend {
		t.Fatalf("sent %d chunks, want cap %d", len(*sent), wechatMaxChunksPerSend)
	}
	last := (*sent)[len(*sent)-1].Msg.ItemList[0].TextItem.Text
	if !strings.Contains(last, "[消息过长，已截断]") {
		t.Errorf("last chunk missing truncation notice: %q", tail(last, 60))
	}

	maxBytes := PlatformLimits[PlatformWechat]
	for i, s := range *sent {
		if n := len(s.Msg.ItemList[0].TextItem.Text); n > maxBytes {
			t.Errorf("chunk %d exceeds byte limit: %d > %d", i, n, maxBytes)
		}
	}
}

func TestWechatSend_ShortOutputUnaffected(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "user-1")
	a, sent := newWechatTestAdapter(t, mgr, nil)

	err := a.Send(context.Background(), ChannelBinding{
		ChannelID:             "user-1",
		ContextToken:          "tok",
		ContextTokenUpdatedAt: time.Now(),
	}, OutboundEvent{Kind: OutboundEventText, Text: "short message"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(*sent) != 1 {
		t.Fatalf("expected 1 chunk, got %d", len(*sent))
	}
	if strings.Contains((*sent)[0].Msg.ItemList[0].TextItem.Text, "已截断") {
		t.Error("short message must not carry a truncation notice")
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}

func (b *stubInboundBridge) SubmitInboundMessage(ctx context.Context, msg InboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.submitErr != nil {
		return b.submitErr
	}
	b.messages = append(b.messages, msg)
	return nil
}

// ---- from wecom_adapter_issue974_test.go ----

func wecomIssue974Gateway(t *testing.T, respond func(cmd string, frame map[string]any) (int, string, bool)) (*wecomAdapter, func()) {
	t.Helper()
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			var frame map[string]any
			if err := conn.ReadJSON(&frame); err != nil {
				return
			}
			cmd, _ := frame["cmd"].(string)
			if code, msg, ok := respond(cmd, frame); ok {
				headers, _ := frame["headers"].(map[string]any)
				reqID, _ := headers["req_id"].(string)
				ack := map[string]any{
					"cmd":     cmd,
					"headers": map[string]any{"req_id": reqID},
					"body":    map[string]any{"errcode": code, "errmsg": msg},
				}
				if err := conn.WriteJSON(ack); err != nil {
					return
				}
			}
		}
	}))

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	clientConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial fake gateway: %v", err)
	}

	a := &wecomAdapter{
		name:        "test",
		seen:        map[string]time.Time{},
		replyReqIDs: map[string]string{},
		ackTimeout:  2 * time.Second,
	}
	a.mu.Lock()
	a.ws = clientConn
	a.connected = true
	a.mu.Unlock()

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			_, msgBytes, err := clientConn.ReadMessage()
			if err != nil {
				return
			}
			var payload map[string]any
			if json.Unmarshal(msgBytes, &payload) != nil {
				continue
			}
			a.dispatchPayload(context.Background(), payload)
		}
	}()

	cleanup := func() {
		clientConn.Close()
		srv.Close()
		select {
		case <-readerDone:
		case <-time.After(2 * time.Second):
		}
	}
	return a, cleanup
}

func TestWeComSendErrcodeRejected(t *testing.T) {
	a, cleanup := wecomIssue974Gateway(t, func(cmd string, frame map[string]any) (int, string, bool) {
		if cmd == wecomCmdSend {
			return 45009, "api freq out of limit", true
		}
		return 0, "", false
	})
	defer cleanup()

	err := a.Send(context.Background(), ChannelBinding{ChannelID: "chat1"},
		OutboundEvent{Kind: OutboundEventText, Text: "hello"})
	if err == nil {
		t.Fatal("errcode 45009 rejection must surface as an error")
	}
	if !strings.Contains(err.Error(), "45009") {
		t.Fatalf("error should carry the errcode, got %v", err)
	}
}

func TestWeComSendAckSuccess(t *testing.T) {
	a, cleanup := wecomIssue974Gateway(t, func(cmd string, frame map[string]any) (int, string, bool) {
		if cmd == wecomCmdSend {
			return 0, "ok", true
		}
		return 0, "", false
	})
	defer cleanup()

	if err := a.Send(context.Background(), ChannelBinding{ChannelID: "chat1"},
		OutboundEvent{Kind: OutboundEventText, Text: "hello"}); err != nil {
		t.Fatalf("acked send must succeed, got %v", err)
	}
}

func TestWeComSendNoAckTimesOut(t *testing.T) {
	a, cleanup := wecomIssue974Gateway(t, func(string, map[string]any) (int, string, bool) {
		return 0, "", false
	})
	defer cleanup()
	a.mu.Lock()
	a.ackTimeout = 300 * time.Millisecond
	a.mu.Unlock()

	start := time.Now()
	err := a.Send(context.Background(), ChannelBinding{ChannelID: "chat1"},
		OutboundEvent{Kind: OutboundEventText, Text: "hello"})
	if err == nil || !strings.Contains(err.Error(), "no ack") {
		t.Fatalf("missing ack must time out with error, got %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}

func TestWeComRespondFallsBackOnErrcode(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	a, cleanup := wecomIssue974Gateway(t, func(cmd string, frame map[string]any) (int, string, bool) {
		mu.Lock()
		cmds = append(cmds, cmd)
		mu.Unlock()
		switch cmd {
		case wecomCmdRespond:
			return 45009, "reply quota exceeded", true
		case wecomCmdSend:
			return 0, "ok", true
		}
		return 0, "", false
	})
	defer cleanup()

	a.mu.Lock()
	a.replyReqIDs["msg-9"] = "req-inbound-1"
	a.mu.Unlock()

	err := a.Send(context.Background(),
		ChannelBinding{ChannelID: "chat1", LastInboundMessageID: "msg-9"},
		OutboundEvent{Kind: OutboundEventText, Text: "hi"})
	if err != nil {
		t.Fatalf("respond->proactive fallback must succeed, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cmds) != 2 || cmds[0] != wecomCmdRespond || cmds[1] != wecomCmdSend {
		t.Fatalf("expected [respond, send] sequence, got %v", cmds)
	}
}

func TestWeComRespondAckSuccess(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	a, cleanup := wecomIssue974Gateway(t, func(cmd string, frame map[string]any) (int, string, bool) {
		mu.Lock()
		cmds = append(cmds, cmd)
		mu.Unlock()
		return 0, "ok", true
	})
	defer cleanup()

	a.mu.Lock()
	a.replyReqIDs["msg-1"] = "req-inbound-1"
	a.mu.Unlock()

	if err := a.Send(context.Background(),
		ChannelBinding{ChannelID: "chat1", LastInboundMessageID: "msg-1"},
		OutboundEvent{Kind: OutboundEventText, Text: "hi"}); err != nil {
		t.Fatalf("acked respond must succeed, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cmds) != 1 || cmds[0] != wecomCmdRespond {
		t.Fatalf("expected single respond frame, got %v", cmds)
	}
}

func TestWeComDispatchPayloadResolvesPendingAck(t *testing.T) {
	a := &wecomAdapter{}
	ch := make(chan error, 1)
	a.pendingAcks.Store("send-1", ch)

	a.dispatchPayload(context.Background(), map[string]any{
		"cmd":     wecomCmdSend,
		"headers": map[string]any{"req_id": "send-1"},
		"body":    map[string]any{"errcode": 45009.0, "errmsg": "rate limited"},
	})

	select {
	case err := <-ch:
		if err == nil || !strings.Contains(err.Error(), "45009") {
			t.Fatalf("want errcode 45009 error, got %v", err)
		}
	default:
		t.Fatal("pending ack was not resolved")
	}
}

func TestWeComReplyReqIDOldestEviction(t *testing.T) {
	a := &wecomAdapter{name: "t", seen: map[string]time.Time{}, replyReqIDs: map[string]string{}}

	for i := 0; i < wecomDedupMaxSize+5; i++ {
		a.handleMessage(context.Background(), map[string]any{
			"cmd":     wecomCmdCallback,
			"headers": map[string]any{"req_id": fmt.Sprintf("req-%d", i)},
			"body": map[string]any{
				"msgid":    fmt.Sprintf("msg-%d", i),
				"chatid":   fmt.Sprintf("chat-%d", i),
				"chattype": "single",
				"msgtype":  "text",
				"text":     map[string]any{"content": "x"},
				"from":     map[string]any{"userid": "u1"},
			},
		})
	}

	if len(a.replyReqIDs) > wecomDedupMaxSize {
		t.Fatalf("replyReqIDs size %d exceeds cap %d", len(a.replyReqIDs), wecomDedupMaxSize)
	}
	if _, ok := a.replyReqIDs["msg-0"]; ok {
		t.Fatal("oldest entry msg-0 must be evicted first")
	}
	if _, ok := a.replyReqIDs[fmt.Sprintf("msg-%d", wecomDedupMaxSize+4)]; !ok {
		t.Fatal("newest entry must survive eviction")
	}
}

func TestWeComReqIDUniqueness(t *testing.T) {
	const n = 1000
	ids := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		id := newWeComReqID("send")
		if ids[id] {
			t.Fatalf("duplicate req_id generated: %s", id)
		}
		ids[id] = true
	}
}

// ---- from whatsapp_adapter_issue974_test.go ----

func waInboundEvent(fromMe bool, id, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				IsFromMe: fromMe,
			},
			ID: types.MessageID(id),
		},
		Message: &waE2E.Message{Conversation: proto.String(text)},
	}
}

func TestWhatsAppInboundFiltersIsFromMe(t *testing.T) {
	a := &whatsappAdapter{name: "t", seen: map[string]time.Time{}}

	a.handleInbound(waInboundEvent(true, "self-1", "my own outgoing echo"))
	if len(a.seen) != 0 {
		t.Fatalf("IsFromMe message must be dropped before any processing; seen=%v", a.seen)
	}

	a.handleInbound(waInboundEvent(false, "peer-1", "hello from peer"))
	if len(a.seen) != 1 {
		t.Fatalf("peer message should be processed exactly once; seen=%v", a.seen)
	}
}

func TestWhatsAppInboundDedup(t *testing.T) {
	a := &whatsappAdapter{name: "t", seen: map[string]time.Time{}}

	for i := 0; i < 3; i++ {
		a.handleInbound(waInboundEvent(false, "dup-1", "redelivery"))
	}
	if len(a.seen) != 1 {
		t.Fatalf("redelivered msgid must be deduplicated; seen=%v", a.seen)
	}
}

func TestWhatsAppSendWhenDisconnectedReturnsError(t *testing.T) {
	a := &whatsappAdapter{name: "t", seen: map[string]time.Time{}}
	err := a.Send(context.Background(),
		ChannelBinding{ChannelID: "8613800138000@s.whatsapp.net"},
		OutboundEvent{Kind: OutboundEventText, Text: "hi"})
	if err == nil {
		t.Fatal("Send during disconnect window must return an error, got nil")
	}
	if !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("want not-connected error, got %v", err)
	}
}

func TestWhatsAppSignalSessionDoneTerminalUpgrade(t *testing.T) {
	done := make(chan error, 1)
	a := &whatsappAdapter{name: "t", sessionDone: done}

	a.signalSessionDone(errors.New("whatsapp disconnected"))
	a.signalSessionDone(errWhatsAppLoggedOut)

	select {
	case err := <-done:
		if !errors.Is(err, errWhatsAppLoggedOut) {
			t.Fatalf("buffered signal must upgrade to terminal error, got %v", err)
		}
	default:
		t.Fatal("expected a signal in the done channel")
	}
}

func TestWhatsAppClientSnapshotRace(t *testing.T) {
	a := &whatsappAdapter{name: "race", seen: map[string]time.Time{}, storeDir: t.TempDir()}
	c1 := whatsmeow.NewClient(&store.Device{}, nil)
	c2 := whatsmeow.NewClient(&store.Device{}, nil)

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				a.mu.Lock()
				a.client = c1
				a.mu.Unlock()
				a.mu.Lock()
				a.client = c2
				a.mu.Unlock()
			}
		}()
		go func(g int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if c := a.currentClient(); c != nil && c.Store == nil {
					t.Error("snapshot client must carry a store")
				}
				a.publishState(true, "connected", "")
				a.handleInbound(waInboundEvent(false, fmt.Sprintf("m-%d-%d", g, j), "x"))
			}
		}(g)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				a.markLoggedOut()
			}
		}()
	}
	wg.Wait()
}

// ---- from zz_issue2737_test.go ----

func TestIssue2737NoCryptoMachineSendsPlaintext(t *testing.T) {
	a := &matrixAdapter{userID: "@bot:example.org", name: "test"}
	content := &event.MessageEventContent{MsgType: event.MsgText, Body: "hello"}
	evtType, payload := a.maybeEncryptMessage(context.Background(), "!room:example.org", content)
	if evtType != event.EventMessage {
		t.Fatalf("expected event.EventMessage with nil mach, got %v", evtType)
	}
	if payload != content {
		t.Fatalf("expected identical payload passthrough, got %T", payload)
	}
}

func TestIssue2737SendPathsRouteThroughEncryption(t *testing.T) {
	src, err := os.ReadFile("matrix_adapter.go")
	if err != nil {
		t.Fatalf("read matrix_adapter.go: %v", err)
	}
	text := string(src)
	for _, fn := range []string{"func (a *matrixAdapter) sendText(", "func (a *matrixAdapter) sendImage("} {
		idx := strings.Index(text, fn)
		if idx < 0 {
			t.Fatalf("function %q not found", fn)
		}

		end := strings.Index(text[idx+len(fn):], "\nfunc ")
		if end < 0 {
			t.Fatalf("end of %q not found", fn)
		}
		body := text[idx : idx+len(fn)+end]
		if !strings.Contains(body, "a.maybeEncryptMessage(ctx, roomID, content)") {
			t.Errorf("%q does not route content through maybeEncryptMessage (#2737 regression)", fn)
		}
		if strings.Contains(body, "SendMessageEvent(ctx, id.RoomID(roomID), event.EventMessage,") {
			t.Errorf("%q still hardcodes event.EventMessage in SendMessageEvent (#2737 regression)", fn)
		}
	}

	if !strings.Contains(text, "mach.EncryptMegolmEvent(ctx, id.RoomID(roomID), event.EventMessage, content)") {
		t.Error("maybeEncryptMessage no longer wraps content with EncryptMegolmEvent (#2737 regression)")
	}
	if !strings.Contains(text, "return event.EventEncrypted, enc") {
		t.Error("maybeEncryptMessage no longer returns m.room.encrypted payload (#2737 regression)")
	}
}

// ---- from zz_issue2747_test.go ----

type issue2747RecordingConn struct {
	net.Conn
	deadlineSet     bool
	deadlineCleared bool
}

func (c *issue2747RecordingConn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		c.deadlineCleared = true
	} else {
		c.deadlineSet = true
	}
	return nil
}

func TestIssue2747SendRawSetsWriteDeadlineViaInterface(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go func() {
		_, _ = io.Copy(io.Discard, server)
	}()

	rec := &issue2747RecordingConn{Conn: client}
	adapter := newTestTwitchAdapter(nil)
	adapter.mu.Lock()
	adapter.conn = rec
	adapter.mu.Unlock()

	if err := adapter.sendRaw("PING :probe"); err != nil {
		t.Fatalf("sendRaw: %v", err)
	}
	if !rec.deadlineSet {
		t.Fatalf("write deadline NOT set via net.Conn interface — #2747 regression: sendRaw still relies on a *net.TCPConn type assertion that never matches the production *tls.Conn")
	}
	if !rec.deadlineCleared {
		t.Fatalf("write deadline NOT cleared after write — later I/O on this conn would inherit the stale deadline")
	}
}

// ---- from zz_issue3317_test.go ----

func TestIssue3317_EchoSlotRecordedAndNoCollision(t *testing.T) {
	adapter, sent := newQQSendTestAdapter(t)
	mgr := NewManager()
	stored := &ChannelBinding{
		Workspace:            "ws",
		Adapter:              "hermes",
		ChannelID:            "group-1",
		LastInboundMessageID: "msg-42",
		PassiveReplyCount:    1,
	}
	mgr.currentBindings["hermes"] = stored
	adapter.manager = mgr

	if err := adapter.sendReplyText(context.Background(), "group-1", "msg-42", "已在新工作区应答"); err != nil {
		t.Fatalf("echo send failed: %v", err)
	}
	if stored.PassiveReplyCount != 2 {
		t.Fatalf("echo must record its consumed slot: count=%d, want 2 (pre-fix the slot leaked and the next Send collided)", stored.PassiveReplyCount)
	}

	binding := *stored
	if err := adapter.Send(context.Background(), binding, OutboundEvent{Kind: OutboundEventText, Text: "正式回复"}); err != nil {
		t.Fatalf("regular send failed: %v", err)
	}
	for _, r := range *sent {
		if r.Body["msg_seq"] == nil {
			continue
		}
		if f, ok := r.Body["msg_seq"].(float64); ok && int(f) == 2 && r.Body["msg_type"] != nil {
			t.Fatalf("regular Send reused slot 2 burned by the echo (server would dedup it): %s", r.RawBody)
		}
	}
}

func TestIssue3317_PerSendRecordingExactNoDoubleCount(t *testing.T) {
	adapter, sent := newQQSendTestAdapter(t)
	mgr := NewManager()
	stored := &ChannelBinding{
		Workspace:            "ws",
		Adapter:              "hermes",
		ChannelID:            "group-1",
		LastInboundMessageID: "msg-42",
		PassiveReplyCount:    0,
	}
	mgr.currentBindings["hermes"] = stored
	adapter.manager = mgr

	limit := PlatformLimits[PlatformQQ]
	content := strings.Repeat("chunk ", limit*2)
	if err := adapter.Send(context.Background(), *stored, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("send failed: %v", err)
	}

	messages := 0
	for _, r := range *sent {
		if _, ok := r.Body["msg_type"]; ok {
			messages++
		}
	}
	if messages < 2 {
		t.Fatalf("expected >=2 chunked messages, got %d", messages)
	}

	if stored.PassiveReplyCount != messages {
		t.Fatalf("PassiveReplyCount=%d must equal sent messages=%d exactly (no double count)", stored.PassiveReplyCount, messages)
	}
}

// ---- from zz_issue3325_test.go ----

var (
	_ FileSender = (*feishuAdapter)(nil)
	_ FileSender = (*wecomAdapter)(nil)
	_ FileSender = (*signalAdapter)(nil)
	_ FileSender = (*mattermostAdapter)(nil)
	_ FileSender = (*whatsappAdapter)(nil)
)

func TestIssue3325_SignalSendFileAttachment(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v2/send") {
			t.Errorf("wrong endpoint: %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Errorf("bad payload: %v", err)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a := &signalAdapter{name: "sig", account: "+10000000000", baseURL: srv.URL, conn: srv.Client()}
	binding := ChannelBinding{Adapter: "sig", ChannelID: "+15550001111"}
	file := OutboundFile{Path: "/tmp/report.pdf", Filename: "report.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4")}
	if err := a.SendFile(context.Background(), binding, file, "weekly report"); err != nil {
		t.Fatalf("SendFile failed: %v", err)
	}

	if gotBody["message"] != "weekly report" {
		t.Fatalf("caption must ride the message field natively: %v", gotBody["message"])
	}
	recipients, _ := gotBody["recipients"].([]any)
	if len(recipients) != 1 || recipients[0] != "+15550001111" {
		t.Fatalf("recipients wrong: %v", gotBody["recipients"])
	}
	atts, ok := gotBody["base64_attachments"].([]any)
	if !ok || len(atts) != 1 {
		t.Fatalf("base64_attachments missing: %v", gotBody["base64_attachments"])
	}
	att, _ := atts[0].(string)
	wantPrefix := "data:application/pdf;filename=report.pdf;base64,"
	if !strings.HasPrefix(att, wantPrefix) {
		t.Fatalf("attachment data-URL wrong: %q", att)
	}
	b64 := strings.TrimPrefix(att, wantPrefix)
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || string(decoded) != "%PDF-1.4" {
		t.Fatalf("attachment bytes wrong: %q err=%v", b64, err)
	}
}

func TestIssue3325_SignalSendFileGroupRecipient(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a := &signalAdapter{name: "sig", account: "+10000000000", baseURL: srv.URL, conn: srv.Client()}
	binding := ChannelBinding{Adapter: "sig", ChannelID: "group:abc"}
	if err := a.SendFile(context.Background(), binding, OutboundFile{Filename: "f.txt", MIME: "text/plain", Data: []byte("X")}, ""); err != nil {
		t.Fatalf("SendFile failed: %v", err)
	}
	recipients, _ := gotBody["recipients"].([]any)
	if len(recipients) != 1 {
		t.Fatalf("recipients missing: %v", gotBody["recipients"])
	}

	r, _ := recipients[0].(string)
	if !strings.HasPrefix(r, "group.") {
		t.Fatalf("group recipient not double-encoded: %q", r)
	}
}

func TestIssue3325_MattermostSendFileDocument(t *testing.T) {
	var uploadPath, uploadQuery, uploadFilename, postBody string
	var fileBytes []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/files"):
			uploadPath = r.URL.Path
			uploadQuery = r.URL.RawQuery
			if err := r.ParseMultipartForm(10 << 20); err == nil {
				if f, hdr, err := r.FormFile("files"); err == nil {
					uploadFilename = hdr.Filename
					fileBytes, _ = io.ReadAll(f)
				}
			}
			_, _ = w.Write([]byte(`[{"id":"FILEID1"}]`))
		case strings.Contains(r.URL.Path, "/posts"):
			body, _ := io.ReadAll(r.Body)
			postBody = string(body)
			_, _ = w.Write([]byte(`{"id":"POST1"}`))
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	a := &mattermostAdapter{name: "mm", baseURL: srv.URL, token: "TOK", conn: srv.Client()}
	binding := ChannelBinding{Adapter: "mm", ChannelID: "chan-9"}
	file := OutboundFile{Path: "/tmp/build.log", Filename: "build.log", MIME: "text/plain", Data: []byte("BUILD OUTPUT")}
	if err := a.SendFile(context.Background(), binding, file, "latest build"); err != nil {
		t.Fatalf("SendFile failed: %v", err)
	}

	if !strings.Contains(uploadQuery, "channel_id=chan-9") {
		t.Fatalf("upload must target the channel: %s?%s", uploadPath, uploadQuery)
	}
	if uploadFilename != "build.log" {
		t.Fatalf("upload must keep the real filename, got %q", uploadFilename)
	}
	if !strings.Contains(string(fileBytes), "BUILD OUTPUT") {
		t.Fatal("document bytes must be the payload")
	}
	if !strings.Contains(postBody, "FILEID1") {
		t.Fatalf("post must attach file_ids: %s", postBody)
	}
	if !strings.Contains(postBody, "latest build") {
		t.Fatalf("caption must ride the post message natively: %s", postBody)
	}
}

func TestIssue3325_MattermostExtensionlessFilename(t *testing.T) {
	var uploadFilename string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/files") {
			if _, hdr, err := r.FormFile("files"); err == nil {
				uploadFilename = hdr.Filename
			}
			_, _ = w.Write([]byte(`[{"id":"F"}]`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"P"}`))
	}))
	defer srv.Close()

	a := &mattermostAdapter{name: "mm", baseURL: srv.URL, token: "TOK", conn: srv.Client()}
	binding := ChannelBinding{Adapter: "mm", ChannelID: "c"}

	file := OutboundFile{Filename: "screenshot", MIME: "image/png", Data: []byte("PNG")}
	if err := a.SendFile(context.Background(), binding, file, ""); err != nil {
		t.Fatalf("SendFile failed: %v", err)
	}
	if uploadFilename != "screenshot.png" {
		t.Fatalf("extensionless name must gain a MIME-derived ext, got %q", uploadFilename)
	}
}

func TestIssue3325_SendFileGuards(t *testing.T) {
	ctx := context.Background()
	file := OutboundFile{Filename: "f.bin", MIME: "application/octet-stream", Data: []byte("DATA")}

	cases := []struct {
		name string
		call func() error
	}{
		{"feishu", func() error {
			return (&feishuAdapter{name: "fs"}).SendFile(ctx, ChannelBinding{Adapter: "fs"}, file, "")
		}},
		{"wecom", func() error {
			return (&wecomAdapter{name: "wc"}).SendFile(ctx, ChannelBinding{Adapter: "wc"}, file, "")
		}},
		{"signal", func() error {
			return (&signalAdapter{name: "sg"}).SendFile(ctx, ChannelBinding{Adapter: "sg"}, file, "")
		}},
		{"mattermost", func() error {
			return (&mattermostAdapter{name: "mm"}).SendFile(ctx, ChannelBinding{Adapter: "mm"}, file, "")
		}},
	}
	for _, tc := range cases {
		if err := tc.call(); err != ErrNoChannelBound {
			t.Errorf("%s: empty binding must return ErrNoChannelBound, got %v", tc.name, err)
		}
	}

	if err := (&whatsappAdapter{name: "wa"}).SendFile(ctx, ChannelBinding{Adapter: "wa"}, file, ""); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Errorf("whatsapp: empty binding on disconnected adapter must fail explicitly, got %v", err)
	}

	bound := ChannelBinding{Adapter: "fs", ChannelID: "oc_chat"}
	if err := (&feishuAdapter{name: "fs"}).SendFile(ctx, bound, file, ""); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Errorf("feishu disconnected must fail explicitly, got %v", err)
	}
	bound.Adapter = "wc"
	if err := (&wecomAdapter{name: "wc"}).SendFile(ctx, bound, file, ""); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Errorf("wecom disconnected must fail explicitly, got %v", err)
	}
	bound.Adapter = "wa"
	if err := (&whatsappAdapter{name: "wa"}).SendFile(ctx, bound, file, ""); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Errorf("whatsapp disconnected must fail explicitly, got %v", err)
	}
}

func TestIssue3332_SignalFilenameSemicolonNeutralized(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a := &signalAdapter{name: "sig", account: "+10000000000", baseURL: srv.URL, conn: srv.Client()}
	binding := ChannelBinding{Adapter: "sig", ChannelID: "+15550001111"}

	file := OutboundFile{Filename: "a;b.pdf", MIME: "application/pdf", Data: []byte("%PDF")}
	if err := a.SendFile(context.Background(), binding, file, ""); err != nil {
		t.Fatalf("SendFile failed: %v", err)
	}
	atts, _ := gotBody["base64_attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("base64_attachments missing: %v", gotBody["base64_attachments"])
	}
	att, _ := atts[0].(string)

	head := att[:strings.LastIndex(att, ";base64,")]
	if !strings.HasSuffix(head, "filename=a_b.pdf") {
		t.Fatalf("filename must be neutralized with extension kept, got %q", head)
	}
	if strings.Count(strings.TrimPrefix(head, "data:application/pdf;"), ";") != 0 {
		t.Fatalf("raw ';' inside filename segment would be truncated server-side: %q", head)
	}
}

func TestIssue3325_WecomFileCapDistinctFromImageCap(t *testing.T) {
	a := &wecomAdapter{name: "wc"}

	big := make([]byte, wecomMaxFileBytes+1)
	_, err := a.wecomUploadMediaTyped(context.Background(), big, "big.bin", "file", wecomMaxFileBytes)
	if err == nil || !strings.Contains(err.Error(), "limit is") {
		t.Fatalf("oversized file must fail the size gate, got %v", err)
	}
	if strings.Contains(err.Error(), "image") {
		t.Fatalf("file path must not report the image wording: %v", err)
	}

	_, err = a.wecomUploadMediaTyped(context.Background(), make([]byte, wecomMaxImageBytes+1), "big.png", "image", wecomMaxImageBytes)
	if err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("oversized image must keep the image wording, got %v", err)
	}
}

// ---- from zz_issue3353_test.go ----

func TestIssue3353_SendFileConnectedReadUnderLock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	discord := &discordAdapter{name: "dc", apiBase: srv.URL, httpClient: srv.Client(), connected: true}
	slack := &slackAdapter{name: "sl", apiBase: srv.URL, httpClient: srv.Client(), botToken: "x", connected: true}
	file := OutboundFile{Filename: "a.txt", MIME: "text/plain", Data: []byte("X")}
	binding := ChannelBinding{ChannelID: "c1"}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			discord.mu.Lock()
			discord.connected = i%2 == 0
			discord.mu.Unlock()
		}
		discord.mu.Lock()
		discord.connected = true
		discord.mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			slack.mu.Lock()
			slack.connected = i%2 == 0
			slack.mu.Unlock()
		}
		slack.mu.Lock()
		slack.connected = true
		slack.mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = discord.SendFile(context.Background(), binding, file, "")
			_ = slack.SendFile(context.Background(), binding, file, "")
		}
	}()
	wg.Wait()

	if err := discord.SendFile(context.Background(), binding, file, ""); err != nil {
		t.Fatalf("discord SendFile final send failed: %v", err)
	}
	if err := slack.SendFile(context.Background(), binding, file, ""); err != nil {
		t.Fatalf("slack SendFile final send failed: %v", err)
	}
}

// ---- from zz_issue5078_test.go ----

// #5078: Start assigned a.server AFTER autoBind with no synchronization, so a
// concurrent Send raced on the unsynchronized write (nil-tolerant read window
// + data race). The fix assigns before registration AND guards a.server with
// the adapter mutex. This harness runs Start concurrently with Send hammers
// under -race: any unsynchronized a.server access fails the race detector.
func TestIssue5078StartSendRace(t *testing.T) {
	mgr := NewManager()
	if mgr == nil {
		t.Fatal("NewManager returned nil")
	}

	for i := 0; i < 3; i++ {
		a := newDummyAdapter("race-t", config.IMConfig{}, config.IMAdapterConfig{}, mgr)
		if a.server != nil {
			t.Fatal("server must start nil")
		}

		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			for {
				select {
				case <-done:
					return
				default:
					_ = a.Send(ctx, ChannelBinding{}, OutboundEvent{})
				}
			}
		}()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		a.Start(ctx) // assigns server (mu-guarded), then autoBind, returns promptly
		close(done)
		wg.Wait()

		a.mu.Lock()
		got := a.server
		a.mu.Unlock()
		if got == nil {
			t.Fatal("server must be assigned after Start ran")
		}
	}
}

// ---- from zz_issue569_test.go ----

type mockEmitter struct {
	emitTextCalls         []string
	emitTextError         error
	sendInteractiveMsgIDs map[string]string
}

func (m *mockEmitter) EmitText(text string) error {
	if m.emitTextCalls == nil {
		m.emitTextCalls = []string{}
	}
	m.emitTextCalls = append(m.emitTextCalls, text)
	return m.emitTextError
}

func (m *mockEmitter) EmitAskUserInteractive(title string, q toolpkg.AskUserQuestion, fallbackText string) map[string]string {
	if m.sendInteractiveMsgIDs == nil {
		m.sendInteractiveMsgIDs = make(map[string]string)
	}

	return map[string]string{"discord": "msg_123", "feishu": "msg_456"}
}

type mockAdapter struct {
	name                 string
	interactiveSupported bool
}

func TestBugD_EmitTextReturnsError(t *testing.T) {
	mockEm := &mockEmitter{}
	mockEm.emitTextError = errors.New("IM disconnected")

	err := mockEm.EmitText("test message")
	if err == nil {
		t.Fatal("EmitText should return error when IM is disconnected")
	}
	if err.Error() != "IM disconnected" {
		t.Fatalf("Expected 'IM disconnected', got: %v", err)
	}
}

func TestBugF_PendingAskRegisteredBeforeSend(t *testing.T) {
	mockEm := &mockEmitter{}

	req := toolpkg.AskUserRequest{
		Title: "Test Question",
		Questions: []toolpkg.AskUserQuestion{
			{
				ID:    "q1",
				Title: "Choose an option",
				Kind:  toolpkg.AskUserKindSingle,
				Choices: []toolpkg.AskUserChoice{
					{ID: "1", Label: "Option 1"},
					{ID: "2", Label: "Option 2"},
				},
			},
		},
	}

	msgIDs := mockEm.EmitAskUserInteractive("Test", req.Questions[0], "fallback text")
	if len(msgIDs) == 0 {
		t.Fatal("EmitAskUserInteractive should return message IDs")
	}
	if msgIDs["discord"] == "" {
		t.Fatal("Expected message ID for discord adapter")
	}
}

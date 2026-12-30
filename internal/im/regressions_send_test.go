// send regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// ---- from issue_1240_1243_test.go ----

type recordingBridge1240 struct {
	mu    sync.Mutex
	count int
	last  InboundMessage
}

func TestTGFormatMessagesHTMLEscape(t *testing.T) {
	a := newTGTestAdapter("", "HTML")
	msgs, err := a.formatMessages("i < len(s) & a > b")
	if err != nil {
		t.Fatalf("formatMessages: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatal("no messages")
	}
	want := "i &lt; len(s) &amp; a &gt; b"
	if msgs[0].Text != want {
		t.Fatalf("HTML mode must escape &<>: got %q, want %q", msgs[0].Text, want)
	}
	if got := a.legacyCaption("a<b&c"); got != "a&lt;b&amp;c" {
		t.Fatalf("legacyCaption HTML escaping: got %q", got)
	}
}

func TestTGSendPhotoUploadRetries429(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/botTESTTOKEN/sendPhoto") {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		requests++
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":5}}`)
	}))
	defer srv.Close()

	a := newTGTestAdapter(srv.URL, "")
	start := time.Now()
	if err := a.sendPhotoByUpload(context.Background(), "100", []byte("fakepng"), "img.png", "", ""); err != nil {
		t.Fatalf("sendPhotoByUpload must survive a 429: %v", err)
	}
	if requests != 2 {
		t.Fatalf("expected exactly 2 upload requests (429 + success), got %d", requests)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("retry must honor retry_after=1s, completed in %v", elapsed)
	}
}

func TestTGSendImageLoopDelay(t *testing.T) {
	var sends int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
		_ = sends
	}))
	defer srv.Close()

	a := newTGTestAdapter(srv.URL, "")
	a.manager = nil

	img1 := tinyPNGBase64(t, 255, 0, 0)
	img2 := tinyPNGBase64(t, 0, 255, 0)
	content := "![a](data:image/png;base64," + img1 + ") ![b](data:image/png;base64," + img2 + ") trailing text"
	start := time.Now()
	if err := a.Send(context.Background(), ChannelBinding{ChannelID: "100"}, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	elapsed := time.Since(start)

	if elapsed < 1500*time.Millisecond {
		t.Fatalf("2-image send completed in %v; expected >= ~2s of inter-message spacing (#1242)", elapsed)
	}
}

func TestTGInboundCaptionMergedIntoText(t *testing.T) {
	a, bridge, _ := newTGAdapterFor1240(t)

	a.handleUpdate(context.Background(), map[string]any{
		"update_id": 200,
		"message": map[string]any{
			"message_id": 10.0,
			"date":       float64(time.Now().Unix()),
			"chat":       map[string]any{"id": 100.0, "type": "private"},
			"from":       map[string]any{"id": 7.0, "first_name": "Ada"},
			"caption":    "看这个报错截图，是 panic 了",
			"photo": []any{
				map[string]any{"file_id": "f1", "width": 100.0, "height": 100.0},
				map[string]any{"file_id": "f2", "width": 400.0, "height": 400.0},
			},
		},
	})

	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	if bridge.count != 1 {
		t.Fatalf("expected 1 inbound message, got %d", bridge.count)
	}
	if !strings.Contains(bridge.last.Text, "panic") {
		t.Fatalf("#1240: caption must be merged into text, got %q", bridge.last.Text)
	}

}

func TestTGInboundGroupCaptionMentionStripped(t *testing.T) {
	a, bridge, _ := newTGAdapterFor1240(t)
	a.mu.Lock()
	a.botUsername = "mybot"
	a.mu.Unlock()

	a.handleUpdate(context.Background(), map[string]any{
		"update_id": 201,
		"message": map[string]any{
			"message_id": 11.0,
			"date":       float64(time.Now().Unix()),
			"chat":       map[string]any{"id": 100.0, "type": "supergroup"},
			"from":       map[string]any{"id": 7.0, "first_name": "Ada"},
			"caption":    "@mybot check this log",
			"photo": []any{
				map[string]any{"file_id": "f3", "width": 10.0, "height": 10.0},
			},
		},
	})

	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	if bridge.count != 1 {
		t.Fatalf("expected 1 inbound message, got %d", bridge.count)
	}
	if got := bridge.last.Text; got != "check this log" {
		t.Fatalf("group caption must have the bot mention stripped, got %q", got)
	}
}

func TestTGMessageLevelErrorNoWarningState(t *testing.T) {
	a, _, m := newTGAdapterFor1240(t)

	m.mu.Lock()
	m.session = nil
	m.mu.Unlock()

	a.handleUpdate(context.Background(), map[string]any{
		"update_id": 202,
		"message": map[string]any{
			"message_id": 12.0,
			"date":       float64(time.Now().Unix()),
			"chat":       map[string]any{"id": 100.0, "type": "private"},
			"from":       map[string]any{"id": 7.0, "first_name": "Ada"},
			"text":       "hello",
		},
	})

	m.mu.Lock()
	state, exists := m.adapters["tg"]
	m.mu.Unlock()
	if exists && state.Status == "warning" {
		t.Fatalf("#1243: message-level error must not publish a sticky warning state, got %+v", state)
	}
}

func (r *recordingBridge1240) SubmitInboundMessage(_ context.Context, msg InboundMessage) error {
	r.mu.Lock()
	r.count++
	r.last = msg
	r.mu.Unlock()
	return nil
}

func newTGAdapterFor1240(t *testing.T) (*tgAdapter, *recordingBridge1240, *Manager) {
	t.Helper()
	bridge := &recordingBridge1240{}
	m := NewManager()
	m.bridge = bridge
	m.bindingStore = mustTestBindingStore(t)
	m.BindSession(SessionBinding{Workspace: "/tmp/ws-1240", SessionID: "sess-1"})
	m.currentBindings["tg"] = &ChannelBinding{Workspace: "/tmp/ws-1240", Adapter: "tg", ChannelID: "100"}
	a := &tgAdapter{
		name:       "tg",
		manager:    m,
		httpClient: &http.Client{Timeout: 5 * time.Second},
		seen:       make(map[int]time.Time),
	}
	return a, bridge, m
}

// ---- from issue_1247_1251_test.go ----

func TestTwitchSendRawConcurrentLinesIntact(t *testing.T) {
	srv := newTwitchFakeIRCServer(t)
	adapter := newTestTwitchAdapter(srv.dialTo())

	client, err := srv.dialTo()("ignored")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	adapter.mu.Lock()
	adapter.conn = client
	adapter.mu.Unlock()

	const goroutines = 8
	const perGoroutine = 10
	want := make(map[string]bool)
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		for i := 0; i < perGoroutine; i++ {

			want[fmt.Sprintf("PRIVMSG #chan%d :%s-%d", g, strings.Repeat("x", 1024), i)] = true
		}
	}
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				if err := adapter.sendRaw(fmt.Sprintf("PRIVMSG #chan%d :%s-%d", g, strings.Repeat("x", 1024), i)); err != nil {
					t.Errorf("sendRaw: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	deadline := time.Now().Add(5 * time.Second)
	total := goroutines * perGoroutine
	for time.Now().Before(deadline) {
		lines := srv.lines()
		if len(lines) >= total {
			for _, l := range lines {
				if !want[l] {
					t.Fatalf("#1249: corrupted/interleaved IRC line (len=%d, prefix=%q...)", len(l), l[:40])
				}
			}
			if len(lines) != total {
				t.Fatalf("expected exactly %d lines, got %d", total, len(lines))
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("only %d/%d lines arrived", len(srv.lines()), total)
}

func TestWechatSendImageAllFailedHonestError(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "u1")
	adapter, _ := newWechatTestAdapter(t, mgr, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"errcode":500,"errmsg":"boom"}`)
	})

	err := adapter.Send(context.Background(), ChannelBinding{
		ChannelID:    "u1",
		ContextToken: "tok",
		Platform:     PlatformWechat,
		Adapter:      "wc",
		Workspace:    "/ws",
		TargetID:     "u1",
	}, OutboundEvent{Kind: OutboundEventText, Text: "![pic](https://example.com/a.png)"})
	if err == nil {
		t.Fatal("#1250: all images failed - Send must return an error, not a success placeholder")
	}
	if !strings.Contains(err.Error(), "failed") {
		t.Fatalf("expected honest failure mentioning failed images, got %q", err)
	}
}

func TestWechatSendImageNotDeliverableHonestError(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "u1")
	adapter, _ := newWechatTestAdapter(t, mgr, nil)

	err := adapter.Send(context.Background(), ChannelBinding{
		ChannelID: "u1",
		Platform:  PlatformWechat,
		Adapter:   "wc",
		Workspace: "/ws",
		TargetID:  "u1",
	}, OutboundEvent{Kind: OutboundEventText, Text: "![local](data:image/png;base64,iVBORw0KGgo=)"})
	if err == nil {
		t.Fatal("#1250: undeliverable images must surface an error")
	}
	if !strings.Contains(err.Error(), "not deliverable") {
		t.Fatalf("expected not-deliverable error, got %q", err)
	}
}

func TestWechatVoiceMessageRepliesUnsupportedNotice(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "u1")
	adapter, sent := newWechatTestAdapter(t, mgr, nil)

	adapter.handleMessage(context.Background(), ilinkMessage{
		MessageID:    42,
		FromUserID:   "u1",
		ToUserID:     "bot",
		MessageType:  ilinkMsgTypeUser,
		ContextToken: "tok-1",
		ItemList:     []ilinkItem{{Type: ilinkItemVoice}},
	})

	if n := len(*sent); n != 1 {
		t.Fatalf("#1251: expected 1 notice reply, got %d sends", n)
	}
	first := (*sent)[0]
	if first.Msg.ItemList[0].TextItem == nil || first.Msg.ItemList[0].TextItem.Text != "[暂不支持语音消息，请发送文字]" {
		t.Fatalf("expected voice-unsupported notice, got %+v", first.Msg.ItemList)
	}
	bridge.mu.Lock()
	n := len(bridge.messages)
	bridge.mu.Unlock()
	if n != 0 {
		t.Fatalf("unsupported voice message must not be routed as inbound, got %d", n)
	}
}

func TestWechatVideoMessageRepliesUnsupportedNotice(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "u1")
	adapter, sent := newWechatTestAdapter(t, mgr, nil)

	adapter.handleMessage(context.Background(), ilinkMessage{
		MessageID:   43,
		FromUserID:  "u1",
		ToUserID:    "bot",
		MessageType: ilinkMsgTypeUser,
		ItemList:    []ilinkItem{{Type: ilinkItemVideo}},
	})

	if n := len(*sent); n != 1 {
		t.Fatalf("#1251: expected 1 notice reply, got %d sends", n)
	}
	if txt := (*sent)[0].Msg.ItemList[0].TextItem.Text; txt != "[暂不支持视频消息，请发送文字]" {
		t.Fatalf("expected video-unsupported notice, got %q", txt)
	}
}

func TestWechatSendMultiImageSpacing(t *testing.T) {
	mgr, _ := newWechatTestManager(t, "u1")
	adapter, sent := newWechatTestAdapter(t, mgr, nil)

	start := time.Now()
	err := adapter.Send(context.Background(), ChannelBinding{
		ChannelID: "u1",
		Platform:  PlatformWechat,
		Adapter:   "wc",
		Workspace: "/ws",
		TargetID:  "u1",
	}, OutboundEvent{Kind: OutboundEventText, Text: "![a](https://example.com/1.png) ![b](https://example.com/2.png)"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if n := len(*sent); n != 2 {
		t.Fatalf("expected 2 image sends, got %d", n)
	}
	if elapsed := time.Since(start); elapsed < 950*time.Millisecond {
		t.Fatalf("2-image send completed in %v; expected >= ~1s of inter-image spacing (#1250)", elapsed)
	}
}

func TestWechatVoiceWithTextRoutesText(t *testing.T) {
	mgr, bridge := newWechatTestManager(t, "u1")
	adapter, sent := newWechatTestAdapter(t, mgr, nil)

	adapter.handleMessage(context.Background(), ilinkMessage{
		MessageID:   44,
		FromUserID:  "u1",
		ToUserID:    "bot",
		MessageType: ilinkMsgTypeUser,
		ItemList: []ilinkItem{
			{Type: ilinkItemVoice},
			{Type: ilinkItemText, TextItem: &ilinkTextItem{Text: "语音附带的文字说明"}},
		},
	})

	bridge.mu.Lock()
	n := len(bridge.messages)
	bridge.mu.Unlock()
	if n != 1 {
		t.Fatalf("mixed voice+text message: text must be routed, got %d inbound", n)
	}
	if got := bridge.last().Text; got != "语音附带的文字说明" {
		t.Fatalf("routed text = %q", got)
	}
	if cnt := len(*sent); cnt != 0 {
		t.Fatalf("mixed message with usable text must NOT trigger the unsupported notice, got %d sends", cnt)
	}
}

// ---- from issue_1252_1257_test.go ----

func TestWecomUploadChunkAckRetried(t *testing.T) {
	f := newFakeWeComServer(t)
	defer f.srv.Close()
	f.chunkDrops = 1
	a := newWecomMediaAdapter(t, f)
	a.ackTimeout = 300 * time.Millisecond

	data := make([]byte, 600<<10)
	mediaID, err := a.wecomUploadMedia(context.Background(), data, "shot.png")
	if err != nil {
		t.Fatalf("#1254: chunk ack loss must be retried, got: %v", err)
	}
	if mediaID != "MEDIA123" {
		t.Fatalf("media_id = %q", mediaID)
	}

	if got := f.cmdCount(wecomCmdUploadChunk); got < 3 {
		t.Fatalf("expected >=3 chunk frames (2 chunks + retry), got %d", got)
	}
	f.mu.Lock()
	drops := f.chunkDrops
	f.mu.Unlock()
	if drops != 0 {
		t.Fatalf("the single dropped ack must have been consumed by a retry, %d left", drops)
	}
}

func TestWecomMultiImageSendSpacing(t *testing.T) {
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(make([]byte, 4<<10))
	}))
	defer imgSrv.Close()

	f := newFakeWeComServer(t)
	defer f.srv.Close()
	a := newWecomMediaAdapter(t, f)

	start := time.Now()
	err := a.Send(context.Background(), ChannelBinding{
		ChannelID: "chat-1",
		Platform:  PlatformWeCom,
		Adapter:   "wc",
		Workspace: "/ws",
		TargetID:  "chat-1",
	}, OutboundEvent{Kind: OutboundEventText, Text: "![a](" + imgSrv.URL + "/1.png) ![b](" + imgSrv.URL + "/2.png) see these two shots"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	elapsed := time.Since(start)
	if min := 3 * wecomInterMsgDelay; elapsed < min-150*time.Millisecond {
		t.Fatalf("#1254: 2 images + first text completed in %v; expected >= ~%v of spacing", elapsed, min)
	}
}

func TestWhatsappMediaCaption(t *testing.T) {
	cases := []struct {
		name string
		msg  *waE2E.Message
		want string
	}{
		{"image caption", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("这个报错怎么修")}}, "这个报错怎么修"},
		{"video caption", &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: proto.String("看这段录像")}}, "看这段录像"},
		{"document caption", &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{Caption: proto.String("见附件说明")}}, "见附件说明"},
		{"no media", &waE2E.Message{Conversation: proto.String("plain")}, ""},
		{"nil message", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := whatsappMediaCaption(tc.msg); got != tc.want {
				t.Fatalf("whatsappMediaCaption = %q, want %q", got, tc.want)
			}
		})
	}
}

func wecomInboundPayload(msgType string, bodyExtras map[string]any) map[string]any {
	body := map[string]any{
		"msgid":    "m-1",
		"chatid":   "chat-1",
		"chattype": "single",
		"msgtype":  msgType,
		"from":     map[string]any{"userid": "user-1"},
	}
	for k, v := range bodyExtras {
		body[k] = v
	}
	return map[string]any{
		"headers": map[string]any{"req_id": "req-1"},
		"body":    body,
	}
}

func TestWecomPureImageMessageRoutedWithAttachment(t *testing.T) {
	a, bridge, _ := newWecomInboundHarness(t)

	a.handleMessage(context.Background(), wecomInboundPayload("image", map[string]any{
		"image": map[string]any{"url": "https://example.com/shot.png"},
	}))

	msg := bridge.last()
	if msg.Text != "" {
		t.Fatalf("pure image message should carry no text, got %q", msg.Text)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("#1252: pure image message dropped its attachment (got %d); must route with 1", len(msg.Attachments))
	}
	if msg.Attachments[0].Kind != AttachmentImage || msg.Attachments[0].URL != "https://example.com/shot.png" {
		t.Fatalf("unexpected attachment: %+v", msg.Attachments[0])
	}
}

func TestWecomPureFileMessageRouted(t *testing.T) {
	a, bridge, _ := newWecomInboundHarness(t)

	a.handleMessage(context.Background(), wecomInboundPayload("file", map[string]any{
		"file": map[string]any{"url": "https://example.com/doc.pdf"},
	}))

	if len(bridge.last().Attachments) != 1 {
		t.Fatalf("#1252: pure file message must route with its attachment")
	}
}

func TestWecomMixedMessageImageCollected(t *testing.T) {
	a, bridge, _ := newWecomInboundHarness(t)

	a.handleMessage(context.Background(), wecomInboundPayload("mixed", map[string]any{
		"mixed": map[string]any{
			"msg_item": []any{
				map[string]any{
					"msgtype": "text",
					"text":    map[string]any{"content": "这是报错截图"},
				},
				map[string]any{
					"msgtype": "image",
					"image":   map[string]any{"url": "https://example.com/mixed-shot.png"},
				},
			},
		},
	}))

	msg := bridge.last()
	if !strings.Contains(msg.Text, "这是报错截图") {
		t.Fatalf("mixed text missing: %q", msg.Text)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].URL != "https://example.com/mixed-shot.png" {
		t.Fatalf("#1253: mixed image item lost, attachments = %+v", msg.Attachments)
	}
}

func newWecomInboundHarness(t *testing.T) (*wecomAdapter, *stubInboundBridge, *Manager) {
	t.Helper()
	mgr := NewManager()
	bridge := &stubInboundBridge{}
	mgr.SetBridge(bridge)
	mgr.SetBindingStore(mustTestBindingStore(t))
	mgr.BindSession(SessionBinding{Workspace: "/ws"})
	mgr.currentBindings["wc"] = &ChannelBinding{
		Workspace: "/ws",
		Platform:  PlatformWeCom,
		Adapter:   "wc",
		ChannelID: "chat-1",
	}
	a := &wecomAdapter{
		name:        "wc",
		manager:     mgr,
		seen:        map[string]time.Time{},
		replyReqIDs: map[string]string{},
	}
	return a, bridge, mgr
}

func TestWecomPairingFlowNoWarningState(t *testing.T) {
	mgr := NewManager()
	mgr.SetBindingStore(mustTestBindingStore(t))
	a := &wecomAdapter{
		name:        "wc",
		manager:     mgr,
		seen:        map[string]time.Time{},
		replyReqIDs: map[string]string{},
	}

	a.handleMessage(context.Background(), wecomInboundPayload("text", map[string]any{
		"text": map[string]any{"content": "hello"},
	}))

	mgr.mu.RLock()
	state, ok := mgr.adapters["wc"]
	mgr.mu.RUnlock()
	if ok && state.Status == "warning" {
		t.Fatalf("#1255: pairing flow must not pin a warning state: %+v", state)
	}
}

// ---- from issue_960_961_962_test.go ----

func TestInstanceDetectIsPrimarySkipsDeadPID(t *testing.T) {
	tmp := t.TempDir()
	d := NewInstanceDetect(tmp)
	d.checkAlive = func(pid int) bool { return pid == d.info.PID }

	if _, err := d.Register(); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(d.Unregister)

	stale := InstanceInfo{
		PID:       999999,
		UUID:      "crashed-instance-uuid-0001",
		StartedAt: d.info.StartedAt.Add(-time.Hour),
	}
	data, err := json.Marshal(stale)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(d.pidFilePath(stale.PID, stale.UUID), data, 0o644); err != nil {
		t.Fatalf("write stale pid file: %v", err)
	}

	if !d.IsPrimary() {
		t.Fatal("sole surviving instance should be primary despite earlier crashed leftover PID file")
	}
}

func TestInstanceDetectIsPrimaryStillDemotedByLivePeer(t *testing.T) {
	tmp := t.TempDir()
	d := NewInstanceDetect(tmp)
	selfAlive := true
	d.checkAlive = func(pid int) bool {
		return (pid == d.info.PID) || (pid == 4242 && selfAlive)
	}

	if _, err := d.Register(); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(d.Unregister)

	peer := InstanceInfo{
		PID:       4242,
		UUID:      "live-earlier-instance-uuid1",
		StartedAt: d.info.StartedAt.Add(-time.Hour),
	}
	data, _ := json.Marshal(peer)
	if err := os.WriteFile(d.pidFilePath(peer.PID, peer.UUID), data, 0o644); err != nil {
		t.Fatalf("write peer pid file: %v", err)
	}

	if d.IsPrimary() {
		t.Fatal("instance with a live earlier peer must NOT be primary")
	}
	selfAlive = false
	if !d.IsPrimary() {
		t.Fatal("after peer dies, instance should become primary")
	}
}

func TestIRCSendRawConcurrentNoInterleave(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	type result struct {
		lines []string
		errCh chan error
	}
	res := &result{errCh: make(chan error, 1)}

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			res.errCh <- err
			return
		}
		defer conn.Close()
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			res.lines = append(res.lines, sc.Text())
		}
		res.errCh <- sc.Err()
	}()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer clientConn.Close()

	a := &ircAdapter{name: "test", nick: "testbot"}
	a.mu.Lock()
	a.conn = clientConn
	a.mu.Unlock()

	const goroutines = 4
	const perGoroutine = 200
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				line := fmt.Sprintf("PRIVMSG #chan%d :writer-%d-message-%08d", g%2, g, i)
				if err := a.sendRaw(line); err != nil {
					t.Errorf("sendRaw: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	_ = clientConn.Close()

	select {
	case err := <-res.errCh:
		if err != nil {
			t.Fatalf("server read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for server to finish reading")
	}

	total := goroutines * perGoroutine
	if len(res.lines) != total {
		t.Fatalf("expected %d lines, got %d (lost/merged lines)", total, len(res.lines))
	}

	lineRe := regexp.MustCompile(`^PRIVMSG #chan[01] :writer-\d-message-\d{8}$`)
	for _, line := range res.lines {
		if !lineRe.MatchString(line) {
			t.Fatalf("malformed/interleaved line: %q", line)
		}
	}
}

func TestIRCMentionCaseInsensitive(t *testing.T) {
	if !ircTextContainsNick("hey Bot: check this", "bot") {
		t.Fatal("mention with different case should match")
	}
	if !ircTextContainsNick("BOT are you there", "bot") {
		t.Fatal("upper-case mention should match")
	}
	if ircTextContainsNick("completely unrelated", "bot") {
		t.Fatal("no mention should not match")
	}

	got := ircRemoveNick("hey BOT: check this", "bot")
	if strings.Contains(strings.ToLower(got), "bot") {
		t.Fatalf("mention should be stripped case-insensitively, got %q", got)
	}

	if strings.Join(strings.Fields(got), " ") != "hey check this" {
		t.Fatalf("unexpected remainder %q", got)
	}
}

func TestIRCNoMentionDropped(t *testing.T) {
	if ircTextContainsNick("hello everyone", "bot") {
		t.Fatal("text without mention must not pass gate")
	}
}

func TestMatrixCheckIsDMViaAPINoPermanentCache(t *testing.T) {
	a := &matrixAdapter{name: "test"}
	a.dmRooms = make(map[string]bool)

	if !a.checkIsDMViaAPI(context.Background(), "!two:example.org") {
		t.Fatal("nil client must fail open, not silently drop DM traffic (#4645)")
	}
	if len(a.dmRooms) != 0 {
		t.Fatalf("dmRooms must stay empty, got %v", a.dmRooms)
	}
}

func TestMatrixDMRoomDeterminationSemantics(t *testing.T) {
	var dmMap map[string][]string
	payload := `{"@alice:example.org": ["!realDM:example.org"], "@bob:example.org": ["!other:example.org", "!another:example.org"]}`
	if err := json.Unmarshal([]byte(payload), &dmMap); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	found := make(map[string]bool)
	for _, rooms := range dmMap {
		for _, rid := range rooms {
			found[rid] = true
		}
	}
	if !found["!realDM:example.org"] || !found["!another:example.org"] {
		t.Fatal("m.direct rooms should be collected")
	}
	if found["!twoperson-group:example.org"] {
		t.Fatal("2-member room not in m.direct must not be DM")
	}
}

// ---- from tg_adapter_issue970_test.go ----

func newTGTestAdapter(apiBase, parseMode string) *tgAdapter {
	a := &tgAdapter{
		name:       "test",
		httpClient: util.NewInsecureAwareClient(5 * time.Second),
		botToken:   "TESTTOKEN",
		apiBase:    apiBase,
		parseMode:  parseMode,
		seen:       make(map[int]time.Time),
	}
	a.mu.Lock()
	a.connected = true
	a.mu.Unlock()
	return a
}

func TestTGSendInteractiveReturnsMessageID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/botTESTTOKEN/sendMessage") {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["reply_markup"]; !ok {
			t.Errorf("sendMessage body missing reply_markup (inline keyboard)")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":4242,"chat":{"id":1},"text":"hi"}}`)
	}))
	defer srv.Close()

	a := newTGTestAdapter(srv.URL, "")
	msgID, err := a.SendInteractive(context.Background(), ChannelBinding{ChannelID: "100"}, InteractiveMessage{
		Text: "pick one",
		Buttons: []InteractiveButton{
			{Label: "A", Value: "a"},
			{Label: "B", Value: "b"},
		},
	})
	if err != nil {
		t.Fatalf("SendInteractive: %v", err)
	}
	if msgID == "" {
		t.Fatalf("SendInteractive returned empty message_id; interactive edit/update flows would silently break")
	}
	if msgID != "4242" {
		t.Fatalf("SendInteractive message_id = %q, want 4242", msgID)
	}
}

func TestTGDownloadFileUsesAPIBase(t *testing.T) {
	getFileHit := false
	downloadHit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/botTESTTOKEN/getFile":
			getFileHit = true
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true,"result":{"file_id":"f1","file_path":"private/server/file.ogg"}}`)
		case r.URL.Path == "/file/botTESTTOKEN/private/server/file.ogg":
			downloadHit = true
			w.Header().Set("Content-Type", "audio/ogg")
			w.Write([]byte("OGGDATABYTES"))
		default:
			t.Errorf("unexpected request to fake server: %s", r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	a := newTGTestAdapter(srv.URL, "")
	data, mimeType, err := a.downloadTGFile(context.Background(), "f1")
	if err != nil {
		t.Fatalf("downloadTGFile: %v", err)
	}
	if !getFileHit {
		t.Error("getFile was not routed to the fake apiBase server")
	}
	if !downloadHit {
		t.Fatal("file download did not hit <apiBase>/file/bot<token>/<path>; it would have gone to api.telegram.org and 404'd for private Bot API servers")
	}
	if string(data) != "OGGDATABYTES" {
		t.Fatalf("downloaded data = %q", data)
	}
	if mimeType != "audio/ogg" {
		t.Fatalf("mimeType = %q", mimeType)
	}
}

func TestTGFormatMessagesEscapeBeforeSplit(t *testing.T) {
	a := newTGTestAdapter("", "MarkdownV2")

	text := strings.Repeat(".", 4000) + " tail"
	msgs, err := a.formatMessages(text)
	if err != nil {
		t.Fatalf("formatMessages: %v", err)
	}
	if len(msgs) < 2 {
		t.Fatalf("expected multiple chunks for oversized text, got %d", len(msgs))
	}
	var total int
	for i, m := range msgs {
		n := len([]rune(m.Text))
		if n > tgMaxTextLen {
			t.Fatalf("chunk %d has %d runes, exceeds Telegram limit %d (400 'message is too long')", i, n, tgMaxTextLen)
		}
		total += n
	}
	if total < 4000 {
		t.Fatalf("escaped content lost: total %d runes for 4000-char input", total)
	}
}

func TestTGTruncateRunesDanglingEscape(t *testing.T) {
	if got := truncateTGRunes("abc\\", 10); got != "abc\\" {
		t.Fatalf("no-truncation case changed input: %q", got)
	}

	if got := truncateTGRunes("a\\*b", 3); got != "a\\*" {
		t.Fatalf("dangling backslash not dropped: %q", got)
	}
}

func TestTGParseIntOverflow(t *testing.T) {
	if _, err := parseInt("9223372036854775808"); err == nil {
		t.Fatal("parseInt accepted int64 overflow value 2^63")
	}
	if _, err := parseInt("123"); err != nil {
		t.Fatalf("parseInt(123) error: %v", err)
	}
}

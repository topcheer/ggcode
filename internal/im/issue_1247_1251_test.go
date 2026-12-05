package im

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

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

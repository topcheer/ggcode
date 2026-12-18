package webui

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/safego"
)

// 回归(审查复现 TestRevInteractionHubPublishAfterUnsubscribePanics):
// handleChatWS 的断开路径先 unsubInteractions 再关闭出站通道,而
// InteractionHub.Publish* 在锁内拷贝订阅回调、锁外逐个调用——拷贝之后、调用之前
// tab 断开,迟到的回调就向已关闭的 channel 发送,panic 落在发布方 goroutine
// (TUI Update 循环 / IM bridge,不在 safego 内),进程直接崩溃。
// wsOutbound 的数据通道永不关闭、退出由 done 驱动,迟到的发送只丢弃。

// 任何关闭后的发送路径都不得 panic:直接在测试 goroutine 上调用,
// send on closed channel 会直接暴露为测试失败。
func TestWSOutbound_SendAfterCloseDoesNotPanic(t *testing.T) {
	out := newWSOutbound(1)
	out.close()
	out.close() // idempotent
	out.send("late")
	if out.trySend("late") {
		t.Fatal("trySend after close must report not buffered")
	}
	start := time.Now()
	if out.sendWait("late", 5*time.Second) {
		t.Fatal("sendWait after close must report not delivered")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("sendWait after close took %v, want immediate return via done", d)
	}
}

// 等待缓冲区的发送方(终止性消息 / 队列事件)在连接关闭时立即被 done 唤醒,
// 不必等满超时——否则 EmitQueueEvent 的每 sink goroutine 会挂满 5s。
func TestWSOutbound_SendWaitWakesOnClose(t *testing.T) {
	out := newWSOutbound(1)
	out.send("fill") // buffer full, nobody drains
	returned := make(chan bool, 1)
	go func() { returned <- out.sendWait("queued", queueEventSendTimeout) }()
	select {
	case <-returned:
		t.Fatal("sendWait returned before the buffer freed or the connection closed")
	case <-time.After(50 * time.Millisecond):
	}
	out.close()
	select {
	case ok := <-returned:
		if ok {
			t.Fatal("sendWait must report not delivered when woken by close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sendWait was not woken by close (would have parked until its timeout)")
	}
}

// 发布方与订阅/退订/关闭并发压测(审查复现 stress 的正式化):发布方以 recover
// 捕获任何 panic 上报失败;订阅方循环走 tab 生命周期(Subscribe → 收几条 → unsub →
// close)。修复前立即 panic: send on closed channel;修复后不 panic、-race 无竞态。
func TestInteractionHub_PublishRacingUnsubscribeAndClose(t *testing.T) {
	hub := NewInteractionHub()
	panicCh := make(chan any, 1)
	stop := make(chan struct{})
	publisherDone := make(chan struct{})
	var published, delivered atomic.Int64
	go func() {
		defer close(publisherDone)
		defer func() {
			if r := recover(); r != nil {
				panicCh <- r
			}
		}()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			id := "r" + strconv.Itoa(i)
			hub.PublishRequest(InteractionEvent{Kind: InteractionKindApproval, ID: id})
			hub.PublishResult(InteractionKindApproval, id, InteractionDecisionAllow)
			published.Add(2)
		}
	}()
	defer func() {
		close(stop)
		<-publisherDone
	}()

	deadline := time.Now().Add(500 * time.Millisecond)
	for i := 0; time.Now().Before(deadline); i++ {
		out := newWSOutbound(64)
		unsub := hub.Subscribe(func(ev InteractionEvent) {
			delivered.Add(1)
			out.send(ev)
		})
		// 隔轮让订阅存活 1ms(覆盖正常投递路径),其余立即断开(命中竞争窗口)
		if i%2 == 0 {
			time.Sleep(time.Millisecond)
		}
		unsub()
		out.close()
	}
	select {
	case r := <-panicCh:
		t.Fatalf("publisher panicked while a tab disconnected: %v", r)
	default:
	}
	if published.Load() == 0 || delivered.Load() == 0 {
		t.Fatal("stress loop did not exercise publish + delivery")
	}
}

// 队列事件同模式:EmitQueueEvent 在 wsMu 内拷贝 sink、锁外起 goroutine 等待缓冲区;
// 注销 + 关闭之后,在途 goroutine 的发送不得 panic(safego 会 recover 并记 PANIC 日志,
// 这里捕获日志断言为零)。
func TestEmitQueueEvent_SinkClosedWhileWaitingDoesNotPanic(t *testing.T) {
	var panics atomic.Int64
	safego.SetLogger(func(category, format string, args ...any) {
		if category == "safego" && strings.Contains(format, "PANIC") {
			panics.Add(1)
		}
	})
	defer safego.SetLogger(nil)

	s := NewServer(nil)
	s.SetQueueSnapshotFn(func() []string { return []string{"x"} })
	out := newWSOutbound(1)
	unregister := s.registerQueueSink(out)
	out.send("fill") // buffer full: the queue-event goroutine must park in sendWait
	s.EmitQueueEvent("append", "x", 1)
	unregister()
	out.close()
	// 给在途 goroutine 时间走到发送点(旧实现在此 send on closed channel)
	time.Sleep(100 * time.Millisecond)
	if n := panics.Load(); n != 0 {
		t.Fatalf("queue-event goroutine panicked %d time(s) after the sink closed", n)
	}
}

// 端到端:真实 /api/chat/ws tab 反复连接/断开,发布方(TUI / IM bridge 角色)持续发布
// 交互事件;服务端断开路径(unsubInteractions → out.close)与在途回调竞争,发布方不得
// panic。
func TestChatWS_PublishRacingTabDisconnectDoesNotPanic(t *testing.T) {
	bridge := NewTUIChatBridge(stubTUIAgent{}, nil)
	s := NewServer(config.DefaultConfig())
	s.SetChatBridge(bridge)
	srv := httptest.NewServer(s.mux)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/chat/ws?token=" + s.Token()

	panicCh := make(chan any, 1)
	stop := make(chan struct{})
	publisherDone := make(chan struct{})
	go func() {
		defer close(publisherDone)
		defer func() {
			if r := recover(); r != nil {
				panicCh <- r
			}
		}()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			bridge.PublishInteraction(InteractionEvent{Kind: InteractionKindApproval, ID: "e" + strconv.Itoa(i)})
			bridge.ResolveInteraction(InteractionKindApproval, "e"+strconv.Itoa(i), InteractionDecisionAllow)
		}
	}()
	defer func() {
		close(stop)
		<-publisherDone
	}()

	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	deadline := time.Now().Add(time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		ws, _, err := dialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		if i%2 == 0 {
			// 隔轮先读到一条事件(确认服务端已订阅并在投递)再断开
			ws.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			_, _, _ = ws.ReadMessage()
		}
		ws.Close() // 客户端突然断开 → 服务端 ReadMessage 出错 → unsub + out.close
	}
	select {
	case r := <-panicCh:
		t.Fatalf("publisher panicked while a tab disconnected: %v", r)
	default:
	}
}

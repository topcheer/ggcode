//go:build !integration

package tunnel

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// 回归(审查复现 TestRevRelayReconnectAfterServerDrop):服务端突然断开时 readPump
// 失败,run() 调 conn.Close() 后 wg.Wait() 等 writePump;writePump 的 select 此前没有
// done,只能等 relayPingInterval(20s)的 ping 写失败才退出,重连被拖慢 ~20s。
// 现在断连后 writePump 立即退出,重连延迟远小于一个 ping 周期。
func TestRelayClientReconnectsPromptlyAfterServerDrop(t *testing.T) {
	var conns atomic.Int32
	var reconnectAt atomic.Int64
	droppedAt := make(chan time.Time, 1)
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		if conns.Add(1) == 1 {
			go func() {
				time.Sleep(300 * time.Millisecond)
				now := time.Now()
				c.Close() // abrupt server-side drop
				droppedAt <- now
			}()
			return
		}
		reconnectAt.Store(time.Now().UnixNano())
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	rc, err := NewRelayClientWithDescriptor("ws://"+u.Host, testShareDescriptor(t), "server", RelayClientMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if err := rc.Connect(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(30 * time.Second)
	for conns.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no reconnect within 30s (conns=%d)", conns.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	latency := time.Duration(reconnectAt.Load() - (<-droppedAt).UnixNano())
	t.Logf("reconnect latency after server-side drop: %v", latency)
	// 修复前 writePump 要等 %v 的 ping ticker 才退出,重连 ~20s;阈值远小于一个 ping 周期
	const maxLatency = 2 * time.Second
	if latency > maxLatency {
		t.Fatalf("reconnect took %v (> %v): writePump is only woken by the %v ping ticker after readPump fails", latency, maxLatency, relayPingInterval)
	}
}

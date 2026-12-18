package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A bare http.Server keeps every connection open forever; a few slow or
// half-open clients could pin sockets and goroutines on the public relay.
func TestNewHTTPServer_SetsEveryTimeout(t *testing.T) {
	srv := newHTTPServer(":0", http.NewServeMux())
	if srv.Addr != ":0" || srv.Handler == nil {
		t.Fatalf("addr/handler not wired: %+v", srv)
	}
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatalf("relay http.Server must set all timeouts, got ReadHeader=%s Read=%s Write=%s Idle=%s",
			srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout)
	}
	if srv.ReadHeaderTimeout != relayReadHeaderTimeout || srv.ReadTimeout != relayReadTimeout ||
		srv.WriteTimeout != relayWriteTimeout || srv.IdleTimeout != relayIdleTimeout {
		t.Fatalf("server timeouts diverge from the documented relay constants")
	}
}

// The /ws peers are long-lived, so the WriteTimeout/ReadTimeout must not apply
// once the connection has been upgraded. gorilla/websocket clears the net/http
// deadlines on Upgrade; this pins that behaviour with sub-second timeouts so a
// future library change that stops clearing them fails here rather than in
// production as random disconnects at exactly WriteTimeout.
func TestWebSocketSurvivesServerWriteTimeout(t *testing.T) {
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(mt, msg); err != nil {
				t.Errorf("echo write after server timeout elapsed: %v", err)
				return
			}
		}
	})
	srv := httptest.NewUnstartedServer(echo)
	srv.Config.ReadHeaderTimeout = 50 * time.Millisecond
	srv.Config.ReadTimeout = 50 * time.Millisecond
	srv.Config.WriteTimeout = 50 * time.Millisecond
	srv.Config.IdleTimeout = 50 * time.Millisecond
	srv.Start()
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	time.Sleep(250 * time.Millisecond) // 5x every server timeout

	if err := conn.WriteMessage(websocket.TextMessage, []byte("still alive")); err != nil {
		t.Fatalf("websocket write failed after server timeouts elapsed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	mt, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("websocket read failed after server timeouts elapsed: %v", err)
	}
	if mt != websocket.TextMessage || string(msg) != "still alive" {
		t.Fatalf("unexpected echo: mt=%d msg=%q", mt, msg)
	}
}

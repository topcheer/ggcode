package im

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
)

func testWSServer(t *testing.T) (url string) {
	t.Helper()
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + srv.URL[4:]
}

func dialWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return conn
}

func TestQQAdapterClose(t *testing.T) {
	wsURL := testWSServer(t)
	conn := dialWS(t, wsURL)

	a := &qqAdapter{}
	a.mu.Lock()
	a.ws = conn
	a.connected = true
	a.mu.Unlock()

	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.connected {
		t.Fatal("should not be connected after Close")
	}
	if a.ws != nil {
		t.Fatal("ws should be nil after Close")
	}

	a.mu.Lock()
	old := a.ws
	a.ws = nil
	a.mu.Unlock()
	_ = old
}

func TestQQAdapterCloseNoConnection(t *testing.T) {
	a := &qqAdapter{}
	if err := a.Close(); err != nil {
		t.Fatalf("Close on nil ws: %v", err)
	}
}

func TestDiscordAdapterClose(t *testing.T) {
	wsURL := testWSServer(t)
	conn := dialWS(t, wsURL)

	a := &discordAdapter{}
	a.mu.Lock()
	a.ws = conn
	a.connected = true
	a.mu.Unlock()

	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.connected {
		t.Fatal("should not be connected after Close")
	}
}

func TestSlackAdapterClose(t *testing.T) {
	wsURL := testWSServer(t)
	conn := dialWS(t, wsURL)

	a := &slackAdapter{}
	a.mu.Lock()
	a.ws = conn
	a.connected = true
	a.mu.Unlock()

	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.connected {
		t.Fatal("should not be connected after Close")
	}
}

func TestDingTalkAdapterClose(t *testing.T) {
	wsURL := testWSServer(t)
	conn := dialWS(t, wsURL)

	a := &dingtalkAdapter{}
	a.mu.Lock()
	a.ws = conn
	a.connected = true
	a.mu.Unlock()

	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.connected {
		t.Fatal("should not be connected after Close")
	}
}

func TestFeishuAdapterCloseNoServer(t *testing.T) {
	a := &feishuAdapter{}
	if err := a.Close(); err != nil {
		t.Fatalf("Close with no httpServer: %v", err)
	}
}

func TestFeishuAdapterCloseWithServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	a := &feishuAdapter{}
	a.mu.Lock()
	a.httpServer = srv.Config
	a.mu.Unlock()

	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.httpServer != nil {
		t.Fatal("httpServer should be nil after Close")
	}
}

func TestTGAdapterClose(t *testing.T) {
	a := &tgAdapter{}
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestTGAdapterCloseIdleConnections(t *testing.T) {

	a := &tgAdapter{httpClient: &http.Client{}}
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	a.mu.RLock()
	connected := a.connected
	a.mu.RUnlock()
	if connected {
		t.Fatal("expected connected=false after Close")
	}
}

func TestPCAdapterClose(t *testing.T) {
	a := &pcAdapter{}
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestDummyAdapterClose(t *testing.T) {
	a := &dummyAdapter{}
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestInterfaceConformance is the package's single compile-time interface pin:
// every adapter is a Closer, the WhatsApp adapter is also a Sink and a
// TypingIndicator (the two lines moved over from whatsapp_adapter_test.go).
// The var _ assignments are the assertion - a missing method fails the build -
// so the body has nothing left to do at run time.
func TestInterfaceConformance(t *testing.T) {
	var _ Closer = (*qqAdapter)(nil)
	var _ Closer = (*discordAdapter)(nil)
	var _ Closer = (*slackAdapter)(nil)
	var _ Closer = (*dingtalkAdapter)(nil)
	var _ Closer = (*feishuAdapter)(nil)
	var _ Closer = (*tgAdapter)(nil)
	var _ Closer = (*pcAdapter)(nil)
	var _ Closer = (*dummyAdapter)(nil)
	var _ Closer = (*whatsappAdapter)(nil)
	var _ Closer = (*signalAdapter)(nil)
	var _ Closer = (*nostrAdapter)(nil)
	var _ Closer = (*ircAdapter)(nil)
	var _ Closer = (*twitchAdapter)(nil)
	var _ Closer = (*matrixAdapter)(nil)
	var _ Closer = (*mattermostAdapter)(nil)
	var _ Closer = (*WechatAdapter)(nil)
	var _ Closer = (*wecomAdapter)(nil)

	var _ Sink = (*whatsappAdapter)(nil)
	var _ TypingIndicator = (*whatsappAdapter)(nil)
}

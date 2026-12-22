package agentruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeRelay is the smallest relay the real Session / RelayClient / Broker
// path needs: it issues rooms over POST /share/session and upgrades /ws for the
// server (ggcode) and client (phone) roles, announcing a phone join to the
// server the way the real relay does. Nothing under test is mocked; the host
// runs its production StartShare code against it (S4#40).
type fakeRelay struct {
	t     *testing.T
	srv   *httptest.Server
	wsURL string
	up    websocket.Upgrader

	mu           sync.Mutex
	writeMu      sync.Mutex // serializes websocket writes (one writer per connection)
	issued       int
	servers      map[string]*websocket.Conn
	phones       int
	phoneConns   []*websocket.Conn
	serverClosed int
}

func newFakeRelay(t *testing.T) *fakeRelay {
	r := &fakeRelay{t: t, servers: map[string]*websocket.Conn{}}
	r.up = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.HandleFunc("/share/session", r.issue)
	mux.HandleFunc("/ws", r.ws)
	r.srv = httptest.NewServer(mux)
	u, _ := url.Parse(r.srv.URL)
	r.wsURL = "ws://" + u.Host
	t.Cleanup(r.close)
	return r
}

func (r *fakeRelay) issue(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.issued++
	n := r.issued
	r.mu.Unlock()
	room := fmt.Sprintf("room-%d", n)
	now := time.Now().UTC()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"protocol_version":   3,
		"share_mode":         "v3",
		"room_id":            room,
		"server_auth_ticket": "sauth-" + room,
		"client_auth_ticket": "cauth-" + room,
		"server_renew_token": "srenew-" + room,
		"auth_expires_at":    now.Add(time.Hour).Format(time.RFC3339),
		"renew_expires_at":   now.Add(24 * time.Hour).Format(time.RFC3339),
	})
}

// writeJSON serializes writes to one connection (one writer at a time).
func (r *fakeRelay) writeJSON(conn *websocket.Conn, v any) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	_ = conn.WriteJSON(v)
}

func (r *fakeRelay) ws(w http.ResponseWriter, req *http.Request) {
	role := req.URL.Query().Get("role")
	room := req.URL.Query().Get("room_id")
	conn, err := r.up.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	if role == "server" {
		r.serveServer(room, conn)
		return
	}
	r.servePhone(room, conn)
}

func (r *fakeRelay) serveServer(room string, conn *websocket.Conn) {
	r.mu.Lock()
	r.servers[room] = conn
	r.mu.Unlock()
	r.writeJSON(conn, map[string]any{
		"type": "connected", "role": "server", "session_id": "relay-" + room,
		"data": map[string]any{"protocol_version": 3, "share_mode": "v3", "room_id": room},
	})
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	r.mu.Lock()
	if r.servers[room] == conn {
		delete(r.servers, room)
	}
	r.serverClosed++
	r.mu.Unlock()
	_ = conn.Close()
}

func (r *fakeRelay) servePhone(room string, conn *websocket.Conn) {
	r.mu.Lock()
	r.phones++
	n := r.phones
	r.phoneConns = append(r.phoneConns, conn)
	server := r.servers[room]
	r.mu.Unlock()
	// gorilla/websocket allows one concurrent writer per connection, and the
	// server connection is written from both the server's own handler and every
	// phone that joins its room: serialize the writes.
	r.writeJSON(conn, map[string]any{"type": "connected", "role": "client",
		"data": map[string]any{"protocol_version": 3, "room_id": room}})
	if server != nil {
		r.writeJSON(server, map[string]any{
			"type": "connected", "role": "client", "client_id": fmt.Sprintf("phone-%d", n),
			"data": map[string]any{"protocol_version": 3, "room_id": room, "clients": n, "client_id": fmt.Sprintf("phone-%d", n)},
		})
	}
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	_ = conn.Close()
}

// dialPhone joins a room as a client, like the mobile app does.
func (r *fakeRelay) dialPhone(t *testing.T, room string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(r.wsURL+"/ws?role=client&proto=3&room_id="+url.QueryEscape(room), nil)
	if err != nil {
		t.Fatalf("phone dial: %v", err)
	}
	return conn
}

func (r *fakeRelay) issuedRooms() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.issued
}

func (r *fakeRelay) closedServers() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.serverClosed
}

func (r *fakeRelay) close() {
	r.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(r.servers)+len(r.phoneConns))
	for _, c := range r.servers {
		conns = append(conns, c)
	}
	conns = append(conns, r.phoneConns...)
	r.servers = map[string]*websocket.Conn{}
	r.phoneConns = nil
	r.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	r.srv.Close()
}

// S4#40: a second /share (StartShare) while the share is alive must re-show the
// SAME invite - same session, broker, URL and token - and must not touch the
// relay session, so a phone that already paired stays connected. Only a dead
// session (closed) is replaced by a fresh one.
func TestStartShareReusesLiveSessionAndReplacesDeadOne(t *testing.T) {
	relay := newFakeRelay(t)
	h := NewTunnelHost()
	defer h.Close()

	cfg := ShareConfig{Workspace: "/tmp/ws", Model: "m", Provider: "p", Mode: "supervised", Version: "test", RelayURL: relay.wsURL}

	first, err := h.StartShare(cfg)
	if err != nil {
		t.Fatalf("first StartShare: %v", err)
	}
	if first.Session == nil || first.Broker == nil {
		t.Fatal("first StartShare returned no session/broker")
	}
	if !strings.Contains(first.ConnectURL, "room-1") {
		t.Fatalf("first invite not for room-1: %s", first.ConnectURL)
	}

	// Pair a fake phone through the relay, like the mobile app does.
	phone := relay.dialPhone(t, first.RoomID)
	defer phone.Close()
	if !waitFor(5*time.Second, func() bool { return first.Broker.RelayClientCount() == 1 }) {
		t.Fatal("phone never joined the room (broker relay client count stayed 0)")
	}

	second, err := h.StartShare(cfg)
	if err != nil {
		t.Fatalf("second StartShare: %v", err)
	}
	if second.Session != first.Session || second.Broker != first.Broker {
		t.Fatalf("second StartShare replaced the live session: session same=%v broker same=%v", second.Session == first.Session, second.Broker == first.Broker)
	}
	if second.ConnectURL != first.ConnectURL || second.Token != first.Token || second.RoomID != first.RoomID {
		t.Fatalf("second invite differs:\n first=%+v\nsecond=%+v", inviteFields(first), inviteFields(second))
	}
	if second.QRCode == "" || second.QRCode != first.QRCode {
		t.Fatalf("second invite must carry the same QR code (empty=%v)", second.QRCode == "")
	}
	if got := h.ShareBroker(); got != first.Broker {
		t.Fatalf("ShareBroker() changed after the second StartShare: %p != %p", got, first.Broker)
	}
	if info := h.GetShareInfo(); info == nil || info.ConnectURL != first.ConnectURL {
		t.Fatalf("GetShareInfo() after the second StartShare = %+v, want the original invite", info)
	}
	if n := relay.issuedRooms(); n != 1 {
		t.Fatalf("relay issued %d rooms, want 1: a live share must not be replaced", n)
	}
	// The paired phone is still in the room: the server connection never went
	// away and the broker still counts the client. Give a replacement (which
	// closes the old socket synchronously) time to show up before asserting.
	time.Sleep(300 * time.Millisecond)
	if n := relay.closedServers(); n != 0 {
		t.Fatalf("server connection was closed %d time(s) by the second StartShare; the phone was dropped", n)
	}
	if got := first.Broker.RelayClientCount(); got != 1 {
		t.Fatalf("broker relay client count = %d after the second StartShare, want 1 (phone still paired)", got)
	}

	// The session dies (relay dropped for good / closed behind the host's
	// back): the share is no longer reported active and the next StartShare
	// issues a fresh session instead of re-showing the dead invite.
	first.Session.Stop()
	if !waitFor(5*time.Second, func() bool { return relay.closedServers() == 1 }) {
		t.Fatal("relay never saw the stopped server connection leave")
	}
	if info := h.GetShareInfo(); info != nil {
		t.Fatalf("GetShareInfo() must not report a closed session as active: %+v", info)
	}
	if out := h.ShareStatusSnapshot(); out["active"] != false {
		t.Fatalf("ShareStatusSnapshot() active=%v for a closed session, want false", out["active"])
	}
	if got := h.ShareBroker(); got != nil {
		t.Fatalf("ShareBroker() = %p for a closed session, want nil like GetShareInfo (no client can answer approvals)", got)
	}

	third, err := h.StartShare(cfg)
	if err != nil {
		t.Fatalf("third StartShare after the session died: %v", err)
	}
	if third.Session == first.Session || third.Broker == first.Broker {
		t.Fatal("dead share must be replaced by a fresh session/broker")
	}
	if n := relay.issuedRooms(); n != 2 {
		t.Fatalf("relay issued %d rooms after the replacement, want 2", n)
	}
	if !strings.Contains(third.ConnectURL, "room-2") || third.RoomID == first.RoomID {
		t.Fatalf("replacement invite is not a fresh room: %+v", inviteFields(third))
	}
	if got := h.ShareBroker(); got != third.Broker {
		t.Fatalf("ShareBroker() = %p after the replacement, want the new broker %p", got, third.Broker)
	}
	if got := h.OnlineBroker(); got != third.Broker {
		t.Fatalf("OnlineBroker() = %p after the replacement, want the new broker %p", got, third.Broker)
	}
	if !waitFor(5*time.Second, func() bool {
		relay.mu.Lock()
		defer relay.mu.Unlock()
		return relay.servers["room-2"] != nil
	}) {
		t.Fatal("replacement session never connected to the relay")
	}

	// StopShare is unchanged: it clears the share and closes the new session.
	h.StopShare()
	if h.GetShareInfo() != nil || h.ShareBroker() != nil {
		t.Fatal("StopShare must clear the share")
	}
	if !third.Session.Closed() {
		t.Fatal("StopShare must close the share session")
	}
}

func inviteFields(r *ShareResult) string {
	return fmt.Sprintf("url=%s token=%s room=%s", r.ConnectURL, r.Token, r.RoomID)
}

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeShareRelay is the smallest relay the production StartShare path needs
// to reach an active share: it issues a room over POST /share/session and
// upgrades /ws for the server role, answering "connected" like the real relay.
// Messages the server sends are read and dropped - the test observes the
// broker through a recording P2P transport instead (internal/agentruntime's
// own fakeRelay is test-only there, hence this copy).
type fakeShareRelay struct {
	srv   *httptest.Server
	wsURL string
	up    websocket.Upgrader

	mu      sync.Mutex
	writeMu sync.Mutex
	issued  int
	servers map[string]*websocket.Conn
}

func newFakeShareRelay(t *testing.T) *fakeShareRelay {
	t.Helper()
	r := &fakeShareRelay{servers: map[string]*websocket.Conn{}}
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

func (r *fakeShareRelay) issue(w http.ResponseWriter, _ *http.Request) {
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

func (r *fakeShareRelay) writeJSON(conn *websocket.Conn, v any) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	_ = conn.WriteJSON(v)
}

func (r *fakeShareRelay) ws(w http.ResponseWriter, req *http.Request) {
	if req.URL.Query().Get("role") != "server" {
		// Phones are not part of these tests; the broker is observed through
		// a recording P2P transport.
		http.Error(w, "server role only", http.StatusForbidden)
		return
	}
	room := req.URL.Query().Get("room_id")
	conn, err := r.up.Upgrade(w, req, nil)
	if err != nil {
		return
	}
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
	r.mu.Unlock()
	_ = conn.Close()
}

func (r *fakeShareRelay) close() {
	r.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(r.servers))
	for _, c := range r.servers {
		conns = append(conns, c)
	}
	r.servers = map[string]*websocket.Conn{}
	r.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	r.srv.Close()
}

// clientJoins reports a phone joining room to the server connection, the way
// the real relay does: a "connected" notice with the client role (S4#41).
func (r *fakeShareRelay) clientJoins(t *testing.T, room, clientID string) {
	t.Helper()
	r.clientJoinsAs(t, room, clientID, "client")
}

// clientJoinsAs is clientJoins with the joiner's role ("client" is the phone;
// any other role must not read as a phone joining).
func (r *fakeShareRelay) clientJoinsAs(t *testing.T, room, clientID, role string) {
	t.Helper()
	r.mu.Lock()
	conn := r.servers[room]
	r.mu.Unlock()
	if conn == nil {
		t.Fatalf("no server connection for room %s", room)
	}
	r.writeJSON(conn, map[string]any{
		"type": "connected", "role": role, "client_id": clientID, "session_id": "relay-" + room,
		"data": map[string]any{"protocol_version": 3, "share_mode": "v3", "room_id": room, "clients": 1, "client_id": clientID},
	})
}

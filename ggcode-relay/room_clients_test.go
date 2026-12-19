package main

import (
	"encoding/json"
	"testing"
)

// The host decides whether a P2P DataChannel (one client) may carry the
// stream alone from the room size the relay reports: count + id on every
// client join, and a client_disconnected notice with the remaining count.

func readServerNotice(t *testing.T, server *peer) relayMessage {
	t.Helper()
	select {
	case raw := <-server.sendCh:
		var msg relayMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatal(err)
		}
		return msg
	default:
		t.Fatal("expected a notice to the server")
		return relayMessage{}
	}
}

func TestRoomNotifyServerClientConnectedReportsClientCount(t *testing.T) {
	r := newRoom("token")
	r.sessionID = "sess-1"
	server := newPeer(nil, r, "server", nil)
	r.server = server
	joiner := newPeer(nil, r, "client", nil)
	joiner.clientID = "c2"
	joiner.protocolVersion = shareProtocolV3
	r.clients[joiner] = struct{}{}
	r.clients[newPeer(nil, r, "client", nil)] = struct{}{}

	joiner.notifyServerClientConnected(false)

	msg := readServerNotice(t, server)
	if msg.Type != "connected" || msg.Role != "client" || msg.ClientID != "c2" {
		t.Fatalf("unexpected notice: %+v", msg)
	}
	var meta struct {
		ProtocolVersion int    `json:"protocol_version"`
		Clients         int    `json:"clients"`
		ClientID        string `json:"client_id"`
	}
	if err := json.Unmarshal(msg.Data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Clients != 2 || meta.ClientID != "c2" || meta.ProtocolVersion != shareProtocolV3 {
		t.Fatalf("notice must report the room size and the joiner, got %+v", meta)
	}
}

func TestClientDetachNotifiesServerOfRemainingClients(t *testing.T) {
	h := newHub(nil)
	r := newRoom("token")
	r.sessionID = "sess-1"
	server := newPeer(nil, r, "server", nil)
	r.server = server
	keep := newPeer(nil, r, "client", nil)
	keep.clientID = "keep"
	gone := newPeer(nil, r, "client", nil)
	gone.clientID = "gone"
	r.clients[keep] = struct{}{}
	r.clients[gone] = struct{}{}
	r.clientsByID["keep"] = keep
	r.clientsByID["gone"] = gone

	gone.detachFromRoom(false, h)

	msg := readServerNotice(t, server)
	if msg.Type != "client_disconnected" || msg.ClientID != "gone" {
		t.Fatalf("unexpected notice: %+v", msg)
	}
	var data struct {
		Clients int `json:"clients"`
	}
	if err := json.Unmarshal(msg.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Clients != 1 || len(r.clients) != 1 {
		t.Fatalf("one client must remain, notice=%+v room=%d", data, len(r.clients))
	}

	keep.detachFromRoom(false, h)

	msg = readServerNotice(t, server)
	if msg.Type != "client_disconnected" || msg.ClientID != "keep" {
		t.Fatalf("unexpected notice: %+v", msg)
	}
	if err := json.Unmarshal(msg.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Clients != 0 || len(r.clients) != 0 {
		t.Fatalf("no client must remain, notice=%+v room=%d", data, len(r.clients))
	}
}

func TestServerDetachSendsNoClientNotice(t *testing.T) {
	h := newHub(nil)
	r := newRoom("token")
	r.sessionID = "sess-1"
	server := newPeer(nil, r, "server", nil)
	r.server = server
	server.detachFromRoom(true, h)
	select {
	case raw := <-server.sendCh:
		var msg relayMessage
		_ = json.Unmarshal(raw, &msg)
		if msg.Type == "client_disconnected" {
			t.Fatalf("a server leaving must not look like a client leaving: %+v", msg)
		}
	default:
	}
}

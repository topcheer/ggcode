// server regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- from issue2898_test.go ----

// TestExpireRoomTombstoneBlocksOrphanedRegistration verifies the #2898 fix:
// expireRoom removes the room from the hub AND sets a tombstone, so an
// in-flight server registration that fetched the room reference before
// expiry must abort at its commit point instead of silently becoming an
// orphaned server in a room that no longer exists.
func TestExpireRoomTombstoneBlocksOrphanedRegistration(t *testing.T) {
	h := newHub(nil)
	room := h.getOrCreateRoom("token-2898")

	room.mu.Lock()
	room.lastEventAt = time.Now().Add(-10 * time.Minute)
	room.mu.Unlock()
	h.expireRoom("token-2898")

	h.mu.Lock()
	_, inHub := h.rooms["token-2898"]
	h.mu.Unlock()
	if inHub {
		t.Fatal("expireRoom should remove the room from the hub")
	}

	room.mu.RLock()
	expired := room.expired
	room.mu.RUnlock()
	if !expired {
		t.Fatal("expireRoom must set the tombstone so in-flight registrations abort")
	}

	fresh := h.getOrCreateRoom("token-2898")
	if fresh == room {
		t.Fatal("fresh getOrCreateRoom after expiry must not resurrect the tombstoned room")
	}
	fresh.mu.RLock()
	freshExpired := fresh.expired
	fresh.mu.RUnlock()
	if freshExpired {
		t.Fatal("fresh room must not inherit the tombstone")
	}
}

// TestExpireRoomKeepsLiveServerRoom verifies expireRoom is a no-op when the
// server completed registration first (hasServer path) - the tombstone must
// never fire on a live room.
func TestExpireRoomKeepsLiveServerRoom(t *testing.T) {
	h := newHub(nil)
	room := h.getOrCreateRoom("token-live")

	room.mu.Lock()
	room.server = newPeer(h, room, "server", nil)
	room.mu.Unlock()

	h.expireRoom("token-live")

	h.mu.Lock()
	_, inHub := h.rooms["token-live"]
	h.mu.Unlock()
	if !inHub {
		t.Fatal("live room must survive expireRoom")
	}
	room.mu.RLock()
	expired := room.expired
	room.mu.RUnlock()
	if expired {
		t.Fatal("live room must not be tombstoned")
	}
}

// ---- from issue539_test.go ----

// TestDetachFromRoomStaleServerDetachKeepsNewServer reproduces the probe
// scenario: a new server takes over, then the deposed old server's deferred
// detach fires. The old detach must NOT clear room.server/serverReady.
func TestDetachFromRoomStaleServerDetachKeepsNewServer(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-a")

	oldServer := newPeer(h, r, "server", nil)
	newServer := newPeer(h, r, "server", nil)

	r.mu.Lock()
	r.server = newServer
	r.serverReady = true
	r.mu.Unlock()

	oldServer.detachFromRoom(false, h)

	r.mu.RLock()
	serverAfter := r.server
	readyAfter := r.serverReady
	r.mu.RUnlock()

	if serverAfter != newServer {
		t.Fatalf("old server detach must not evict new server: server==nil? %t", serverAfter == nil)
	}
	if !readyAfter {
		t.Fatal("old server detach must not clear serverReady for the new server")
	}
}

// TestDetachFromRoomCurrentServerDetachStillClears guards the fix: a genuine
// current-server detach must still clear server/serverReady and schedule
// room expiry (recovery path).
func TestDetachFromRoomCurrentServerDetachStillClears(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-a2")

	server := newPeer(h, r, "server", nil)
	r.mu.Lock()
	r.server = server
	r.serverReady = true
	r.mu.Unlock()

	server.detachFromRoom(false, h)

	r.mu.RLock()
	serverAfter := r.server
	readyAfter := r.serverReady
	retained := r.offlineTimer != nil
	r.mu.RUnlock()

	if serverAfter != nil {
		t.Fatal("current server detach must clear room.server")
	}
	if readyAfter {
		t.Fatal("current server detach must clear serverReady")
	}
	if !retained {
		t.Fatal("current server detach must schedule room expiry (offline timer armed)")
	}
}

// TestHandleServerBroadcastRejectedFromDeposedServer reproduces the probe:
// S2 takes over and binds sess-new; deposed-but-open S1 sends a broadcast
// carrying sess-old with a foreign epoch and replace semantics — it must be
// rejected without touching sessionID, epoch, or history.
func TestHandleServerBroadcastRejectedFromDeposedServer(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-b")

	oldServer := newPeer(h, r, "server", nil)
	oldServer.clientID = "old-server"
	newServer := newPeer(h, r, "server", nil)
	newServer.clientID = "new-server"
	client := newPeer(h, r, "client", nil)
	client.ready = true
	r.mu.Lock()
	r.server = newServer
	r.clients[client] = struct{}{}
	r.sessionID = "sess-new"
	r.authorityEpoch = 2
	r.history = []roomEvent{{sessionID: "sess-new", eventID: "ev-000000001", typ: "encrypted"}}
	r.mu.Unlock()

	oldServer.handleServerBroadcast(nil, relayMessage{
		Type:           "encrypted",
		SessionID:      "sess-old",
		EventID:        "ev-000000999",
		AuthorityEpoch: 99,
	})

	r.mu.RLock()
	sid := r.sessionID
	epoch := r.authorityEpoch
	hist := len(r.history)
	r.mu.RUnlock()

	if sid != "sess-new" {
		t.Fatalf("deposed server rewrote sessionID: got %q want sess-new", sid)
	}
	if epoch != 2 {
		t.Fatalf("deposed server rewrote authorityEpoch: got %d want 2", epoch)
	}
	if hist != 1 {
		t.Fatalf("deposed server mutated history: len=%d want 1", hist)
	}

	select {
	case raw := <-client.sendCh:
		t.Fatalf("stale server frame must not reach clients, got %s", raw)
	default:
	}
}

// TestHandleServerBroadcastAcceptedFromCurrentServer guards the fix: the
// authoritative server's broadcast still flows through.
func TestHandleServerBroadcastAcceptedFromCurrentServer(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-b2")

	server := newPeer(h, r, "server", nil)
	server.clientID = "the-server"
	client := newPeer(h, r, "client", nil)
	client.ready = true
	r.mu.Lock()
	r.server = server
	r.clients[client] = struct{}{}
	r.sessionID = "sess-1"
	r.mu.Unlock()

	server.handleServerBroadcast(nil, relayMessage{
		Type:      "encrypted",
		SessionID: "sess-1",
		EventID:   "ev-000000002",
	})

	r.mu.RLock()
	hist := len(r.history)
	r.mu.RUnlock()
	if hist != 1 {
		t.Fatalf("current server broadcast should append history, got %d", hist)
	}
	select {
	case raw := <-client.sendCh:
		var msg relayMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.EventID != "ev-000000002" {
			t.Fatalf("client should receive broadcast, got %+v", msg)
		}
	default:
		t.Fatal("client should receive current server broadcast")
	}
}

// TestOnActiveSessionRejectedFromDeposedServer covers the active_session path
// of Bug B: a deposed server's late active_session(replace_history, epoch=99)
// must not destroy the new server's session.
func TestOnActiveSessionRejectedFromDeposedServer(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-b3")

	oldServer := newPeer(h, r, "server", nil)
	oldServer.clientID = "old-server"
	newServer := newPeer(h, r, "server", nil)
	newServer.clientID = "new-server"
	client := newPeer(h, r, "client", nil)
	client.ready = true
	r.mu.Lock()
	r.server = newServer
	r.clients[client] = struct{}{}
	r.sessionID = "sess-new"
	r.authorityEpoch = 2
	r.history = []roomEvent{{sessionID: "sess-new", eventID: "ev-000000001", typ: "encrypted"}}
	r.mu.Unlock()

	oldServer.onActiveSession(relayMessage{
		Type:           "active_session",
		SessionID:      "sess-old",
		AuthorityEpoch: 99,
		ResumeMode:     activeSessionModeReplace,
		Data:           mustJSON(map[string]any{"session_id": "sess-old"}),
	})

	r.mu.RLock()
	sid := r.sessionID
	epoch := r.authorityEpoch
	hist := len(r.history)
	r.mu.RUnlock()

	if sid != "sess-new" {
		t.Fatalf("deposed server active_session rewrote sessionID: got %q", sid)
	}
	if epoch != 2 {
		t.Fatalf("deposed server active_session rewrote epoch: got %d", epoch)
	}
	if hist != 1 {
		t.Fatalf("deposed server active_session cleared history: len=%d", hist)
	}
}

// TestSendRawDoesNotBlockOnFullBuffer proves the fix: a full sendCh no longer
// stalls the caller for 2s — sendRaw returns promptly, counts the drop, and
// (with a nil conn) simply skips the close.
func TestSendRawDoesNotBlockOnFullBuffer(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-c")
	p := newPeer(h, r, "client", nil)
	p.clientID = "slow-client"

	for i := 0; i < cap(p.sendCh); i++ {
		p.sendCh <- []byte("x")
	}

	done := make(chan struct{})
	go func() {
		p.sendRaw([]byte("overflow"))
		close(done)
	}()

	select {
	case <-done:

	case <-time.After(500 * time.Millisecond):
		t.Fatal("sendRaw blocked on full buffer (slow-consumer stall regression)")
	}

	if got := atomic.LoadUint64(&h.stats.droppedSends); got != 1 {
		t.Fatalf("expected droppedSends=1, got %d", got)
	}
}

// TestSendRawFullBufferSerialFanoutNoStall reproduces the probe shape: three
// full-buffer slow clients must not cost 3×2s when a server broadcasts while
// holding sendMu.
func TestSendRawFullBufferSerialFanoutNoStall(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("token-issue539-c2")
	server := newPeer(h, r, "server", nil)
	r.mu.Lock()
	r.server = server
	r.mu.Unlock()

	var slow []*peer
	for i := 0; i < 3; i++ {
		c := newPeer(h, r, "client", nil)
		c.ready = true
		for j := 0; j < cap(c.sendCh); j++ {
			c.sendCh <- []byte("x")
		}
		r.mu.Lock()
		r.clients[c] = struct{}{}
		r.mu.Unlock()
		slow = append(slow, c)
	}

	start := time.Now()
	server.handleServerBroadcast(nil, relayMessage{
		Type:      "encrypted",
		SessionID: "sess-1",
		EventID:   "ev-000000001",
	})
	elapsed := time.Since(start)

	if elapsed > 500*time.Millisecond {
		t.Fatalf("fanout to 3 full-buffer clients took %v; serial 2s×N stall is back", elapsed)
	}
	if got := atomic.LoadUint64(&h.stats.droppedSends); got != uint64(len(slow)) {
		t.Fatalf("expected droppedSends=%d, got %d", len(slow), got)
	}
}

// TestOnAckConcurrentWithBindRoomSessionRace exercises onAck concurrently
// with bindRoomSession (which writes room.sessionID under room.mu). Run with
// -race: the pre-fix unsynchronized read of room.sessionID in onAck trips
// the race detector; the fix reads it under the lock, so this test must pass
// cleanly.
func TestOnAckConcurrentWithBindRoomSessionRace(t *testing.T) {

	h := newHub(newStoreForTest(t))
	r := h.getOrCreateRoom("token-issue539-e")
	client := newPeer(h, r, "client", nil)
	client.clientID = "client-1"
	client.ready = true
	r.mu.Lock()
	r.clients[client] = struct{}{}
	r.mu.Unlock()

	var wg sync.WaitGroup
	stop := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			sid := "sess-writer"
			if i%2 == 0 {
				sid = "sess-writer-alt"
			}
			client.bindRoomSession(sid, uint64(1+(i%3)), false)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			client.onAck(relayMessage{
				EventID: "ev-000000001",
			}, h)
			time.Sleep(200 * time.Microsecond)
		}
	}()

	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
}

// ---- from zz_issue2890_2891_test.go ----

// TestIssue2891SessionIDReadInsideLock is a -race probe: notifyRelayRestarting
// must copy room.sessionID inside the room.mu.RLock critical section. The old
// code read it after RUnlock while bindRoomSession writes it under room.mu -
// a data race on the string header (undefined behavior, -race detector hit).
// The notices the ready client collects make the read observable too: each
// one carries the id as it was under the lock - the room's initial "" or the
// bound "sess" - never a torn header.
func TestIssue2891SessionIDReadInsideLock(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("race-token")
	p := newPeer(h, r, "client", nil)
	p.ready = true
	r.clients[p] = struct{}{}

	stop := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p.bindRoomSession("sess", 0, false)
		}
	}()

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		h.notifyRelayRestarting()
	}
	close(stop)
	wg.Wait()

	notices := 0
	for done := false; !done; {
		select {
		case raw := <-p.sendCh:
			var msg relayMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatalf("client notice: %v", err)
			}
			if msg.Type != "server_offline" {
				t.Fatalf("client notice type = %q, want server_offline", msg.Type)
			}
			if msg.SessionID != "" && msg.SessionID != "sess" {
				t.Fatalf("server_offline session_id = %q, want the id read under the room lock (\"\" or \"sess\")", msg.SessionID)
			}
			notices++
		default:
			done = true
		}
	}
	if notices == 0 {
		t.Fatal("the ready client received no server_offline notice: the probe never read room.sessionID")
	}
}

// TestIssue2890StaleServerStopSharingIgnored: only the CURRENT room server
// may stop sharing. A superseded shadow server calling stop_sharing must not
// destroy the room out from under the legitimate server and its clients.
func TestIssue2890StaleServerStopSharingIgnored(t *testing.T) {
	h := newHub(nil)
	r := h.getOrCreateRoom("stale-token")

	legit := newPeer(h, r, "server", nil)
	legit.ready = true
	r.server = legit

	client := newPeer(h, r, "client", nil)
	client.ready = true
	r.clients[client] = struct{}{}

	shadow := newPeer(h, r, "server", nil)
	shadow.ready = true

	if !shadow.onStopSharing(relayMessage{Type: "stop_sharing"}, h) {
		t.Fatal("stop_sharing should be consumed by the handler")
	}
	h.mu.RLock()
	_, exists := h.rooms["stale-token"]
	h.mu.RUnlock()
	if !exists {
		t.Fatal("#2890: shadow server's stop_sharing destroyed the room - stale server must not be able to destroy the room")
	}

	if !legit.onStopSharing(relayMessage{Type: "stop_sharing"}, h) {
		t.Fatal("legit stop_sharing should be handled")
	}
	h.mu.RLock()
	_, exists = h.rooms["stale-token"]
	h.mu.RUnlock()
	if exists {
		t.Fatal("legit server's stop_sharing should destroy the room")
	}

	select {
	case raw := <-client.sendCh:
		var msg relayMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if msg.Type != "sharing_stopped" {
			t.Fatalf("expected sharing_stopped, got %q", msg.Type)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sharing_stopped notice")
	}
}

// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package lanchat

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from store_issue990_test.go ----

func TestStoreAppendTwoInstancesBothMessagesSurvive(t *testing.T) {
	dir := t.TempDir()
	storeA := NewStore(dir)
	storeB := NewStore(dir)

	msgA := Message{ID: "msg-a", FromNodeID: "node-a", FromNick: "alice", Content: "from instance A", Timestamp: time.Now().UnixMilli()}
	msgB := Message{ID: "msg-b", FromNodeID: "node-b", FromNick: "bob", Content: "from instance B", Timestamp: time.Now().UnixMilli()}

	if err := storeA.Append("sess", msgA); err != nil {
		t.Fatalf("storeA.Append: %v", err)
	}
	if err := storeB.Append("sess", msgB); err != nil {
		t.Fatalf("storeB.Append: %v", err)
	}

	msgs, err := storeB.LoadRecent("sess", 0)
	if err != nil {
		t.Fatalf("LoadRecent: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("got %d messages, want 2 (both instances must survive)", len(msgs))
	}
	if msgs[0].ID != "msg-a" || msgs[1].ID != "msg-b" {
		t.Fatalf("message order/IDs = [%s, %s], want [msg-a, msg-b]", msgs[0].ID, msgs[1].ID)
	}
}

func TestStoreAppendConcurrentInstancesNoLoss(t *testing.T) {
	dir := t.TempDir()
	storeA := NewStore(dir)
	storeB := NewStore(dir)

	const perInstance = 25
	var wg sync.WaitGroup
	for idx, store := range []*Store{storeA, storeB} {
		wg.Add(1)
		go func(s *Store, prefix int) {
			defer wg.Done()
			for i := 0; i < perInstance; i++ {
				msg := Message{
					ID:         fmt.Sprintf("msg-%d-%d", prefix, i),
					FromNodeID: "node-x",
					Content:    fmt.Sprintf("msg %d", i),
					Timestamp:  time.Now().UnixMilli(),
				}
				if err := s.Append("sess", msg); err != nil {
					t.Errorf("Append: %v", err)
					return
				}
			}
		}(store, idx)
	}
	wg.Wait()

	msgs, err := storeA.LoadRecent("sess", 0)
	if err != nil {
		t.Fatalf("LoadRecent: %v", err)
	}
	if len(msgs) != perInstance*2 {
		t.Fatalf("got %d messages, want %d: concurrent appenders lost messages", len(msgs), perInstance*2)
	}
}

func TestStoreAppendHealsTornTailLine(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sess.jsonl"), []byte("{torn-fragment"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := Message{ID: "msg-ok", FromNodeID: "n", FromNick: "alice", Content: "after torn tail", Timestamp: time.Now().UnixMilli()}
	if err := store.Append("sess", msg); err != nil {
		t.Fatalf("Append: %v", err)
	}

	msgs, err := store.LoadRecent("sess", 0)
	if err != nil {
		t.Fatalf("LoadRecent: %v", err)
	}
	if len(msgs) != 1 || msgs[0].ID != "msg-ok" {
		t.Fatalf("got %d messages, want exactly the post-fragment message to survive", len(msgs))
	}
}

func TestApprovalPoliciesCorruptFileNotWipedBySetApprovalPolicy(t *testing.T) {
	dir := t.TempDir()
	corrupt := []byte("{not valid json")
	if err := os.WriteFile(filepath.Join(dir, "approval-policies.json"), corrupt, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadApprovalPolicies(dir); err == nil {
		t.Fatal("LoadApprovalPolicies should fail on corrupt JSON")
	}

	hub := NewHub("node-A", "tui", "http://localhost:11111", "", NewStore(dir), WorkspaceMeta{})
	if hub.approvalPoliciesLoaded {
		t.Fatal("hub should mark approval policies as not-loaded on corrupt file")
	}

	hub.SetApprovalPolicy("PeerHuman", "always")

	after, err := os.ReadFile(filepath.Join(dir, "approval-policies.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt approval-policies.json was overwritten: %q", string(after))
	}
}

func TestApprovalPoliciesSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	in := map[string]string{"alice": "always", "bob": "never"}
	if err := SaveApprovalPolicies(dir, in); err != nil {
		t.Fatalf("SaveApprovalPolicies: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "approval-policies.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("tmp file should not linger after atomic rename")
	}
	out, err := LoadApprovalPolicies(dir)
	if err != nil {
		t.Fatalf("LoadApprovalPolicies: %v", err)
	}
	if len(out) != 2 || out["alice"] != "always" || out["bob"] != "never" {
		t.Fatalf("round-trip mismatch: %v", out)
	}
}

func TestSetSessionIDRejectsUnsafeIDs(t *testing.T) {
	base := t.TempDir()
	origStore := NewStore(t.TempDir())
	hub := NewHub("node-A", "tui", "http://localhost:11111", "", origStore, WorkspaceMeta{})

	for _, bad := range []string{"../evil", "a/b", "a\\b", "..", "sub/../../escape"} {
		hub.SetSessionID(base, bad)
		hub.mu.RLock()
		dir := hub.store.dir
		hub.mu.RUnlock()
		if dir != origStore.dir {
			t.Fatalf("sessionID %q should be rejected and keep the old store (store dir changed to %s)", bad, dir)
		}
		if _, err := os.Stat(filepath.Join(base, "sessions")); !os.IsNotExist(err) {
			t.Fatalf("sessionID %q should not create any sessions directory", bad)
		}
	}

	hub.SetSessionID(base, "session-1")
	hub.mu.RLock()
	dir := hub.store.dir
	hub.mu.RUnlock()
	want := filepath.Join(base, "sessions", "session-1")
	if dir != want {
		t.Fatalf("valid sessionID store dir = %q, want %q", dir, want)
	}
	if !strings.HasSuffix(dir, "session-1") {
		t.Fatalf("unexpected store dir %q", dir)
	}
}

// ---- from udp_transport_issue991_test.go ----

func gzipBomb(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	payload := make([]byte, maxUDPDecompressed+1024*1024)
	if _, err := gz.Write(payload); err != nil {
		t.Fatalf("write bomb: %v", err)
	}
	gz.Close()
	return buf.Bytes()
}

func TestIssue991GzipBombDroppedBeforeAllocation(t *testing.T) {
	hub, port := udpTestHub(t)
	udp, err := NewUDPTransport(port, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	got := make(chan string, 1)
	hub.SetCallbacks(func(m Message) { got <- m.ID }, nil, nil, nil, nil, nil)
	udp.Start()

	bomb := gzipBomb(t)
	if len(bomb) > 60*1024 {
		t.Logf("note: bomb datagram is %d bytes", len(bomb))
	}
	addr, ok := udp.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("transport addr is %T", addr)
	}
	sender, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatalf("dial transport: %v", err)
	}
	defer sender.Close()

	udp.processDatagram(bomb, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 65001}, "udp-test")

	select {
	case id := <-got:
		t.Fatalf("oversized gzip payload dispatched message %q", id)
	case <-time.After(300 * time.Millisecond):

	}

	env := udpEnvelope{Type: "message", APIKey: hub.APIKey(), FromNode: "peer-991"}
	payload, _ := json.Marshal(Message{ID: "m-after-bomb", FromNodeID: "peer-991", Content: "ok"})
	env.Payload = payload
	data, _ := json.Marshal(env)
	if _, err := sender.Write(data); err != nil {
		t.Fatalf("write follow-up: %v", err)
	}
	select {
	case id := <-got:
		if id != "m-after-bomb" {
			t.Fatalf("unexpected message %q after bomb", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("transport dead after gzip bomb (normal message not dispatched)")
	}
}

func TestIssue991NormalGzipStillPasses(t *testing.T) {
	hub, port := udpTestHub(t)
	udp, err := NewUDPTransport(port, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	got := make(chan string, 1)
	hub.SetCallbacks(func(m Message) { got <- m.ID }, nil, nil, nil, nil, nil)
	udp.Start()

	env := udpEnvelope{Type: "message", APIKey: hub.APIKey(), FromNode: "peer-991"}
	payload, _ := json.Marshal(Message{ID: "m-gzip", FromNodeID: "peer-991", Content: "compressed hello"})
	env.Payload = payload
	plain, _ := json.Marshal(env)
	data := compressIfNeeded(plain)

	addr, ok := udp.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("transport addr is %T", addr)
	}
	sender, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatalf("dial transport: %v", err)
	}
	defer sender.Close()
	if _, err := sender.Write(data); err != nil {
		t.Fatalf("write gzip message: %v", err)
	}
	select {
	case id := <-got:
		if id != "m-gzip" {
			t.Fatalf("unexpected message %q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("normal gzipped message was not dispatched (cap too strict?)")
	}
}

func TestIssue991SendUnicastErrorOnRetryExhaustion(t *testing.T) {
	hub, port := udpTestHub(t)
	udp, err := NewUDPTransport(port, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	orig := udpAckWaitFn
	udpAckWaitFn = func() time.Duration { return 20 * time.Millisecond }
	defer func() { udpAckWaitFn = orig }()

	dead, err := net.ResolveUDPAddr("udp4", "127.0.0.1:1")
	if err != nil {
		t.Fatalf("resolve dead addr: %v", err)
	}

	env := udpEnvelope{Type: "message", APIKey: hub.APIKey(), FromNode: hub.NodeID()}
	payload, _ := json.Marshal(Message{ID: "m-991", FromNodeID: hub.NodeID(), Content: "anyone?"})
	env.Payload = payload

	done := make(chan error, 1)
	go func() {
		done <- udp.SendUnicast(context.Background(), dead, env)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("SendUnicast returned nil after exhausting all ACK retries (silent loss, multicast fallback skipped)")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SendUnicast did not return within 2s with shrunk retry timeout")
	}
}

func TestIssue991SendUnicastSuccessReturnsNil(t *testing.T) {
	hubA, portA := udpTestHub(t)
	udpA, err := NewUDPTransport(portA, "", hubA, hubA.NodeID(), hubA.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport A: %v", err)
	}
	defer udpA.Stop()

	hubB, portB := udpTestHub(t)
	udpB, err := NewUDPTransport(portB, "", hubB, hubB.NodeID(), hubB.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport B: %v", err)
	}
	defer udpB.Stop()

	orig := udpAckWaitFn
	udpAckWaitFn = func() time.Duration { return 500 * time.Millisecond }
	defer func() { udpAckWaitFn = orig }()

	hubA.SetCallbacks(func(Message) {}, nil, nil, nil, nil, nil)
	hubB.SetCallbacks(func(Message) {}, nil, nil, nil, nil, nil)
	udpA.Start()
	udpB.Start()

	env := udpEnvelope{Type: "message", APIKey: hubA.APIKey(), FromNode: hubA.NodeID()}
	payload, _ := json.Marshal(Message{ID: "m-ok", FromNodeID: hubA.NodeID(), Content: "hello"})
	env.Payload = payload

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	baddr, ok := udpB.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("B addr is %T", udpB.conn.LocalAddr())
	}

	baddr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: baddr.Port}
	if err := udpA.SendUnicast(ctx, baddr, env); err != nil {
		t.Fatalf("ACKed unicast send returned error: %v", err)
	}
}

func TestIssue991ACKPreregistrationNoLoss(t *testing.T) {
	hubA, portA := udpTestHub(t)
	udpA, err := NewUDPTransport(portA, "", hubA, hubA.NodeID(), hubA.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport A: %v", err)
	}
	defer udpA.Stop()

	hubB, portB := udpTestHub(t)
	udpB, err := NewUDPTransport(portB, "", hubB, hubB.NodeID(), hubB.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport B: %v", err)
	}
	defer udpB.Stop()

	orig := udpAckWaitFn
	udpAckWaitFn = func() time.Duration { return time.Second }
	defer func() { udpAckWaitFn = orig }()

	hubA.SetCallbacks(func(Message) {}, nil, nil, nil, nil, nil)
	hubB.SetCallbacks(func(Message) {}, nil, nil, nil, nil, nil)
	udpA.Start()
	udpB.Start()

	baddr, ok := udpB.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("B addr is %T", udpB.conn.LocalAddr())
	}
	baddr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: baddr.Port}
	start := time.Now()
	for i := 0; i < 20; i++ {
		env := udpEnvelope{
			Type:       "message",
			APIKey:     hubA.APIKey(),
			FromNode:   hubA.NodeID(),
			FragmentID: fmt.Sprintf("race-%d", i),
		}
		payload, _ := json.Marshal(Message{ID: fmt.Sprintf("m-race-%d", i), FromNodeID: hubA.NodeID(), Content: "ping"})
		env.Payload = payload
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := udpA.SendUnicast(ctx, baddr, env); err != nil {
			cancel()
			t.Fatalf("send %d failed (ACK lost to registration race?): %v", i, err)
		}
		cancel()
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("20 loopback sends took %v — ACKs are being missed and retried", elapsed)
	}
}

// ---- from zz_ghost_leads_test.go ----

// A peer the A2A registry reported (instance id and endpoint, no identity) is
// a discovery lead, not a sighting: it is online once it answered a presence.
// Reporting it online at discovery time let every dead instance id still
// sitting in a long-lived mDNS browser cache cycle through the roster - online
// for ageOffline, offline until the sweep forgot it, discovered again on the
// next registry tick.
func TestUpdatePeersRegistryLeadIsOnlineOnlyOnceItAnswers(t *testing.T) {
	hub := NewHub("node-self", "cli", "http://localhost:1234", "", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/tmp"})

	hub.UpdatePeers([]Participant{{NodeID: "node-lead", Endpoint: "http://127.0.0.1:1"}})

	hub.mu.RLock()
	lead, kept := hub.peers["node-lead"]
	online := kept && lead.Online
	hub.mu.RUnlock()
	if !kept {
		t.Fatal("a registry lead is kept so the presence probe can reach it")
	}
	if online {
		t.Fatal("a registry lead must not be online before it answered a presence")
	}

	hub.HandlePresence(Participant{
		NodeID: "node-lead", HumanNick: "ada", AgentNick: "ada_dev_agent", Endpoint: "http://127.0.0.1:1",
	})
	hub.mu.RLock()
	online = hub.peers["node-lead"].Online
	hub.mu.RUnlock()
	if !online {
		t.Fatal("a lead that answered the presence probe is online")
	}
}

// A registry entry that already carries a seat identity is a sighting.
func TestUpdatePeersRegistryEntryWithIdentityIsOnline(t *testing.T) {
	hub := NewHub("node-self", "cli", "http://localhost:1234", "", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/tmp"})

	hub.UpdatePeers([]Participant{{NodeID: "node-seat", HumanNick: "bo", AgentNick: "bo_dev_agent", Endpoint: "http://127.0.0.1:1"}})

	hub.mu.RLock()
	seat, kept := hub.peers["node-seat"]
	online := kept && seat.Online
	hub.mu.RUnlock()
	if !kept || !online {
		t.Fatalf("a registry entry carrying a seat identity is online (kept=%v online=%v)", kept, online)
	}
}

// A lead that never answers leaves no "peer went offline" trace behind: the
// sweep only marks peers offline that were online.
func TestUpdatePeersSilentLeadIsSweptWithoutOfflineTransition(t *testing.T) {
	origDelete := peerDeleteAfter
	peerDeleteAfter = 40 * time.Millisecond
	defer func() { peerDeleteAfter = origDelete }()

	hub := NewHub("node-self", "cli", "http://localhost:1234", "", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/tmp"})
	var left []string
	hub.SetCallbacks(nil, nil, nil, func(nodeID, humanNick string) {
		left = append(left, humanNick)
	}, nil, nil)

	hub.UpdatePeers([]Participant{{NodeID: "node-lead", Endpoint: "http://127.0.0.1:1"}})
	hub.SetPeerLastSeenForTest("node-lead", time.Now().Add(-time.Minute))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hub.UpdatePeers(nil)
		hub.mu.RLock()
		_, kept := hub.peers["node-lead"]
		hub.mu.RUnlock()
		if !kept {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hub.mu.RLock()
	_, kept := hub.peers["node-lead"]
	hub.mu.RUnlock()
	if kept {
		t.Fatal("a lead that never answered is swept after peerDeleteAfter")
	}
	time.Sleep(50 * time.Millisecond)
	if len(left) != 0 {
		t.Fatalf("a lead that was never online must not raise a leave notification: %v", left)
	}
}

// ---- from zz_issue2114_test.go ----

func TestReceiptsFIFOEviction(t *testing.T) {
	h := &Hub{receipts: make(map[string]Receipt)}
	for i := 0; i < receiptCap+50; i++ {
		id := "msg-" + string(rune('a'+i%26)) + "-" + itoa(i)
		h.mu.Lock()
		h.storeReceiptLocked(Receipt{MessageID: id, Status: StatusDelivered})
		h.mu.Unlock()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.receipts) != receiptCap {
		t.Fatalf("receipts = %d, want capped at %d", len(h.receipts), receiptCap)
	}
	if len(h.receiptOrder) != receiptCap {
		t.Fatalf("receiptOrder = %d, want %d", len(h.receiptOrder), receiptCap)
	}

	if _, ok := h.receipts["msg-a-0"]; ok {
		t.Fatal("oldest receipt must be evicted")
	}
	newest := "msg-" + string(rune('a'+(receiptCap+49)%26)) + "-" + itoa(receiptCap+49)
	if _, ok := h.receipts[newest]; !ok {
		t.Fatal("newest receipt must survive")
	}
}

func TestStoreReceiptOverwriteKeepsOrderOnce(t *testing.T) {
	h := &Hub{receipts: make(map[string]Receipt)}
	h.mu.Lock()
	h.storeReceiptLocked(Receipt{MessageID: "m1", Status: StatusPending})
	h.storeReceiptLocked(Receipt{MessageID: "m1", Status: StatusApproved})
	h.mu.Unlock()
	if len(h.receiptOrder) != 1 {
		t.Fatalf("re-storing the same MessageID must not duplicate the FIFO entry: %d", len(h.receiptOrder))
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.receipts["m1"].Status != StatusApproved {
		t.Fatal("re-store must update the receipt payload")
	}
}

// TestReceiptStatusNeverRegresses: the loopback and inbound paths write
// delivered / approved / processing / completed from separate goroutines, so
// the stored record keeps the highest rank - a late "delivered" cannot
// outlive "completed" (a CI run of TestSendAsAgentIdentityLoopsBackToASeat
// ended on "delivered"). A transport failure still gives way to a later ACK.
func TestReceiptStatusNeverRegresses(t *testing.T) {
	h := &Hub{receipts: make(map[string]Receipt)}
	h.mu.Lock()
	h.storeReceiptLocked(Receipt{MessageID: "m1", FromNodeID: "n1", Status: StatusCompleted})
	h.storeReceiptLocked(Receipt{MessageID: "m1", FromNodeID: "n1", Status: StatusDelivered})
	h.storeReceiptLocked(Receipt{MessageID: "m1", FromNodeID: "n1", Status: StatusApproved})
	h.storeReceiptLocked(Receipt{MessageID: "m2", FromNodeID: "n1", Status: StatusFailed})
	h.storeReceiptLocked(Receipt{MessageID: "m2", FromNodeID: "n1", Status: StatusSent})
	h.storeReceiptLocked(Receipt{MessageID: "m2", FromNodeID: "n1", Status: StatusDelivered})
	// Another seat's receipt still replaces the single record (#5727).
	h.storeReceiptLocked(Receipt{MessageID: "m3", FromNodeID: "n1", Status: StatusCompleted})
	h.storeReceiptLocked(Receipt{MessageID: "m3", FromNodeID: "n2", Status: StatusSent})
	h.mu.Unlock()
	for id, want := range map[string]string{"m1": StatusCompleted, "m2": StatusDelivered} {
		if got := h.receipts[id].Status; got != want {
			t.Errorf("%s: status = %q, want %q", id, got, want)
		}
		if got := h.deliveryReceipts[id]["n1"].Status; got != want {
			t.Errorf("%s: per-recipient status = %q, want %q", id, got, want)
		}
	}
	if got := h.receipts["m3"].Status; got != StatusSent {
		t.Errorf("m3: another recipient's receipt must replace the single record, got %q", got)
	}
	if got := h.deliveryReceipts["m3"]["n1"].Status; got != StatusCompleted {
		t.Errorf("m3: n1 record = %q, want %q", got, StatusCompleted)
	}
	if got := h.deliveryReceipts["m3"]["n2"].Status; got != StatusSent {
		t.Errorf("m3: n2 record = %q, want %q", got, StatusSent)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// ---- from zz_issue2765_test.go ----

func TestIssue2765SingleDatagramDeliveredToHub(t *testing.T) {
	hub, port := udpTestHub(t)
	udp, err := NewUDPTransport(port, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	got := make(chan Message, 1)
	hub.SetCallbacks(func(m Message) { got <- m }, nil, nil, nil, nil, nil)
	udp.Start()

	msg := Message{ID: "msg-2765", FromNodeID: "peer-2765", Content: "single datagram body"}
	payload, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	env := udpEnvelope{
		Type:       "message",
		APIKey:     hub.APIKey(),
		FromNode:   "peer-2765",
		FragmentID: "frag-2765",
		Payload:    payload,
	}
	envBytes, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	frags := splitFragments(compressIfNeeded(envBytes), env.FragmentID, env.APIKey, env.FromNode, env.Type)
	if len(frags) != 1 {
		t.Fatalf("expected single datagram, got %d fragments", len(frags))
	}
	if frags[0].IsFragment {
		t.Fatal("small payload must take the non-fragment single-datagram path")
	}

	addr, ok := udp.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("transport addr is %T", addr)
	}
	sender, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatalf("dial transport: %v", err)
	}
	defer sender.Close()
	wire, err := json.Marshal(frags[0])
	if err != nil {
		t.Fatalf("marshal wire datagram: %v", err)
	}
	if _, err := sender.Write(wire); err != nil {
		t.Fatalf("write datagram: %v", err)
	}

	select {
	case m := <-got:
		if m.ID != "msg-2765" {
			t.Fatalf("hub received wrong message: %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("message never reached the hub callback - silently dropped (#2765: base64-wrapped payload failed the hub's json.Unmarshal while the ACK reported delivery)")
	}
}

// ---- from zz_issue3033_test.go ----

func TestIssue3033_AckEnvelopeSwallowedQuietly(t *testing.T) {
	h := &Hub{}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("ack envelope must not panic: %v", r)
		}
	}()
	h.handleUDPEnvelope(udpEnvelope{Type: "ack", ACKID: "ack-123"}, &net.UDPAddr{})
}

func TestIssue3033_TrackerGone(t *testing.T) {
	//nolint:revive // reflect type walk
	ht := reflect.TypeOf(Hub{})
	for i := 0; i < ht.NumField(); i++ {
		if ht.Field(i).Name == "ackTracker" {
			t.Fatal("#3033: ackTracker must stay removed - it is unread dead state")
		}
	}
}

// ---- from zz_issue3419_test.go ----

func TestIssue3419_TamperedIDFailsVerification(t *testing.T) {
	key, err := LoadOrCreateNodeKey(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateNodeKey: %v", err)
	}
	m := Message{
		ID: "orig-id", FromNodeID: "friend-node", FromRole: RoleAgent, FromNick: "P",
		ToNodeID: "self-node", ToRole: RoleAgent, Content: "hello", Timestamp: 1700000000000,
	}
	signMessage(&m, key)
	if ok, _, err := verifyMessage(&m); !ok || err != nil {
		t.Fatalf("roundtrip must verify, ok=%v err=%v", ok, err)
	}

	replay := m
	replay.ID = "replay-fresh-id"
	if ok, _, _ := verifyMessage(&replay); ok {
		t.Fatal("replaying a captured DM under a new id must fail verification (ID is signed)")
	}
}

// ---- from zz_issue4918_test.go ----

func TestCanonicalWorkspaceComparableSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "wslink")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if canonicalWorkspaceComparable(link) != canonicalWorkspaceComparable(dir) {
		t.Fatalf("#4918: symlink spelling must compare equal: link=%q dir=%q",
			canonicalWorkspaceComparable(link), canonicalWorkspaceComparable(dir))
	}
}

func TestCanonicalWorkspaceComparableFallback(t *testing.T) {
	got := canonicalWorkspaceComparable("/definitely/not/here/../here")
	if got == "" {
		t.Fatal("#4918: fallback must return a lexical Clean path, got empty")
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("expected absolute fallback, got %q", got)
	}
}

func TestSharedWorkspacePeersSeesSymlinkPeer(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "wslink2")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	h2 := &Hub{peers: map[string]*Participant{
		"peer":    {NodeID: "peer", Online: true, Workspace: link},
		"other":   {NodeID: "other", Online: true, Workspace: t.TempDir()},
		"offline": {NodeID: "offline", Online: false, Workspace: link},
	}}
	peers := sharedWorkspacePeers(h2, "somebody-else", real)
	if len(peers) != 1 || peers[0].NodeID != "peer" {
		t.Fatalf("#4918: symlink-spelling peer not detected, got %d peers", len(peers))
	}

}

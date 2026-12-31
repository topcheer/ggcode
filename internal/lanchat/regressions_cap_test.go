// cap regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package lanchat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from hub_issue987_test.go ----

func newIssue987Hub(t *testing.T) *Hub {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "store"))
	return NewHub("self-node", "tui", "http://127.0.0.1:1", "", store, WorkspaceMeta{})
}

type receiptRecorder struct {
	mu       sync.Mutex
	receipts []Receipt
}

func (r *receiptRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/lanchat/receipt" {
		w.WriteHeader(http.StatusOK)
		return
	}
	var rc Receipt
	if err := json.NewDecoder(req.Body).Decode(&rc); err != nil {
		http.Error(w, "bad receipt", http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.receipts = append(r.receipts, rc)
	r.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (r *receiptRecorder) find(messageID, status string) *Receipt {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.receipts {
		if r.receipts[i].MessageID == messageID && r.receipts[i].Status == status {
			cp := r.receipts[i]
			return &cp
		}
	}
	return nil
}

func agentDirectMsg(id, fromRole string) Message {
	return Message{
		ID:         id,
		FromNodeID: "peer-987",
		FromNick:   "peerHuman",
		FromRole:   fromRole,
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "run the tests please",
		Timestamp:  time.Now().UnixMilli(),
	}
}

func registerPeer(h *Hub, srv *httptest.Server) {
	h.HandlePresence(Participant{
		NodeID:    "peer-987",
		HumanNick: "peerHuman",
		AgentNick: "peerHuman_agent",
		Endpoint:  srv.URL,
		Online:    true,
		LastSeen:  time.Now().Unix(),
	})
}

func TestIssue987ManualApprovalCompletedReceipt(t *testing.T) {
	rec := &receiptRecorder{}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	h := newIssue987Hub(t)
	registerPeer(h, srv)

	msg := agentDirectMsg("msg-987-approve", RoleHuman)
	h.HandleIncomingMessage(msg)

	pending := h.PendingApprovals()
	if len(pending) != 1 || pending[0].Message.ID != msg.ID {
		t.Fatalf("expected 1 pending approval for %s, got %+v", msg.ID, pending)
	}

	approved, err := h.ApproveMessage(msg.ID)
	if err != nil || approved == nil {
		t.Fatalf("ApproveMessage(%s) failed: %v", msg.ID, err)
	}

	h.NotifyAgentComplete(msg.ID)

	deadline := time.Now().Add(2 * time.Second)
	for rec.find(msg.ID, StatusCompleted) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := rec.find(msg.ID, StatusCompleted); got == nil {
		t.Fatalf("no completed receipt sent for manually approved @agent message %s (NotifyAgentComplete lookup failed)", msg.ID)
	}
}

func TestIssue987DuplicateMessageDeduped(t *testing.T) {
	h := newIssue987Hub(t)

	var mu sync.Mutex
	injected := 0
	h.SetOnAutoApprove(func(Message) {
		mu.Lock()
		injected++
		mu.Unlock()
	})

	msg := agentDirectMsg("msg-987-dup", RoleAgent)
	// Auto-approval (and with it the on-auto-approve callback under test)
	// requires a signature-verified sender; from_role is self-reported.
	signForDelivery(t, &msg)
	h.HandleIncomingMessage(msg)

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := injected
		mu.Unlock()
		if n == 1 || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	first := injected
	mu.Unlock()
	if first != 1 {
		t.Fatalf("first delivery should inject exactly once, got %d", first)
	}

	h.HandleIncomingMessage(msg)
	h.HandleIncomingMessage(msg)

	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	final := injected
	mu.Unlock()
	if final != 1 {
		t.Fatalf("duplicate deliveries must not re-inject into agent loop: injected %d times, want 1", final)
	}
}

func TestIssue987PendingApprovalTTLCleanup(t *testing.T) {
	rec := &receiptRecorder{}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	h := newIssue987Hub(t)
	registerPeer(h, srv)

	h.mu.Lock()
	h.pendingApproval = append(h.pendingApproval, PendingAgentMsg{
		Message:  agentDirectMsg("msg-987-stale", RoleHuman),
		Received: time.Now().Add(-pendingApprovalTTL - time.Minute),
	})
	h.mu.Unlock()

	fresh := agentDirectMsg("msg-987-fresh", RoleHuman)
	h.HandleIncomingMessage(fresh)

	pending := h.PendingApprovals()
	if len(pending) != 1 || pending[0].Message.ID != fresh.ID {
		t.Fatalf("expected only the fresh pending approval to survive, got %+v", pending)
	}

	deadline := time.Now().Add(2 * time.Second)
	for rec.find("msg-987-stale", StatusRejected) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if rec.find("msg-987-stale", StatusRejected) == nil {
		t.Fatal("expired pending approval should emit a rejected receipt to the sender")
	}
}

func TestIssue987PendingApprovalCapacityCap(t *testing.T) {
	rec := &receiptRecorder{}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	h := newIssue987Hub(t)
	registerPeer(h, srv)

	h.mu.Lock()
	for i := 0; i < maxPendingApprovals; i++ {
		h.pendingApproval = append(h.pendingApproval, PendingAgentMsg{
			Message:  agentDirectMsg("msg-987-cap", RoleHuman),
			Received: time.Now(),
		})
	}
	h.mu.Unlock()

	fresh := agentDirectMsg("msg-987-newest", RoleHuman)
	h.HandleIncomingMessage(fresh)

	pending := h.PendingApprovals()
	if len(pending) != maxPendingApprovals {
		t.Fatalf("pending approval queue must be capped at %d, got %d", maxPendingApprovals, len(pending))
	}
	found := false
	for _, p := range pending {
		if p.Message.ID == fresh.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("newest pending approval must survive the cap eviction")
	}
}

// ---- from zz_issue1583_test.go ----

func TestIssue1583_BodyCap(t *testing.T) {
	store := NewStore(t.TempDir())
	h := NewHub("self-node", "cli", "http://127.0.0.1:1", "community", store, WorkspaceMeta{})
	defer h.Close()

	huge := []byte(`{"content":"` + strings.Repeat("x", 2<<20) + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/lanchat/message", bytes.NewReader(huge))
	rec := httptest.NewRecorder()
	h.handleReceiveMessage(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body must 413, got %d", rec.Code)
	}
}

// ---- from zz_issue3732_test.go ----

func issue3732Transport(t *testing.T) *UDPTransport {
	t.Helper()
	tr := &UDPTransport{
		nodeID:    "self",
		fragments: make(map[string]*fragmentAssembly),
	}
	return tr
}

func issue3732FragEnv(id string, total, seq int, chunk string) udpEnvelope {
	payload, _ := json.Marshal(chunk)
	return udpEnvelope{
		Type:          "fragment",
		FromNode:      "peer",
		FragmentID:    id,
		FragmentTotal: total,
		FragmentSeq:   seq,
		Payload:       payload,
	}
}

func TestIssue3732_AbsurdTotalRejected(t *testing.T) {
	tr := issue3732Transport(t)
	tr.handleFragment(issue3732FragEnv("huge", 1000000, 0, "x"), nil, "multicast")
	if len(tr.fragments) != 0 {
		t.Fatalf("absurd FragmentTotal must not create an assembly, got %d", len(tr.fragments))
	}

	tr.handleFragment(issue3732FragEnv("zero", 0, 0, "x"), nil, "multicast")
	if len(tr.fragments) != 0 {
		t.Fatal("zero FragmentTotal must be rejected")
	}
}

func TestIssue3732_SeqOutOfBoundsDropped(t *testing.T) {
	tr := issue3732Transport(t)
	tr.handleFragment(issue3732FragEnv("oob", 2, 0, "a"), nil, "multicast")
	tr.handleFragment(issue3732FragEnv("oob", 2, 5, "b"), nil, "multicast")
	if len(tr.fragments["oob"].received) != 1 {
		t.Fatal("out-of-range seq must be dropped, assembly kept")
	}
}

func TestIssue3732_ByteCapEvictsAssembly(t *testing.T) {
	tr := issue3732Transport(t)
	big := string(make([]byte, 1024*1024))
	tr.handleFragment(issue3732FragEnv("flood", maxFragmentTotal, 0, big), nil, "multicast")
	for i := 1; i < maxAssemblyBytes/(1024*1024)+2 && tr.fragments["flood"] != nil; i++ {
		tr.handleFragment(issue3732FragEnv("flood", maxFragmentTotal, i, big), nil, "multicast")
	}
	if _, alive := tr.fragments["flood"]; alive {
		t.Fatal("assembly exceeding maxAssemblyBytes must be evicted")
	}
}

func TestIssue3732_LegitimateSmallMessageStillReassembles(t *testing.T) {
	tr := issue3732Transport(t)
	tr.handleFragment(issue3732FragEnv("ok", 2, 0, "hello "), nil, "multicast")
	a := tr.fragments["ok"]
	if a == nil || len(a.received) != 1 || string(a.received[0]) != "hello " {
		t.Fatal("legitimate fragment must be stored")
	}
	if a.bytes != len("hello ") {
		t.Fatalf("byte accounting wrong: %d", a.bytes)
	}
}

// ---- from zz_issue5727_test.go ----

func newHub5727(t *testing.T, dir string) *Hub {
	t.Helper()
	return NewHub("node-self", "tui", "http://localhost:12345", "", NewStore(dir), WorkspaceMeta{Workspace: "/tmp/test5727"})
}

// Feature 2 (Gap B): the peer-identity archive survives a full restart of
// the sender. The stale-id resolution chain (old node_id -> archive ->
// nick -> fresh holder) relies on the archive hop; before #5727 a restart
// of the sender wiped its own identity history and the hop disappeared.
func TestIssue5727ArchivePersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	hub1 := newHub5727(t, dir)
	hub1.ArchivePeer(Participant{NodeID: "node-old", HumanNick: "alice_dev", AgentNick: "alice_dev_agent", Role: "dev", Team: "platform", LastSeen: 111})
	hub1.ArchivePeer(Participant{NodeID: "node-old2", HumanNick: "bob_dev", Role: "qa", Team: "platform", LastSeen: 222})

	if _, err := os.Stat(filepath.Join(dir, peerArchiveFile)); err != nil {
		t.Fatalf("archive file not written: %v", err)
	}

	hub2 := newHub5727(t, dir)
	arch := hub2.Archive()
	if len(arch) != 2 {
		t.Fatalf("archive after restart = %d entries, want 2", len(arch))
	}
	if arch[0].NodeID != "node-old" || arch[0].HumanNick != "alice_dev" || arch[0].AgentNick != "alice_dev_agent" ||
		arch[0].Role != "dev" || arch[0].Team != "platform" || arch[0].LastSeen != 111 {
		t.Fatalf("archive entry fields lost across restart: %+v", arch[0])
	}
	if ap := hub2.LookupArchiveByNodeID("node-old"); ap == nil {
		t.Fatal("LookupArchiveByNodeID lost after restart - stale-id chain archive hop broken")
	}
	if ap := hub2.LookupArchiveByNick("bob_dev"); ap == nil || ap.NodeID != "node-old2" {
		t.Fatalf("LookupArchiveByNick lost after restart: %+v", ap)
	}
}

// GC policy: disk and memory share the 500-entry ring; the same cap trims
// the persisted file.
func TestIssue5727ArchiveCapAppliesOnDisk(t *testing.T) {
	dir := t.TempDir()
	hub := newHub5727(t, dir)
	for i := 0; i < maxArchiveEntries+10; i++ {
		hub.ArchivePeer(Participant{NodeID: fmt.Sprintf("node-%04d", i), HumanNick: fmt.Sprintf("user%04d", i)})
	}
	entries, err := LoadPeerArchive(dir)
	if err != nil {
		t.Fatalf("LoadPeerArchive: %v", err)
	}
	if len(entries) != maxArchiveEntries {
		t.Fatalf("disk ring = %d entries, want %d", len(entries), maxArchiveEntries)
	}
	if entries[0].NodeID != "node-0010" {
		t.Fatalf("oldest entry not evicted on disk: %s", entries[0].NodeID)
	}
}

// A corrupt archive file must not be silently replaced: saves are refused
// (same policy as trusted-peers) so the only historical record survives
// for manual recovery.
func TestIssue5727ArchiveCorruptFileNotClobbered(t *testing.T) {
	dir := t.TempDir()
	garbage := []byte("{not valid json")
	if err := os.WriteFile(filepath.Join(dir, peerArchiveFile), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	hub := newHub5727(t, dir)
	if got := hub.Archive(); len(got) != 0 {
		t.Fatalf("corrupt archive should load empty, got %d entries", len(got))
	}
	hub.ArchivePeer(Participant{NodeID: "node-x", HumanNick: "x_dev"})
	data, err := os.ReadFile(filepath.Join(dir, peerArchiveFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(garbage) {
		t.Fatal("corrupt archive file was overwritten although persist should be blocked")
	}
}

// Feature 1: receipts for a multi-recipient message stay queryable per
// recipient instead of collapsing to one last-write-wins entry.
func TestIssue5727PerRecipientDeliveryReceipts(t *testing.T) {
	hub := newHub5727(t, t.TempDir())
	mid := "msg-multi"
	hub.HandleReceipt(Receipt{MessageID: mid, Status: StatusDelivered, FromNodeID: "node-c", Timestamp: 1})
	hub.HandleReceipt(Receipt{MessageID: mid, Status: StatusRejected, FromNodeID: "node-b", Reason: "auto-rejected by policy", Timestamp: 2})

	rs := hub.DeliveryReceipts(mid)
	if len(rs) != 2 {
		t.Fatalf("per-recipient receipts = %d, want 2", len(rs))
	}
	if rs[0].FromNodeID != "node-b" || rs[0].Status != StatusRejected || rs[0].Reason == "" {
		t.Fatalf("recipient[0] = %+v, want node-b rejected with reason", rs[0])
	}
	if rs[1].FromNodeID != "node-c" || rs[1].Status != StatusDelivered {
		t.Fatalf("recipient[1] = %+v, want node-c delivered", rs[1])
	}

	// Legacy surface unchanged: single receipt, last write wins.
	if r, ok := hub.GetReceipt(mid); !ok || r.FromNodeID != "node-b" {
		t.Fatalf("GetReceipt compatibility broken: %+v ok=%v", r, ok)
	}

	if got := hub.DeliveryReceipts("unknown-id"); got != nil {
		t.Fatalf("unknown id should return nil, got %+v", got)
	}
}

func TestIssue5727RecentDeliveryReceiptIDsNewestFirst(t *testing.T) {
	hub := newHub5727(t, t.TempDir())
	for i := 0; i < 3; i++ {
		hub.HandleReceipt(Receipt{MessageID: fmt.Sprintf("m%d", i), Status: StatusDelivered, FromNodeID: "node-b"})
	}
	ids := hub.RecentDeliveryReceiptIDs(2)
	if len(ids) != 2 || ids[0] != "m2" || ids[1] != "m1" {
		t.Fatalf("recent ids = %v, want [m2 m1]", ids)
	}
}

// Direct sends record a send-time disposition: failed (with the transport
// error) or sent (handed to transport, outcome unknown). A later ACK from
// the same recipient overwrites the disposition on the same record.
func TestIssue5727DirectSendDispositionAndACKUpgrade(t *testing.T) {
	hub := newHub5727(t, t.TempDir())
	hub.UpdatePeers([]Participant{{NodeID: "node-b", HumanNick: "bob_dev", Endpoint: "http://127.0.0.1:1"}})

	oldDelay := PeerRetryDelayFn
	PeerRetryDelayFn = func(int) time.Duration { return 0 }
	defer func() { PeerRetryDelayFn = oldDelay }()

	msg, err := hub.SendDirectMsg(context.Background(), "node-b", RoleHuman, "hello", nil)
	if err == nil {
		t.Skip("port 1 accepted a connection in this environment; cannot assert failure path")
	}
	rs := hub.DeliveryReceipts(msg.ID)
	if len(rs) != 1 {
		t.Fatalf("dispositions = %d, want 1", len(rs))
	}
	if rs[0].Status != StatusFailed || rs[0].FromNodeID != "node-b" || rs[0].Reason == "" {
		t.Fatalf("failed disposition wrong: %+v", rs[0])
	}

	hub.HandleReceipt(Receipt{MessageID: msg.ID, Status: StatusDelivered, FromNodeID: "node-b", Timestamp: time.Now().UnixMilli()})
	rs = hub.DeliveryReceipts(msg.ID)
	if len(rs) != 1 || rs[0].Status != StatusDelivered {
		t.Fatalf("ACK should upgrade the same record: %+v", rs[0])
	}
}

// Broadcasts record one disposition per targeted recipient under the single
// broadcast message id, synchronously at send time.
func TestIssue5727BroadcastRecordsPerRecipientDispositions(t *testing.T) {
	hub := newHub5727(t, t.TempDir())
	hub.UpdatePeers([]Participant{
		{NodeID: "node-b", HumanNick: "bob_dev", Endpoint: "http://127.0.0.1:1"},
		{NodeID: "node-c", HumanNick: "carol_dev", Endpoint: "http://127.0.0.1:1"},
	})
	if err := hub.SendBroadcast(context.Background(), "team ping", nil); err != nil {
		t.Fatalf("SendBroadcast: %v", err)
	}
	ids := hub.RecentDeliveryReceiptIDs(1)
	if len(ids) != 1 {
		t.Fatalf("expected exactly one recorded message id, got %v", ids)
	}
	rs := hub.DeliveryReceipts(ids[0])
	if len(rs) != 2 {
		t.Fatalf("broadcast dispositions = %d, want 2 (one per recipient)", len(rs))
	}
	seen := map[string]bool{}
	for _, r := range rs {
		if r.Status != StatusSent && r.Status != StatusFailed {
			t.Fatalf("broadcast disposition status = %s, want sent or failed", r.Status)
		}
		seen[r.FromNodeID] = true
	}
	if !seen["node-b"] || !seen["node-c"] {
		t.Fatalf("broadcast disposition recipients = %v, want node-b and node-c", seen)
	}
}

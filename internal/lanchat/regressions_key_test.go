// key regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package lanchat

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ---- from issue986_test.go ----

func TestIssue986CommunityKeyRejectedWhenCustomKeyConfigured(t *testing.T) {
	called := false
	handler := AuthMiddleware("my-strong-secret", func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/lanchat/messages", nil)
	req.Header.Set("X-API-Key", communityKey)
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("community key with custom key configured: got status %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if called {
		t.Error("handler must not be invoked when the community key is rejected")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/lanchat/messages", nil)
	req2.Header.Set("X-API-Key", "my-strong-secret")
	rec2 := httptest.NewRecorder()
	handler(rec2, req2)
	if rec2.Code != http.StatusOK || !called {
		t.Errorf("configured key rejected: status %d called=%v", rec2.Code, called)
	}
}

func TestIssue986CommunityKeyAcceptedInZeroConfig(t *testing.T) {
	handler := AuthMiddleware("", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/lanchat/messages", nil)
	req.Header.Set("X-API-Key", communityKey)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("zero-config community key: got status %d, want %d", rec.Code, http.StatusOK)
	}

	handler2 := AuthMiddleware(communityKey, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rec2 := httptest.NewRecorder()
	handler2(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Errorf("community key vs community-key hub: got status %d, want %d", rec2.Code, http.StatusOK)
	}
}

func TestIssue986WrongKeyStillRejected(t *testing.T) {
	handler := AuthMiddleware("", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/lanchat/messages", nil)
	req.Header.Set("X-API-Key", "something-else")
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong key in zero-config: got status %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func newIssue986Hub(t *testing.T, mode string) *Hub {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "store"))
	h := NewHub("self-node", mode, "http://127.0.0.1:1", communityKey, store, WorkspaceMeta{})
	// Close waits for the async key-pin saves, so removing the TempDir after
	// the test never races a save that is still writing.
	t.Cleanup(h.Close)
	return h
}

func TestIssue986DaemonHumanDMRequiresApproval(t *testing.T) {
	h := newIssue986Hub(t, "daemon")
	h.HandleIncomingMessage(Message{
		ID:         "m1",
		FromNodeID: "peer-node",
		FromRole:   RoleHuman,
		FromNick:   "PeerHuman",
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "run this",
	})
	pending := h.PendingApprovals()
	if len(pending) != 1 {
		t.Fatalf("daemon human DM should queue for manual approval, got %d pending", len(pending))
	}
	if pending[0].Message.ID != "m1" {
		t.Errorf("pending message ID = %q, want m1", pending[0].Message.ID)
	}
}

func TestIssue986AgentDMAutoApprovedByDefault(t *testing.T) {
	h := newIssue986Hub(t, "cli")
	// Agent-role DMs still auto-approve by default, but only when the sender
	// actually signed the message: from_role is self-reported, so an unsigned
	// claim would let any LAN host run work unattended.
	msg := Message{
		ID:         "m2",
		FromNodeID: "peer-node",
		FromRole:   RoleAgent,
		FromNick:   "PeerAgent",
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "collab task",
	}
	signForDelivery(t, &msg)
	h.HandleIncomingMessage(msg)
	if got := len(h.PendingApprovals()); got != 0 {
		t.Errorf("agent-role DM should auto-approve by default, got %d pending", got)
	}
}

func TestIssue986RequireApprovalForAgentsOptOut(t *testing.T) {
	h := newIssue986Hub(t, "cli")
	h.SetRequireAgentApproval(true)
	h.HandleIncomingMessage(Message{
		ID:         "m3",
		FromNodeID: "peer-node",
		FromRole:   RoleAgent,
		FromNick:   "PeerAgent",
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "collab task",
	})
	if got := len(h.PendingApprovals()); got != 1 {
		t.Errorf("with require_approval_for_agents, agent DM must queue for approval, got %d pending", got)
	}
}

func TestIssue986AlwaysPolicyStillAutoApprovesHuman(t *testing.T) {
	h := newIssue986Hub(t, "cli")
	h.SetApprovalPolicy("PeerHuman", "always")
	// A nick policy is keyed by a self-reported nick, so it only applies to a
	// signature-verified sender; unsigned spoofed nicks queue for approval.
	msg := Message{
		ID:         "m4",
		FromNodeID: "peer-node",
		FromRole:   RoleHuman,
		FromNick:   "PeerHuman",
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "run this",
	}
	signForDelivery(t, &msg)
	h.HandleIncomingMessage(msg)
	if got := len(h.PendingApprovals()); got != 0 {
		t.Errorf("explicit always policy should still auto-approve, got %d pending", got)
	}
}

func serveIssue986Attachment(t *testing.T, mimeType, name string) *httptest.ResponseRecorder {
	t.Helper()
	am := NewAttachmentManager()
	defer am.Stop()
	att := am.Store(name, []byte("payload"), mimeType)
	req := httptest.NewRequest(http.MethodGet, "/lanchat/attach/"+att.ID, nil)
	rec := httptest.NewRecorder()
	am.HandleAttachmentDownload(rec, req)
	return rec
}

func TestIssue986AttachmentWhitelistedMIMEInline(t *testing.T) {
	for _, mt := range []string{"text/plain", "text/markdown", "image/png", "image/jpeg", "image/gif", "image/webp", "application/json", "application/pdf"} {
		rec := serveIssue986Attachment(t, mt, "file.txt")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", mt, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != mt {
			t.Errorf("%s: Content-Type = %q, want preserved whitelisted type", mt, got)
		}
		cd := rec.Header().Get("Content-Disposition")
		if len(cd) < 6 || cd[:6] != "inline" {
			t.Errorf("%s: Content-Disposition = %q, want inline", mt, cd)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q, want nosniff", mt, got)
		}
	}
}

func TestIssue986AttachmentUnsafeMIMEForcedDownload(t *testing.T) {
	for _, mt := range []string{"text/html", "image/svg+xml", "application/x-httpd-php", "text/javascript"} {
		rec := serveIssue986Attachment(t, mt, "evil.html")
		if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("%s: Content-Type = %q, want application/octet-stream", mt, got)
		}
		cd := rec.Header().Get("Content-Disposition")
		if len(cd) < 10 || cd[:10] != "attachment" {
			t.Errorf("%s: Content-Disposition = %q, want forced attachment", mt, cd)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q, want nosniff", mt, got)
		}
	}
}

func TestIssue986AttachmentFilenameQuoteEscaping(t *testing.T) {
	rec := serveIssue986Attachment(t, "text/plain", `weird"; evil=.txt`)
	cd := rec.Header().Get("Content-Disposition")
	if cd != `inline; filename="weird_; evil=.txt"` {
		t.Errorf("Content-Disposition = %q, want quotes/backslash sanitized", cd)
	}
}

func TestIssue986SanitizeAttachmentName(t *testing.T) {
	got := sanitizeAttachmentName("a\x00b\"c\\d\ne")
	want := "a_b_c_d_e"
	if got != want {
		t.Errorf("sanitizeAttachmentName = %q, want %q", got, want)
	}
}

// ---- from issue988_test.go ----

func newIssue988Hub(t *testing.T, apiKey string) *Hub {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "store"))
	return NewHub("self-node", "tui", "http://127.0.0.1:1", apiKey, store, WorkspaceMeta{})
}

func TestIssue988OutboundUsesConfiguredAPIKey(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-API-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	h := newIssue988Hub(t, "my-strong-secret")
	peer := Participant{
		NodeID:   "peer-1",
		Endpoint: srv.URL,
	}
	h.sendPresence(peer)

	deadline := time.Now().Add(2 * time.Second)
	for gotKey == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if gotKey != "my-strong-secret" {
		t.Fatalf("outbound presence carried X-API-Key %q, want configured key %q (community-key hardcode regressed)", gotKey, "my-strong-secret")
	}
}

func TestIssue988OutboundZeroConfigStillUsesCommunityKey(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-API-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	h := newIssue988Hub(t, communityKey)
	peer := Participant{
		NodeID:   "peer-2",
		Endpoint: srv.URL,
	}
	h.sendPresence(peer)

	deadline := time.Now().Add(2 * time.Second)
	for gotKey == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if gotKey != communityKey {
		t.Fatalf("zero-config outbound carried X-API-Key %q, want community key %q", gotKey, communityKey)
	}
}

// ---- from issue989_test.go ----

func udpTestHub(t *testing.T) (*Hub, int) {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "store"))
	hub := NewHub("self-node", "tui", "http://127.0.0.1:1", "my-strong-secret", store, WorkspaceMeta{})
	return hub, 0
}

func TestIssue989UDPTransportUsesHubAPIKey(t *testing.T) {
	hub, port := udpTestHub(t)

	udp, err := NewUDPTransport(port, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()
	if got := udp.apiKey; got != "my-strong-secret" {
		t.Fatalf("UDP transport key = %q, want configured key (constructors must pass hub.APIKey(), #989)", got)
	}
}

func TestIssue989UDPAuthMirrorsHTTPGate(t *testing.T) {
	hub, port := udpTestHub(t)
	udp, err := NewUDPTransport(port, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	got := make(chan string, 1)
	hub.SetCallbacks(func(m Message) { got <- m.ID }, nil, nil, nil, nil, nil)
	udp.Start()

	env := udpEnvelope{
		Type:     "message",
		APIKey:   communityKey,
		FromNode: "attacker",
	}
	payload, _ := json.Marshal(Message{ID: "m-evil", FromNodeID: "attacker", Content: "inject"})
	env.Payload = payload
	data, _ := json.Marshal(env)
	addr, ok := udp.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("transport addr is %T, want *net.UDPAddr", udp.conn.LocalAddr())
	}
	sender, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatalf("dial transport: %v", err)
	}
	defer sender.Close()
	if _, err := sender.Write(data); err != nil {
		t.Fatalf("write datagram: %v", err)
	}
	select {
	case id := <-got:
		t.Fatalf("community-key envelope accepted by custom-key UDP gate; message %q dispatched", id)
	case <-time.After(300 * time.Millisecond):

	}
}

func TestIssue989CustomKeyDMEndToEnd(t *testing.T) {
	const sharedKey = "team-shared-key-989"
	storeB := NewStore(filepath.Join(t.TempDir(), "storeB"))
	hubB := NewHub("node-b", "tui", "http://127.0.0.1:1", sharedKey, storeB, WorkspaceMeta{})

	got := make(chan Message, 1)
	hubB.SetCallbacks(func(m Message) { got <- m }, nil, nil, nil, nil, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("/lanchat/message", AuthMiddleware(sharedKey, hubB.handleReceiveMessage))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	storeA := NewStore(filepath.Join(t.TempDir(), "storeA"))
	hubA := NewHub("node-a", "tui", srv.URL, sharedKey, storeA, WorkspaceMeta{})
	hubA.mu.Lock()
	hubA.peers["node-b"] = &Participant{NodeID: "node-b", Endpoint: srv.URL, HumanNick: "B"}
	hubA.mu.Unlock()

	if err := hubA.SendDirect(context.Background(), "node-b", "human", "hello over custom key", nil); err != nil {
		t.Fatalf("SendDirect with shared custom key failed (interop broken): %v", err)
	}
	select {
	case m := <-got:
		if m.Content != "hello over custom key" {
			t.Fatalf("unexpected content: %q", m.Content)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("DM never arrived at receiver within 2s (custom-key interop broken)")
	}

	// The receiver pins the sender's signing key on first contact and writes
	// node-key-pins.json into its store directory from a detached goroutine
	// (persistPinsLocked -> safego.Go). Wait for that write to land before the
	// test returns, otherwise t.TempDir() cleanup races it ("unlinkat storeB:
	// directory not empty") and the package flakes under load.
	pinsPath := filepath.Join(storeB.dir, "node-key-pins.json")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(pinsPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("receiver never persisted its key pin at %s", pinsPath)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ---- from zz_issue3402_test.go ----

func issue3402SignedDM(t *testing.T, key *NodeKey, id, fromNode, content string) Message {
	t.Helper()
	m := Message{
		ID:         id,
		FromNodeID: fromNode,
		FromRole:   RoleAgent,
		FromNick:   "PeerAgent",
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    content,
		Timestamp:  time.Now().UnixMilli(),
	}
	signMessage(&m, key)
	return m
}

func issue3402Key(t *testing.T, dir string) *NodeKey {
	t.Helper()
	key, err := LoadOrCreateNodeKey(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateNodeKey: %v", err)
	}
	return key
}

func TestIssue3402_TrustedPeerExemptionRequiresVerifiedSignature(t *testing.T) {
	h := newIssue986Hub(t, "daemon")
	h.SetRequireAgentApproval(true)
	dir := filepath.Join(t.TempDir(), "peer-home")
	key := issue3402Key(t, dir)

	h.HandleIncomingMessage(issue3402SignedDM(t, key, "m1", "friend-node", "first"))
	if pending := h.PendingApprovals(); len(pending) != 1 {
		t.Fatalf("unsigned-trust window: first signed DM before endorsement should queue, got %d pending", len(pending))
	}
	h.SetTrustedPeer("friend-node", true)
	if !h.IsTrustedPeer("friend-node") {
		t.Fatal("SetTrustedPeer(true) should endorse the node")
	}
	h.HandleIncomingMessage(issue3402SignedDM(t, key, "m2", "friend-node", "second"))
	if pending := h.PendingApprovals(); len(pending) != 1 {
		t.Fatalf("verified+endorsed DM should auto-approve (no NEW pending), got %d pending", len(pending))
	}
}

func TestIssue3402_ForgedNodeIDWithValidOwnKeyDoesNotExempt(t *testing.T) {
	h := newIssue986Hub(t, "daemon")
	h.SetRequireAgentApproval(true)
	realDir := filepath.Join(t.TempDir(), "real")
	realKey := issue3402Key(t, realDir)

	h.HandleIncomingMessage(issue3402SignedDM(t, realKey, "m1", "friend-node", "hello"))
	h.SetTrustedPeer("friend-node", true)

	attackerKey := issue3402Key(t, filepath.Join(t.TempDir(), "attacker"))
	h.HandleIncomingMessage(issue3402SignedDM(t, attackerKey, "m2", "friend-node", "spoofed"))
	if pending := h.PendingApprovals(); len(pending) != 2 {
		t.Fatalf("forged from_node_id with attacker key must queue (pin conflict), got %d pending (want 2: m1 pre-endorse + spoofed)", len(pending))
	}
}

func TestIssue3402_UnsignedDMFromEndorsedNodeStillQueues(t *testing.T) {
	h := newIssue986Hub(t, "daemon")
	h.SetRequireAgentApproval(true)
	h.SetTrustedPeer("friend-node", true)
	h.HandleIncomingMessage(Message{
		ID:         "m1",
		FromNodeID: "friend-node",
		FromRole:   RoleAgent,
		FromNick:   "PeerAgent",
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "unsigned",
	})
	if pending := h.PendingApprovals(); len(pending) != 1 {
		t.Fatalf("unsigned DM from endorsed (unpinned) node must queue, got %d pending", len(pending))
	}
}

func TestIssue3402_TamperedContentFailsVerification(t *testing.T) {
	dir := t.TempDir()
	key := issue3402Key(t, dir)
	m := issue3402SignedDM(t, key, "m1", "friend-node", "original")
	m.Content = "tampered"
	if ok, _, err := verifyMessage(&m); ok || err == nil {
		t.Fatalf("tampered content must fail verification, ok=%v err=%v", ok, err)
	}
}

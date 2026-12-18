package lanchat

import (
	"crypto/ed25519"
	"path/filepath"
	"testing"
	"time"
)

func newApprovalHub(t *testing.T) *Hub {
	t.Helper()
	return NewHub("self-node", "tui", "http://127.0.0.1:1", "", NewStore(filepath.Join(t.TempDir(), "store")), WorkspaceMeta{})
}

// signForDelivery signs msg with a throwaway peer key, the way a real peer's
// message arrives at HandleIncomingMessage (which verifies it and sets
// msg.Verified).
func signForDelivery(t *testing.T, msg *Message) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generating peer key: %v", err)
	}
	signMessage(msg, &NodeKey{Private: priv, Public: pub})
	if ok, _, err := verifyMessage(msg); !ok {
		t.Fatalf("signing test message %s: ok=%v err=%v", msg.ID, ok, err)
	}
}

// directAgentMsg builds a message addressed to this node's agent role.
func directAgentMsg(id, fromNick, fromRole string) Message {
	return Message{
		ID:         id,
		FromNodeID: "peer-node",
		FromNick:   fromNick,
		FromRole:   fromRole,
		ToNodeID:   "self-node",
		ToRole:     RoleAgent,
		Content:    "run the tests please",
		Timestamp:  time.Now().UnixMilli(),
	}
}

// A nick policy is a grant to execute work without a human in the loop, so it
// must only apply to a signature-verified message. FromNick is self-reported:
// before the Verified gate any LAN host could send from_role=agent,
// from_nick=alice and get auto-approved.
func TestAutoApprovalRequiresVerifiedMessage(t *testing.T) {
	h := newApprovalHub(t)
	h.SetApprovalPolicy("alice", "always")

	unsigned := directAgentMsg("m1", "alice", RoleHuman)
	if unsigned.Verified {
		t.Fatal("test message must start unverified")
	}
	approved, rejected := h.decideAutoApprovalLocked(unsigned)
	if approved || rejected {
		t.Fatalf("unverified message with a matching nick policy: approved=%v rejected=%v, want both false (pending approval)", approved, rejected)
	}

	signed := directAgentMsg("m2", "alice", RoleHuman)
	signForDelivery(t, &signed)
	signed.Verified = true
	approved, rejected = h.decideAutoApprovalLocked(signed)
	if !approved || rejected {
		t.Fatalf("verified message with policy=always: approved=%v rejected=%v, want approved", approved, rejected)
	}

	h.SetApprovalPolicy("bob", "never")
	never := directAgentMsg("m3", "bob", RoleHuman)
	never.Verified = true
	if approved, rejected = h.decideAutoApprovalLocked(never); approved || !rejected {
		t.Fatalf("verified message with policy=never: approved=%v rejected=%v, want rejected", approved, rejected)
	}
	unverifiedNever := directAgentMsg("m4", "bob", RoleHuman)
	if approved, rejected = h.decideAutoApprovalLocked(unverifiedNever); approved || rejected {
		t.Fatalf("unverified message with policy=never: approved=%v rejected=%v, want both false (pending approval)", approved, rejected)
	}
}

// The agent role path auto-approves when agent approvals are off. That is a
// policy decision about *agent* messages, not about anybody who claims to be
// one: unverified senders still land in the pending queue.
func TestAutoApprovalAgentRoleRequiresVerifiedMessage(t *testing.T) {
	h := newApprovalHub(t)
	h.SetRequireAgentApproval(false)

	unsigned := directAgentMsg("m1", "peer", RoleAgent)
	if approved, _ := h.decideAutoApprovalLocked(unsigned); approved {
		t.Fatal("unverified message claiming from_role=agent was auto-approved")
	}

	signed := directAgentMsg("m2", "peer", RoleAgent)
	signForDelivery(t, &signed)
	signed.Verified = true
	if approved, _ := h.decideAutoApprovalLocked(signed); !approved {
		t.Fatal("verified agent message must still auto-approve when agent approvals are off")
	}
}

// End to end through HandleIncomingMessage: an unsigned spoofed message is
// queued for human approval instead of running, and no auto-approve receipt
// is sent for it.
func TestHandleIncomingMessageDoesNotAutoApproveSpoofedNick(t *testing.T) {
	h := newApprovalHub(t)
	h.SetApprovalPolicy("alice", "always")

	var autoApproved []Message
	h.SetOnAutoApprove(func(m Message) { autoApproved = append(autoApproved, m) })

	msg := directAgentMsg("spoof-1", "alice", RoleHuman)
	h.HandleIncomingMessage(msg)

	if len(autoApproved) != 0 {
		t.Fatalf("spoofed unsigned message was auto-approved: %+v", autoApproved[0])
	}
	h.mu.RLock()
	pending := len(h.pendingApproval)
	h.mu.RUnlock()
	if pending != 1 {
		t.Fatalf("pending approvals = %d, want 1 (the spoofed message must wait for a human)", pending)
	}
}

package lanchat

import (
	"testing"
	"time"
)

// PendingApprovals prunes entries that expired since the last inbound
// message (the tui2 approval dialog lists the queue on open) and keeps the
// fresh ones.
func TestPendingApprovalsPrunesExpired(t *testing.T) {
	h := NewHub("node", "test", "http://node", "key", NewStore(t.TempDir()), WorkspaceMeta{})
	t.Cleanup(h.Close)
	old := Message{ID: "old", FromNick: "alice", FromRole: RoleHuman, Content: "stale"}
	fresh := Message{ID: "fresh", FromNick: "alice", FromRole: RoleHuman, Content: "new"}
	h.mu.Lock()
	h.pendingApproval = append(h.pendingApproval,
		PendingAgentMsg{Message: old, Received: time.Now().Add(-pendingApprovalTTL - time.Minute)},
		PendingAgentMsg{Message: fresh, Received: time.Now()})
	h.mu.Unlock()

	got := h.PendingApprovals()
	if len(got) != 1 || got[0].Message.ID != "fresh" {
		t.Fatalf("pending after prune = %+v, want only the fresh request", got)
	}
	h.mu.RLock()
	queued := len(h.pendingApproval)
	h.mu.RUnlock()
	if queued != 1 {
		t.Fatalf("queue still holds %d entries after PendingApprovals", queued)
	}
}

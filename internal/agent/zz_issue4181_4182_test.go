package agent

import "testing"

func TestReverifyFailedMutationDoesNotAdvance(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "No matches found", false, 2)

	for i := 3; i <= 8; i++ {
		s.recordToolResult("edit_file", `{"path":"a.go"}`, "old_text not found", true, i)
	}

	if msg := s.checkStaleTrap("The fix is complete, everything works now.", 9); msg != "" {
		t.Fatalf("failed mutations must not stale the observation, got: %s", msg)
	}
}

func TestReverifySuccessfulMutationStillAdvances(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "No matches found", false, 2)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 3)
	msg := s.checkStaleTrap("The fix is complete, everything works now.", 9)
	if msg == "" {
		t.Fatal("successful mutation must still stale the observation")
	}
}

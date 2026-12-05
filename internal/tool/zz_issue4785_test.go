package tool

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// #4785 (S-14/S-25): the first blocked DM must carry the precise countdown
// and a bounded retry instruction. Pre-fix behavior gave no retry semantics
// and forced blind sleeps of unvalidated length.

var issue4785SecondsRE = regexp.MustCompile(`use sleep tool with seconds=(\d+)`)

func issue4785RetrySeconds(t *testing.T, msg string) int {
	t.Helper()
	m := issue4785SecondsRE.FindStringSubmatch(msg)
	if m == nil {
		t.Fatalf("rate-limit message lacks bounded retry instruction: %q", msg)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("retry seconds not numeric: %v", err)
	}
	return n
}

func TestIssue4785DoSendSurfacesRetryInstructionOnFirstBlock(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Role:      "dev",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	r, err := tool.doSend(ctx, "urgent update", []string{"node-bob"}, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r.IsError {
		t.Fatal("blocked DM must return an error result")
	}
	if !strings.Contains(r.Content, "rate-limited") {
		t.Fatalf("first blocked send must say rate-limited, got: %s", r.Content)
	}
	issue4785RetrySeconds(t, r.Content)
}

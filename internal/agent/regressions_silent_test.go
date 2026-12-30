// silent regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue1177_test.go ----

func TestIssue1177_CrossTurnConflictEscalates(t *testing.T) {
	s := newReasonActionState()

	if hint := s.checkAlignment("Let me run the tests to verify the fix.",
		[]toolCallInfo{{Name: "git_add"}}); hint != "" {
		t.Fatalf("statement turn must not escalate: %s", hint)
	}

	if hint := s.checkAlignment("", []toolCallInfo{{Name: "edit_file"}}); hint != "" {
		t.Fatalf("conflict turn must not escalate immediately: %s", hint)
	}

	s.checkAlignment("", []toolCallInfo{{Name: "read_file"}})

	hint := s.checkAlignment("", []toolCallInfo{{Name: "read_file"}})
	if hint == "" {
		t.Fatal("cross-turn conflict (verify stated, fix materialized later) never escalated")
	}
	if !strings.Contains(hint, "verify") || !strings.Contains(hint, "edit_file") {
		t.Fatalf("warning should name the stated intent and the cross-turn conflicting tool, got: %s", hint)
	}
	if s.warnings != 1 {
		t.Fatalf("expected exactly 1 warning, got %d", s.warnings)
	}
}

func TestIssue1177_PureTextStatementTurnRegistersPending(t *testing.T) {
	s := newReasonActionState()

	if hint := s.checkAlignment("Let me verify the fix works.", nil); hint != "" {
		t.Fatalf("statement turn must not escalate: %s", hint)
	}
	if len(s.pending) != 1 {
		t.Fatalf("pure-text statement turn must register a pending intent, got %d", len(s.pending))
	}

	s.checkAlignment("", []toolCallInfo{{Name: "edit_file"}})

	s.checkAlignment("", []toolCallInfo{{Name: "read_file"}})

	if hint := s.checkAlignment("", []toolCallInfo{{Name: "read_file"}}); hint == "" {
		t.Fatal("intent stated on a pure-text turn never escalated despite a later conflicting action")
	}
	if s.warnings != 1 {
		t.Fatalf("expected exactly 1 warning, got %d", s.warnings)
	}
}

func TestIssue1177_InWindowFulfillmentStillSilent(t *testing.T) {
	s := newReasonActionState()
	turns := [][]toolCallInfo{
		{{Name: "git_add"}},
		{{Name: "edit_file"}},
		{{Name: "run_command"}},
	}
	for i, tcs := range turns {
		if hint := s.checkAlignment("I should verify the results.", tcs); hint != "" {
			t.Fatalf("turn %d: in-window fulfillment must stay silent: %s", i+1, hint)
		}
	}
	if s.warnings != 0 {
		t.Fatalf("fulfilled intent produced %d warnings, want 0", s.warnings)
	}
	if len(s.pending) != 0 {
		t.Fatalf("fulfilled intent should resolve silently, %d still pending", len(s.pending))
	}
}

func TestIssue1177_NonConflictingCrossTurnStillSilent(t *testing.T) {
	s := newReasonActionState()

	s.checkAlignment("Let me run the tests to verify the fix.",
		[]toolCallInfo{{Name: "git_add"}})

	for i := 0; i < raAlignmentWindow+1; i++ {
		if hint := s.checkAlignment("", []toolCallInfo{{Name: "read_file"}}); hint != "" {
			t.Fatalf("turn %d: non-conflicting cross-turn actions must stay silent: %s", i+2, hint)
		}
	}
	if s.warnings != 0 {
		t.Fatalf("non-conflicting cross-turn actions produced %d warnings, want 0", s.warnings)
	}
	if len(s.pending) != 0 {
		t.Fatalf("intent without conflict should drain silently, %d still pending", len(s.pending))
	}
}

// ---- from zz_issue4805_test.go ----

func coArgs(t *testing.T, branch, path string, create bool) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"branch": branch, "path": path, "create": create})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIssue4805_CheckoutAdvisoryOnSharedTree(t *testing.T) {
	a := &Agent{workingDir: "/Volumes/new/ggai/ggcode"}

	adv := a.checkoutAdvisory("git_checkout", coArgs(t, "fix-1234", "", false))
	if adv == "" {
		t.Fatal("switch to a fix branch in the shared tree must advise")
	}
	if !strings.Contains(adv, "fix-1234") || !strings.Contains(adv, "#4805") {
		t.Fatalf("advisory must name branch and tag, got %q", adv)
	}
	if a.checkoutAdvisory("git_checkout", coArgs(t, "fix-1234", "", true)) == "" {
		t.Fatal("create-and-switch must advise identically")
	}
}

func TestIssue4805_CheckoutAdvisorySilentCases(t *testing.T) {
	a := &Agent{workingDir: "/Volumes/new/ggai/ggcode"}

	if got := a.checkoutAdvisory("git_checkout", coArgs(t, "main", "", false)); got != "" {
		t.Fatalf("returning to trunk must stay silent, got %q", got)
	}
	if got := a.checkoutAdvisory("git_checkout", coArgs(t, "fix-1", "/repo/.ggcode/worktrees/w1", false)); got != "" {
		t.Fatalf("worktree path must stay silent, got %q", got)
	}
	if got := a.checkoutAdvisory("git_status", []byte(`{}`)); got != "" {
		t.Fatal("other tools must stay silent")
	}
	wa := &Agent{workingDir: "/repo/.ggcode/worktrees/w2"}
	if got := wa.checkoutAdvisory("git_checkout", coArgs(t, "fix-1", "", false)); got != "" {
		t.Fatalf("agent cwd inside a worktree must stay silent, got %q", got)
	}
	if got := a.checkoutAdvisory("git_checkout", []byte(`{}`)); got != "" {
		t.Fatal("missing branch must stay silent")
	}
}

// ---- from zz_issue5843_stream_test.go ----

// Fix-ref pin for issue #5843 direction 1: a user-approved execution keeps
// the run's streaming event channel live - it acknowledges execution start
// and emits still-running heartbeats for long tools. References the new
// gate symbols, so it only compiles at the fix (documented compile-pin).

type streamCollector5843 struct {
	mu     sync.Mutex
	events []provider.StreamEvent
}

func (c *streamCollector5843) onEvent(ev provider.StreamEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, ev)
}

func (c *streamCollector5843) systemTexts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, ev := range c.events {
		if ev.Type == provider.StreamEventSystem {
			out = append(out, ev.Text)
		}
	}
	return out
}

func TestIssue5843_ApprovedExecutionStreamsAckAndHeartbeat(t *testing.T) {
	if approvedToolHeartbeatInterval > 200*time.Millisecond {
		old := approvedToolHeartbeatInterval
		approvedToolHeartbeatInterval = 25 * time.Millisecond
		defer func() { approvedToolHeartbeatInterval = old }()
	}
	probe := &probe5843Tool{sleep: 120 * time.Millisecond}
	coll := &streamCollector5843{}
	a := new5843GateAgent(allowAll5843, nil, probe)

	res := a.executeToolWithPermissionGate(context.Background(), tc5843, coll.onEvent)
	if res.IsError {
		t.Fatalf("probe must succeed, got: %s", res.Content)
	}
	if probe.count() != 1 {
		t.Fatalf("probe must run exactly once, got %d", probe.count())
	}
	texts := coll.systemTexts()
	var ack, beat bool
	for _, txt := range texts {
		if strings.Contains(txt, "approved - executing") {
			ack = true
		}
		if strings.Contains(txt, "still running") {
			beat = true
		}
	}
	if !ack {
		t.Fatalf("user-approved execution must acknowledge its start on the stream, got system events: %v", texts)
	}
	if !beat {
		t.Fatalf("long approved execution must emit still-running heartbeats, got system events: %v", texts)
	}
}

func TestIssue5843_HeartbeatSilentWithoutApproval(t *testing.T) {
	if approvedToolHeartbeatInterval > 200*time.Millisecond {
		old := approvedToolHeartbeatInterval
		approvedToolHeartbeatInterval = 25 * time.Millisecond
		defer func() { approvedToolHeartbeatInterval = old }()
	}
	probe := &probe5843Tool{sleep: 120 * time.Millisecond}
	coll := &streamCollector5843{}
	a := new5843GateAgent(allowAll5843, nil, probe)
	// Neutralize the Ask gate: with no policy there is no approval gate,
	// so the execution is NOT user-approved and must stay silent.
	a.policy = nil

	res := a.executeToolWithPermissionGate(context.Background(), tc5843, coll.onEvent)
	if res.IsError {
		t.Fatalf("probe must succeed, got: %s", res.Content)
	}
	if texts := coll.systemTexts(); len(texts) != 0 {
		t.Fatalf("non-approved executions must stay silent on the stream, got: %v", texts)
	}
}

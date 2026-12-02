package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/topcheer/ggcode/internal/permission"
)

// Regression for the user report: while the approval panel (bypass mode
// approval) was up, the composer kept focus with a half-written prompt in it.
// Every key aimed at the panel was appended to that prompt, the y/n/a
// shortcuts were dead (#5843 guards them behind an empty composer), and the
// first Enter - meant as "confirm" - sent the whole string to the agent via
// queueApprovalGateSubmission.
//
// Contract now: a non-empty composer is stashed when the gate opens (shown on
// the panel), the gate owns the keyboard, and the draft is restored into the
// composer on every resolution path.

const draftText = "做完之后帮我做一个漂亮的演示视频"

// awaitApprovalDecision reads the gate's answer with a bound. approvalRespond
// delivers it from a safego goroutine, so a non-blocking receive right after
// Update races the scheduler: under GOMAXPROCS=1 (verify-ci's low-load tier)
// the goroutine never runs in between and the test failed 200/200.
func awaitApprovalDecision(t *testing.T, ch <-chan permission.Decision) permission.Decision {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the approval decision")
		return permission.Decision(0)
	}
}

func newDraftGateModel(t *testing.T) (Model, chan permission.Decision) {
	t.Helper()
	m := newTestModel()
	ch := make(chan permission.Decision, 1)
	m.mode = permission.BypassMode
	m.input.SetValue(draftText)
	updated, _ := m.Update(ApprovalMsg{ToolName: "Multi File Write", Input: `{"files":[]}`, Response: ch})
	m = updated.(Model)
	if m.pendingApproval == nil {
		t.Fatal("setup: approval gate did not open")
	}
	return m, ch
}

func TestApprovalGate_StashesComposerDraftOnOpen(t *testing.T) {
	m, _ := newDraftGateModel(t)
	if got := m.input.Value(); got != "" {
		t.Fatalf("composer must be emptied while the gate owns the keyboard, got %q", got)
	}
	if len(m.approvalDraftStash) != 1 || m.approvalDraftStash[0] != draftText {
		t.Fatalf("draft must be stashed verbatim, got %#v", m.approvalDraftStash)
	}
	panel := m.renderContextPanel()
	if !strings.Contains(panel, "Draft set aside") && !strings.Contains(panel, "已暂存") {
		t.Fatalf("panel must tell the user the draft was set aside:\n%s", panel)
	}
	if !strings.Contains(panel, "演示视频") {
		t.Fatalf("panel must preview the stashed draft:\n%s", panel)
	}
}

func TestApprovalGate_EnterConfirmsInsteadOfSendingDraft(t *testing.T) {
	m, ch := newDraftGateModel(t)
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(Model)
	if m.pendingApproval != nil {
		t.Fatal("Enter on the gate must confirm the highlighted option, not queue a submission")
	}
	if d := awaitApprovalDecision(t, ch); d != permission.Allow {
		t.Fatalf("Enter confirms the first option (Allow); got %v", d)
	}
	if got := m.pendingSubmissionCount(); got != 0 {
		t.Fatalf("the stashed draft must NOT be sent as a prompt; queued %d submission(s)", got)
	}
	if got := m.input.Value(); got != draftText {
		t.Fatalf("draft must be restored into the composer after the decision, got %q", got)
	}
}

func TestApprovalGate_LetterShortcutsWorkWithStashedDraft(t *testing.T) {
	m, ch := newDraftGateModel(t)
	updated, _ := m.Update(tea.KeyPressMsg{Text: "n"})
	m = updated.(Model)
	if m.pendingApproval != nil {
		t.Fatal("n must deny while the draft is stashed")
	}
	if d := awaitApprovalDecision(t, ch); d != permission.Deny {
		t.Fatalf("expected Deny, got %v", d)
	}
	if got := m.input.Value(); got != draftText {
		t.Fatalf("draft must survive a deny, got %q", got)
	}
}

func TestApprovalGate_AlwaysAllowRestoresDraft(t *testing.T) {
	m, _ := newDraftGateModel(t)
	updated, _ := m.Update(tea.KeyPressMsg{Text: "a"})
	m = updated.(Model)
	if m.pendingApproval != nil {
		t.Fatal("a must resolve the gate")
	}
	if got := m.input.Value(); got != draftText {
		t.Fatalf("draft must be restored after allow-always, got %q", got)
	}
}

func TestApprovalGate_ModeSwitchRestoresDraft(t *testing.T) {
	m, ch := newDraftGateModel(t)
	m.clearPendingApprovals() // what Shift+Tab / session switch do
	if got := m.input.Value(); got != draftText {
		t.Fatalf("closing the gate without a decision must give the draft back, got %q", got)
	}
	if d := awaitApprovalDecision(t, ch); d != permission.Deny {
		t.Fatalf("closing the gate still denies the pending tool call, got %v", d)
	}
}

func TestApprovalGate_RestoreMergesWithTextTypedDuringGate(t *testing.T) {
	m, _ := newDraftGateModel(t)
	// Remote decision (tunnel / browser) while the user has typed during the gate.
	m.input.SetValue("typed during the gate")
	m.handleApproval(permission.Allow)
	got := m.input.Value()
	if got != draftText+"\ntyped during the gate" {
		t.Fatalf("restore must keep both the draft and the newer text, got %q", got)
	}
}

func TestApprovalGate_EmptyComposerIsNotStashed(t *testing.T) {
	m := newTestModel()
	m.mode = permission.BypassMode
	ch := make(chan permission.Decision, 1)
	updated, _ := m.Update(ApprovalMsg{ToolName: "run_command", Input: "{}", Response: ch})
	m = updated.(Model)
	if len(m.approvalDraftStash) != 0 {
		t.Fatalf("nothing typed: nothing to stash, got %#v", m.approvalDraftStash)
	}
	if m.renderContextPanel() == "" {
		t.Fatal("gate must still render")
	}
}

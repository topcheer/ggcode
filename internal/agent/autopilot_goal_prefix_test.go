package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// The autopilot goal is conversation content, not a system-head segment. It
// used to ride the stable head, so declaring or clearing it rewrote
// messages[0] and turned the next request into a full prefix-cache miss. The
// goal now reaches the model through appends only: the turn-context tail of
// each new user turn, a header line on every strategist guidance message,
// and the post-compaction note. These tests pin all four properties.

func newCruiseAgentForGoal(mp *mockProvider) *Agent {
	// A typed nil would reach NewAgent as a non-nil interface and crash in
	// the mock's CountTokens; hand over an untyped nil instead.
	var p provider.Provider
	if mp != nil {
		p = mp
	}
	a := NewAgent(p, tool.NewRegistry(), "You are a coding assistant.", 0)
	a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.AutopilotMode))
	return a
}

func agentMessages(t *testing.T, a *Agent) []provider.Message {
	t.Helper()
	cm, ok := a.contextManager.(*ctxpkg.Manager)
	if !ok {
		t.Fatalf("context manager is %T, want *ctxpkg.Manager", a.contextManager)
	}
	return cm.Messages()
}

func textOf(msg provider.Message) string {
	var b strings.Builder
	for _, blk := range msg.Content {
		if blk.Type == "text" {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

func systemHead(t *testing.T, a *Agent) string {
	t.Helper()
	msgs := agentMessages(t, a)
	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatalf("no system head: %d messages", len(msgs))
	}
	return textOf(msgs[0])
}

func TestAutopilotGoalNeverRewritesSystemHead(t *testing.T) {
	a := newCruiseAgentForGoal(nil)
	a.maybeInjectStableSystemHead()
	before := systemHead(t, a)

	a.SetAutopilotGoal("ship the prompt-cache fix")
	a.maybeInjectStableSystemHead()
	if after := systemHead(t, a); after != before {
		t.Fatalf("declaring the goal rewrote the system head (%d -> %d bytes); head carries the goal: %t",
			len(before), len(after), strings.Contains(after, "ship the prompt-cache fix"))
	}

	a.ClearAutopilotGoal()
	a.maybeInjectStableSystemHead()
	if after := systemHead(t, a); after != before {
		t.Fatalf("clearing the goal rewrote the system head (%d -> %d bytes)", len(before), len(after))
	}

	if strings.Contains(before, "ACTIVE GOAL") {
		t.Fatalf("system head still carries an autopilot goal segment: %q", before)
	}
}

func TestAutopilotGoalRidesTurnContextTail(t *testing.T) {
	a := newCruiseAgentForGoal(nil)
	if got := a.renderVolatileTurnContext("hello"); strings.Contains(strings.ToLower(got), "autopilot goal") {
		t.Fatalf("goal section rendered without a goal: %q", got)
	}

	a.SetAutopilotGoal("migrate the config loader")
	// Not change-gated: every user turn while the goal is open carries it.
	for _, prompt := range []string{"first", "second"} {
		got := a.renderVolatileTurnContext(prompt)
		if !strings.HasPrefix(got, volatileTurnContextHeader) {
			t.Fatalf("prompt %q: tail block missing the volatile header: %q", prompt, got)
		}
		if !strings.Contains(got, autopilotGoalTailHeading) || !strings.Contains(got, "migrate the config loader") {
			t.Fatalf("prompt %q: tail block does not carry the goal: %q", prompt, got)
		}
	}

	a.ClearAutopilotGoal()
	if got := a.renderVolatileTurnContext("hello"); strings.Contains(got, "migrate the config loader") {
		t.Fatalf("cleared goal still rendered into the tail: %q", got)
	}

	// A goal left over from cruise mode must not leak once the mode changed.
	a.SetAutopilotGoal("stale goal")
	a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode))
	if got := a.renderVolatileTurnContext("hello"); strings.Contains(got, "stale goal") {
		t.Fatalf("goal rendered outside cruise mode: %q", got)
	}
}

func TestStrategistGuidanceCarriesAutopilotGoal(t *testing.T) {
	mp := &mockProvider{
		chatResponses: []*provider.ChatResponse{
			{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("Continue with step 2.")}}},
			{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("<GOAL_ACHIEVED/>\nAll steps done.")}}},
		},
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("Step 1 done.")}}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("Step 2 done.")}}}),
		},
	}
	a := newCruiseAgentForGoal(mp)
	a.SetAutopilotGoal("refactor the UI")

	if err := a.RunStream(context.Background(), "refactor the UI", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream failed: %v", err)
	}
	if a.hasAutopilotGoal() {
		t.Fatalf("goal must be cleared once the strategist declares it achieved")
	}

	var guidance string
	for _, msg := range agentMessages(t, a) {
		if msg.Role == "user" && strings.Contains(textOf(msg), "Continue with step 2.") {
			guidance = textOf(msg)
		}
	}
	if guidance == "" {
		t.Fatalf("strategist guidance was not injected as a user message")
	}
	if !strings.HasPrefix(guidance, "[Autopilot goal: refactor the UI]\n\nContinue with step 2.") {
		t.Fatalf("guidance does not lead with the active goal: %q", guidance)
	}
}

// A run can end while the goal is still open (here: the strategist is
// unavailable). The next user prompt then starts a new run with the goal
// active: the head must be byte-identical and the goal must arrive in the
// new user turn's tail.
func TestAutopilotGoalCrossesRunBoundaryWithoutHeadRewrite(t *testing.T) {
	mp := &mockProvider{
		chatErr: errors.New("strategist unavailable"),
		streamEvents: [][]provider.StreamEvent{
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("GOAL: tidy the docs\nPart 1 done.")}}}),
			streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("Part 2 done.")}}}),
		},
	}
	a := newCruiseAgentForGoal(mp)

	if err := a.RunStream(context.Background(), "tidy the docs", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if !a.hasAutopilotGoal() {
		t.Fatalf("precondition: the goal stays open when the strategist is unavailable")
	}
	head := systemHead(t, a)
	if strings.Contains(head, "tidy the docs") {
		t.Fatalf("declaring run: the goal leaked into the system head: %q", head)
	}

	if err := a.RunStream(context.Background(), "continue", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if after := systemHead(t, a); after != head {
		t.Fatalf("open goal rewrote the system head across the run boundary (%d -> %d bytes)", len(head), len(after))
	}

	msgs := agentMessages(t, a)
	var turn string
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && strings.HasPrefix(textOf(msgs[i]), "continue") {
			turn = textOf(msgs[i])
			break
		}
	}
	if turn == "" {
		t.Fatalf("second user turn not found in the context")
	}
	if !strings.Contains(turn, volatileTurnContextHeader) || !strings.Contains(turn, autopilotGoalTailHeading) || !strings.Contains(turn, "tidy the docs") {
		t.Fatalf("second user turn does not carry the goal in its tail: %q", turn)
	}
}

// compactForGoalNote fills the context past the summarizer's recent-window
// floor and compacts it, so the post-compaction note is injected.
func compactForGoalNote(t *testing.T, a *Agent, mp *mockProvider) []provider.Message {
	t.Helper()
	mp.chatResponses = []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("Earlier work: the loader was migrated.")}}},
	}
	for i := 0; i < 12; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		a.AddMessage(provider.Message{Role: role, Content: []provider.ContentBlock{
			provider.TextBlock(fmt.Sprintf("exchange %d: enough text to form a message group", i)),
		}})
	}

	cm, ok := a.contextManager.(*ctxpkg.Manager)
	if !ok {
		t.Fatalf("context manager is %T, want *ctxpkg.Manager", a.contextManager)
	}
	if err := cm.Summarize(context.Background(), mp); err != nil {
		t.Fatalf("Summarize failed: %v", err)
	}
	return cm.Messages()
}

// requireSystemNote returns the post-compaction system message carrying want.
func requireSystemNote(t *testing.T, msgs []provider.Message, want string) string {
	t.Helper()
	for _, msg := range msgs {
		if msg.Role == "system" && strings.Contains(textOf(msg), want) {
			return textOf(msg)
		}
	}
	t.Fatalf("no system message after compaction carries %q", want)
	return ""
}

// Compaction drops the conversation that carried the goal, so the runtime
// restores it deterministically through the post-compaction note - together
// with the task-board digest that used to own that note alone.
func TestAutopilotGoalRestoredAfterCompaction(t *testing.T) {
	mp := &mockProvider{}
	a := newCruiseAgentForGoal(mp)
	a.SetTaskBoardSnapshotter(func() string { return "Task board: 2 pending" })
	a.SetAutopilotGoal("finish the migration")

	note := requireSystemNote(t, compactForGoalNote(t, a, mp), "finish the migration")
	if !strings.Contains(note, "Task board: 2 pending") {
		t.Fatalf("goal and task board must share the post-compaction note: %q", note)
	}
}

// SetContextManager swaps the manager (session resume). The note provider
// must follow the new manager, or a later compaction silently drops the goal.
func TestAutopilotGoalNoteSurvivesContextManagerSwap(t *testing.T) {
	mp := &mockProvider{}
	a := newCruiseAgentForGoal(mp)
	a.SetTaskBoardSnapshotter(func() string { return "Task board: 1 pending" })
	a.SetAutopilotGoal("keep me across the swap")
	a.SetContextManager(ctxpkg.NewManager(128000))

	note := requireSystemNote(t, compactForGoalNote(t, a, mp), "keep me across the swap")
	if !strings.Contains(note, "Task board: 1 pending") {
		t.Fatalf("note lost the task-board digest after the manager swap: %q", note)
	}
}

// A cleared goal must not come back from the note after a later compaction.
func TestClearedAutopilotGoalStaysClearedAfterCompaction(t *testing.T) {
	mp := &mockProvider{}
	a := newCruiseAgentForGoal(mp)
	a.SetAutopilotGoal("already finished")
	a.ClearAutopilotGoal()

	for _, msg := range compactForGoalNote(t, a, mp) {
		if msg.Role == "system" && strings.Contains(textOf(msg), "already finished") {
			t.Fatalf("cleared goal resurrected by the post-compaction note: %q", textOf(msg))
		}
	}
}

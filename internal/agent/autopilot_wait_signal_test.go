package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// waitSignalProvider: the main model always ends its turn with text only;
// the strategist serves the scripted responses in order.
type waitSignalProvider struct {
	mockProvider
	turns               int32
	strategistCalls     int32
	strategistResponses []string
}

func (p *waitSignalProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	atomic.AddInt32(&p.turns, 1)
	events := []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "All work I can do right now is done."},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 5, OutputTokens: 1}},
	}
	ch := make(chan provider.StreamEvent, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

func (p *waitSignalProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	isStrategist := false
	for _, m := range messages {
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "autonomous task strategist") {
				isStrategist = true
			}
		}
	}
	text := "ok"
	if isStrategist {
		atomic.AddInt32(&p.strategistCalls, 1)
		if len(p.strategistResponses) > 0 {
			text = p.strategistResponses[0]
			p.strategistResponses = p.strategistResponses[1:]
		}
	}
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: text}}},
		Usage:   provider.TokenUsage{InputTokens: 5, OutputTokens: 1},
	}, nil
}

func TestStrategistWaitMarkerParsing(t *testing.T) {
	cases := []struct {
		name         string
		response     string
		wantWaiting  bool
		wantComplete bool
		wantGuidance string
	}{
		{
			name:         "canonical marker",
			response:     "<WAITING_FOR_EXTERNAL/>\nWaiting for PR review.",
			wantWaiting:  true,
			wantGuidance: "Waiting for PR review.",
		},
		{
			name:         "case insensitive marker",
			response:     "<waiting_for_external/> Waiting for CI to finish.",
			wantWaiting:  true,
			wantGuidance: "Waiting for CI to finish.",
		},
		{
			name:         "marker embedded after lead-in",
			response:     "Nothing actionable remains.\n<Waiting_For_External/> Human approval pending.",
			wantWaiting:  true,
			wantGuidance: "Human approval pending.",
		},
		{
			name:         "complete wins when both markers appear",
			response:     "<GOAL_ACHIEVED/>\n<WAITING_FOR_EXTERNAL/>\nAll work is verified.",
			wantComplete: true,
			wantGuidance: "<GOAL_ACHIEVED/>\n<WAITING_FOR_EXTERNAL/>\nAll work is verified.",
		},
		{
			name:         "marker after leading whitespace on its own line",
			response:     "  \t<Waiting_For_External/>   Deploy pending.",
			wantWaiting:  true,
			wantGuidance: "Deploy pending.",
		},
		{
			// The marker quoted or negated inside guidance is vocabulary, not a
			// signal: parking the run on it would stop work the strategist asked
			// to continue.
			name:         "marker quoted inside guidance is not a wait",
			response:     "Do not emit <WAITING_FOR_EXTERNAL/> yet: the build is still broken. Run go test ./... and fix the failures.",
			wantGuidance: "Do not emit <WAITING_FOR_EXTERNAL/> yet: the build is still broken. Run go test ./... and fix the failures.",
		},
		{
			name:         "marker at the end of a guidance sentence is not a wait",
			response:     "Continue with step 2, then 3; only stop with <waiting_for_external/> once CI is green.",
			wantGuidance: "Continue with step 2, then 3; only stop with <waiting_for_external/> once CI is green.",
		},
		{
			name:         "plain guidance is not a wait",
			response:     "Continue with step 2.",
			wantGuidance: "Continue with step 2.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &waitSignalProvider{strategistResponses: []string{tc.response}}
			a := NewAgent(p, tool.NewRegistry(), "", 0)
			result, err := a.runAutopilotStrategist(context.Background(), "done")
			if err != nil {
				t.Fatalf("runAutopilotStrategist: %v", err)
			}
			if result.Waiting != tc.wantWaiting {
				t.Fatalf("Waiting = %t, want %t", result.Waiting, tc.wantWaiting)
			}
			if result.Complete != tc.wantComplete {
				t.Fatalf("Complete = %t, want %t", result.Complete, tc.wantComplete)
			}
			if result.Guidance != tc.wantGuidance {
				t.Fatalf("Guidance = %q, want %q", result.Guidance, tc.wantGuidance)
			}
		})
	}
}

func TestCompactStrategistWaitReason(t *testing.T) {
	long := strings.Repeat("x", maxStrategistWaitReasonRunes+30)
	longCompact := compactStrategistWaitReason(long)
	if got := len([]rune(longCompact)); got != maxStrategistWaitReasonRunes+1 {
		t.Fatalf("long reason runes = %d, want %d (240 + ellipsis)", got, maxStrategistWaitReasonRunes+1)
	}
	if !strings.HasSuffix(longCompact, "…") {
		t.Fatalf("long reason must end with an ellipsis, got %q", longCompact)
	}

	exact := strings.Repeat("y", maxStrategistWaitReasonRunes)
	if got := compactStrategistWaitReason(exact); got != exact {
		t.Fatalf("exact-length reason must be unchanged, got %d runes", len([]rune(got)))
	}

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: " \n\t ", want: ""},
		{name: "first line only", in: "Waiting for PR review.\nSecond line ignored.", want: "Waiting for PR review."},
		{name: "leading blank lines trimmed", in: "\n\nWaiting for CI.", want: "Waiting for CI."},
		{name: "internal whitespace collapsed", in: "Waiting\t for   CI", want: "Waiting for CI"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := compactStrategistWaitReason(tc.in); got != tc.want {
				t.Fatalf("compactStrategistWaitReason(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestStripStrategistWaitingMarker(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "canonical", in: "<WAITING_FOR_EXTERNAL/> reason", want: "reason"},
		{name: "lowercase", in: "<waiting_for_external/> reason", want: "reason"},
		{name: "no marker", in: "reason", want: "reason"},
		{name: "marker only", in: "<WAITING_FOR_EXTERNAL/>", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripStrategistWaitingMarker(tc.in); got != tc.want {
				t.Fatalf("stripStrategistWaitingMarker(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func newWaitSignalAgent(p *waitSignalProvider, goal string) *Agent {
	a := NewAgent(p, tool.NewRegistry(), "", 0)
	a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.AutopilotMode))
	a.SetAutopilotGoal(goal)
	return a
}

func collectSystemEvents(a *Agent, prompt string) ([]string, error) {
	var events []string
	err := a.RunStream(context.Background(), prompt, func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			events = append(events, ev.Text)
		}
	})
	return events, err
}

// TestAutopilotWaitSignalEndsRunOnce pins the core contract: one strategist
// consultation, a clean run end, a retained goal, exactly one short system
// message, and no repeated goal/guidance injection into the context.
func TestAutopilotWaitSignalEndsRunOnce(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{
		"<WAITING_FOR_EXTERNAL/>\nWaiting for PR review.",
	}}
	a := newWaitSignalAgent(p, "watch CI and merge the PR once review passes")

	events, err := collectSystemEvents(a, "go")
	if err != nil {
		t.Fatalf("run error = %v, want a clean external-wait stop", err)
	}
	if got := atomic.LoadInt32(&p.strategistCalls); got != 1 {
		t.Fatalf("strategist consultations = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&p.turns); got != 1 {
		t.Fatalf("model turns = %d, want 1 (waiting must end the run)", got)
	}
	if !a.hasAutopilotGoal() {
		t.Fatal("autopilot goal must be retained across an external wait")
	}
	joined := strings.Join(events, "\n")
	if got := strings.Count(joined, "[Strategist: waiting for external state - Waiting for PR review.]"); got != 1 {
		t.Fatalf("waiting system messages = %d, want exactly 1; events:\n%s", got, joined)
	}
	if strings.Contains(joined, "goal achieved") || strings.Contains(joined, "autopilot complete") {
		t.Fatalf("waiting must not render as completion, events:\n%s", joined)
	}
	for _, msg := range agentMessages(t, a) {
		if msg.Role == "user" && strings.Contains(textOf(msg), "[Autopilot goal:") {
			t.Fatalf("waiting must not inject goal/guidance into the context: %q", textOf(msg))
		}
	}
}

// A wait reason that is empty still produces one useful generic message and
// keeps the run clean.
func TestAutopilotWaitSignalEmptyReasonUsesGenericText(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{"<WAITING_FOR_EXTERNAL/>"}}
	a := newWaitSignalAgent(p, "watch the external deploy")

	events, err := collectSystemEvents(a, "go")
	if err != nil {
		t.Fatalf("run error = %v", err)
	}
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "[Strategist: waiting for external state - no actionable work remains until the external state changes]") {
		t.Fatalf("generic waiting message missing, events:\n%s", joined)
	}
	if !a.hasAutopilotGoal() {
		t.Fatal("goal must stay open")
	}
}

func TestAutopilotWaitSignalCaseInsensitiveEndToEnd(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{"<waiting_for_external/> waiting for the nightly cron"}}
	a := newWaitSignalAgent(p, "monitor the nightly deploy")

	events, err := collectSystemEvents(a, "go")
	if err != nil {
		t.Fatalf("run error = %v", err)
	}
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "waiting for external state - waiting for the nightly cron") {
		t.Fatalf("lowercase marker not honored, events:\n%s", joined)
	}
	if !a.hasAutopilotGoal() {
		t.Fatal("goal must stay open after a lowercase wait marker")
	}
}

// Completion wins over waiting: the goal is cleared and the completion branch
// runs when both markers appear.
func TestAutopilotWaitSignalCompletePrecedenceEndToEnd(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{
		"<GOAL_ACHIEVED/>\n<WAITING_FOR_EXTERNAL/>\nEverything is verified.",
	}}
	a := newWaitSignalAgent(p, "ship the verified feature")

	events, err := collectSystemEvents(a, "go")
	if err != nil {
		t.Fatalf("run error = %v", err)
	}
	joined := strings.Join(events, "\n")
	if strings.Contains(joined, "waiting for external state") {
		t.Fatalf("completion must win over waiting, events:\n%s", joined)
	}
	if !strings.Contains(joined, "goal achieved - autopilot complete") {
		t.Fatalf("completion message missing, events:\n%s", joined)
	}
	if a.hasAutopilotGoal() {
		t.Fatal("goal must be cleared when completion wins")
	}
}

// The retained goal is usable by the next run: run 1 waits, run 2 completes
// with the same goal still active at start.
func TestAutopilotWaitSignalRetainedGoalResumesNextRun(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{
		"<WAITING_FOR_EXTERNAL/>\nWaiting for CI.",
		"<GOAL_ACHIEVED/>\nCI passed and everything is verified.",
	}}
	a := newWaitSignalAgent(p, "watch CI and finish the release")

	if _, err := collectSystemEvents(a, "go"); err != nil {
		t.Fatalf("first run error = %v", err)
	}
	if !a.hasAutopilotGoal() {
		t.Fatal("goal must survive the waiting run")
	}

	events, err := collectSystemEvents(a, "continue")
	if err != nil {
		t.Fatalf("second run error = %v", err)
	}
	if got := atomic.LoadInt32(&p.strategistCalls); got != 2 {
		t.Fatalf("strategist consultations = %d, want 2 (one per run)", got)
	}
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "goal achieved - autopilot complete") {
		t.Fatalf("second run did not complete, events:\n%s", joined)
	}
	if a.hasAutopilotGoal() {
		t.Fatal("goal must be cleared after the resumed run completes")
	}
}

// Normal guidance must keep the old behavior: injected as a user message
// headed by the active goal, and the run continues.
func TestAutopilotNormalGuidanceStillInjected(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{
		"Continue with step 2.",
		"<GOAL_ACHIEVED/>\nAll steps are verified.",
	}}
	a := newWaitSignalAgent(p, "finish the migration")

	if _, err := collectSystemEvents(a, "go"); err != nil {
		t.Fatalf("run error = %v", err)
	}
	if got := atomic.LoadInt32(&p.turns); got != 2 {
		t.Fatalf("model turns = %d, want 2 (guidance must continue the run)", got)
	}
	found := false
	for _, msg := range agentMessages(t, a) {
		if msg.Role == "user" && strings.Contains(textOf(msg), "[Autopilot goal: finish the migration]\n\nContinue with step 2.") {
			found = true
		}
	}
	if !found {
		t.Fatal("normal strategist guidance must still be injected with the goal header")
	}
}

func TestStrategistPromptDocumentsWaitingSignal(t *testing.T) {
	prompt := autopilotStrategistSystemPrompt
	for _, want := range []string{
		"Waiting for external state",
		"<WAITING_FOR_EXTERNAL/>",
		"PR review",
		"CI run",
		"human approval",
		"one concise reason",
		"as an excuse to stop",
		"mutually exclusive with <GOAL_ACHIEVED/>",
		"completion wins",
		"autopilot goal stays open",
		`cron_create(one_shot=true, after="3m"`,
		"never write <WAITING_FOR_EXTERNAL/> inside guidance",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("strategist system prompt must mention %q", want)
		}
	}
}

// A strategist that mentions the marker inside its guidance (a negation) is
// giving guidance: the run continues with it injected instead of parking.
func TestAutopilotQuotedWaitMarkerIsGuidance(t *testing.T) {
	guidance := "Do not emit <WAITING_FOR_EXTERNAL/> yet: the build is still broken. Run go test ./... and fix the failures."
	p := &waitSignalProvider{strategistResponses: []string{
		guidance,
		"<GOAL_ACHIEVED/>\nAll green.",
	}}
	a := newWaitSignalAgent(p, "get the build green")

	events, err := collectSystemEvents(a, "go")
	if err != nil {
		t.Fatalf("run error = %v", err)
	}
	if got := atomic.LoadInt32(&p.turns); got != 2 {
		t.Fatalf("model turns = %d, want 2 (the quoted marker must not end the run)", got)
	}
	if strings.Contains(strings.Join(events, "\n"), "waiting for external state") {
		t.Fatalf("a quoted marker must not render as a wait; events:\n%s", strings.Join(events, "\n"))
	}
	found := false
	for _, msg := range agentMessages(t, a) {
		if msg.Role == "user" && strings.Contains(textOf(msg), guidance) {
			found = true
		}
	}
	if !found {
		t.Fatal("the guidance carrying the quoted marker must be injected verbatim")
	}
}

// The parked goal says how it resumes, so a wait is never mistaken for a
// finished session.
func TestAutopilotWaitSignalSaysHowItResumes(t *testing.T) {
	p := &waitSignalProvider{strategistResponses: []string{"<WAITING_FOR_EXTERNAL/>\nWaiting for CI."}}
	a := newWaitSignalAgent(p, "watch CI")

	events, err := collectSystemEvents(a, "go")
	if err != nil {
		t.Fatalf("run error = %v", err)
	}
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "Autopilot goal kept open - it resumes on your next message or on a scheduled cron") {
		t.Fatalf("the wait must say how the goal resumes; events:\n%s", joined)
	}
	if strings.Count(joined, "Autopilot goal kept open") != 1 {
		t.Fatalf("resume hint = %d, want exactly 1; events:\n%s", strings.Count(joined, "Autopilot goal kept open"), joined)
	}
}

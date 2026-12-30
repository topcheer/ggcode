// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue5843_test.go ----

// Battery for issue #5843: post-approval execution shape. These tests use
// only pre-existing symbols so they compile at the pre-fix parent and pin
// the behavioral contract: (1) input queued while an approval gate is open
// is drained at the approval boundary, and (2) a retraction queued during
// the approval wait cancels the approved execution instead of running a
// long task the user just withdrew.

type probe5843Tool struct {
	mu       sync.Mutex
	executed int
	sleep    time.Duration
}

func (t *probe5843Tool) Name() string                { return "run_probe" }
func (t *probe5843Tool) Description() string         { return "probe tool for issue 5843 battery" }
func (t *probe5843Tool) Parameters() json.RawMessage { return json.RawMessage("{}") }
func (t *probe5843Tool) Execute(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	t.mu.Lock()
	t.executed++
	t.mu.Unlock()
	if t.sleep > 0 {
		select {
		case <-time.After(t.sleep):
		case <-ctx.Done():
		}
	}
	return tool.Result{Content: "probe ok"}, nil
}

func (t *probe5843Tool) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.executed
}

func new5843GateAgent(onApproval ApprovalFunc, onInterrupt interruptionHandler, probe *probe5843Tool) *Agent {
	reg := tool.NewRegistry()
	if probe != nil {
		reg.Register(probe)
	}
	a := NewAgent(&mockProvider{}, reg, "", 1)
	a.policy = &stubAskPolicy{mode: permission.AutoMode}
	a.onApproval = onApproval
	a.onInterrupt = onInterrupt
	a.askThrottle = permission.NewAskThrottle()
	a.approvalMemory = permission.NewApprovalMemory()
	return a
}

var tc5843 = provider.ToolCallDelta{Name: "run_probe", Arguments: json.RawMessage("{}")}

func allowAll5843(context.Context, string, string) permission.Decision {
	return permission.Allow
}

// ---- from zz_issue611_test.go ----

const issue611Timeout = 1 * time.Nanosecond

func TestIssue611TimeoutWithMaxIter(t *testing.T) {
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("working")},
			},
		},
	}
	registry := newTestRegistry(t)

	a := NewAgent(mp, registry, "", 100)
	a.SetSessionTimeout(issue611Timeout)

	var events []provider.StreamEvent
	err := a.RunStream(context.Background(), "do work", func(ev provider.StreamEvent) {
		events = append(events, ev)
	})

	if err == nil {
		t.Fatal("expected non-nil error from timeout-killed run")
	}
	if !errors.Is(err, ErrSessionTimeout) {
		t.Fatalf("expected ErrSessionTimeout, got %v", err)
	}
	if strings.Contains(err.Error(), "max iterations") {
		t.Fatalf("timeout exit must not report max iterations, got %q", err.Error())
	}

	for _, ev := range events {
		if ev.Type == provider.StreamEventText && strings.Contains(ev.Text, "maximum iterations") {
			t.Fatalf("unexpected max-iterations message alongside timeout stop: %q", ev.Text)
		}
		if ev.Type == provider.StreamEventError && !errors.Is(ev.Error, ErrSessionTimeout) {
			t.Fatalf("unexpected error event: %v", ev.Error)
		}
	}
}

func TestIssue611TimeoutUnlimitedIterations(t *testing.T) {
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{provider.TextBlock("working")},
			},
		},
	}
	registry := newTestRegistry(t)

	a := NewAgent(mp, registry, "", 0)
	a.SetSessionTimeout(issue611Timeout)

	done := make(chan error, 1)
	go func() {
		done <- a.RunStream(context.Background(), "do work", func(provider.StreamEvent) {})
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected non-nil error from timeout-killed unlimited run")
		}
		if !errors.Is(err, ErrSessionTimeout) {
			t.Fatalf("expected ErrSessionTimeout, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not terminate after session timeout")
	}
}

func TestIssue611NoTimeoutStillReportsMaxIter(t *testing.T) {
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{
				Role: "assistant",
				Content: []provider.ContentBlock{
					provider.ToolUseBlock("call_1", "count", []byte(`{}`)),
				},
			},
		},
	}
	registry := newTestRegistry(t)
	var countCount int
	if err := registry.Register(countingTool{name: "count", executed: &countCount}); err != nil {
		t.Fatalf("register countingTool: %v", err)
	}

	a := NewAgent(mp, registry, "", 2)

	err := a.RunStream(context.Background(), "do work", func(provider.StreamEvent) {})
	if err == nil {
		t.Fatal("expected max-iterations error")
	}
	if errors.Is(err, ErrSessionTimeout) {
		t.Fatalf("max-iterations exhaustion must not report ErrSessionTimeout, got %v", err)
	}
	if !strings.Contains(err.Error(), "max iterations") {
		t.Fatalf("expected max iterations error, got %v", err)
	}
}

func newTestRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	return tool.NewRegistry()
}

// ---- from zz_issue612_test.go ----

func injectDonePrecompact(t *testing.T, a *Agent) {
	t.Helper()
	pc := &precompactState{
		done:     make(chan struct{}),
		snapshot: ctxpkg.CompactSnapshot{},
		result:   ctxpkg.CompactResult{Changed: false},
	}
	close(pc.done)
	a.mu.Lock()
	a.precompact = pc
	a.mu.Unlock()
}

func TestIssue612_DiscardRefundsCooldownWhenOverThreshold(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)
	dm := &discardCM{Manager: base, threshold: 100, tokens: 500}
	a.SetContextManager(dm)
	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		startTok: 500,
		snapshot: ctxpkg.CompactSnapshot{OrigLen: 3, Messages: make([]provider.Message, 3)},
		result:   ctxpkg.CompactResult{Changed: true, Messages: []provider.Message{{Role: "system"}}},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (apply rejected)")
	}

	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if !cd.IsZero() {
		t.Fatalf("cooldown must be refunded after live-shrunk discard while over threshold; remaining=%s", time.Until(cd).Round(time.Second))
	}
}

func TestIssue612_DiscardKeepsCooldownWhenUnderThreshold(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	a.ContextManager().SetContextWindow(50000)
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hi")}})

	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	a.mu.Unlock()

	injectDonePrecompact(t, a)
	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (Changed=false result)")
	}

	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if cd.IsZero() || !cd.Equal(future) {
		t.Fatalf("cooldown must be preserved when under threshold, got %v (want %v)", cd, future)
	}
}

// ---- from zz_issue_insert_class_test.go ----

func TestClassifyInsertedTaskHit(t *testing.T) {
	en := "Please also review the billing module for double-charge bugs. The finance team reported duplicated invoices on renewals. Reproduce with the fixture in testdata/billing, then propose a minimal fix with tests."
	if got := classifyInterruption(en); got != InterruptionInsert {
		t.Errorf("en long multi-sentence brief: got %s, want %s", got, InterruptionInsert)
	}
	cn := "另外帮我审查一下 internal/billing 模块的重复扣款问题，财务团队反馈续费订单偶尔出现两次扣款。请在 testdata/billing 目录用现有 fixture 复现该场景。定位根因后给出最小修复方案，并附带回归测试。注意不要改动其他模块的公共接口，完成后简要汇报结论。"
	if got := classifyInterruption(cn); got != InterruptionInsert {
		t.Errorf("cn long multi-sentence brief: got %s, want %s", got, InterruptionInsert)
	}
}

func TestClassifyInsertedTaskMissConservative(t *testing.T) {
	cases := []struct{ name, text string }{
		{"short follow-up", "also add a README while you are in there"},
		{"single long sentence", strings.Repeat("please also handle the retry backoff in the same client path ", 3)},
		{"two sentences but short", "Fix the typo. Also update the doc."},
		{"empty", ""},
	}
	for _, c := range cases {
		if got := classifyInterruption(c.text); got != InterruptionAddition {
			t.Errorf("%s: got %s, want %s", c.name, got, InterruptionAddition)
		}
	}
}

func TestClassifyInsertPrecedence(t *testing.T) {
	long := "Please switch to plan B entirely and drop the old approach. It must also cover the retry path with tests."
	if got := classifyInterruption(long); got != InterruptionRevision {
		t.Errorf("revision marker must win over insert signal: got %s, want %s", got, InterruptionRevision)
	}
	if got := classifyInterruption("stop"); got != InterruptionRetractStop {
		t.Errorf("bare stop must stay retraction: got %s", got)
	}
}

func TestInsertPreambleContract(t *testing.T) {
	p := interruptionPreamble(InterruptionInsert)
	for _, want := range []string{"SEPARATE task", "consider delegating", "spawn_agent", "suspended main task", "resume the suspended main thread"} {
		if !strings.Contains(p, want) {
			t.Errorf("insert preamble missing %q", want)
		}
	}
	if strings.Contains(p, "superseded") {
		t.Errorf("insert preamble must not use revision supersession language")
	}
}

// ---- from zz_multisource_pins_test.go ----

// readAgentAndProcessingSources returns agent.go concatenated with the
// #5543 extraction files, so source-structure pins keep scanning moved
// bodies (same contract, shape-independent file list).
func readAgentAndProcessingSources() ([]byte, error) {
	a, err := os.ReadFile("agent.go")
	if err != nil {
		return nil, err
	}
	for _, extra := range []string{"chat_response_processing.go", "chat_tool_loop.go", "chat_turn_error.go", "conversation_loop.go", "run_stream_setup.go", "stream_chat.go", "watcher_registry.go", "edited_paths.go"} {
		b, err := os.ReadFile(extra)
		if err != nil {
			continue // optional until later knives populate them
		}
		a = append(a, '\n')
		a = append(a, b...)
	}
	return a, nil
}

// ---- from zz_review_incomplete_stream_test.go ----

// A stream that hit EOF before its completion marker must not look like a
// clean end of turn: the provider flags Done.Incomplete and the agent surfaces
// a visible marker while still delivering the partial output.
func TestStreamDoneIncompleteEmitsNotice(t *testing.T) {
	cases := []struct {
		name       string
		incomplete bool
		wantNotice int
	}{
		{"clean end", false, 0},
		{"incomplete end", true, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			mp := &mockProvider{streamEvents: [][]provider.StreamEvent{{
				{Type: provider.StreamEventText, Text: "partial answer"},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 3, OutputTokens: 2}, Incomplete: tc.incomplete},
			}}}
			a := NewAgent(mp, tool.NewRegistry(), "", 5)
			msgs := []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}}

			notices := 0
			sawDone := false
			resp, _, _, _, _, _, err := a.streamChatResponse(context.Background(), msgs, nil, func(ev provider.StreamEvent) {
				switch ev.Type {
				case provider.StreamEventSystem:
					if strings.Contains(ev.Text, "completion marker") {
						notices++
					}
				case provider.StreamEventDone:
					sawDone = true
				}
			})
			if err != nil {
				t.Fatalf("streamChatResponse: %v", err)
			}
			if !sawDone {
				t.Fatal("Done event was not forwarded to the UI")
			}
			if notices != tc.wantNotice {
				t.Fatalf("incomplete-stream notices = %d, want %d", notices, tc.wantNotice)
			}
			if resp == nil || len(resp.Message.Content) == 0 {
				t.Fatal("partial output must still be assembled into the response")
			}
		})
	}
}

// ---- from zz_review_surfaces_harness_test.go ----

// The adversarial evaluator's diff must not carry harness state: a
// .ggcode/ scope (an edit_file on .ggcode/memory/*.md) is dropped, the
// whole-tree fallback excludes the directory, and untracked .ggcode/ lines
// are not this run's output. Otherwise the memory curator's prune reached
// the evaluator as a wall of "deleted files" and the self-review as
// "92 deletions you must account for" (field report 2026-11-26).
func TestAdversarialDiffExcludesHarnessState(t *testing.T) {
	dir := t.TempDir()
	gitCmd5018(t, dir, "init", "-q")
	write := func(rel, content string) {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("mine.go", "package p\n\nconst A = 1\n")
	write(".ggcode/memory/tracked.md", "v1\n")
	gitCmd5018(t, dir, "add", "-f", ".")
	gitCmd5018(t, dir, "commit", "-q", "-m", "base")
	// This run edits mine.go and appends to a memory file; the curator prunes.
	write("mine.go", "package p\n\nconst A = 2\n")
	write(".ggcode/memory/tracked.md", "v2\n")
	write(".ggcode/memory/experience/untracked.md", "x\n")

	a := &Agent{}
	a.SetWorkingDir(dir)

	// 1. A .ggcode scope is dropped; the real scope still drives the diff.
	diff := a.collectAdversarialDiff([]string{"mine.go", filepath.Join(dir, ".ggcode", "memory", "tracked.md")})
	if !strings.Contains(diff, "const A = 2") {
		t.Fatalf("real edit missing:\n%s", diff)
	}
	if strings.Contains(diff, ".ggcode") {
		t.Fatalf(".ggcode scope / untracked line leaked into the scoped diff:\n%s", diff)
	}

	// 2. Only .ggcode scopes -> nothing of this run is reviewable: fall back
	//    to the whole tree WITHOUT the harness directory.
	diff = a.collectAdversarialDiff([]string{".ggcode/memory/tracked.md"})
	if strings.Contains(diff, ".ggcode") {
		t.Fatalf("harness-only scopes must not review harness state:\n%s", diff)
	}

	// 3. No scopes at all: whole-tree fallback excludes the harness dir.
	diff = a.collectAdversarialDiff(nil)
	if !strings.Contains(diff, "const A = 2") {
		t.Fatalf("whole-tree fallback must keep the real edit:\n%s", diff)
	}
	if strings.Contains(diff, ".ggcode") {
		t.Fatalf("whole-tree fallback must exclude harness state:\n%s", diff)
	}
}

// ---- from zz_session_cost_limit_test.go ----

func TestSessionCostLimitThresholds(t *testing.T) {
	a := &Agent{}

	a.SetSessionCostLimit(1.00, 10, 0, 0, 0)
	if got := a.SessionCostLimit(); got != 1.00 {
		t.Fatalf("SessionCostLimit() = %v, want 1.00", got)
	}

	if msg, stop := a.RecordSessionCostUsage(70_000, 0, 0, 0); msg != "" || stop {
		t.Fatalf("70%%: got msg=%q stop=%v, want none", msg, stop)
	}

	msg, stop := a.RecordSessionCostUsage(15_000, 0, 0, 0)
	if msg == "" || stop || !strings.Contains(msg, "80%") {
		t.Fatalf("80%%: got msg=%q stop=%v, want 80%% guidance no-stop", msg, stop)
	}

	msg, stop = a.RecordSessionCostUsage(10_000, 0, 0, 0)
	if msg == "" || stop || !strings.Contains(msg, "95%") {
		t.Fatalf("95%%: got msg=%q stop=%v, want 95%% guidance no-stop", msg, stop)
	}

	msg, stop = a.RecordSessionCostUsage(20_000, 0, 0, 0)
	if msg == "" || !stop || !strings.Contains(msg, "exhausted") {
		t.Fatalf("100%%: got msg=%q stop=%v, want exhausted stop", msg, stop)
	}
	if got := a.SessionCostSpent(); got < 1.14 || got > 1.16 {
		t.Fatalf("SessionCostSpent() = %v, want ~1.15", got)
	}
}

func TestSessionCostLimitDisabledAndUnpriced(t *testing.T) {
	a := &Agent{}

	a.SetSessionCostLimit(0, 10, 10, 0, 0)
	if msg, stop := a.RecordSessionCostUsage(1_000_000, 0, 0, 0); msg != "" || stop {
		t.Fatalf("disabled: got msg=%q stop=%v, want none", msg, stop)
	}
	if got := a.SessionCostSpent(); got < 9.9 || got > 10.1 {
		t.Fatalf("disabled spend = %v, want ~10", got)
	}

	a.SetSessionCostLimit(0.01, 0, 0, 0, 0)
	if msg, stop := a.RecordSessionCostUsage(1_000_000, 1_000_000, 0, 0); msg != "" || stop {
		t.Fatalf("unpriced: got msg=%q stop=%v, want none", msg, stop)
	}

	a.SetSessionCostLimit(1.00, 10, 0, 0, 0)
	a.RecordSessionCostUsage(95_000, 0, 0, 0)
	a.resetSessionCostUsage()
	if got := a.SessionCostSpent(); got != 0 {
		t.Fatalf("after reset spend = %v, want 0", got)
	}
	if msg, stop := a.RecordSessionCostUsage(85_000, 0, 0, 0); !strings.Contains(msg, "80%") || stop {
		t.Fatalf("post-reset 85%%: got msg=%q stop=%v, want 80%% guidance again", msg, stop)
	}
}

func TestSessionCostLimitCachePricing(t *testing.T) {
	a := &Agent{}

	a.SetSessionCostLimit(1.00, 0, 5, 1, 2)

	if msg, stop := a.RecordSessionCostUsage(0, 20_000, 100_000, 50_000); msg != "" || stop {
		t.Fatalf("30%%: got msg=%q stop=%v, want none", msg, stop)
	}
	if got := a.SessionCostSpent(); got < 0.29 || got > 0.31 {
		t.Fatalf("cache priced spend = %v, want ~0.30", got)
	}
}

// ---- from zz_turn_impact_test.go ----

func TestTurnImpactReportAggregatesAndTiers(t *testing.T) {
	r := newTurnImpactRecorder()
	if rep := r.report(); rep != nil {
		t.Fatal("empty recorder must report nil")
	}

	r.recordFileEdit("edit_file", "/w/b.go")
	r.recordFileEdit("write_file", "/w/a.go")
	r.recordFileEdit("edit_file", "/w/b.go") // dedup, first tool wins
	r.recordShellMutation("go test ./...", false)
	r.recordShellMutation("git push --force origin main", true)

	rep := r.report()
	if rep == nil {
		t.Fatal("expected report")
	}
	if len(rep.Files) != 2 || rep.Files[0] != "/w/a.go" || rep.Files[1] != "/w/b.go" {
		t.Fatalf("files must be sorted+deduped: %v", rep.Files)
	}
	if rep.FirstTools["/w/b.go"] != "edit_file" {
		t.Fatalf("first tool must win: %v", rep.FirstTools)
	}
	if rep.ShellCount != 2 || rep.Destructive != 1 {
		t.Fatalf("shell counts wrong: %+v", rep)
	}
	if rep.RiskTier != "high" {
		t.Fatalf("destructive shell must pin high tier, got %s", rep.RiskTier)
	}

	txt := rep.render()
	for _, want := range []string{"Turn Impact", "Risk tier: high", "/w/a.go", "destructive: 1"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("render missing %q:\n%s", want, txt)
		}
	}
}

func TestTurnImpactTiersWithoutDestructive(t *testing.T) {
	r := newTurnImpactRecorder()
	r.recordShellMutation("go build ./...", false)
	if rep := r.report(); rep.RiskTier != "medium" {
		t.Fatalf("shell-only must be medium, got %s", rep.RiskTier)
	}

	r2 := newTurnImpactRecorder()
	for i := 0; i < 7; i++ {
		r2.recordFileEdit("edit_file", fmt.Sprintf("/w/f%d.go", i))
	}
	r2.recordFileEdit("edit_file", "/w/g.go")
	if rep := r2.report(); rep.RiskTier != "medium" {
		t.Fatalf("many files must be medium, got %s", rep.RiskTier)
	}

	r3 := newTurnImpactRecorder()
	r3.recordFileEdit("edit_file", "/w/one.go")
	if rep := r3.report(); rep.RiskTier != "low" {
		t.Fatalf("single file must be low, got %s", rep.RiskTier)
	}
}

func TestShellDestructiveConservative(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"git push origin main", true},
		{"git reset --hard HEAD~1", true},
		{"rm -rf build/", true},
		{"go test -tags goolm ./...", false},
		{"ls -la", false},
		{"GIT PUSH via uppercase", true},
	}
	for _, c := range cases {
		if got := shellDestructive(c.cmd); got != c.want {
			t.Errorf("shellDestructive(%q)=%v want %v", c.cmd, got, c.want)
		}
	}
}

func TestTurnImpactResetClears(t *testing.T) {
	r := newTurnImpactRecorder()
	r.recordFileEdit("edit_file", "/w/x.go")
	r.reset()
	if rep := r.report(); rep != nil {
		t.Fatal("reset must clear all records")
	}
}

// tool regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_counterfactual_repair_test.go ----

func TestCounterfactualRepairClassifiesToolClass(t *testing.T) {
	cases := []struct {
		tool   string
		substr string
	}{
		{"edit_file", "re-read the file immediately"},
		{"multi_file_write", "re-read the file immediately"},
		{"run_command", "full error output"},
		{"start_command", "full error output"},
		{"browser_navigate", "snapshot the DOM"},
		{"go_test_runner", "-run first"}, // test-class via fold
		{"search_files", "narrow the query"},
		{"lsp_references", "re-resolve the symbol"},
		{"something_unknown", "change approach"},
	}
	for _, c := range cases {
		got := CounterfactualRepairStep(c.tool)
		if !strings.Contains(got, c.substr) {
			t.Errorf("repair(%q)=%q want substring %q", c.tool, got, c.substr)
		}
	}
}

func TestRecordFailureAttributionWritesRepair(t *testing.T) {
	dir := t.TempDir()
	RecordFailureAttribution(dir, "fix the failing test suite", "run_command", "/w/main.go", 7)
	entries := loadFailureEntries(filepath.Join(dir, ".ggcode", "playbook_failures.json"))
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	if entries[0].Repair != CounterfactualRepairStep("run_command") {
		t.Fatalf("repair not persisted: %+v", entries[0])
	}
}

func TestFailureHintsForPromptIncludesRepair(t *testing.T) {
	dir := t.TempDir()
	RecordFailureAttribution(dir, "fix the failing test suite", "edit_file", "/w/auth.go", 5)
	hint := FailureHintsForPrompt(dir, "fix the failing test suite", 5)
	if !strings.Contains(hint, "fix: re-read the file immediately") {
		t.Fatalf("hint must carry repair directive:\n%s", hint)
	}
}

// ---- from zz_crash_guard_wiring_test.go ----

// Production wiring of the crash-window replay guard (#6179 review, blocking
// item): the guard is constructed on first use (NewAgent and bare agents
// alike), executeTool consults it before running a call, and
// GGCODE_TOOL_DEDUP=0 really turns it off.

type fakeCommitTool struct{ runs int }

func (f *fakeCommitTool) Name() string                { return "git_commit" }
func (f *fakeCommitTool) Description() string         { return "fake commit" }
func (f *fakeCommitTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeCommitTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	f.runs++
	return tool.Result{Content: "committed"}, nil
}

func newCrashGuardWiringAgent(t *testing.T, sessionID string) (*Agent, *fakeCommitTool) {
	t.Helper()
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	reg := tool.NewRegistry()
	fake := &fakeCommitTool{}
	if err := reg.Register(fake); err != nil {
		t.Fatalf("register fake tool: %v", err)
	}
	a := NewAgent(&mockProvider{}, reg, "sys", 1)
	if a == nil {
		t.Fatal("NewAgent returned nil")
	}
	a.sessionID = sessionID
	a.toolSearch.initAt(reg.ToDefinitions(), reg.Generation())
	return a, fake
}

func TestCrashReplayGuard_ConstructedOnFirstUse(t *testing.T) {
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	a := &Agent{}
	g := a.crashReplayGuard()
	if g == nil {
		t.Fatal("guard must be constructed lazily, not left nil")
	}
	if a.crashReplayGuard() != g {
		t.Fatal("guard must be constructed once")
	}
	na, _ := newCrashGuardWiringAgent(t, "crash-lazy-newagent")
	if na.crashReplayGuard() == nil {
		t.Fatal("a NewAgent-built agent must have a guard")
	}
}

func TestCrashReplayGuard_ExecuteToolRefusesReplayAfterCrash(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-wiring"
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "git_commit", Args: `{"message":"x"}`, At: time.Now().Add(-2 * time.Minute)},
	})
	a, fake := newCrashGuardWiringAgent(t, sid)
	if n := SeedCrashDedup(a, sid); n != 1 {
		t.Fatalf("seeded = %d, want 1", n)
	}

	// The identical side-effecting call that already ran before the crash is
	// refused by executeTool itself - the tool never runs a second time.
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-1", Name: "git_commit", Arguments: json.RawMessage(`{"message":"x"}`),
	})
	if fake.runs != 0 {
		t.Fatalf("replayed call must not run the tool, runs = %d", fake.runs)
	}
	if res.IsError || !strings.Contains(res.Content, "[crash-window dedup]") {
		t.Fatalf("expected the crash-window advisory, got: %+v", res)
	}

	// A different call is not a replay and runs normally.
	res = a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-2", Name: "git_commit", Arguments: json.RawMessage(`{"message":"y"}`),
	})
	if fake.runs != 1 || res.Content != "committed" {
		t.Fatalf("a non-replayed call must run, runs = %d, res = %+v", fake.runs, res)
	}
}

func TestCrashReplayGuard_KillSwitch(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-killed"
	a, fake := newCrashGuardWiringAgent(t, sid)
	t.Setenv("GGCODE_TOOL_DEDUP", "0") // the helper enables the guard; switch it off before first use
	if a.crashReplayGuard() != nil {
		t.Fatal("GGCODE_TOOL_DEDUP=0 must disable the guard")
	}
	a.appendCrashSidecar("git_commit", `{"message":"x"}`)
	if _, err := os.Stat(crashSidecarPath(sid)); !os.IsNotExist(err) {
		t.Fatal("a disabled guard must not write a sidecar")
	}
	// Even with a sidecar left by an earlier run, nothing is seeded or refused.
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "git_commit", Args: `{"message":"x"}`, At: time.Now().Add(-time.Minute)},
	})
	if n := SeedCrashDedup(a, sid); n != 0 {
		t.Fatalf("a disabled guard must seed nothing, got %d", n)
	}
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-1", Name: "git_commit", Arguments: json.RawMessage(`{"message":"x"}`),
	})
	if fake.runs != 1 || res.Content != "committed" {
		t.Fatalf("a disabled guard must not refuse, runs = %d, res = %+v", fake.runs, res)
	}
}

// The shell predicate is the fail-closed read-only classifier: a poll that is
// positively read-only re-runs after a crash restore, anything unknown stays
// guarded (docker ps, make) and a workspace-rewriting command is refused.
func TestCrashReplayGuard_ShellPredicateIsFailClosed(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"cat build.log", false},
		{"git status", false},
		{"go test ./internal/agent/ -count=1", false},
		{"docker ps", true},
		{"make verify-ci", true},
		{"sed -i s/a/b/ x.go", true},
		{"git push", true},
	} {
		if got := isSideEffectTool("run_command", crashShellArgs(t, c.cmd)); got != c.want {
			t.Errorf("isSideEffectTool(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
	if isSideEffectTool("read_file", `{"path":"x"}`) {
		t.Fatal("read_file is not a side effect")
	}
	if !isSideEffectTool("mcp__srv__tool", `{}`) {
		t.Fatal("MCP calls are guarded (unknown side effects)")
	}
}

func crashShellArgs(t *testing.T, cmd string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ---- from zz_issue1195_test.go ----

func TestRedactSecretsMasksAKIAKey(t *testing.T) {
	in := "config:\n  key = AKIAIOSFODNN7EXAMPLE\n  region = us-east-1\n"
	out := redactSecrets("read_file", in)
	if !strings.Contains(out, "[REDACTED:aws_access_key]") {
		t.Fatalf("AWS key must be masked, got: %q", out)
	}
	if strings.Contains(out, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatal("original secret value must not survive redaction")
	}

	if !strings.Contains(out, "region = us-east-1") {
		t.Fatal("surrounding context must be preserved")
	}
	if !strings.HasPrefix(out, "[SECURITY:") {
		t.Fatal("notice must be prepended when secrets are masked")
	}
}

func TestRedactSecretsNonExternalToolUntouched(t *testing.T) {
	in := "key = AKIAIOSFODNN7EXAMPLE"
	if out := redactSecrets("edit_file", in); out != in {
		t.Fatalf("non-external tool output must pass through unchanged, got: %q", out)
	}
}

func TestRedactSecretsNoSecretUnchanged(t *testing.T) {
	in := "just a normal file with no secrets here\n"
	if out := redactSecrets("read_file", in); out != in {
		t.Fatalf("clean content must be returned unchanged, got: %q", out)
	}
}

func TestRedactSecretsLargeContentNoTailLoss(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("prefix AKIAIOSFODNN7EXAMPLE suffix\n")
	for sb.Len() <= maxRedactScanLen {
		sb.WriteString(strings.Repeat("x", 1024) + "\n")
	}
	sb.WriteString("UNIQUE_TAIL_MARKER_9f1e")
	in := sb.String()

	out := redactSecrets("read_file", in)

	if !strings.Contains(out, "[REDACTED:aws_access_key]") {
		t.Fatal("secret in scanned window must be masked")
	}
	if !strings.Contains(out, "UNIQUE_TAIL_MARKER_9f1e") {
		t.Fatal("tail beyond scan window must be returned verbatim (no silent data loss)")
	}
	if !strings.Contains(out, "included verbatim and unscanned") {
		t.Fatal("unscanned tail must be declared in the notice")
	}

	if len(out) < len(in) {
		t.Fatalf("output must not lose content: got %d bytes, input %d", len(out), len(in))
	}
}

func TestRedactSecretsLargeCleanContentIdentical(t *testing.T) {
	var sb strings.Builder
	for sb.Len() <= maxRedactScanLen+4096 {
		sb.WriteString(strings.Repeat("y", 1024) + "\n")
	}
	in := sb.String()
	if out := redactSecrets("read_file", in); out != in {
		t.Fatalf("clean large content must be byte-identical, got len %d want %d", len(out), len(in))
	}
}

func TestCheckRedactedInWriteBlocksWriteTools(t *testing.T) {
	args := `{"path":"/etc/app.conf","old_text":"api_key: [REDACTED:assignment_secret]"}`
	for _, tool := range []string{"edit_file", "write_file", "multi_edit_file", "multi_file_edit", "notebook_edit"} {
		if w := checkRedactedInWrite(tool, args); w == "" {
			t.Fatalf("%s with REDACTED marker must produce a warning", tool)
		}
	}

	if w := checkRedactedInWrite("read_file", args); w != "" {
		t.Fatalf("read_file must not be guarded, got: %q", w)
	}
	if w := checkRedactedInWrite("edit_file", `{"path":"x","old_text":"plain"}`); w != "" {
		t.Fatalf("marker-free args must not be guarded, got: %q", w)
	}
}

// ---- from zz_issue2511_test.go ----

func TestIssue2511_MemoryToolDisabledByDefault(t *testing.T) {
	s := newMemoryToolState()
	if s.enabled {
		t.Fatalf("new memory tool state must start disabled (declaration-gated)")
	}
	dir := t.TempDir()
	args, _ := json.Marshal(memoryRawArgs{Command: "view", Path: "/memories"})
	res := s.executeResult(args, dir)
	if !res.IsError {
		t.Fatalf("expected IsError when memory tool is not enabled, got %+v", res)
	}
	if !strings.Contains(res.Content, "not enabled") {
		t.Fatalf("expected 'not enabled' error, got %q", res.Content)
	}

	if _, err := os.Stat(filepath.Join(dir, ".ggcode", "memories")); !os.IsNotExist(err) {
		t.Fatalf("disabled memory call must not create the store directory, stat err=%v", err)
	}
}

func TestIssue2511_MemoryToolEnabledExecutes(t *testing.T) {
	s := newMemoryToolState()
	s.enabled = true
	dir := t.TempDir()
	args, _ := json.Marshal(memoryRawArgs{Command: "view", Path: "/memories"})
	res := s.executeResult(args, dir)
	if res.IsError {
		t.Fatalf("enabled view of the store root must succeed, got %+v", res)
	}
	if !strings.Contains(res.Content, "/memories") {
		t.Fatalf("expected store root listing, got %q", res.Content)
	}
}

func TestIssue2511_NilStateIsSafe(t *testing.T) {
	var s *memoryToolState
	args, _ := json.Marshal(memoryRawArgs{Command: "view", Path: "/memories"})
	res := s.executeResult(args, t.TempDir())
	if !res.IsError {
		t.Fatalf("nil memoryToolState must return an error result, got %+v", res)
	}
}

func TestIssue2511_AgentSetterGatesExecutor(t *testing.T) {
	a := newTestAgent(t)
	a.memoryTool = newMemoryToolState()
	if a.memoryTool == nil {
		t.Fatalf("memory tool state must exist (initialized in NewAgent)")
	}
	if a.memoryTool.enabled {
		t.Fatalf("memory executor must default to disabled before provider application")
	}
	a.SetMemoryToolEnabled(true)
	if !a.memoryTool.enabled {
		t.Fatalf("SetMemoryToolEnabled(true) must enable the executor")
	}
	a.SetMemoryToolEnabled(false)
	if a.memoryTool.enabled {
		t.Fatalf("SetMemoryToolEnabled(false) must disable the executor (config reload resets)")
	}
}

func TestIssue2511_DisabledInterceptReturnsErrorNotUnknownTool(t *testing.T) {

	a := newTestAgent(t)
	a.memoryTool = newMemoryToolState()
	a.SetMemoryToolEnabled(false)
	res := a.executeToolInner(context.Background(), provider.ToolCallDelta{Name: memoryToolName, Arguments: json.RawMessage(`{"command":"view","path":"/memories"}`)})
	if !res.IsError {
		t.Fatalf("disabled memory intercept must yield IsError, got %+v", res)
	}
	if !strings.Contains(res.Content, "not enabled") {
		t.Fatalf("expected 'not enabled' error, got %q", res.Content)
	}
}

// ---- from zz_issue3289_test.go ----

func TestRunStreamSteeringNeverStrandsToolUsePairing(t *testing.T) {
	mp := &mockProvider{
		chatResponses: []*provider.ChatResponse{
			{
				Message: provider.Message{
					Role: "assistant",
					Content: []provider.ContentBlock{
						provider.ToolUseBlock("call_1", "echo", []byte(`{}`)),
					},
				},
			},
			{
				Message: provider.Message{
					Role:    "assistant",
					Content: []provider.ContentBlock{provider.TextBlock("done")},
				},
			},
		},
	}
	registry := tool.NewRegistry()
	var echoCount int
	if err := registry.Register(countingTool{name: "echo", executed: &echoCount}); err != nil {
		t.Fatalf("register echo tool: %v", err)
	}

	a := NewAgent(mp, registry, "", 3)

	interruptCalls := 0
	a.SetInterruptionHandler(func() []provider.ContentBlock {
		interruptCalls++
		if interruptCalls == 2 {
			return []provider.ContentBlock{{Type: "text", Text: "change of plans"}}
		}
		return nil
	})

	if err := a.RunStream(context.Background(), "start", func(event provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream failed: %v", err)
	}

	if echoCount != 1 {
		t.Fatalf("expected echo tool to execute exactly once despite pending steering, got %d", echoCount)
	}

	msgs := mp.capturedMsgs[len(mp.capturedMsgs)-1]
	paired := false
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "tool_result" && b.ToolID == "call_1" {
				paired = true
			}
		}
	}
	if !paired {
		t.Fatalf("tool_use call_1 has no matching tool_result in follow-up ChatStream payload: %+v", msgs)
	}
}

// ---- from zz_issue4012_test.go ----

func TestIssue4012_ToolPathWiringExists(t *testing.T) {
	src, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatalf("read agent.go: %v", err)
	}
	srcStr := string(src)

	if !strings.Contains(srcStr, "a.mindlessAction.recordStep(len(textBuf)+reasoningChars, true)") {
		t.Fatalf("tool-path recordStep(true) wiring missing - detector is dead again (#4012 regression)")
	}
	toolIdx := strings.Index(srcStr, "a.mindlessAction.recordStep(len(textBuf)+reasoningChars, true)")
	batchIdx := strings.Index(srcStr, "a.cascade.beginBatch()")
	if toolIdx < 0 || batchIdx < 0 || toolIdx < batchIdx {
		t.Fatalf("tool-path wiring must sit at/after the beginBatch boundary")
	}

	if !strings.Contains(srcStr, "a.mindlessAction.recordStep(len(assistantText), false)") {
		t.Fatalf("no-tool reset wiring missing or still using the misleading len(toolCalls) > 0 form")
	}

	if strings.Contains(srcStr, "a.mindlessAction.recordStep(len(assistantText), len(toolCalls) > 0)") {
		t.Fatalf("old dead wiring (constant-false arg) still present (#4012)")
	}
}

func TestIssue4012_StateMachineStillFiresAfterWiring(t *testing.T) {
	s := newMindlessActionState()
	firedAt := -1
	for step := 1; step <= 6; step++ {
		if s.recordStep(20, true) {
			firedAt = step
			break
		}
	}
	if firedAt != 4 {
		t.Fatalf("expected fire at step 4 (streak>=4), got %d", firedAt)
	}

	s2 := newMindlessActionState()
	for i := 0; i < 3; i++ {
		s2.recordStep(20, true)
	}
	s2.recordStep(20, false)
	if s2.recordStep(20, true) {
		t.Fatalf("fired after reset with streak=1 - reset semantics broken")
	}
}

// ---- from zz_issue4595_test.go ----

func TestIssue4595_UnrelatedSameToolRulesDoNotMerge(t *testing.T) {
	a := Rule{
		ID:          "r-a",
		Rule:        "always run gofmt before committing go files in this repo",
		ToolPattern: `git_commit\..*`,
		HitCount:    2,
		LastSeen:    time.Now(),
	}
	b := Rule{
		ID:          "r-b",
		Rule:        "include ticket number from branch name in the commit message body",
		ToolPattern: `git_commit\..*`,
		HitCount:    1,
		LastSeen:    time.Now(),
	}

	sim := ruleSimilarity(a, b)
	if sim >= 0.75 {
		t.Fatalf("unrelated same-tool rules scored %.2f >= 0.75; bonus must not close the gap for low-Jaccard pairs", sim)
	}

	rs := NewRuleStore(t.TempDir())
	rs.AddRule(a)
	n := len(rs.Rules())
	rs.AddRule(b)
	if got := len(rs.Rules()); got != n+1 {
		t.Fatalf("newcomer was merged away: %d rules after add, want %d", got, n+1)
	}
}

func TestIssue4595_RelatedSameToolRulesStillMerge(t *testing.T) {
	a := Rule{
		ID:          "r-a",
		Rule:        "run gofmt on edited go files before committing",
		ToolPattern: `git_commit\..*`,
		HitCount:    2,
		LastSeen:    time.Now(),
	}
	b := Rule{
		ID:          "r-b",
		Rule:        "always gofmt edited files before committing staged work",
		ToolPattern: `git_commit\..*`,
		HitCount:    1,
		LastSeen:    time.Now(),
	}

	if sim := ruleSimilarity(a, b); sim < 0.75 {
		t.Fatalf("same-concept pair scored %.2f < 0.75; gate regressed the original merge intent", sim)
	}
}

func TestIssue4595_MergeKeepsMatchPatternAndFixHint(t *testing.T) {
	rs := NewRuleStore(t.TempDir())
	first := Rule{
		ID:          "r-first",
		Rule:        "run gofmt on edited go files before committing",
		ToolPattern: `git_commit\..*`,
		HitCount:    2,
		LastSeen:    time.Now(),
	}
	dup := Rule{
		ID:           "r-dup",
		Rule:         "always gofmt edited files before committing staged work",
		ToolPattern:  `git_commit\..*`,
		MatchPattern: `^diff.*\+\+\+ .*\.go$`,
		FixHint:      "gofmt -w the touched files",
		HitCount:     1,
		LastSeen:     time.Now(),
	}
	rs.AddRule(first)
	rs.AddRule(dup)

	rules := rs.Rules()
	if len(rules) != 1 {
		t.Fatalf("expected merged single rule, got %d", len(rules))
	}
	if rules[0].MatchPattern == "" || rules[0].FixHint == "" {
		t.Fatalf("#4595 merge dropped fields: MatchPattern=%q FixHint=%q", rules[0].MatchPattern, rules[0].FixHint)
	}
	if !strings.Contains(rules[0].FixHint, "gofmt") {
		t.Fatalf("unexpected FixHint %q", rules[0].FixHint)
	}
	if rules[0].HitCount != 3 {
		t.Fatalf("HitCount=%d, want 3 (2+1)", rules[0].HitCount)
	}
}

// ---- from zz_issue4620_4621_test.go ----

func TestIssue4620_CountersPastSkipGates(t *testing.T) {
	data, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	redactGate := strings.Index(text, "runStats.recordToolCall(tc.Name)")
	if redactGate < 0 {
		t.Fatal("post-gate counter anchor not found")
	}
	for _, marker := range []string{
		"a.toolCallBudget.record()",
		"extractPathsFromToolCall(tc.Name, tc.Arguments, runStats)",
	} {
		idx := strings.Index(text, marker)
		if idx < 0 {
			t.Fatalf("counter %q not found", marker)
		}
		if idx < redactGate {
			t.Fatalf("counter %q sits before the post-gate runToolNames append (#4620)", marker)
		}
	}

	for _, marker := range []string{"runStats.recordToolCall(tc.Name)", "a.toolCallBudget.record()"} {
		if strings.Count(text, marker) != 1 {
			t.Fatalf("expected exactly one %q, found %d", marker, strings.Count(text, marker))
		}
	}
}

func TestIssue4621_ServerToolBlocksCountAsContent(t *testing.T) {
	if hasNonThinkingContent([]provider.ContentBlock{
		{Type: "thinking", Text: "reasoning"},
		{Type: "server_tool_use", Text: ""},
	}) {
		return
	}
	t.Fatal("server_tool_use block must count as non-thinking content (#4621)")
}

func TestIssue4621_ServerToolResultBlocksCountAsContent(t *testing.T) {
	for _, typ := range []string{
		"web_search_tool_result", "web_fetch_tool_result",
		"tool_search_tool_result", "code_execution_tool_result",
	} {
		if !hasNonThinkingContent([]provider.ContentBlock{{Type: typ}}) {
			t.Fatalf("%s block must count as non-thinking content (#4621)", typ)
		}
	}
}

func TestIssue4621_ThinkingOnlyStillCountsAsEmpty(t *testing.T) {
	if hasNonThinkingContent([]provider.ContentBlock{
		{Type: "thinking", Text: "hmm"},
		{Type: "redacted_thinking"},
	}) {
		t.Fatal("thinking-only reply must still count as empty (#4392 contract preserved)")
	}
}

// ---- from zz_issue4948_test.go ----

func TestIssue4948_SetProviderResetsServerToolSearch(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	a.serverToolSearch = true
	a.SetProvider(&mockProvider{})
	if a.serverToolSearch {
		t.Fatalf("serverToolSearch survived SetProvider: MCP schemas would stay deferred against a provider without server-side tool search (#4948)")
	}
}

// ---- from zz_issue5030_test.go ----

// Issue #5030: the adversarial review gate (codeChangedInRun) keys on
// sourceMutatingTools, but extractPathsFromToolCall had no case for
// lsp_rename, so an lsp_rename-only run passed the gate with empty
// RunStats.FilesEdited and collectAdversarialDiff fell back to the whole
// shared-tree diff — re-introducing the #5018 cross-agent misattribution
// in that window. Every gate-passing tool must record its edited paths.

func gitCmd5030(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestIssue5030GateToolsRecordPaths is the drift guard: every tool that
// passes the adversarial gate (sourceMutatingTools) must populate
// FilesEdited, otherwise the scoped diff silently degrades to the
// whole-tree fallback on shared worktrees.
func TestIssue5030GateToolsRecordPaths(t *testing.T) {
	cases := []struct {
		tool string
		args string
	}{
		{"edit_file", `{"path":"a.go","new_text":"x"}`},
		{"write_file", `{"path":"b.go","content":"x"}`},
		{"multi_edit_file", `{"path":"c.go","edits":[]}`},
		{"multi_file_edit", `{"files":[{"path":"d.go","new_text":"x"}]}`},
		{"multi_file_write", `{"files":[{"path":"e.go","content":"x"}]}`},
		{"batch_replace", `{"pattern":"x","replacement":"y","files":["f.go"]}`},
		{"lsp_rename", `{"path":"g.go","line":3,"character":7,"new_name":"H"}`},
		{"file_ops", `{"operations":[{"action":"move","source":"h.go","destination":"i.go"}]}`},
		{"notebook_edit", `{"notebook_path":"j.ipynb","new_source":["x"]}`},
	}
	for _, tc := range cases {
		var stats RunStats
		stats.recordToolCall(tc.tool)
		extractPathsFromToolCall(tc.tool, []byte(tc.args), &stats)
		if !codeChangedInRun(&stats) {
			t.Errorf("%s must pass the adversarial gate (sourceMutatingTools)", tc.tool)
		}
		if len(stats.FilesEdited) == 0 {
			t.Errorf("%s passes the gate but records no FilesEdited (#5030): whole-tree fallback would misattribute shared-tree edits", tc.tool)
		}
	}
}

// TestIssue5030EveryGateToolHasPathRecorder iterates sourceMutatingTools
// itself with a superset of all known path-arg keys: any FUTURE tool added
// to the gate map without a path-recording case in extractPathsFromToolCall
// fails here instead of silently degrading to the whole-tree fallback.
func TestIssue5030EveryGateToolHasPathRecorder(t *testing.T) {
	super := `{"path":"p1.go","file_path":"p2.go","files":["p3.go",{"path":"p7.go"}],"notebook_path":"p4.ipynb","operations":[{"action":"move","source":"p5.go","destination":"p6.go"}]}`
	for tool := range sourceMutatingTools {
		var stats RunStats
		stats.recordToolCall(tool)
		extractPathsFromToolCall(tool, []byte(super), &stats)
		if !codeChangedInRun(&stats) {
			t.Errorf("%s must pass the adversarial gate", tool)
		}
		if len(stats.FilesEdited) == 0 {
			t.Errorf("%s is in sourceMutatingTools but records no FilesEdited (#5030): add an extractPathsFromToolCall case", tool)
		}
	}
}

// TestIssue5030LspRenameRunScopedDiff reproduces the reported scenario with
// the lsp_rename path populated: a shared tree where this agent renamed in
// mine.go while another agent has theirs.go in flight — the adversarial diff
// must not contain the foreign edit.
func TestIssue5030LspRenameRunScopedDiff(t *testing.T) {
	dir := t.TempDir()
	gitCmd5030(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "mine.go"), []byte("package p\n\nconst A = 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "theirs.go"), []byte("package p\n\nconst B = 2\n"), 0o644)
	gitCmd5030(t, dir, "add", ".")
	gitCmd5030(t, dir, "commit", "-q", "-m", "base")

	os.WriteFile(filepath.Join(dir, "mine.go"), []byte("package p\n\nconst A2 = 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "theirs.go"), []byte("package p\n\nconst B = 99\n"), 0o644)

	var stats RunStats
	extractPathsFromToolCall("lsp_rename", []byte(`{"path":"mine.go","line":3,"character":7,"new_name":"A2"}`), &stats)
	if len(stats.FilesEdited) == 0 {
		t.Fatal("lsp_rename must record FilesEdited")
	}

	a := &Agent{}
	a.SetWorkingDir(dir)
	diff := a.collectAdversarialDiff(stats.FilesEdited)
	if !strings.Contains(diff, "const A2 = 1") {
		t.Fatalf("scoped diff must contain this run's lsp_rename edit to mine.go:\n%s", diff)
	}
	if strings.Contains(diff, "const B = 99") {
		t.Fatalf("scoped diff must NOT attribute another agent's theirs.go edit (#5030):\n%s", diff)
	}
}

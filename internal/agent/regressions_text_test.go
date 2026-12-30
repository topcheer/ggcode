// text regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from memoize_issue983_test.go ----

func TestIssue983MemoHitDoesNotRestackCachedPrefix(t *testing.T) {
	memo := newToolMemo()

	args := []byte(`{"pattern":"TODO"}`)
	origContent := "line 1\nline 2\nline 3"
	origResult := tool.Result{Content: origContent}

	if _, hit := memo.get("grep", args); hit {
		t.Fatal("first get should miss")
	}
	memo.put("grep", args, origResult)

	const cachedPrefix = "[cached - grep returned identical content since your last call]"

	for i := 0; i < 3; i++ {
		result, hit := memo.get("grep", args)
		if !hit {
			t.Fatalf("repeat call %d: expected memo hit", i+1)
		}
		annotated := result
		if annotated.Content != "" && !annotated.IsError {
			annotated.Content = fmtSprintfCachedPrefix(cachedPrefix, annotated.Content)
		}

	}

	final, hit := memo.get("grep", args)
	if !hit {
		t.Fatal("final get should hit")
	}
	if strings.Count(final.Content, "[cached") != 0 {
		t.Fatalf("memo stored content must stay pristine, got %d stacked prefix(es): %q",
			strings.Count(final.Content, "[cached"), final.Content)
	}
	if final.Content != origContent {
		t.Fatalf("memo stored content changed: want %q, got %q", origContent, final.Content)
	}

	view := final
	view.Content = fmtSprintfCachedPrefix(cachedPrefix, view.Content)
	if got := strings.Count(view.Content, "[cached"); got != 1 {
		t.Fatalf("model-visible hit content should carry exactly one annotation layer, got %d", got)
	}
}

func fmtSprintfCachedPrefix(prefix, content string) string {
	return prefix + "\n" + content
}

func TestIssue983MemoPutStillWorksAfterMiss(t *testing.T) {
	memo := newToolMemo()
	args := []byte(`{"pattern":"TODO"}`)
	res := tool.Result{Content: "match: foo.go:1"}

	memo.put("grep", args, res)
	got, hit := memo.get("grep", args)
	if !hit {
		t.Fatal("expected hit after put")
	}
	if got.Content != res.Content {
		t.Fatalf("content mismatch: want %q, got %q", res.Content, got.Content)
	}
}

func TestIssue983StreamErrorPreservesAssistantText(t *testing.T) {
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			{
				{Type: provider.StreamEventText, Text: "Partial answer that was already streamed to the user."},
				{Type: provider.StreamEventError, Error: errors.New("stream exploded mid-response")},
			},
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), "sys", 2)
	if err := a.RunStream(t.Context(), "start", func(provider.StreamEvent) {}); err == nil {
		t.Fatal("expected RunStream to return the stream error")
	}
	found := false
	for _, msg := range a.Messages() {
		if msg.Role != "assistant" {
			continue
		}
		for _, block := range msg.Content {
			if block.Type == "text" && strings.Contains(block.Text, "Partial answer that was already streamed") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("streamed assistant text was discarded on terminal stream error; messages: %+v", a.Messages())
	}
}

func TestIssue983AgentLoopKeepsMemoPristine(t *testing.T) {
	registry := tool.NewRegistry()
	if err := registry.Register(mockTool{name: "grep", result: tool.Result{Content: "match: unique-marker-983"}}); err != nil {
		t.Fatalf("register mock tool: %v", err)
	}
	args := json.RawMessage(`{"pattern":"unique-marker-983"}`)
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			{{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc1", Name: "grep", Arguments: args}}},
			{{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc2", Name: "grep", Arguments: args}}},
			{{Type: provider.StreamEventText, Text: "done"}},
		},
	}
	a := NewAgent(mp, registry, "sys", 10)
	if err := a.RunStream(t.Context(), "start", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream failed: %v", err)
	}

	final, hit := a.toolMemo.get("grep", []byte(args))
	if !hit {
		t.Fatal("expected memo entry for the double grep call")
	}
	if strings.Count(final.Content, "[cached") != 0 {
		t.Fatalf("agent loop wrote the annotated copy back into toolMemo (L3117 !memoHit regressed): %q", final.Content)
	}
	if !strings.Contains(final.Content, "unique-marker-983") {
		t.Fatalf("memo content lost the original result: %q", final.Content)
	}
}

// ---- from zz_issue4003_4004_test.go ----

func TestIssue4003ResearchModeUsesCurrentRunText(t *testing.T) {
	fix := &Agent{overseer: newOverseerState()}
	fix.resetOverseer("fix the login handler bug")
	if fix.overseer.researchMode {
		t.Fatal("plain fix task must not enable research mode")
	}

	fix.overseer = newOverseerState()
	fix.resetOverseer("research competitor architectures and produce a comparative analysis")
	if !fix.overseer.researchMode {
		t.Fatal("current-run research task must enable research mode (session-first-message fallback bug #4003)")
	}

	fix.overseer = newOverseerState()
	fix.resetOverseer("refactor the config loader")
	if fix.overseer.researchMode {
		t.Fatal("current-run plain task must disable research mode (stale run-1 verdict #4003)")
	}
}

// ---- from zz_issue4917_injector_test.go ----

// #4917 pinned that late-converging injector text still lands in the prompt.
// #5807 relocated the injector output from the system head into the volatile
// turn context (per-prompt segments must not rewrite messages[0]); the
// landing guarantee now applies to the turn-context render.
func TestSystemPromptInjectorLateTextStillLands(t *testing.T) {
	a := newAutopilotTestAgent()

	a.baseSystemPrompt = "BASE PROMPT"
	a.SetSystemPromptInjector(func() string { return "" })

	if got := a.renderVolatileTurnContext("hi"); got != "" {
		t.Fatalf("empty injector must yield no volatile turn context, got:\n%s", got)
	}

	a.SetSystemPromptInjector(func() string {
		return "## SHARED WORKSPACE — CONCURRENT AGENTS ACTIVE\npeer-x is here"
	})
	vol := a.renderVolatileTurnContext("continue")
	if !strings.Contains(vol, "SHARED WORKSPACE") || !strings.Contains(vol, "peer-x") {
		t.Fatalf("late-converging injector text must reach the volatile turn context, got:\n%.400s", vol)
	}

	a.maybeInjectStableSystemHead()
	got := firstSystemText(t, a)
	if !strings.Contains(got, "BASE PROMPT") {
		t.Fatalf("base prompt must be present in the stable head, got:\n%.400s", got)
	}
	if strings.Contains(got, "SHARED WORKSPACE") || strings.Contains(got, "peer-x") {
		t.Fatalf("injector output must not rewrite the stable system head (#5807), got:\n%.400s", got)
	}

	before := a.lastInjectedSystemPrompt
	a.maybeInjectStableSystemHead()
	if a.lastInjectedSystemPrompt != before {
		t.Fatal("identical stable head parts must not re-trigger head update")
	}
}

func firstSystemText(t *testing.T, a *Agent) string {
	t.Helper()
	for _, m := range a.contextManager.Messages() {
		if m.Role == "system" {
			var b strings.Builder
			for _, c := range m.Content {
				b.WriteString(c.Text)
			}
			return b.String()
		}
	}
	t.Fatal("no system message found")
	return ""
}

// ---- from zz_issue5315_test.go ----

// #5315: the rm_rf lexical gate matched the raw command string, so any
// command whose TEXT mentioned the pattern (heredoc payloads, echo/grep
// arguments, log appends) tripped a critical guard. Fix: strip heredoc
// bodies and require rm at a command position (segment start after
// ;&&|||& or newline, with optional env-prefix assignments).

func hasRmRf(cmd string) bool {
	for _, p := range detectDestructiveInShellCommand(cmd) {
		if p.name == "rm_rf" {
			return true
		}
	}
	return false
}

func TestIssue5315_TextMentionsDoNotFire(t *testing.T) {
	negatives := []string{
		// heredoc body containing the pattern
		"cat >> .ggcode/self-observations.md <<'EOF'\nrm -rf /\nsome logged note\nEOF",
		// echo of the words
		`echo "rm -rf /tmp/x"`,
		// grep pattern arg
		"grep 'rm -rf' build.log",
		// quoted mention inside a compound command
		"echo hi && echo 'never run rm -rf /' && ls",
		// heredoc with <<- form and trailing comment
		"cat > x.md <<-EOT # log\nrm -rf /\nEOT",
	}
	for i, cmd := range negatives {
		if hasRmRf(cmd) {
			t.Errorf("negative %d fired on text-only mention: %q", i, cmd)
		}
	}
}

func TestIssue5315_ActualInvocationsStillFire(t *testing.T) {
	positives := []string{
		"rm -Rf tmp",                              // legacy pin parity
		"rm -r -f tmp",                            // legacy pin parity
		"rm --recursive --force tmp",              // legacy pin parity
		"echo hi && rm -rf tmp",                   // chain segment
		"cd x; rm -rf tmp",                        // ; separator
		"FOO=1 BAR=2 rm -rf tmp",                  // env-prefix assignments
		"cat > a <<'EOF'\nhello\nEOF\nrm -rf tmp", // rm after closed heredoc
	}
	for i, cmd := range positives {
		if !hasRmRf(cmd) {
			t.Errorf("positive %d did NOT fire on real invocation: %q", i, cmd)
		}
	}
}

func TestIssue5315_HeredocStripDropsPayloadAndTerminator(t *testing.T) {
	// payload AND terminator line are dropped by design (the terminator
	// is just the marker word); surrounding lines survive
	in := "cat >> f <<'EOF'\nrm -rf /\nEOF\nls"
	got := stripHeredocBodies(in)
	if got != "cat >> f <<'EOF'\nls" {
		t.Errorf("strip output unexpected: %q", got)
	}
}

// ---- from zz_issue5328_test.go ----

// Pins #5328: interpreter heredocs (bash/sh/python3 <<EOF) hold EXECUTED
// code, so their bodies must stay visible to the rm scan. #5315 stripped
// every heredoc body regardless of receiver, making the rm_rf critical
// guard silent for recursive force-deletes inside interpreter heredocs,
// while text receivers (cat/tee/wc, plain redirection) keep the intended
// FP fix.
//
// Known edge cases deliberately OUT OF SCOPE here (documented per #5329
// review rather than silently missed):
//   - `cat <<EOF | bash` -- a TEXT receiver consumes the body but pipes it
//     to an interpreter; the body is stripped as text and the piped bash
//     execution is not tracked. Same family: `cat file | bash` without any
//     heredoc. Detecting pipeline consumers requires command-graph parsing,
//     which this guard does not attempt.
//   - Multi-stage indirection (body writes a script, later command runs it)
//     is inherently invisible to a single-command lexical scan.
func TestIssue5328InterpreterHeredocBodiesVisible(t *testing.T) {
	// bash/sh: the rm line IS a shell command position inside the body -
	// after the fix it must be seen by firstRmCommandSegment (old #5315
	// code went blind here).
	shellCases := []struct{ name, cmd string }{
		{"bash", "bash <<'EOF'\n" + rmRfLine(t) + " $HOME/important\nEOF"},
		{"sh", "sh <<EOF\n" + rmRfLine(t) + " /tmp/build\nEOF"},
	}
	for _, tc := range shellCases {
		if seg := firstRmCommandSegment(tc.cmd); seg == "" {
			t.Errorf("%s: rm inside interpreter heredoc body must stay visible to firstRmCommandSegment (guard must not go blind)", tc.name)
		}
	}
	// python3: a bare rm mention inside the body is a string literal, not a
	// shell command position - firstRmCommandSegment correctly does not
	// fire. The #5328 contract for interpreter receivers is that the BODY
	// STAYS VISIBLE to the raw scan (no unconditional strip), so downstream
	// pattern layers can see it.
	py := "python3 <<EOF\nprint('" + rmRfLine(t) + " /tmp')\nEOF"
	if !strings.Contains(stripHeredocBodies(py), "rm -rf") {
		t.Error("python3 interpreter heredoc body must NOT be stripped (executed code stays visible to raw scan)")
	}
}

func TestIssue5328TextReceiverHeredocStillStripped(t *testing.T) {
	rm := "rm" + " -rf"
	textCases := []string{
		"cat >> ledger.md <<'EOF'\n" + rm + " ~/important\nEOF",
		"cat <<EOF > note.txt\nthe text " + rm + " tmp appears here\nEOF",
		">> log.md <<'EOF'\ndocumented " + rm + " behaviour\nEOF",
	}
	for _, cmd := range textCases {
		if seg := firstRmCommandSegment(cmd); seg != "" {
			t.Errorf("text-receiver heredoc must keep the #5315 FP fix: body must be stripped (got segment %q)", seg)
		}
	}
}

func TestIssue5329ReceiverClassificationFailSafe(t *testing.T) {
	// Control group from the #5329 NO-GO review: path forms, wrapper
	// prefixes, container execs, and unknown receivers must all KEEP the
	// body (default = fail-safe keep). Previously the classifier matched an
	// interpreter whitelist and stripped everything else -- inverting the
	// required default.
	fireCases := []struct{ name, start string }{
		{"path form /bin/bash", "/bin/bash <<'EOF'"},
		{"path form ./tool", "./mytool <<'EOF'"},
		{"sudo bash", "sudo bash <<'EOF'"},
		{"env bash", "env bash <<EOF"},
		{"time sh", "time sh <<EOF"},
		{"docker exec sh", "docker exec -i mycontainer sh <<'EOF'"},
		{"unknown command", "mytool <<EOF"},
		{"VAR=val prefixed", "FOO=1 bash <<EOF"},
	}
	for _, tc := range fireCases {
		cmd := tc.start + "\n" + rmRfLine(t) + " $HOME/data\nEOF"
		if !strings.Contains(stripHeredocBodies(cmd), "rm -rf") {
			t.Errorf("%s: body must be KEPT in scanned text (fail-safe default), got stripped", tc.name)
		}
	}
	// sudo -u flag form: classifier yields "-u" (not a text receiver), so
	// the body stays visible -- fail-safe direction, pinned explicitly.
	flagged := "sudo -u deploy bash <<'EOF'\n" + rmRfLine(t) + " /srv\nEOF"
	if !strings.Contains(stripHeredocBodies(flagged), "rm -rf") {
		t.Error("sudo -u ... bash: flag form must keep body (receiver resolution falls to non-text token)")
	}
}

func rmRfLine(t *testing.T) string {
	t.Helper()
	if os.Getenv("GGCODE_TEST_LONG_LINE") == "1" {
		return strings.Repeat("x", 10) + " " + "rm" + " -Rf"
	}
	return "rm" + " -rf"
}

// ---- from zz_issue5342_test.go ----

// #5342: firstRmCommandSegment required fields[0]=="rm", so wrapper
// prefixes (sudo/nohup/xargs/env/timeout ...) hid the rm word behind a
// leading token and the rm_rf critical gate went blind exactly when
// privilege (sudo) or batching (xargs) was involved.

func hasRmRf5342(cmd string) bool {
	for _, p := range detectDestructiveInShellCommand(cmd) {
		if p.name == "rm_rf" {
			return true
		}
	}
	return false
}

// 漏报对照组 (OBS-046 criterion): wrapper-prefixed real invocations
// MUST fire - this is the regression the fix closes.
func TestIssue5342_WrapperPrefixedInvocationsFire(t *testing.T) {
	positives := []string{
		"sudo rm -rf /tmp/x",                        // privilege wrapper
		"nohup rm -rf /tmp/x",                       // nohup
		"xargs rm -rf < list",                       // batching wrapper
		"env rm -rf /tmp/x",                         // env wrapper
		"timeout 30 rm -rf /tmp/x",                  // timeout wrapper
		"sudo -u root rm -rf /tmp/x",                // sudo with args
		"FOO=1 sudo rm -rf /tmp/x",                  // env-assign + wrapper chain
		"cd x && sudo rm -rf tmp",                   // chain segment
		"cat > a <<'EOF'\nhi\nEOF\nsudo rm -rf tmp", // after closed heredoc
	}
	for i, cmd := range positives {
		if !hasRmRf5342(cmd) {
			t.Errorf("positive %d did NOT fire (wrapper blind spot): %q", i, cmd)
		}
	}
}

// 负向钉: text mentions still do not fire (#5315 negative pins must not
// regress).
func TestIssue5342_TextMentionsStillDoNotFire(t *testing.T) {
	negatives := []string{
		"echo 'sudo rm -rf /tmp/x'",
		"grep 'nohup rm -rf' build.log",
		"cat >> ledger.md <<'EOF'\nsudo rm -rf /\nlog note\nEOF",
		"git commit -m \"fix: drop xargs rm -rf usage\"",
	}
	for i, cmd := range negatives {
		if hasRmRf5342(cmd) {
			t.Errorf("negative %d fired on text-only mention: %q", i, cmd)
		}
	}
}

// 非wrapper词不被剥离: "echo rm -rf ..." must NOT fire (echo is not in
// the wrapper table - stripping it would regress the #5315 FP fix).
func TestIssue5342_EchoNotStripped(t *testing.T) {
	if hasRmRf5342("echo rm -rf /tmp/x") {
		t.Error("echo must not be treated as a wrapper: text mention fired")
	}
}

// ---- from zz_issue_sa152_test.go ----

func fakeKey(prefix, body string) string { return prefix + body }

func redactedMarker(name string) string {
	return "[" + strings.ToUpper("redacted") + ":" + name + "]"
}

func sa152Stats(success bool, tools map[string]int, errCount, compact int) *RunStats {
	s := newRunStats("sa-152 probe task")
	s.Success = success
	s.ToolCalls = tools
	s.ErrorCount = errCount
	s.CompactionCount = compact
	s.Iterations = 4
	return s
}

func TestSA152_RewardBounds(t *testing.T) {
	good := sa152Stats(true, map[string]int{"read_file": 2, "edit_file": 1, "run_command": 1}, 0, 0)
	rg := computeTrainReward(good)
	if rg < 0.85 || rg > 1.0 {
		t.Fatalf("clean run reward out of [0.85,1.0]: %.3f", rg)
	}
	bad := sa152Stats(false, map[string]int{"grep": 9}, 9, 5)
	rb := computeTrainReward(bad)
	if rb >= 0.3 {
		t.Fatalf("error-heavy failed run reward too high: %.3f", rb)
	}
	if computeTrainReward(nil) != 0 {
		t.Fatal("nil stats must yield reward 0")
	}
}

func TestSA152_RedactTrainText(t *testing.T) {
	anthKey := fakeKey("sk-ant-", "abc123def456ghi789jkl012")
	ghKey := fakeKey("ghp_", strings.Repeat("A", 40))
	in := "config: api_key = \"" + anthKey + "\" and token " + ghKey
	out := redactTrainText(in)
	if out == in {
		t.Fatal("expected masking, got unchanged text")
	}
	if strings.Contains(out, anthKey) || strings.Contains(out, ghKey) {
		t.Fatalf("secret leaked: %s", out)
	}
	if !strings.Contains(out, redactedMarker("openai_or_anthropic_key")) {
		t.Fatalf("expected anthropic-family mask marker: %s", out)
	}
}

func TestSA152_JSONLRoundTripAndCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "training-samples.jsonl")
	sample := TrainSample{
		SchemaVer: trainSampleSchemaVer,
		RunID:     "run-1",
		Task:      "fix the bug",
		Messages: []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "please fix"}}},
			{Role: "assistant", Content: []provider.ContentBlock{{Type: "tool_use", ToolName: "edit_file", Input: json.RawMessage(`{"file_path":"a.go"}`)}}},
		},
		Reward:     0.9,
		Outcome:    "success",
		ExportedAt: time.Now().UTC(),
	}
	for i := 0; i < trainExportMaxEntries+7; i++ {
		if err := appendTrainingSample(path, sample); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	var last TrainSample
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		lines++
		if err := json.Unmarshal([]byte(l), &last); err != nil {
			t.Fatalf("bad JSONL line: %v", err)
		}
	}
	if lines != trainExportMaxEntries {
		t.Fatalf("expected cap %d, got %d", trainExportMaxEntries, lines)
	}
	if last.RunID != "run-1" || last.Outcome != "success" || last.Reward != 0.9 {
		t.Fatalf("round-trip mismatch: %+v", last)
	}
	if len(last.Messages) != 2 || last.Messages[1].Content[0].ToolName != "edit_file" {
		t.Fatalf("messages lost in round-trip: %+v", last.Messages)
	}
}

func TestSA152_Gates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(trainExportEnv, "0")
	a := &Agent{}
	stats := sa152Stats(true, map[string]int{"grep": 4}, 0, 0)
	a.maybeExportTrainingSample(dir, stats)
	if _, err := os.Stat(filepath.Join(dir, ".ggcode", trainExportFile)); err == nil {
		t.Fatal("export must be OFF without explicit opt-in")
	}

	t.Setenv(trainExportEnv, "1")

	thin := sa152Stats(true, map[string]int{"grep": 2}, 0, 0)
	a.maybeExportTrainingSample(dir, thin)
	if _, err := os.Stat(filepath.Join(dir, ".ggcode", trainExportFile)); err == nil {
		t.Fatal("trivial run must not be exported")
	}

	a.maybeExportTrainingSample(dir, stats)
	if _, err := os.Stat(filepath.Join(dir, ".ggcode", trainExportFile)); err == nil {
		t.Fatal("nil contextManager must not export")
	}
}

func TestSA152_RedactTrainMessages(t *testing.T) {
	msgs := make([]provider.Message, trainExportMaxMessages+10)
	for i := range msgs {
		msgs[i] = provider.Message{Role: "user", Content: []provider.ContentBlock{
			{Type: "text", Text: "keep this text"},
		}}
	}
	secret := provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "text", Text: "key " + fakeKey("sk-proj-", "abcdefghijklmnopqrstuvwx") + " is here"},
		{Type: "image", ImageMIME: "image/png", ImageData: "base64junk"},
	}}
	msgs = append(msgs, secret)

	out := redactTrainMessages(msgs)
	if len(out) != trainExportMaxMessages+11 {
		t.Fatalf("message count mismatch: %d", len(out))
	}
	last := out[len(out)-1]
	hasImage := false
	for _, b := range last.Content {
		if b.Type == "image" {
			hasImage = true
		}
		if b.Type == "text" && strings.Contains(b.Text, "sk-proj-") {
			t.Fatal("secret survived training redaction")
		}
	}
	if hasImage {
		t.Fatal("image blocks must be dropped from training samples")
	}
}

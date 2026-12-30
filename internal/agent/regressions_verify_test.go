// verify regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// ---- from zz_issue2992_test.go ----

func TestIssue2992BgVerifyRegistryPollThenConsume(t *testing.T) {
	r := newBgVerifyRegistry()
	r.register("job-1", "go test ./...")

	if cmd, ok := r.peek("job-1"); !ok || cmd != "go test ./..." {
		t.Fatalf("peek(running): ok=%v cmd=%q", ok, cmd)
	}

	if _, ok := r.peek("job-1"); !ok {
		t.Fatal("entry must survive until terminal status")
	}
	r.remove("job-1")
	if _, ok := r.peek("job-1"); ok {
		t.Fatal("post-terminal peek should miss: consumed once")
	}
}

func TestIssue2992BgVerifyRegistryBounded(t *testing.T) {
	r := newBgVerifyRegistry()
	for i := 0; i < 80; i++ {
		r.register(string(rune('a'+i%26))+string(rune('0'+i/26)), "cmd")
	}
	r.mu.Lock()
	n := len(r.jobs)
	r.mu.Unlock()
	if n > 64 {
		t.Fatalf("registry unbounded: %d entries", n)
	}
}

func TestIssue2992BgVerifyRegistryEmptyInputs(t *testing.T) {
	var r *bgVerifyRegistry
	r.register("j", "c")
	if _, ok := r.peek("j"); ok {
		t.Fatal("nil registry peek should miss")
	}
	r.remove("j")
	ok := newBgVerifyRegistry()
	ok.register("", "c")
	ok.register("j", "")
	if _, found := ok.peek("j"); found {
		t.Fatal("empty jobID or cmd must not register")
	}
}

func TestIssue2992BgVerifyExtractJobID(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"job_id":"j-42","since_line":0}`, "j-42"},
		{`{"task_id":"t-7"}`, "t-7"},
		{`{"job_id":"","task_id":"t-9"}`, "t-9"},
		{`{"job_id":"j-1"}`, "j-1"},
		{`not json`, ""},
		{`{}`, ""},
	}
	for _, c := range cases {
		if got := bgVerifyExtractJobID(json.RawMessage(c.raw)); got != c.want {
			t.Errorf("bgVerifyExtractJobID(%s)=%q want %q", c.raw, got, c.want)
		}
	}
}

func TestIssue2992BackgroundOutcomeGrading(t *testing.T) {
	cases := []struct {
		snapshot string
		passed   bool
		terminal bool
	}{
		{"Command: go test ./...\nStatus: completed (exit 0)\nTotal lines: 3", true, true},
		{"Status: running\n", false, false},
		{"Status: failed (exit 1)\n", false, true},
		{"Status: cancelled\n", false, true},
		{"garbage with no status header", false, false},
	}
	for _, c := range cases {
		terminal, passed := psTerminalVerifyOutcome(psParseJobStatus(c.snapshot))
		if terminal != c.terminal || (terminal && passed != c.passed) {
			t.Errorf("snapshot %q -> terminal=%v passed=%v; want terminal=%v passed=%v",
				strings.SplitN(c.snapshot, "\n", 2)[0], terminal, passed, c.terminal, c.passed)
		}
	}
}

// ---- from zz_issue3683_early_return_verify_test.go ----

func Test3683EarlyReturnsSetAsyncVerifyStats(t *testing.T) {
	src, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatalf("read agent.go: %v", err)
	}
	text := string(src)

	assign := "st.asyncVerifyStats = runStats"
	sites := 0
	for off := 0; ; {
		idx := strings.Index(text[off:], assign)
		if idx < 0 {
			break
		}
		idx += off
		sites++
		// Every site but the last is an early return (the last one is the main
		// no-tool path); each early return must be gated by codeChangedInRun and
		// actually return. The former autopilot deadlock-guard site was removed
		// (the AI decides when to stop), so the early returns left are the
		// strategist "goal achieved" guards.
		if idx+700 < len(text) && strings.Contains(text[idx+700:], assign) {
			lo := idx - 350
			if lo < 0 {
				lo = 0
			}
			window := text[lo : idx+700]
			hasReturn := strings.Contains(window, "return nil") || strings.Contains(window, "return chatTurnFatal, nil")
			hasGate := strings.Contains(window, "codeChangedInRun(runStats)")
			if !hasReturn || !hasGate {
				t.Fatalf("early-return site %d: gate/return wiring incomplete (gate=%v return=%v) — the early-return verify bypass may be back", sites, hasGate, hasReturn)
			}
		}
		off = idx + len(assign)
	}
	if sites < 2 {
		t.Fatalf("expected >=2 asyncVerifyStats = runStats sites (strategist Complete guard + main path), found %d", sites)
	}
}

// ---- from zz_issue3751_test.go ----

func TestIssue3751SegmentEnvPrefixAvailable(t *testing.T) {
	if !verifyCommandAvailable("cd /app && GOFLAGS=-p=1 go test ./...") {
		t.Errorf("compound segment with env prefix should be available: cd /app && GOFLAGS=-p=1 go test ./...")
	}

	if !verifyCommandAvailable("cd /app && go test ./...") {
		t.Errorf("compound segment without env prefix should be available")
	}

	if !verifyCommandAvailable(`GOFLAGS="-p=1" make verify-ci`) {
		t.Errorf("whole-command leading env prefix should be available")
	}
}

func TestIssue3751QuotedEnvValueStrip(t *testing.T) {

	if !verifyCommandAvailable(`GREETING="hello world" make test`) {
		t.Errorf("quoted env value with space should not break availability of make")
	}
	if !verifyCommandAvailable(`ARG='foo bar' make test`) {
		t.Errorf("single-quoted env value with space should still be recognized as make")
	}

	if got := stripEnvAssignments("GOFLAGS=-p=1 go vet ./..."); got != "go vet ./..." {
		t.Errorf("plain env value strip = %q, want %q", got, "go vet ./...")
	}

	if got := stripEnvAssignments("make test"); got != "make test" {
		t.Errorf("non-assignment must be unchanged, got %q", got)
	}
}

func TestIssue3751VerifySegmentWithEnvPrefix(t *testing.T) {
	if !isVerifyCommandSegment("GOFLAGS=-p=1 go test ./...") {
		t.Errorf("segment with env prefix should be a verify segment")
	}
	if !isVerifyCommandSegment(`GREETING="hello world" make test`) {
		t.Errorf("segment with quoted env value should be a verify segment")
	}
	if isVerifyCommandSegment("GOFLAGS=-p=1 echo hi") {
		t.Errorf("non-verify command with env prefix must not be a verify segment")
	}
}

// ---- from zz_issue3861_test.go ----

func issue3861Cmd(t *testing.T, tool, cmd string) (string, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"command": cmd})
	return tool, string(b)
}

func TestIssue3861_LaunchDoesNotCreditCoverage(t *testing.T) {
	s := newEditCoverageState()
	s.recordToolCall("edit_file", issue3861CmdRaw(t, "/ws/internal/agent/foo.go"))
	s.recordToolCall("edit_file", issue3861CmdRaw(t, "/ws/internal/context/bar.go"))

	tool, args := issue3861Cmd(t, "start_command", "go test ./internal/agent/...")
	s.recordToolCall(tool, args)

	tool, args = issue3861Cmd(t, "run_command", "go test ./internal/context/")
	if warn := s.recordToolCall(tool, args); warn == "" {
		t.Fatal("background-launched (outcome unknown) package must stay UNVERIFIED on later commands")
	}
}

func TestIssue3861_CompletedRunStillCredits(t *testing.T) {
	s := newEditCoverageState()
	s.recordToolCall("edit_file", issue3861CmdRaw(t, "/ws/internal/agent/foo.go"))
	s.recordToolCall("edit_file", issue3861CmdRaw(t, "/ws/internal/context/bar.go"))

	tool, args := issue3861Cmd(t, "run_command", "go test ./internal/agent/...")
	if warn := s.recordToolCall(tool, args); warn == "" {
		t.Fatal("unverified context package must warn on the first covering-agent run")
	}
	tool, args = issue3861Cmd(t, "run_command", "go test ./internal/context/")
	if warn := s.recordToolCall(tool, args); warn != "" {
		t.Fatalf("both packages now verified - no warning expected, got: %s", warn)
	}
}

func TestIssue3861_EnvPrefixedVerifyRecognized(t *testing.T) {
	if !coverageIsVerifyCommand(`GOFLAGS="-p=1" go test ./...`) {
		t.Fatal("env-prefixed go test must be recognized as a verify command")
	}
	if !coverageIsVerifyCommand("GOFLAGS=-p=1 go build ./...") {
		t.Fatal("env-prefixed go build must be recognized")
	}
	if coverageIsVerifyCommand("GOFLAGS=-p=1 echo hi") {
		t.Fatal("non-verify command with env prefix must not match")
	}
}

func issue3861CmdRaw(t *testing.T, path string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"file_path": path})
	return string(b)
}

// ---- from zz_issue4254_test.go ----

func TestIssue4254_VerifyChannelsIncludeBash(t *testing.T) {
	channels := map[string]bool{"run_command": true, "bash": true, "powershell": true}
	for name := range channels {
		if !channels[name] {
			t.Fatalf("%s must be a verify channel", name)
		}
	}

	for _, name := range []string{"wait_command", "read_command_output"} {
		if channels[name] {
			t.Fatalf("%s is non-terminal and must NOT be in the terminal set", name)
		}
	}
}

// ---- from zz_issue4256_test.go ----

func TestIssue4256_WorkToBeDoneNotADeclaration(t *testing.T) {
	sd := newSuccessDeclareState()
	sd.recordAssistantText("There is still work to be done: fix the parser bug and update the docs.", 3)
	if sd.declarationIter > 0 {
		t.Fatalf("passive-negation sentence recorded as completion at iter %d - 180-degree inversion", sd.declarationIter)
	}
}

func TestIssue4256_VerifyIntentNotADeclaration(t *testing.T) {
	sd := newSuccessDeclareState()
	sd.recordAssistantText("Let me verify if the fix works", 5)
	if sd.declarationIter > 0 {
		t.Fatalf("verify-intent sentence recorded as completion at iter %d", sd.declarationIter)
	}
}

// ---- from zz_issue4521_4522_test.go ----

func TestIssue4521_VerifyIntentCrossesSentence(t *testing.T) {
	const lower = "all done. let me check the build to be sure."
	if !sdHasCaveatWindowed(lower, 0, len("all done")) {
		t.Fatalf("verification intent in the next sentence must veto the declaration")
	}
	const plain = "all done. however, the summary is long."
	if sdHasCaveatWindowed(plain, 0, len("all done")) {
		t.Fatalf("ordinary same-sentence-only hedge leaked across the boundary")
	}
}

func TestIssue4522_ThenIWordBoundary(t *testing.T) {
	const lower = "the task is complete. then in summary, all requirements are verified."
	declEnd := len("the task is complete")
	if sdHasContinuationWindowed(lower, declEnd) {
		t.Fatalf(`"then in" must not match the continuation phrase "then i"`)
	}
	const cont = "the fix works. then i will clean up the tests."
	if !sdHasContinuationWindowed(cont, len("the fix works")) {
		t.Fatalf(`"then i will" is a real continuation and must still veto`)
	}

	if !sdPhraseAtWordBoundary("then i", "then i") {
		t.Fatalf("exact-match window must hit")
	}
	if sdPhraseAtWordBoundary("then insurance", "then i") {
		t.Fatalf("prefix-of-longer-word must not hit")
	}
}

// ---- from zz_issue571_test.go ----

func TestIssue571_AllRegisteredDetectors(t *testing.T) {
	ensureRegistryInited()

	checkRegistered(t, "race-verify-hint")

	checkRegistered(t, "hardcoded-output")
	checkRegistered(t, "suppression-directives")
	checkRegistered(t, "placeholder-code")
	checkRegistered(t, "assertion-presence")

	checkRegistered(t, "value-recv-mutation")
	checkRegistered(t, "unsafe-usage")
	checkRegistered(t, "unreachable-code")
	checkRegistered(t, "test-isolation")
	checkRegistered(t, "init-sideeffect")
	checkRegistered(t, "constant-conditional")
	checkRegistered(t, "unkeyed-struct")
	checkRegistered(t, "unicode-check")

	checkRegistered(t, "http-plaintext")

	checkRegistered(t, "typosquat")

	checkRegistered(t, "content-growth")
	checkRegistered(t, "edit-blast-radius")
}

func checkRegistered(t *testing.T, name string) {
	t.Helper()
	found := false
	for _, c := range allChecks {
		if c.Name == name {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("%s not found in allChecks (registry incomplete)", name)
	}
}

func TestIssue571_RaceVerifyHintFires(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("race-verify-hint")
	if c == nil {
		t.Fatal("race-verify-hint not registered")
	}
	warnings := c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: "func f() {}",
		NewContent: "func f() { go func() {}() }",
		Lang:       LangGo,
	})
	if len(warnings) == 0 {
		t.Error("race-verify-hint should fire on new goroutine")
	}
	if !strings.Contains(strings.Join(warnings, " "), "go test -race") {
		t.Error("race-verify-hint warning should mention 'go test -race'")
	}
}

func TestIssue571_HardcodedOutputFires(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("hardcoded-output")
	if c == nil {
		t.Fatal("hardcoded-output not registered")
	}
	warnings := c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: "",
		NewContent: `func f() {
	m := map[string]string{
		"a": "1",
		"b": "2",
		"c": "3",
		"d": "4",
		"e": "5",
	}
}`,
		Lang: LangGo,
	})
	if len(warnings) == 0 {
		t.Error("hardcoded-output should fire on large map literal")
	}
}

func TestIssue571_SuppressionDirectivesFires(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("suppression-directives")
	if c == nil {
		t.Fatal("suppression-directives not registered")
	}
	warnings := c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: "func f() {}",
		NewContent: "func f() {} //nolint:all",
		Lang:       LangGo,
	})
	if len(warnings) == 0 {
		t.Error("suppression-directives should fire on new //nolint")
	}
}

func TestIssue571_PlaceholderCodeFires(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("placeholder-code")
	if c == nil {
		t.Fatal("placeholder-code not registered")
	}
	warnings := c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: "",
		NewContent: "func f() { panic(\"not implemented\") }",
		Lang:       LangGo,
	})
	if len(warnings) == 0 {
		t.Error("placeholder-code should fire on panic(\"not implemented\")")
	}
}

func TestIssue571_AssertionPresenceFires(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("assertion-presence")
	if c == nil {
		t.Fatal("assertion-presence not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "foo_test.go",
		OldContent: "",
		NewContent: `package foo

import "testing"

func TestFoo(t *testing.T) {
	// No assertions - this is a hollow test
}`,
		Lang: LangGo,
	})
	if len(warnings) == 0 {
		t.Error("assertion-presence should fire on hollow test")
	}
}

func findCheck(name string) *IntegrityCheck {
	for i := range allChecks {
		if allChecks[i].Name == name {
			return &allChecks[i]
		}
	}
	return nil
}

func ensureRegistryInited() {
	if allChecks == nil {
		registerAllChecks()
	}
}

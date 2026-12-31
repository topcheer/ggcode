// hook regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package hooks

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/hooks/hooktest"
)

// ---- from zz_issue566_test.go ----

func TestIssue566_ShellQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "''"},
		{"plain", "'plain'"},
		{"/tmp/my file.txt", "'/tmp/my file.txt'"},
		{`it's`, `'it'\''s'`},
		{"a; rm -rf /", `'a; rm -rf /'`},
		{"$(touch pwned)", `'$(touch pwned)'`},
		{"`id`", "'`id`'"},
		{"a\"b", `'a"b'`},
	}
	for _, tc := range cases {
		if got := shellQuote(tc.in); got != tc.want {
			t.Errorf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestIssue566_ShellQuoteForFollowsTheHookShell pins the shell-aware form the
// runner uses (#566 on Windows, #6248 review item 6): under PowerShell an
// apostrophe inside a single-quoted word is doubled, and the POSIX
// close-escape-reopen form is a parse error - so a FILE_PATH such as
// `it's a file.txt` used to fail every hook command that used $FILE_PATH
// before it ran (the Windows seat's one surviving hooks failure). Any other
// shell name keeps the POSIX form.
func TestIssue566_ShellQuoteForFollowsTheHookShell(t *testing.T) {
	cases := []struct{ in, shell, want string }{
		{"it's a file.txt", "powershell", "'it''s a file.txt'"},
		{"C:\\tmp\\it's.txt", "powershell", `'C:\tmp\it''s.txt'`},
		{"plain", "powershell", "'plain'"},
		{"", "powershell", "''"},
		{"a; rm -rf /", "powershell", "'a; rm -rf /'"},
		{"$(touch pwned)", "powershell", "'$(touch pwned)'"},
		{"it's", "sh", `'it'\''s'`},
		{"it's", "git-bash", `'it'\''s'`},
		{"it's", "bash", `'it'\''s'`},
		{"it's", "", `'it'\''s'`}, // unknown shell: the historical POSIX form
	}
	for _, tc := range cases {
		if got := shellQuoteFor(tc.in, tc.shell); got != tc.want {
			t.Errorf("shellQuoteFor(%q, %q) = %q, want %q", tc.in, tc.shell, got, tc.want)
		}
	}
}

// TestIssue566_ExpandHookTemplateQuotesForTheHookShell pins the expansion the
// runner performs for each shell: every quoted placeholder follows the shell,
// the boolean stays bare, and unknown ${...} references stay untouched.
func TestIssue566_ExpandHookTemplateQuotesForTheHookShell(t *testing.T) {
	env := HookEnv{Event: "PreToolUse", ToolName: "edit_file", FilePath: "/tmp/it's a file.txt", ToolError: "can't", ToolSuccess: true}
	for shell, want := range map[string]string{
		"powershell": `audit 'edit_file' '/tmp/it''s a file.txt' 'can''t' 'PreToolUse' true`,
		"sh":         `audit 'edit_file' '/tmp/it'\''s a file.txt' 'can'\''t' 'PreToolUse' true`,
		"":           `audit 'edit_file' '/tmp/it'\''s a file.txt' 'can'\''t' 'PreToolUse' true`,
	} {
		got := expandHookTemplateFor(`audit $TOOL_NAME $FILE_PATH $TOOL_ERROR $EVENT $TOOL_SUCCESS $KEEP_ME`, env, "", shell)
		if got != want+" ${KEEP_ME}" {
			t.Errorf("%s: expandHookTemplateFor = %q, want %q", shell, got, want+" ${KEEP_ME}")
		}
	}
	// The POSIX wrapper is what the historical form expands to.
	if a, b := expandHookTemplate(`x $FILE_PATH`, env, ""), expandHookTemplateFor(`x $FILE_PATH`, env, "", "sh"); a != b {
		t.Errorf("expandHookTemplate = %q, POSIX form = %q", a, b)
	}
	// The brace form ${FILE_PATH} is the same placeholder through os.Expand
	// (#6251 review item 4): it must get the shell's quoting too, under
	// PowerShell as well as POSIX.
	for shell, want := range map[string]string{
		"powershell": `audit 'edit_file' '/tmp/it''s a file.txt' 'can''t' 'PreToolUse' true`,
		"sh":         `audit 'edit_file' '/tmp/it'\''s a file.txt' 'can'\''t' 'PreToolUse' true`,
	} {
		got := expandHookTemplateFor(`audit ${TOOL_NAME} ${FILE_PATH} ${TOOL_ERROR} ${EVENT} ${TOOL_SUCCESS}`, env, "", shell)
		if got != want {
			t.Errorf("%s: brace-form expandHookTemplateFor = %q, want %q", shell, got, want)
		}
	}
}

func TestIssue566_TruncateHookEnv(t *testing.T) {

	small := strings.Repeat("a", 1000)
	got, trunc := truncateHookEnv(small)
	if trunc || got != small {
		t.Errorf("small value: trunc=%v changed=%v", trunc, got != small)
	}

	big := strings.Repeat("a", maxHookEnvValue+1000)
	got, trunc = truncateHookEnv(big)
	if !trunc {
		t.Fatal("oversized value not flagged as truncated")
	}
	if len(got) > maxHookEnvValue {
		t.Errorf("truncated length %d exceeds cap %d", len(got), maxHookEnvValue)
	}

	cjk := strings.Repeat("界", maxHookEnvValue/3+50)
	got, trunc = truncateHookEnv(cjk)
	if !trunc {
		t.Fatal("oversized CJK value not flagged as truncated")
	}
	for _, r := range got {
		if r == 0xFFFD {
			t.Fatalf("rune boundary split produced U+FFFD in truncated value")
		}
		_ = r
	}
}

func TestIssue566_EnvNotTruncatedForNormalSize(t *testing.T) {
	rawInput := `{"file_path":"/tmp/some file.txt","content":"hello"}`
	h := Hook{Command: hookCmd(t, "env-ne", "GGCODE_RAW_INPUT", "", hooktest.And, "env-eq", "GGCODE_RAW_INPUT_TRUNCATED", "")}
	env := HookEnv{
		Event:    EventPreToolUse,
		ToolName: "write_file",
		RawInput: rawInput,
	}
	res := executeCommandHook(h, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("normal-size env should pass through untruncated: %v", res.Err)
	}
}

func TestIssue566_LargeRawInputDoesNotBreakHookExec(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	big := strings.Repeat("x", 1024*1024)
	h := Hook{Command: hookCmd(t, "env-eq", "GGCODE_RAW_INPUT_TRUNCATED", "1", hooktest.And, "env-max", "GGCODE_RAW_INPUT", 65536, hooktest.And, "echo", "ok")}
	env := HookEnv{
		Event:    EventPreToolUse,
		ToolName: "write_file",
		RawInput: big,
		FilePath: "/tmp/big.txt",
	}
	res := executeCommandHook(h, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("hook must run (not E2BIG) with 1MB RawInput: %v", res.Err)
	}
	if out := strings.TrimSpace(res.Output); out != "ok" {
		t.Fatalf("hook output = %q, want ok (truncation marker or size cap missing)", out)
	}
}

func TestIssue566_SpecialCharPathNotMisblocked(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	dir := t.TempDir()
	path := dir + "/it's a file.txt"
	if err := os.WriteFile(path, []byte("hi"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	h := Hook{Command: hookCmd(t, "read-file", hooktest.Raw("$FILE_PATH"), hooktest.And, "echo", "seen")}
	env := HookEnv{
		Event:    EventPreToolUse,
		ToolName: "edit_file",
		FilePath: path,
	}
	res := executeCommandHook(h, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("quoted FILE_PATH must survive shell parsing: %v", res.Err)
	}
	if !res.Allowed {
		t.Fatalf("legitimate call mis-blocked (exit 2 path): %+v", res)
	}
}

func TestIssue566_RawInputInjectionNeutralized(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	dir := t.TempDir()
	sentinel := dir + "/pwned566"
	_ = os.Remove(sentinel)
	malicious := "}; touch " + sentinel + " #"
	h := Hook{Command: hookCmd(t, "arg-length", hooktest.Raw("$RAW_INPUT"))}
	env := HookEnv{
		Event:    EventPreToolUse,
		ToolName: "write_file",
		RawInput: malicious,
	}
	res := executeCommandHook(h, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("hook failed: %v", res.Err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatalf("command injection executed! sentinel %s created", sentinel)
	}
}

// TestIssue566_RunnerExpandsForTheDetectedShell pins the wiring: the runner
// must hand the detected shell's name to the expansion, or the shell-aware
// quoting is never used (mutation: shell := "" passed -> RED).
func TestIssue566_RunnerExpandsForTheDetectedShell(t *testing.T) {
	src, err := os.ReadFile("runner.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	i := strings.Index(body, "func executeCommandHook(")
	if i < 0 {
		t.Fatal("executeCommandHook not found")
	}
	j := strings.Index(body[i:], "\nfunc ")
	if j < 0 {
		j = len(body) - i
	}
	fn := body[i : i+j]
	k := strings.Index(fn, "shell = spec.Name")
	call := strings.Index(fn, "expandHookTemplateFor(h.Command, env, payloadJSON, shell)")
	if k < 0 || call < 0 || k > call {
		t.Fatalf("executeCommandHook must detect the shell (shell = spec.Name) before expanding with it:\n%s", fn)
	}
}

// ---- from zz_issue684_test.go ----

func TestIssue684_TruncateHookEnvJSON_AlwaysValidJSON(t *testing.T) {

	big := strings.Repeat("a", 200*1024)
	payload := `{"tool":"edit_file","input":{"content":"` + big + `","path":"/tmp/x.go"}}`

	got := truncateHookEnvJSON(payload)
	if len(got) > maxHookEnvValue {
		t.Fatalf("truncated payload still over budget: %d bytes", len(got))
	}
	if payload == got {
		t.Fatal("payload under budget should be returned unchanged — test payload is malformed")
	}
	if !json.Valid([]byte(got)) {
		t.Fatalf("truncated payload is not valid JSON (len=%d): %.120q...", len(got), got)
	}
}

func TestIssue684_TruncateHookEnvJSON_EscapeCutAvoided(t *testing.T) {

	big := strings.Repeat(`quote:\"backslash:\\unicode:é `, 8*1024)
	payload := `{"content":"` + big + `"}`
	got := truncateHookEnvJSON(payload)
	if !json.Valid([]byte(got)) {
		t.Fatalf("cut landed inside an escape sequence: invalid JSON %.120q...", got)
	}
}

func TestIssue684_TruncateHookEnvJSON_MarkerFallbackIsValid(t *testing.T) {

	big := strings.Repeat("x", 300*1024)
	payload := `{"content":"` + big + `"}`
	got := truncateHookEnvJSON(payload)
	if !json.Valid([]byte(got)) {
		t.Fatalf("fallback marker not valid JSON: %q", got)
	}
	if !strings.Contains(got, "stdin") {
		t.Fatalf("fallback marker should point to stdin: %q", got)
	}
}

func TestIssue684_TruncateHookEnvJSON_UnderBudgetUnchanged(t *testing.T) {
	payload := `{"small":true}`
	if got := truncateHookEnvJSON(payload); got != payload {
		t.Fatalf("under-budget payload must be unchanged, got %q", got)
	}
}

func TestIssue684_ExpandHookTemplate_KeepsJSONValid(t *testing.T) {
	big := strings.Repeat("b", 200*1024)
	env := HookEnv{Event: EventPreToolUse, ToolName: "edit_file", RawInput: `{"content":"` + big + `"}`}
	expanded := expandHookTemplate(`audit --payload $PAYLOAD`, env, `{"content":"`+big+`"}`)

	quoted := strings.TrimSuffix(strings.TrimPrefix(strings.SplitN(expanded, "'", 2)[1], "'"), "'")

	if i := strings.Index(quoted, "'"); i >= 0 {
		quoted = quoted[:i]
	}
	if !json.Valid([]byte(quoted)) {
		t.Fatalf("argv $PAYLOAD expansion is not valid JSON: %.120q...", quoted)
	}
}

func TestIssue684_PostExit2Reason_ReachesOutput(t *testing.T) {

	h := Hook{
		Command: hookCmd(t, "stderr-exit", 2, "forbidden: secret file"),
		Match:   "*",
	}
	env := HookEnv{Event: EventPostToolUse, ToolName: "write_file"}
	res := executeCommandHook(h, env, buildTestPayload())
	if res.Allowed != true {
		t.Fatalf("post_tool_use exit 2 must not block, got Allowed=%v", res.Allowed)
	}
	if res.PolicyNotice == "" || !strings.Contains(res.PolicyNotice, "forbidden: secret file") {
		t.Fatalf("PolicyNotice must carry the stderr reason, got %q", res.PolicyNotice)
	}
}

func TestIssue684_RunPostHooks_FoldsReasonIntoOutput(t *testing.T) {

	hooksList := []Hook{{Command: hookCmd(t, "stderr-exit", 2, "no secrets in output"), Match: "*"}}
	env := HookEnv{Event: EventPostToolUse, ToolName: "write_file"}
	res := runSync(hooksList, env)
	if !res.Allowed {
		t.Fatal("post hooks must never block")
	}
	if !strings.Contains(res.Output, "no secrets in output") {
		t.Fatalf("violation reason must be folded into Output (the only field consumers read), got %q", res.Output)
	}
	if !strings.Contains(res.Output, "policy") {
		t.Fatalf("folded reason should be labeled as a policy verdict, got %q", res.Output)
	}
}

func TestIssue684_BlockingEvent_Exit2StillBlocks(t *testing.T) {

	hooksList := []Hook{{Command: hookCmd(t, "stderr-exit", 2, "denied"), Match: "*"}}
	env := HookEnv{Event: EventPreToolUse, ToolName: "write_file"}
	res := runSync(hooksList, env)
	if res.Allowed {
		t.Fatal("pre_tool_use exit 2 must still block")
	}
	if !strings.Contains(res.Output, "denied") {
		t.Fatalf("block message must carry reason, got %q", res.Output)
	}
}

func TestIssue684_HTTP403_NonBlocking_Notice(t *testing.T) {
	notice := formatPolicyNotice(EventPostToolUse, "PII detected")
	if !strings.Contains(notice, "post_tool_use policy") || !strings.Contains(notice, "PII detected") {
		t.Fatalf("notice format wrong: %q", notice)
	}
}

func buildTestPayload() HookPayload {
	return HookPayload{Event: EventPostToolUse, Tool: &PayloadTool{Name: "write_file"}}
}

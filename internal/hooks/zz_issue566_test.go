package hooks

import (
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/hooks/hooktest"
)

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

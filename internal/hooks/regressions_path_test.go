// path regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package hooks

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/hooks/hooktest"
)

// ---- from zz_issue547_test.go ----

func TestIssue547_RunSyncPropagatesHookError(t *testing.T) {
	h := Hook{
		Match:   "write_file",
		Command: hookCmd(t, "stderr-exit", 1, "boom"),
	}
	env := HookEnv{Event: EventPostToolUse, ToolName: "write_file", RawInput: `{}`}
	result := RunPostHooks([]Hook{h}, env)
	if !result.Allowed {
		t.Error("non-blocking hook failure must not set Allowed=false")
	}
	if result.Err == nil {
		t.Fatal("HookResult.Err is nil — hook failure silently swallowed (bug E)")
	}
	if !strings.Contains(result.Err.Error(), "hook command failed") {
		t.Errorf("unexpected error text: %v", result.Err)
	}
}

func TestIssue547_RunSyncJoinsMultipleHookErrors(t *testing.T) {
	hooksList := []Hook{
		{Match: "write_file", Command: hookCmd(t, "exit", 3)},
		{Match: "write_file", Command: hookCmd(t, "exit", 4)},
	}
	env := HookEnv{Event: EventPreToolUse, ToolName: "write_file", RawInput: `{}`}
	result := RunPreHooks(hooksList, env)
	if result.Err == nil {
		t.Fatal("expected joined errors from two failing hooks")
	}
	for _, want := range []string{"exit status 3", "exit status 4"} {
		if !strings.Contains(result.Err.Error(), want) {
			t.Errorf("joined error missing %q: %v", want, result.Err)
		}
	}
}

func TestIssue547_RunSyncSuccessKeepsErrNil(t *testing.T) {
	h := Hook{Match: "write_file", Command: hookCmd(t, "echo", "fine")}
	env := HookEnv{Event: EventPostToolUse, ToolName: "write_file", RawInput: `{}`}
	result := RunPostHooks([]Hook{h}, env)
	if result.Err != nil {
		t.Errorf("successful hook must leave Err nil, got %v", result.Err)
	}
	if result.Allowed != true {
		t.Error("expected Allowed=true")
	}
}

func TestIssue547_AsyncStopHookSurvivesCallerCtxCancel(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker.txt")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := HookConfig{
		OnAgentStop: []Hook{
			{Match: "*", Command: hookCmd(t, "sleep-append", "1s", "done", marker)},
		},
	}
	env := HookEnv{
		Event:     EventOnAgentStop,
		Ctx:       ctx,
		SessionID: "issue547",
	}
	Dispatch(cfg, env)

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("marker file not written within 6s — async on_agent_stop hook was killed by cancelled ctx (bug F)")
}

func TestIssue547_ExtractFilePathIgnoresContentPaths(t *testing.T) {

	raw := `{"file_path":"/real/target.go","content":"{\n  \"path\": \"/etc/example/config.yaml\",\n  \"level\": 2\n}\n"}`
	got := ExtractFilePath("write_file", raw)
	if got != "/real/target.go" {
		t.Errorf("ExtractFilePath = %q, want /real/target.go — content-embedded path leaked (bug G)", got)
	}
}

func TestIssue547_ExtractFilePathContentOnlyReturnsEmpty(t *testing.T) {

	raw := `{"content":"write config to \"path\": \"/etc/example\" then reload"}`
	if got := ExtractFilePath("write_file", raw); got != "" {
		t.Errorf("ExtractFilePath = %q, want empty — content substring must not be scanned", got)
	}
}

func TestIssue547_ExtractFilePathStructuredFields(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"file_path":"/tmp/test.go","content":"hello"}`, "/tmp/test.go"},
		{`{"path":"src/main.go"}`, "src/main.go"},
		{`{"file":"/etc/config.yaml"}`, "/etc/config.yaml"},
		{`{"command":"ls -la"}`, ""},
		{`{"file_path":null,"content":"hello"}`, ""},
		{`{"file_path":42,"content":"hello"}`, ""},
		{`{"file_path":true,"content":"hello"}`, ""},
		{`{"file_path":null,"path":"/real/path"}`, "/real/path"},
		{`not json at all`, ""},
		{``, ""},
	}
	for _, tc := range cases {
		if got := ExtractFilePath("write_file", tc.raw); got != tc.want {
			t.Errorf("ExtractFilePath(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestIssue547_ExtractFilePathEditOldNewText(t *testing.T) {

	raw := `{"file_path":"/app/main.go","old_text":"open(\"path\": \"/old\")","new_text":"open(\"path\": \"/new\")"}`
	if got := ExtractFilePath("edit_file", raw); got != "/app/main.go" {
		t.Errorf("ExtractFilePath = %q, want /app/main.go", got)
	}
}

// ---- from zz_issue679_test.go ----

func TestIssue679_TailStarAnchorsOnPath(t *testing.T) {
	cases := []struct {
		name          string
		pattern, tool string
		input         string
		want          bool
	}{
		{

			name:    "content substring must not match",
			pattern: "edit_file(internal/*)",
			tool:    "edit_file",
			input:   `{"file_path":"/src/other/main.go","new_text":"see internal/ docs"}`,
			want:    false,
		},
		{
			name:    "real path prefix matches",
			pattern: "edit_file(internal/*)",
			tool:    "edit_file",
			input:   `{"file_path":"internal/agent/foo.go","new_text":"x"}`,
			want:    true,
		},
		{
			name:    "path containing-but-not-prefixed must not match",
			pattern: "edit_file(internal/*)",
			tool:    "edit_file",
			input:   `{"file_path":"/Volumes/internal-ish/x.go"}`,
			want:    false,
		},
		{

			name:    "no extractable path falls back to contains",
			pattern: "run_command(git commit *)",
			tool:    "run_command",
			input:   `{"command":"git commit -m test"}`,
			want:    true,
		},
	}
	for _, tc := range cases {
		if got := matchTool(tc.pattern, tc.tool, tc.input); got != tc.want {
			t.Errorf("%s: matchTool(%q, %q) = %v, want %v", tc.name, tc.pattern, tc.input, got, tc.want)
		}
	}
}

func TestIssue679_TailStarNoMisBlockEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	h := Hook{Match: "edit_file(internal/*)", Command: hookCmd(t, "exit", 2)}
	env := HookEnv{
		Event:    EventPreToolUse,
		ToolName: "edit_file",
		RawInput: `{"file_path":"/src/other/main.go","new_text":"see internal/ docs"}`,
	}
	res := RunPreHooks([]Hook{h}, env)
	if !res.Allowed {
		t.Fatalf("audit hook mis-blocked on content substring: %+v", res)
	}
}

func TestIssue679_TailStarStillBlocksRealPath(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	h := Hook{Match: "edit_file(internal/*)", Command: hookCmd(t, "stderr-exit", 2, "denied")}
	env := HookEnv{
		Event:    EventPreToolUse,
		ToolName: "edit_file",
		RawInput: `{"file_path":"internal/agent/foo.go","new_text":"y"}`,
	}
	res := RunPreHooks([]Hook{h}, env)
	if res.Allowed {
		t.Fatal("real internal/ path prefix must still block via exit 2")
	}
	if !strings.Contains(res.Output, "denied") {
		t.Errorf("block reason missing from output: %q", res.Output)
	}
}

func runArgvSizeProbe(t *testing.T, tmpl, varName string, env HookEnv) int {
	t.Helper()
	// The template expands $<var> into a shell word; the helper reports its
	// byte length, which is what `printf '%s' $VAR | wc -c` used to count.
	h := Hook{Match: "*", Command: hookCmd(t, "arg-length", hooktest.Raw("$"+varName))}
	env.Event = EventPreToolUse
	res := executeCommandHook(h, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("hook with oversized %s failed to run: %v", varName, res.Err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(res.Output))
	if err != nil {
		t.Fatalf("unexpected probe output %q: %v", res.Output, err)
	}
	return n
}

func TestIssue679_RawInputArgvTruncated(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	big := strings.Repeat("x", 512*1024)
	env := HookEnv{ToolName: "write_file", RawInput: big, FilePath: "/tmp/big.txt"}
	n := runArgvSizeProbe(t, "", "RAW_INPUT", env)
	if n == 0 || n > maxHookEnvValue {
		t.Errorf("$RAW_INPUT argv = %d bytes, want 0 < n <= %d (truncation missing)", n, maxHookEnvValue)
	}
}

func TestIssue679_PayloadArgvTruncated(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	env := HookEnv{
		ToolName: "write_file",
		RawInput: `{"file_path":"/tmp/x.go","content":"` + strings.Repeat("y", 300*1024) + `"}`,
	}
	n := runArgvSizeProbe(t, "", "PAYLOAD", env)
	if n == 0 || n > maxHookEnvValue {
		t.Errorf("$PAYLOAD argv = %d bytes, want 0 < n <= %d (truncation missing)", n, maxHookEnvValue)
	}
}

func TestIssue679_NormalSizeArgvUntouched(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	raw := `{"file_path":"/tmp/f.txt","content":"hello world"}`

	h := Hook{Command: hookCmd(t, "arg-eq", hooktest.Raw("$RAW_INPUT"), raw, hooktest.And, "echo", "verbatim")}
	env := HookEnv{Event: EventPreToolUse, ToolName: "write_file", RawInput: raw}
	res := executeCommandHook(h, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("normal-size $RAW_INPUT must pass through verbatim: %v", res.Err)
	}
	if got := strings.TrimSpace(res.Output); got != "verbatim" {
		t.Errorf("output = %q, want verbatim", got)
	}
}

func TestIssue679_PostToolUseExit2KeepsInjection(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	hooks := []Hook{
		{Match: "write_file", Command: hookCmd(t, "echo", "first"), InjectOutput: true},
		{Match: "write_file", Command: hookCmd(t, "stderr-exit", 2, "reason"), InjectOutput: true},
		{Match: "write_file", Command: hookCmd(t, "echo", "third"), InjectOutput: true},
	}
	env := HookEnv{Event: EventPostToolUse, ToolName: "write_file", RawInput: `{}`}
	res := RunPostHooks(hooks, env)
	if !res.Allowed {
		t.Fatalf("post_tool_use exit 2 must not block: %+v", res)
	}
	for _, want := range []string{"first", "third"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("injected output missing %q (short-circuit dropped it): %q", want, res.Output)
		}
	}
	if res.Err == nil || !strings.Contains(res.Err.Error(), "exit status 2") {
		t.Errorf("exit 2 on post hook must surface as non-blocking Err, got %v", res.Err)
	}
}

func TestIssue679_PostToolUseHTTP403NonBlocking(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "policy violation")
	}))
	defer server.Close()

	h := Hook{Match: "*", Type: HookTypeHTTP, URL: server.URL}
	env := HookEnv{Event: EventPostToolUse, ToolName: "write_file", RawInput: `{}`}
	res := executeHTTPHook(h, env, BuildPayload(env))
	if !res.Allowed {
		t.Fatalf("HTTP 403 on post_tool_use must not block: %+v", res)
	}

	if res.PolicyNotice == "" || !strings.Contains(res.PolicyNotice, "policy violation") {
		t.Errorf("403 reason must surface via PolicyNotice, got %q", res.PolicyNotice)
	}
}

func TestIssue679_OnUserMessageExit2StillBlocks(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a shell process")
	}
	h := Hook{Match: "*", Command: hookCmd(t, "exit", 2)}
	env := HookEnv{ToolName: "", RawInput: `{}`}
	res := RunUserMessageHooks([]Hook{h}, env)
	if res.Allowed {
		t.Fatal("on_user_message exit 2 must still block (isBlockingEvent must include it)")
	}
}

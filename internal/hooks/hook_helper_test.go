package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/hooks/hooktest"
)

// TestHelperHookProcess is the helper process behind the hook tests in this
// package: hooktest.Serve re-runs this test binary as the hook command
// (os.Args[0]) instead of a POSIX one-liner, so the suite runs under the
// PowerShell runner on Windows as well. A plain `go test` run leaves it a
// no-op (the env guard is unset and no `--` statements follow).
func TestHelperHookProcess(t *testing.T) {
	hooktest.Serve()
}

// hookCmd builds the hook command that re-runs this test binary as the helper
// with the given statements - sub-commands per hooktest.Command, chained
// with hooktest.And where the one-liners used `&&` - and arms the helper's
// env guard for the test (t.Setenv restores it).
func hookCmd(t *testing.T, args ...any) string {
	t.Helper()
	t.Setenv(hooktest.Env, "1")
	return hooktest.Command(os.Args[0], args...)
}

// TestHookHelperWriteHasNoBOM pins the Windows baseline symptom that started
// the helper-process rewrite: `echo fired >> marker` through PowerShell 5.1
// goes through Out-File -Encoding utf8 and lands a UTF-8 BOM in front of the
// text, so the marker read "\ufefffired". The helper writes with os.WriteFile
// through the real runner: on every OS the file is exactly the text and a
// newline.
func TestHookHelperWriteHasNoBOM(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker.txt")
	env := HookEnv{Event: EventPreToolUse, ToolName: "write_file"}
	res := executeCommandHook(Hook{Match: "*", Command: hookCmd(t, "write", "fired", marker)}, env, BuildPayload(env))
	if res.Err != nil {
		t.Fatalf("helper write through the runner: %v", res.Err)
	}
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("helper did not write the marker: %v", err)
	}
	if string(b) != "fired\n" {
		t.Fatalf("marker bytes = %q, want \"fired\\n\" with no BOM", b)
	}
	if got := readMarker(t, marker); got != "fired" {
		t.Fatalf("readMarker = %q, want fired", got)
	}
}

// TestHookHelperExit2StillBlocks pins the semantics the hooks product code
// relies on, now through the helper: exit 2 on a blocking event with the
// reason on stderr blocks, exit 2 on a non-blocking event does not.
func TestHookHelperExit2StillBlocks(t *testing.T) {
	blocking := Hook{Match: "*", Command: hookCmd(t, "stderr-exit", 2, "locked")}
	pre := RunPreHooks([]Hook{blocking}, HookEnv{Event: EventPreToolUse, ToolName: "write_file"})
	if pre.Allowed || !strings.Contains(pre.Output, "locked") {
		t.Fatalf("helper exit 2 must block pre_tool_use with the stderr reason: %+v", pre)
	}
	post := RunPostHooks([]Hook{blocking}, HookEnv{Event: EventPostToolUse, ToolName: "write_file"})
	if !post.Allowed {
		t.Fatalf("helper exit 2 on post_tool_use must not block: %+v", post)
	}
}

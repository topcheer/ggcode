package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
)

// recordingTool captures every input it receives under a fixed name.
type recordingTool struct {
	name  string
	mu    sync.Mutex
	seen  []string
	calls int
}

func (r *recordingTool) Name() string        { return r.name }
func (r *recordingTool) Description() string { return "records its input" }
func (r *recordingTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (r *recordingTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.seen = append(r.seen, string(input))
	return Result{Content: fmt.Sprintf("ok-%d", r.calls)}, nil
}

func (r *recordingTool) snapshot() (int, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, append([]string(nil), r.seen...)
}

func runSandboxCode(t *testing.T, reg *Registry, code string) Result {
	t.Helper()
	res, err := CodeExecution{Registry: reg}.Execute(context.Background(), json.RawMessage(
		fmt.Sprintf(`{"code": %q}`, code),
	))
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	return res
}

// The real thing: run_command is callable from the sandbox, runs the shell
// command and is traced in the "[tool calls made by code: ...]" footer.
func TestSandboxRunCommand_RunsAndIsTraced(t *testing.T) {
	reg := NewRegistry()
	reg.Register(RunCommand{
		WorkingDir: t.TempDir(),
		Policy:     &mockPolicy{mode: permission.BypassMode},
		SecLedger:  &SecurityLedger{},
		RiskLedger: NewAllowedRiskLedger(), // the zero value has a nil detector and panics
	})
	code := "var r = await tools.run_command({command: '# probe\\necho hello-from-sandbox', description: 'probe'});\n" +
		"console.log(r);\n"
	res := runSandboxCode(t, reg, code)
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "hello-from-sandbox") {
		t.Fatalf("command output missing, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "[tool calls made by code: run_command]") {
		t.Fatalf("run_command must be traced, got: %s", res.Content)
	}
	if !sandboxCallable(sandboxShellTool) {
		t.Fatal("SandboxToolNames must include run_command")
	}
}

// run_command's own timeout is clamped below the 30 s run budget (its
// JobManager path detaches the command context, so an unclamped command would
// outlive the sandbox). A shorter explicit timeout is respected.
func TestSandboxRunCommand_TimeoutClamped(t *testing.T) {
	rec := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	reg.Register(rec)
	runSandboxCode(t, reg, `
await tools.run_command({command: "a", timeout: 1800});
await tools.run_command({command: "b"});
await tools.run_command({command: "c", timeout: 5});
`)
	n, seen := rec.snapshot()
	if n != 3 {
		t.Fatalf("expected 3 calls, got %d: %v", n, seen)
	}
	want := []int{sandboxShellTimeoutSec, sandboxShellTimeoutSec, 5}
	for i, w := range want {
		var args struct {
			Command string `json:"command"`
			Timeout int    `json:"timeout"`
		}
		if err := json.Unmarshal([]byte(seen[i]), &args); err != nil {
			t.Fatalf("call %d: bad json %q: %v", i, seen[i], err)
		}
		if args.Timeout != w {
			t.Errorf("call %d (%s): timeout = %d, want %d", i, args.Command, args.Timeout, w)
		}
	}
}

// A buggy JS retry loop must not turn the 30 s budget into dozens of
// processes: the cap rejects with an actionable message, inside try/catch.
func TestSandboxRunCommand_CallBudget(t *testing.T) {
	rec := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	reg.Register(rec)
	res := runSandboxCode(t, reg, fmt.Sprintf(`
var ran = 0, rejected = "";
for (var i = 0; i < %d; i++) {
  try { await tools.run_command({command: "x"}); ran++; }
  catch (e) { rejected = String(e); break; }
}
console.log("ran=" + ran);
console.log("rejected=" + rejected);
`, maxShellCallsPerRun+5))
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, fmt.Sprintf("ran=%d", maxShellCallsPerRun)) {
		t.Fatalf("expected exactly %d commands to run, got: %s", maxShellCallsPerRun, res.Content)
	}
	if !strings.Contains(res.Content, "shell command budget exceeded") {
		t.Fatalf("expected budget error to surface in JS, got: %s", res.Content)
	}
	if n, _ := rec.snapshot(); n != maxShellCallsPerRun {
		t.Fatalf("tool executed %d times, want %d", n, maxShellCallsPerRun)
	}
}

// run_command is callable in code_execution ONLY: it must stay out of
// readOnlyToolNames, which also gates define_tool / macro steps (replayable
// sequences must remain side-effect free).
func TestSandboxRunCommand_NotInReadOnlyNames(t *testing.T) {
	if readOnlyToolNames[sandboxShellTool] {
		t.Fatal("run_command must not be in readOnlyToolNames (define_tool/macro share that allowlist)")
	}
	if !sandboxCallable(sandboxShellTool) {
		t.Fatal("run_command must be sandbox-callable")
	}
	// describe() must expose its schema to the sandbox
	rec := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	reg.Register(rec)
	res := runSandboxCode(t, reg, `var d = JSON.parse(await tools.describe('run_command')); console.log(d.name);`)
	if strings.Contains(res.Content, "not callable") || !strings.Contains(res.Content, "run_command") {
		t.Fatalf("describe('run_command') must work, got: %s", res.Content)
	}
}

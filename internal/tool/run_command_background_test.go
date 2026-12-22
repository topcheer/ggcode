package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

// run_command's auto-background path only runs when a JobManager is wired.
// RegisterBuiltinTools used to build RunCommand without one, so the documented
// "stalled commands auto-background after 120s" branch was unreachable dead
// code and every slow command blocked the agent loop for the full timeout.
func TestBuiltinRunCommandHasJobManager(t *testing.T) {
	reg := NewRegistry()
	if err := RegisterBuiltinTools(reg, nil, t.TempDir(), nil, nil); err != nil {
		t.Fatal(err)
	}
	rcAny, ok := reg.Get("run_command")
	if !ok {
		t.Fatal("run_command not registered")
	}
	rc, ok := rcAny.(*RunCommand)
	if !ok {
		t.Fatalf("run_command registered as %T, want *RunCommand", rcAny)
	}
	if rc.JobManager == nil {
		t.Fatal("run_command has no JobManager: the auto-background path is unreachable")
	}
	if rc.JobManager != reg.JobManager() {
		t.Error("run_command does not share the registry job manager used by read_command_output/stop_command")
	}
}

// Job path: a command that hits its timeout must be reported as a timeout
// (with its partial output), not as a generic "signal: terminated" failure.
func TestRunCommandJobPathReportsTimeout(t *testing.T) {
	dir := t.TempDir()
	jm := NewCommandJobManager(dir)
	defer jm.ShutdownAll(2 * time.Second)
	rc := RunCommand{WorkingDir: dir, JobManager: jm, SecLedger: &SecurityLedger{}, RiskLedger: NewAllowedRiskLedger()}

	start := time.Now()
	res, err := rc.Execute(context.Background(), json.RawMessage(`{"command":"echo partial; sleep 5","timeout":1,"description":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("timeout took %s, want ~1s", elapsed)
	}
	if !res.IsError {
		t.Errorf("expected an error result, got %q", res.Content)
	}
	if !strings.Contains(res.Content, "timed out") {
		t.Errorf("timeout misclassified, got %q", res.Content)
	}
	if !strings.Contains(res.Content, "partial") {
		t.Errorf("partial output before the timeout was lost, got %q", res.Content)
	}
}

// Job path: canceling the tool context must not mark the detached job as
// cancelled when the process itself exits 0, and the tool result must say the
// call was cancelled instead of claiming the command ran for the full delay.
func TestRunCommandJobPathCallerCancelKeepsJobAlive(t *testing.T) {
	dir := t.TempDir()
	jm := NewCommandJobManager(dir)
	defer jm.ShutdownAll(2 * time.Second)
	rc := RunCommand{WorkingDir: dir, JobManager: jm, SecLedger: &SecurityLedger{}, RiskLedger: NewAllowedRiskLedger()}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	res, err := rc.Execute(ctx, json.RawMessage(`{"command":"sleep 1; echo done-ok","timeout":60,"description":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancelled call took %s, want it to return promptly", elapsed)
	}
	if !res.IsError || !strings.Contains(res.Content, "command cancelled") {
		t.Errorf("cancelled call misclassified, got isErr=%v content=%q", res.IsError, res.Content)
	}

	jobs := jm.List()
	if len(jobs) != 1 {
		t.Fatalf("jobs=%d, want 1", len(jobs))
	}
	snap, err := jm.Wait(context.Background(), jobs[0].ID, 10*time.Second, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Status != CommandJobCompleted {
		t.Errorf("process exited 0 but job status=%q err=%q", snap.Status, snap.ErrText)
	}
	if len(snap.Lines) == 0 || !strings.Contains(snap.Lines[len(snap.Lines)-1], "done-ok") {
		t.Errorf("job output lost, lines=%v", snap.Lines)
	}
}

// Foreground path (no JobManager): the same classification applies.
func TestRunCommandForegroundTimeoutClassified(t *testing.T) {
	dir := t.TempDir()
	rc := RunCommand{WorkingDir: dir, SecLedger: &SecurityLedger{}, RiskLedger: NewAllowedRiskLedger()}

	start := time.Now()
	res, err := rc.Execute(context.Background(), json.RawMessage(`{"command":"echo partial; sleep 5","timeout":1,"description":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("timeout took %s, want ~1s", elapsed)
	}
	if !res.IsError || !strings.Contains(res.Content, "timed out") {
		t.Errorf("timeout misclassified, got isErr=%v content=%q", res.IsError, res.Content)
	}
	if !strings.Contains(res.Content, "partial") {
		t.Errorf("partial output before the timeout was lost, got %q", res.Content)
	}
}

func TestRunCommandForegroundCancelClassified(t *testing.T) {
	dir := t.TempDir()
	rc := RunCommand{WorkingDir: dir, SecLedger: &SecurityLedger{}, RiskLedger: NewAllowedRiskLedger()}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	res, err := rc.Execute(ctx, json.RawMessage(`{"command":"sleep 5","timeout":60,"description":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("cancelled call took %s, want it to return promptly", elapsed)
	}
	if !res.IsError || !strings.Contains(res.Content, "command cancelled") {
		t.Errorf("cancelled call misclassified, got isErr=%v content=%q", res.IsError, res.Content)
	}
}

// startAutoBackgroundJob builds the command the same way Execute does and runs
// it through executeWithAutoBackground with a custom delay, so the detach
// policy can be tested without waiting for the 120s production threshold.
func startAutoBackgroundJob(t *testing.T, rc RunCommand, command string, timeout, delay time.Duration) Result {
	t.Helper()
	cmdCtx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	cmd, _, err := util.NewShellCommandContext(cmdCtx, command)
	if err != nil {
		t.Fatalf("resolve shell: %v", err)
	}
	configureCommandCancellation(cmd)
	if rc.WorkingDir != "" {
		cmd.Dir = rc.WorkingDir
	}
	cmd.Env = normalizedCommandEnv()
	res, err := rc.executeWithAutoBackground(context.Background(), cmdCtx, cancel, cmd, command, timeout, delay, commandProgress{})
	if err != nil {
		t.Fatalf("executeWithAutoBackground: %v", err)
	}
	return res
}

// A command that keeps streaming output must stay in the foreground even past
// the detach delay: the deadline is stall-based, not total-runtime.
func TestRunCommandAutoBackgroundIsStallBased(t *testing.T) {
	dir := t.TempDir()
	jm := NewCommandJobManager(dir)
	t.Cleanup(func() { jm.ShutdownAll(2 * time.Second) })
	rc := RunCommand{WorkingDir: dir, JobManager: jm, SecLedger: &SecurityLedger{}, RiskLedger: NewAllowedRiskLedger()}

	command := "for i in 1 2 3 4 5 6 7 8 9 10; do echo tick-$i; sleep 0.2; done; echo final-line"
	start := time.Now()
	res := startAutoBackgroundJob(t, rc, command, 30*time.Second, time.Second)
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Fatalf("command finished after %s; the test needs ~2s of streaming output", elapsed)
	}
	if strings.Contains(res.Content, "moved to background") {
		t.Errorf("streaming command was detached after the delay: %q", res.Content)
	}
	if !strings.Contains(res.Content, "final-line") {
		t.Errorf("final output missing from the foreground result: %q", res.Content)
	}
}

// A command that produces nothing for the whole delay is moved to the
// background after the delay (not held for its full timeout).
func TestRunCommandAutoBackgroundDetachesSilentCommand(t *testing.T) {
	dir := t.TempDir()
	jm := NewCommandJobManager(dir)
	t.Cleanup(func() { jm.ShutdownAll(2 * time.Second) })
	rc := RunCommand{WorkingDir: dir, JobManager: jm, SecLedger: &SecurityLedger{}, RiskLedger: NewAllowedRiskLedger()}

	start := time.Now()
	res := startAutoBackgroundJob(t, rc, "sleep 10", 30*time.Second, time.Second)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("silent command did not detach after the ~1s delay: %s", elapsed)
	}
	if !strings.Contains(res.Content, "Automatically moved to background") {
		t.Errorf("silent command was not detached: %q", res.Content)
	}
}

package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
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

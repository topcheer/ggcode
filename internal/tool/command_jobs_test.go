package tool

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCommandJobManagerStop(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())

	started, err := mgr.Start(context.Background(), "sleep 5", false, 30*time.Second)
	if err != nil {
		t.Fatalf("start command job: %v", err)
	}

	if _, err := mgr.Stop(started.ID); err != nil {
		t.Fatalf("stop command job: %v", err)
	}

	snap, err := mgr.Wait(context.Background(), started.ID, 2*time.Second, 20, 0)
	if err != nil {
		t.Fatalf("wait stopped command job: %v", err)
	}
	if snap.Status != CommandJobCancelled {
		t.Fatalf("expected cancelled status, got %s", snap.Status)
	}
}

func TestCommandJobManagerOwnerContextCancellationDoesNotStopJob(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	mgr := NewCommandJobManager(t.TempDir())

	started, err := mgr.Start(ctx, "sleep 5", false, 30*time.Second)
	if err != nil {
		t.Fatalf("start command job: %v", err)
	}

	cancel()

	time.Sleep(100 * time.Millisecond)

	snap, err := mgr.Read(started.ID, 10, 0)
	if err != nil {
		t.Fatalf("read command job: %v", err)
	}
	if snap.Status != CommandJobRunning {
		t.Fatalf("expected running status after owner context cancel, got %s", snap.Status)
	}

	stopJobTolerant(t, mgr, started.ID)
}

func TestCommandJobManagerWaitHonoursCancelledContext(t *testing.T) {

	mgr := NewCommandJobManager(t.TempDir())
	started, err := mgr.Start(context.Background(), "sleep 5", false, 30*time.Second)
	if err != nil {
		t.Fatalf("start command job: %v", err)
	}

	waitCtx, cancel := context.WithCancel(context.Background())
	cancel()

	snap, err := mgr.Wait(waitCtx, started.ID, 1*time.Second, 20, 0)
	if err == nil {
		t.Fatalf("expected context error on cancelled context, got snapshot: %+v", snap)
	}

	stopJobTolerant(t, mgr, started.ID)
}

// stopJobTolerant stops a job as test cleanup. Stop waits 2 s for the process
// to exit after cancelling it; on a heavily loaded machine the kill and reap
// can take longer, which is not what these tests are about.
func stopJobTolerant(t *testing.T, mgr *CommandJobManager, id string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		_, err := mgr.Stop(id)
		if err == nil || strings.Contains(err.Error(), "already finished") {
			return
		}
		if !strings.Contains(err.Error(), "still shutting down") || time.Now().After(deadline) {
			t.Fatalf("stop command job: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestCommandJobManagerWriteInputFailsForStoppedJob(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())
	t.Cleanup(func() { mgr.ShutdownAll(5 * time.Second) })

	// Shell-neutral on purpose: on Windows the production runner resolves
	// to PowerShell (DetectShell: powershell > git-bash > bash), where the
	// POSIX printf builtin does not exist - the job would end "failed"
	// before the status check (the Windows rig's 10/10 on this test).
	started, err := mgr.Start(context.Background(), "echo done", false, 5*time.Second)
	if err != nil {
		t.Fatalf("start command job: %v", err)
	}

	// Wait on the finished STATUS, not on Wait's nil error: Wait returns nil
	// on its own timeout too, and under a loaded rig printf had not exited
	// within 2 s - the job was still running and Write legitimately worked
	// (the Windows seat's flake, D9-4). Poll with a deadline instead.
	snap := waitForFinishedCommandJob(t, mgr, started.ID)
	if snap.Status != CommandJobCompleted {
		t.Fatalf("job status = %q, want %q", snap.Status, CommandJobCompleted)
	}
	// The status path specifically: a dead-pipe write error would also be
	// "an error", so pin the message that proves the not-running check ran.
	if _, err := mgr.Write(started.ID, "late input", true); err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Fatalf("expected the not-running error for a completed command job, got %v", err)
	}
}

// waitForFinishedCommandJob polls the job's snapshot until its status is a
// finished one and returns that snapshot; it fails the test if the job is
// not finished within 30 s (no fixed sleep can guarantee that on a loaded
// machine).
func waitForFinishedCommandJob(t *testing.T, mgr *CommandJobManager, id string) CommandJobSnapshot {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		snap, err := mgr.Read(id, 10, 0)
		if err != nil {
			t.Fatalf("read command job %q: %v", id, err)
		}
		if isFinishedCommandStatus(snap.Status) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("command job %q still %q after 30 s", id, snap.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCommandJobToolDescriptionsGuideInteractiveUse(t *testing.T) {
	start := StartCommandTool{}
	for _, want := range []string{"long-running, streaming, or interactive", "Prefer run_command for quick one-shot", "write_command_input for stdin"} {
		if !strings.Contains(start.Description(), want) {
			t.Fatalf("start_command description should mention %q, got %q", want, start.Description())
		}
	}
	if !strings.Contains(string(start.Parameters()), "# ") {
		t.Fatalf("start_command schema should guide quick commands, got %s", string(start.Parameters()))
	}

	writeInput := WriteCommandInputTool{}
	if !strings.Contains(writeInput.Description(), "does not start a new command") {
		t.Fatalf("write_command_input description should clarify stdin-only behavior, got %q", writeInput.Description())
	}
	if !strings.Contains(string(writeInput.Parameters()), "not a new shell command") {
		t.Fatalf("write_command_input schema should clarify stdin-only behavior, got %s", string(writeInput.Parameters()))
	}
}

func TestSecondsToDurationClampsOverflow(t *testing.T) {
	tests := []struct {
		name    string
		seconds int
		want    time.Duration
	}{
		{"negative_uses_fallback", -1, 30 * time.Second},
		{"zero_uses_fallback", 0, 30 * time.Second},
		{"normal_value", 60, 60 * time.Second},
		{"overflow_negative_wrap", 9223372037, 86400 * time.Second},
		{"overflow_positive_wrap", 18446744074, 86400 * time.Second},
		{"absurd_value", 99999999999, 86400 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := secondsToDuration(tt.seconds, 30*time.Second)
			if got != tt.want {
				t.Fatalf("secondsToDuration(%d) = %v, want %v", tt.seconds, got, tt.want)
			}
		})
	}
}

func TestCommandJobs_RunningJobNeverEvicted(t *testing.T) {
	m := NewCommandJobManager(t.TempDir())
	runner := m.newJob("sleep 100", time.Minute, func() {})

	for i := 1; i <= maxFinishedJobs+5; i++ {
		job := m.newJob("quick", time.Minute, func() {})
		job.finish(CommandJobCompleted, "")
		m.mu.Lock()
		m.recordFinishLocked(job)
		m.evictFinishedLocked()
		m.mu.Unlock()
	}

	if _, err := m.get(runner.ID); err != nil {
		t.Fatalf("running job evicted: %v", err)
	}
}

func TestCommandJobManager_SandboxPolicyDisabled(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())

	mgr.SetSandboxPolicy(NewSandboxPolicy(false, nil, nil))

	started, err := mgr.Start(context.Background(), "printf 'job-ok'", false, 5*time.Second)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	snap, err := mgr.Wait(context.Background(), started.ID, 2*time.Second, 20, 0)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if snap.Status != CommandJobCompleted || snap.TotalLines != 1 || snap.Lines[0] != "job-ok" {
		t.Fatalf("unexpected job result: %+v", snap)
	}
}

func TestCommandJobManagerLifecycle(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())

	started, err := mgr.Start(context.Background(), "printf 'one\\ntwo\\n'", false, 5*time.Second)
	if err != nil {
		t.Fatalf("start command job: %v", err)
	}
	if started == nil || started.ID == "" {
		t.Fatal("expected command job id")
	}

	snap, err := mgr.Wait(context.Background(), started.ID, 2*time.Second, 20, 0)
	if err != nil {
		t.Fatalf("wait command job: %v", err)
	}
	if snap.Status != CommandJobCompleted {
		t.Fatalf("expected completed status, got %s", snap.Status)
	}
	if snap.TotalLines != 2 {
		t.Fatalf("expected 2 lines, got %d", snap.TotalLines)
	}
	if len(snap.Lines) != 2 || snap.Lines[0] != "one" || snap.Lines[1] != "two" {
		t.Fatalf("unexpected output lines: %#v", snap.Lines)
	}
}

func TestCommandJobManagerWriteInput(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())

	started, err := mgr.Start(context.Background(), "read line; printf 'echo:%s\\n' \"$line\"", false, 5*time.Second)
	if err != nil {
		t.Fatalf("start command job: %v", err)
	}

	if _, err := mgr.Write(started.ID, "hello async", true); err != nil {
		t.Fatalf("write command input: %v", err)
	}

	snap, err := mgr.Wait(context.Background(), started.ID, 2*time.Second, 20, 0)
	if err != nil {
		t.Fatalf("wait command job: %v", err)
	}
	if snap.Status != CommandJobCompleted {
		t.Fatalf("expected completed status, got %s", snap.Status)
	}
	if len(snap.Lines) != 1 || snap.Lines[0] != "echo:hello async" {
		t.Fatalf("unexpected output lines: %#v", snap.Lines)
	}
}

func TestSnapshotTotalLinesExcludesPartial(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())
	started, err := mgr.Start(context.Background(), "printf 'line1\\npartial-without-newline'; sleep 0.3; printf -- '-continued\\n'", false, 10*time.Second)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	var snap1 *CommandJobSnapshot
	for i := 0; i < 50; i++ {
		s, err := mgr.Read(started.ID, 10, 0)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if s.TotalLines > 0 || (len(s.Lines) > 0 && strings.Contains(s.Lines[len(s.Lines)-1], "partial-without-newline")) {
			snap1 = &s
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap1 == nil {
		t.Fatal("never observed the partial-line snapshot")
	}

	if snap1.TotalLines != 1 {
		t.Fatalf("snapshot with trailing partial: TotalLines = %d, want 1 (completed lines only)", snap1.TotalLines)
	}

	var snap2 *CommandJobSnapshot
	for i := 0; i < 100; i++ {
		s, err := mgr.Read(started.ID, 10, 0)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if s.TotalLines >= 2 {
			snap2 = &s
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap2 == nil {
		t.Fatal("never observed the merged-line snapshot")
	}
	if snap2.TotalLines != 2 {
		t.Fatalf("after merge: TotalLines = %d, want 2", snap2.TotalLines)
	}

	s, err := mgr.Read(started.ID, 10, 1)
	if err != nil {
		t.Fatalf("read since: %v", err)
	}
	found := false
	for _, l := range s.Lines {
		if strings.Contains(l, "partial-without-newline-continued") {
			found = true
		}
	}
	if !found {
		t.Fatalf("since_line=1 polling must return the merged line, got %q", s.Lines)
	}

	if _, err := mgr.Stop(started.ID); err != nil && !strings.Contains(err.Error(), "already finished") {
		t.Fatalf("stop: %v", err)
	}
}

func TestCommandJobs_FinishedJobEviction(t *testing.T) {
	m := NewCommandJobManager(t.TempDir())

	total := maxFinishedJobs + 10
	for i := 0; i < total; i++ {
		job := m.newJob(fmt.Sprintf("echo %d", i), time.Minute, func() {})

		job.finish(CommandJobCompleted, "")
		m.mu.Lock()
		m.recordFinishLocked(job)
		m.evictFinishedLocked()
		m.mu.Unlock()
	}

	m.mu.Lock()
	count := len(m.jobs)
	m.mu.Unlock()
	if count != maxFinishedJobs {
		t.Fatalf("expected %d retained finished jobs, got %d", maxFinishedJobs, count)
	}

	if _, err := m.get("cmd-1"); err == nil {
		t.Error("oldest finished job should have been evicted")
	}
	if _, err := m.get(fmt.Sprintf("cmd-%d", total)); err != nil {
		t.Errorf("newest finished job must be retained: %v", err)
	}
}

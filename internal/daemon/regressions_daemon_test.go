// daemon regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ---- from zz_issue1196_test.go ----

func TestIssue1196_LiveDaemonWithOldPIDFileNotStale(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Setenv("PWD", t.TempDir())

	workDir := t.TempDir()
	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	child, err := os.StartProcess("/bin/sleep", []string{"ggcode[issue1196]", "30"}, &os.ProcAttr{})
	if err != nil {
		t.Skipf("cannot spawn test child (unsupported platform?): %v", err)
	}
	t.Cleanup(func() { _ = child.Kill() })

	mustWritePIDFile(t, pidPath, child.Pid, "sess", workDir)

	stale := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(pidPath, stale, stale); err != nil {
		t.Fatal(err)
	}

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	if !daemonIdentityMatches(child.Pid, workDir) {
		t.Fatal("REGRESSION: live daemon with >24h-old PID file judged stale despite correct workingDir (#1196)")
	}
}

func TestIssue1196_DeadProcessStillRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	if daemonIdentityMatches(999999, t.TempDir()) {
		t.Fatal("REGRESSION: dead PID accepted as daemon (#1196)")
	}
}

func TestIssue1196_CheckExistingDaemonHonorsRealWorkingDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PWD", t.TempDir())

	workDir := t.TempDir()
	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	child, err := os.StartProcess("/bin/sleep", []string{"ggcode[issue1196-e2e]", "30"}, &os.ProcAttr{})
	if err != nil {
		t.Skipf("cannot spawn test child (unsupported platform?): %v", err)
	}
	t.Cleanup(func() { _ = child.Kill() })

	mustWritePIDFile(t, pidPath, child.Pid, "sess", workDir)
	stale := time.Now().Add(-30 * time.Hour)
	if err := os.Chtimes(pidPath, stale, stale); err != nil {
		t.Fatal(err)
	}

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	pid, err := CheckExistingDaemon(workDir)
	if err != nil {
		t.Fatalf("CheckExistingDaemon: %v", err)
	}
	if pid != child.Pid {
		t.Fatalf("expected existing daemon pid %d, got %d (PID file wrongly evicted)", child.Pid, pid)
	}
	if _, statErr := os.Stat(pidPath); os.IsNotExist(statErr) {
		t.Fatal("REGRESSION: live daemon's PID file was deleted despite correct workingDir (#1196)")
	}
}

// ---- from zz_issue552_test.go ----

func spawnDaemonLikeChild(t *testing.T) *os.Process {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	name := "ggcode-child"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	childPath := filepath.Join(t.TempDir(), name)
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read test binary: %v", err)
	}
	if err := os.WriteFile(childPath, data, 0o755); err != nil {
		t.Fatalf("copy test binary: %v", err)
	}
	proc, err := os.StartProcess(childPath,
		[]string{"ggcode[zz-issue552]", "-test.run=TestDaemonChildHelper"},

		&os.ProcAttr{
			Env:   append(os.Environ(), "GG_TEST_DAEMON_CHILD=1"),
			Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		},
	)
	if err != nil {
		t.Fatalf("spawn helper: %v (unsupported platform?)", err)
	}
	return proc
}

func TestDaemonChildHelper(t *testing.T) {
	if os.Getenv("GG_TEST_DAEMON_CHILD") != "1" {
		t.Skip("helper entry point; active only when re-executed as daemon child")
	}
	time.Sleep(60 * time.Second)
}

func TestIssue552A_EnsureDaemonSlotRejectsLiveDaemon(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	if err := EnsureDaemonSlot(workDir); err != nil {
		t.Fatalf("empty slot should be allowed, got: %v", err)
	}

	child := spawnDaemonLikeChild(t)
	t.Cleanup(func() { _ = child.Kill() })

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}
	mustWritePIDFile(t, pidPath, child.Pid, "sess", workDir)

	err = EnsureDaemonSlot(workDir)
	if err == nil {
		t.Fatal("REGRESSION: live daemon did not block a second start (#552-A)")
	}
	if !strings.Contains(err.Error(), "already running") {
		t.Errorf("unexpected error: %v", err)
	}

	if err := child.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = child.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := EnsureDaemonSlot(workDir); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("slot never freed after daemon death")
}

func TestIssue552A_EnsureDaemonSlotPropagatesReadError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}
	mustWritePIDFile(t, pidPath, 4242, "sess", workDir)
	makePIDFileUnreadable(t, pidPath)

	if err := EnsureDaemonSlot(workDir); err == nil {
		t.Fatal("unreadable PID file must produce an error, not a silent allow")
	}
}

func TestIssue552B_ForkStdinIsDevNull(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	var gotStdinName string
	orig := osStartProcess
	osStartProcess = func(name string, argv []string, attr *os.ProcAttr) (*os.Process, error) {
		if len(attr.Files) > 0 {

			gotStdinName = attr.Files[0].Name()
		}
		return nil, syscall.ENOENT
	}
	t.Cleanup(func() { osStartProcess = orig })

	_, _ = ForkIntoBackground("cfg", workDir, "sess")

	if gotStdinName == "" {
		t.Fatal("start hook not invoked")
	}
	if gotStdinName != os.DevNull {
		t.Fatalf("REGRESSION: daemon stdin is %q, want %q (#552-B: inheriting the tty breaks echo and SSH EOF kills the daemon)", gotStdinName, os.DevNull)
	}
}

func TestIssue552C_ForkFailureRemovesStalePIDFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}
	mustWritePIDFile(t, pidPath, 999999, "sess", workDir)

	orig := osStartProcess
	osStartProcess = func(string, []string, *os.ProcAttr) (*os.Process, error) {
		return nil, syscall.ENOENT
	}
	t.Cleanup(func() { osStartProcess = orig })

	if _, err := ForkIntoBackground("cfg", workDir, "sess"); err == nil {
		t.Fatal("expected fork failure")
	}
	if _, statErr := os.Stat(pidPath); !os.IsNotExist(statErr) {
		t.Fatal("REGRESSION: stale PID file survived a failed fork (#552-C)")
	}
}

func TestIssue552E_CleanupDaemonOwnership(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	child := spawnDaemonLikeChild(t)
	t.Cleanup(func() { _ = child.Kill() })
	mustWritePIDFile(t, pidPath, child.Pid, "sess", workDir)
	CleanupDaemon(workDir)
	if _, statErr := os.Stat(pidPath); os.IsNotExist(statErr) {
		t.Fatal("REGRESSION: foreground cleanup deleted the background daemon's PID file (#552-E)")
	}

	_ = os.Remove(pidPath)
	mustWritePIDFile(t, pidPath, os.Getpid(), "sess", workDir)
	CleanupDaemon(workDir)
	if _, statErr := os.Stat(pidPath); !os.IsNotExist(statErr) {
		t.Fatal("own PID file should be removed")
	}

	if err := os.WriteFile(pidPath, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	CleanupDaemon(workDir)
	if _, statErr := os.Stat(pidPath); !os.IsNotExist(statErr) {
		t.Fatal("corrupt PID file should be removed")
	}

	CleanupDaemon(workDir)
}

// ---- from zz_issue574_test.go ----

func TestIssue574D_WritePIDFileFlockPreventsConcurrentFork(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	held, err := WritePIDFile(pidPath, 1000, "sess1", workDir)
	if err != nil {
		t.Fatalf("first WritePIDFile should succeed: %v", err)
	}
	defer held.Close()

	_, err = WritePIDFile(pidPath, 2000, "sess2", workDir)
	if err == nil {
		t.Fatal("REGRESSION: second WritePIDFile should fail with flock held (#574-D)")
	}
	if !strings.Contains(err.Error(), "locked") && !strings.Contains(err.Error(), "concurrent") {
		t.Errorf("expected lock-related error, got: %v", err)
	}
	info, err := ReadPIDFile(pidPath)
	if err != nil || info.PID != 1000 {
		t.Fatalf("the losing writer must not overwrite the winner's PID file: %+v, %v", info, err)
	}
}

func TestIssue574D_WritePIDFileFlockAllowsReuseAfterUnlock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	// Closing the handle returned by WritePIDFile releases the slot: the lock
	// used to live until process exit only because the file was never closed.
	held, err := WritePIDFile(pidPath, 1000, "sess1", workDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WritePIDFile(pidPath, 2000, "sess2", workDir); err == nil {
		t.Fatal("second WritePIDFile must be refused while the first handle is open")
	}
	if err := held.Close(); err != nil {
		t.Fatalf("close the lock handle: %v", err)
	}

	second, err := WritePIDFile(pidPath, 2000, "sess2", workDir)
	if err != nil {
		t.Fatalf("second WritePIDFile should succeed after the first handle is closed: %v", err)
	}
	second.Close()
	info, err := ReadPIDFile(pidPath)
	if err != nil || info.PID != 2000 {
		t.Fatalf("PID file = %+v, %v; want pid 2000", info, err)
	}
}

func TestIssue574C_DaemonIdentityMatchesDeadProcessReturnsFalse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PWD", t.TempDir())

	deadPid := 999999

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	if daemonIdentityMatches(deadPid, t.TempDir()) {
		t.Fatal("REGRESSION: daemonIdentityMatches returned true for dead PID with empty cmdline (#574-C)")
	}
}

func TestIssue574C_DaemonIdentityMatchesLiveProcessRecentFileReturnsTrue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	t.Setenv("PWD", workDir)

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	child, err := os.StartProcess("/bin/sleep", []string{"ggcode[issue574c]", "30"}, &os.ProcAttr{})
	if err != nil {
		t.Skipf("cannot spawn test child (unsupported platform?): %v", err)
	}
	t.Cleanup(func() { _ = child.Kill() })

	mustWritePIDFile(t, pidPath, child.Pid, "sess", workDir)

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	if !daemonIdentityMatches(child.Pid, workDir) {
		t.Fatal("daemonIdentityMatches should return true for live process with recent PID file")
	}
}

func TestIssue574C_DaemonIdentityMatchesLiveProcessOldFileReturnsTrue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	t.Setenv("PWD", workDir)

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	child, err := os.StartProcess("/bin/sleep", []string{"ggcode[issue574c-stale]", "30"}, &os.ProcAttr{})
	if err != nil {
		t.Skipf("cannot spawn test child (unsupported platform?): %v", err)
	}
	t.Cleanup(func() { _ = child.Kill() })

	mustWritePIDFile(t, pidPath, child.Pid, "sess", workDir)
	staleTime := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(pidPath, staleTime, staleTime); err != nil {
		t.Fatalf("backdating PID file: %v", err)
	}

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	if !daemonIdentityMatches(child.Pid, workDir) {
		t.Fatal("REGRESSION: live daemon with >24h-old PID file wrongly judged stale (#1196)")
	}
}

func TestIssue574C_CheckExistingDaemonCleansUpStaleWithEmptyCmdline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(pidPath, []byte(fmt.Sprintf(`{"pid": 999999, "session_id": "sess", "working_dir": "%s", "started_at": "2024-01-01T00:00:00Z"}`, workDir)), 0o644); err != nil {
		t.Fatal(err)
	}

	staleTime := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(pidPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	pid, err := CheckExistingDaemon(workDir)
	if err != nil {
		t.Fatalf("CheckExistingDaemon: %v", err)
	}
	if pid != 0 {
		t.Errorf("expected no daemon, got pid %d", pid)
	}
	if _, statErr := os.Stat(pidPath); !os.IsNotExist(statErr) {
		t.Fatal("REGRESSION: stale PID file with empty cmdline not cleaned up (#574-C)")
	}
}

func TestIssue574C_CleanupDaemonRemovesDeadProcessPIDFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	deadPid := 999999
	mustWritePIDFile(t, pidPath, deadPid, "sess", workDir)

	orig := testProcessCmdline
	testProcessCmdline = func(int) string { return "" }
	t.Cleanup(func() { testProcessCmdline = orig })

	CleanupDaemon(workDir)

	if daemonIdentityMatches(deadPid, t.TempDir()) {
		t.Fatal("REGRESSION: daemonIdentityMatches should return false for dead process (#574-C)")
	}
}

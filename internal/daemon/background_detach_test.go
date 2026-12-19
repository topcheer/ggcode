package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The background child re-execs the parent argv. Flags the parent owns must be
// dropped before the fresh --resume=/--new-session/--__daemonized are appended,
// otherwise the child's cobra validation rejects it ("[resume resume-picker]
// were all set") and the "Switched to background (PID ...)" notice points at a
// process that already died.
func TestDaemonChildArgvDropsInheritedResumeFlags(t *testing.T) {
	cases := []struct {
		name   string
		parent []string
		extra  []string
		want   []string
	}{
		{
			name:   "TUI started with --resume-picker, detached with d",
			parent: []string{"ggcode", "daemon", "--resume-picker"},
			extra:  []string{"--resume=s1", "--bypass"},
			want:   []string{"ggcode", "daemon", "--__daemonized", "--resume=s1", "--bypass"},
		},
		{
			name:   "daemon -b --resume-picker",
			parent: []string{"ggcode", "daemon", "-b", "--resume-picker"},
			extra:  []string{"--bypass=false", "--resume=picker"},
			want:   []string{"ggcode", "daemon", "-b", "--__daemonized", "--bypass=false", "--resume=picker"},
		},
		{
			name:   "--resume <id> two-token form",
			parent: []string{"ggcode", "daemon", "--resume", "abc", "--full"},
			extra:  []string{"--resume=def"},
			want:   []string{"ggcode", "daemon", "--full", "--__daemonized", "--resume=def"},
		},
		{
			name:   "--resume=<id> form",
			parent: []string{"ggcode", "daemon", "--resume=abc"},
			extra:  []string{"--resume=def"},
			want:   []string{"ggcode", "daemon", "--__daemonized", "--resume=def"},
		},
		{
			name:   "--resume-picker=<v> form",
			parent: []string{"ggcode", "daemon", "--resume-picker=true", "--tunnel"},
			extra:  []string{"--resume=s1"},
			want:   []string{"ggcode", "daemon", "--tunnel", "--__daemonized", "--resume=s1"},
		},
		{
			name:   "--new-session inherited while the child resumes a session",
			parent: []string{"ggcode", "daemon", "--new-session"},
			extra:  []string{"--resume=s1"},
			want:   []string{"ggcode", "daemon", "--__daemonized", "--resume=s1"},
		},
		{
			name:   "re-daemonized parent keeps exactly one --__daemonized",
			parent: []string{"ggcode", "daemon", "--__daemonized", "--follow", "--__daemonized=true"},
			extra:  nil,
			want:   []string{"ggcode", "daemon", "--__daemonized"},
		},
		{
			name:   "runtime-toggled --follow/--etunnel are dropped; the fork passes the live value",
			parent: []string{"ggcode", "daemon", "--follow", "--etunnel", "--full"},
			extra:  []string{"--resume=s1", "--follow"},
			want:   []string{"ggcode", "daemon", "--full", "--__daemonized", "--resume=s1", "--follow"},
		},
		{
			name:   "--etunnel=false is dropped like the bare form",
			parent: []string{"ggcode", "daemon", "--etunnel=false"},
			extra:  []string{"--resume=s1"},
			want:   []string{"ggcode", "daemon", "--__daemonized", "--resume=s1"},
		},
		{
			name:   "--resume as the last token without a value",
			parent: []string{"ggcode", "daemon", "--resume"},
			extra:  []string{"--new-session"},
			want:   []string{"ggcode", "daemon", "--__daemonized", "--new-session"},
		},
		{
			name:   "--resume followed by a flag (missing value) does not swallow the flag",
			parent: []string{"ggcode", "daemon", "--resume", "--full"},
			extra:  []string{"--resume=s1"},
			want:   []string{"ggcode", "daemon", "--full", "--__daemonized", "--resume=s1"},
		},
		{
			name:   "unrelated flags and values are untouched",
			parent: []string{"ggcode", "daemon", "--full", "--bypass", "--config", "/x/y.yaml"},
			extra:  []string{"--resume=s1"},
			want:   []string{"ggcode", "daemon", "--full", "--bypass", "--config", "/x/y.yaml", "--__daemonized", "--resume=s1"},
		},
	}
	for _, c := range cases {
		got := DaemonChildArgv(c.parent, c.extra...)
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: DaemonChildArgv(%q, %q) = %q, want %q", c.name, c.parent, c.extra, got, c.want)
		}
	}
}

// TestDaemonChildExitHelper is the re-exec'd "daemon" for the immediate-exit
// tests: it exits at once with a distinctive status.
func TestDaemonChildExitHelper(t *testing.T) {
	switch os.Getenv("GG_TEST_DAEMON_CHILD_EXIT") {
	case "":
		t.Skip("helper entry point; active only when re-executed as daemon child")
	case "sleep":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	default:
		os.Exit(3)
	}
}

// startChildStub makes ForkIntoBackground spawn a copy of the test binary
// running TestDaemonChildExitHelper instead of the real daemon.
func startChildStub(t *testing.T, mode string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	name := "ggcode-child-detach"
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
	orig := osStartProcess
	osStartProcess = func(_ string, _ []string, attr *os.ProcAttr) (*os.Process, error) {
		return os.StartProcess(childPath,
			[]string{"ggcode[child-stub]", "-test.run=TestDaemonChildExitHelper"},
			&os.ProcAttr{
				Dir:   attr.Dir,
				Env:   append(os.Environ(), "GG_TEST_DAEMON_CHILD_EXIT="+mode),
				Files: attr.Files,
			},
		)
	}
	t.Cleanup(func() { osStartProcess = orig })
}

// startChildStubCapturing is startChildStub that also hands back the child
// process ForkIntoBackground started, so a test can check what became of it.
func startChildStubCapturing(t *testing.T, mode string) func() *os.Process {
	t.Helper()
	startChildStub(t, mode)
	var child *os.Process
	stub := osStartProcess
	osStartProcess = func(name string, args []string, attr *os.ProcAttr) (*os.Process, error) {
		p, err := stub(name, args, attr)
		child = p
		return p, err
	}
	return func() *os.Process { return child }
}

func widenExitGrace(t *testing.T) {
	t.Helper()
	orig := backgroundExitGrace
	backgroundExitGrace = 10 * time.Second
	t.Cleanup(func() { backgroundExitGrace = orig })
}

func TestForkIntoBackgroundReportsChildThatExitsImmediately(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	startChildStub(t, "exit")
	widenExitGrace(t)

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}

	pid, err := ForkIntoBackground("cfg", workDir, "sess", "--resume=s1")
	if err == nil {
		_ = os.Remove(pidPath)
		t.Fatalf("REGRESSION: child died at once but ForkIntoBackground reported pid %d", pid)
	}
	if !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("error should carry the child's exit status, got: %v", err)
	}
	if pid != 0 {
		t.Fatalf("pid must be 0 on failure, got %d", pid)
	}
	if _, statErr := os.Stat(pidPath); !os.IsNotExist(statErr) {
		t.Fatalf("PID file %s must not survive a child that exited immediately", pidPath)
	}
}

func TestForkIntoBackgroundKeepsChildThatStaysAlive(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	startChildStub(t, "sleep")

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if info, err := ReadPIDFile(pidPath); err == nil {
			if p, err := os.FindProcess(info.PID); err == nil {
				_ = p.Kill()
				_, _ = p.Wait()
			}
		}
	})

	pid, err := ForkIntoBackground("cfg", workDir, "sess", "--resume=s1")
	if err != nil {
		t.Fatalf("long-running child must not be reported as a failure: %v", err)
	}
	if pid == 0 {
		t.Fatal("expected a pid")
	}
	info, err := ReadPIDFile(pidPath)
	if err != nil || info.PID != pid {
		t.Fatalf("PID file = %+v, %v; want pid %d", info, err, pid)
	}
	// EnsureDaemonSlot probes the recorded pid for liveness - a second start
	// must now be refused, which proves the child really is running.
	if err := EnsureDaemonSlot(workDir); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("daemon child %d is not running (EnsureDaemonSlot: %v)", pid, err)
	}
}

// A concurrent fork whose parent still holds the slot lock must not be
// overridden: ForkIntoBackground used to only log the flock error, so the
// second child kept running as an unannounced duplicate while the PID file
// named the first one.
func TestForkIntoBackgroundReportsLockedSlotAndStopsDuplicateChild(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	child := startChildStubCapturing(t, "sleep")

	pidPath, err := PIDFilePath(workDir)
	if err != nil {
		t.Fatal(err)
	}
	// The competing fork's parent is alive and still owns the slot.
	winner, err := WritePIDFile(pidPath, 4242, "winner", workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer winner.Close()

	pid, err := ForkIntoBackground("cfg", workDir, "sess", "--resume=s1")
	if err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("a fork into a locked slot must fail with the lock error, got pid %d, err %v", pid, err)
	}
	if pid != 0 {
		t.Fatalf("pid must be 0 on failure, got %d", pid)
	}
	info, err := ReadPIDFile(pidPath)
	if err != nil || info.PID != 4242 {
		t.Fatalf("the winner's PID file was overwritten: %+v, %v", info, err)
	}
	// The duplicate child is taken down and the exit watcher goroutine reaps it.
	dup := child()
	if dup == nil {
		t.Fatal("the fork never started a child")
	}
	deadline := time.Now().Add(10 * time.Second)
	for checkProcessAlive(dup) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if err := checkProcessAlive(dup); err == nil {
		t.Fatalf("duplicate child %d is still running after the failed fork", dup.Pid)
	}
}

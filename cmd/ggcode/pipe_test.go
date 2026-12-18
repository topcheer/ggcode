package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
)

func TestFormatPipeProgressEventToolCall(t *testing.T) {
	args, err := json.Marshal(map[string]string{"path": "packages/web/src/App.tsx"})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	got := formatPipeProgressEvent(provider.StreamEvent{
		Type: provider.StreamEventToolCallDone,
		Tool: provider.ToolCallDelta{Name: "read_file", Arguments: args},
	})
	if got != "tool: read_file packages/web/src/App.tsx" {
		t.Fatalf("unexpected tool call progress: %q", got)
	}
}

func TestFormatPipeProgressEventToolResult(t *testing.T) {
	got := formatPipeProgressEvent(provider.StreamEvent{
		Type:   provider.StreamEventToolResult,
		Result: "Status: running\nTotal lines: 4\nRecent output:\nstep 4\n",
	})
	if got != "tool result: Status: running" {
		t.Fatalf("unexpected tool result progress: %q", got)
	}
}

func TestSummarizePipeToolArgumentsPrefersCommandPreview(t *testing.T) {
	args, err := json.Marshal(map[string]string{"command": "# comment\nnpm test\nnpm run build\n"})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	got := summarizePipeToolArguments(args)
	if got != "npm test" {
		t.Fatalf("unexpected command preview: %q", got)
	}
}

func TestTruncatePipeProgress(t *testing.T) {
	got := truncatePipeProgress(strings.Repeat("a", 20), 10)
	if got != "aaaaaaa..." {
		t.Fatalf("unexpected truncation: %q", got)
	}
}

func TestPipeAllowedDirsAlwaysIncludesWorkingDir(t *testing.T) {
	cfg := &config.Config{AllowedDirs: []string{"."}}
	workingDir := filepath.Join(string(filepath.Separator), "tmp", "workspace")
	cfgPath := filepath.Join(string(filepath.Separator), "Users", "me", ".ggcode", "ggcode.yaml")
	got := pipeAllowedDirs(cfg, cfgPath, workingDir)
	want := []string{workingDir, filepath.Dir(cfgPath)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pipeAllowedDirs() = %#v, want %#v", got, want)
	}
}

func TestPipeAllowedDirsDedupesIdenticalBases(t *testing.T) {
	cfg := &config.Config{AllowedDirs: []string{"."}}
	workingDir := filepath.Join(string(filepath.Separator), "tmp", "repo")
	cfgPath := filepath.Join(workingDir, "ggcode.yaml")
	got := pipeAllowedDirs(cfg, cfgPath, workingDir)
	want := []string{workingDir}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pipeAllowedDirs() = %#v, want %#v", got, want)
	}
}

func TestPipePermissionModeHonorsBypass(t *testing.T) {
	if got := pipePermissionMode(true, ""); got != permission.BypassMode {
		t.Fatalf("pipePermissionMode(true) = %v, want %v", got, permission.BypassMode)
	}
	if got := pipePermissionMode(false, ""); got != permission.AutoMode {
		t.Fatalf("pipePermissionMode(false, empty) = %v, want %v", got, permission.AutoMode)
	}
	if got := pipePermissionMode(false, "bypass"); got != permission.BypassMode {
		t.Fatalf("pipePermissionMode(false, bypass) = %v, want %v", got, permission.BypassMode)
	}
}

func TestEffectivePipeAllowedDirsPrefersExplicitOverride(t *testing.T) {
	cfg := &config.Config{AllowedDirs: []string{"."}}
	workingDir := filepath.Join(string(filepath.Separator), "tmp", "workspace")
	cfgPath := filepath.Join(string(filepath.Separator), "Users", "me", ".ggcode", "ggcode.yaml")
	override := []string{workingDir, filepath.Join(string(filepath.Separator), "tmp", "shared"), workingDir}
	got := effectivePipeAllowedDirs(cfg, cfgPath, workingDir, override)
	want := []string{workingDir, filepath.Join(string(filepath.Separator), "tmp", "shared")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effectivePipeAllowedDirs() = %#v, want %#v", got, want)
	}
}

// TestPipeInterruptHelperProcess is the child of TestPipeSecondInterruptExitsAtOnce:
// it runs the real guard and then behaves like a run that keeps winding down
// for a while after the first Ctrl-C.
func TestPipeInterruptHelperProcess(t *testing.T) {
	if os.Getenv("GGCODE_TEST_PIPE_INTERRUPT_HELPER") != "1" {
		t.Skip("helper process for TestPipeSecondInterruptExitsAtOnce")
	}
	ctx, stop := pipeInterruptGuard()
	defer stop()
	fmt.Println("ready")
	<-ctx.Done()
	fmt.Println("cancelled")
	time.Sleep(30 * time.Second)
	fmt.Println("finished")
	os.Exit(0)
}

// `ggcode -p` used to swallow every Ctrl-C after the first: signal.NotifyContext
// keeps its handler registered - with nobody reading the channel - until the run
// returns, so a stuck run could not be interrupted at all. The first signal
// cancels the run; the second must end the process.
func TestPipeSecondInterruptExitsAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGINT delivery to a child process is unix-only")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestPipeInterruptHelperProcess$")
	cmd.Env = append(os.Environ(), "GGCODE_TEST_PIPE_INTERRUPT_HELPER=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	lines := bufio.NewReader(stdout)
	waitFor := func(want string) {
		t.Helper()
		got := make(chan string, 1)
		go func() {
			line, _ := lines.ReadString('\n')
			got <- strings.TrimSpace(line)
		}()
		select {
		case line := <-got:
			if line != want {
				t.Fatalf("child printed %q, want %q (stderr=%q)", line, want, stderr.String())
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("timed out waiting for %q (stderr=%q)", want, stderr.String())
		}
	}
	waitFor("ready")

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	waitFor("cancelled")
	// The first Ctrl-C only asks the run to wind down: the process stays up.
	select {
	case err := <-waitErr:
		t.Fatalf("the child exited after the first SIGINT: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waitErr:
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != pipeExitInterrupted {
			t.Fatalf("second SIGINT: wait = %v, want exit code %d (stderr=%q)", err, pipeExitInterrupted, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the child survived a second SIGINT: still swallowed")
	}
	rest, _ := io.ReadAll(lines)
	if strings.Contains(string(rest), "finished") {
		t.Fatalf("the run finished on its own instead of being interrupted (stdout tail=%q)", rest)
	}
}

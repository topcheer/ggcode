package restart

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestHelperProcessSleep stands in for a server that does not exit on its
// own (an MCP server, a dev server): the restart path has to kill it. It only
// acts when launched as a helper (GGCODE_RESTART_HELPER=sleep); as a plain
// test it returns at once.
func TestHelperProcessSleep(t *testing.T) {
	if os.Getenv("GGCODE_RESTART_HELPER") != "sleep" {
		return
	}
	time.Sleep(time.Minute)
}

// TestHelperProcessReadStdin stands in for a server that exits on stdin EOF:
// the restart path's graceful stop must be enough, no kill. It prints READY
// once it is reading, so the test knows the EOF will be acted on at once.
func TestHelperProcessReadStdin(t *testing.T) {
	if os.Getenv("GGCODE_RESTART_HELPER") != "stdin" {
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, "READY")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

var helperKinds = map[string]string{
	"sleep": "Sleep",
	"stdin": "ReadStdin",
}

// startHelper starts a helper child of the given kind and returns its command
// and stdin. A stdin helper is not returned before it reports READY (a
// race-built test binary needs about a second to reach its test function, so
// closing stdin earlier would eat the reap grace on startup, not on exit).
// Children still alive at the end of the test are reaped by the cleanup, so
// the test binary never leaves a zombie of its own.
func startHelper(t *testing.T, kind string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess"+helperKinds[kind]+"$")
	cmd.Env = append(os.Environ(), "GGCODE_RESTART_HELPER="+kind)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if kind == "stdin" {
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		ready := make(chan error, 1)
		go func() {
			line, err := bufio.NewReader(stdout).ReadString('\n')
			if err == nil && strings.TrimSpace(line) != "READY" {
				err = fmt.Errorf("helper said %q, want READY", line)
			}
			ready <- err
		}()
		t.Cleanup(func() { _ = stdout.Close() })
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-ready:
			if err != nil {
				t.Fatalf("stdin helper never became ready: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("stdin helper did not report READY within 30s")
		}
	} else if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.ProcessState == nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd, stdin
}

func registrySize() int {
	childrenMu.Lock()
	defer childrenMu.Unlock()
	return len(children)
}

// The single-flight Wait: a waiter goroutine owns the child, the restart path
// joins the same wait, every caller sees the same result, ProcessState is set
// and the entry leaves the registry.
func TestTrackWaitIsSingleFlight(t *testing.T) {
	cmd, _ := startHelper(t, "sleep")
	child := Track("test:single-flight", cmd, nil)
	if registrySize() == 0 {
		t.Fatal("Track did not register the child")
	}

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = child.Wait()
		}(i)
	}
	_ = cmd.Process.Kill()
	wg.Wait()

	for i, err := range errs {
		if err != errs[0] || err == nil {
			t.Fatalf("waiter %d got %v, waiter 0 got %v: Wait is not single-flight", i, err, errs[0])
		}
	}
	if cmd.ProcessState == nil {
		t.Fatal("child reaped but ProcessState is nil: cmd.Wait was bypassed")
	}
	if !child.Exited() {
		t.Fatal("Exited false after Wait returned")
	}
	select {
	case <-child.Done():
	default:
		t.Fatal("Done still open after Wait returned")
	}
	if n := registrySize(); n != 0 {
		t.Fatalf("registry holds %d entries after the only child was reaped", n)
	}
}

func TestRegisterStopperUnregister(t *testing.T) {
	unregister := RegisterStopper("test", func() {})
	if got := len(snapshotStoppers()); got != 1 {
		t.Fatalf("registered stoppers = %d, want 1", got)
	}
	unregister()
	if got := len(snapshotStoppers()); got != 0 {
		t.Fatalf("registered stoppers = %d after unregister, want 0", got)
	}
}

// ExecRestart must stop and Wait every tracked child (and run every stopper)
// BEFORE the exec: a child that is not reaped here is a zombie for the life
// of the new image. The exec is replaced so the assertions run at the exact
// moment the real one would have replaced the process.
func TestExecRestartReapsTrackedChildrenBeforeExec(t *testing.T) {
	issue5753IsolatedDir(t)

	const n = 3
	kids := make([]*Child, 0, n)
	for i := 0; i < n; i++ {
		cmd, _ := startHelper(t, "sleep")
		kids = append(kids, Track("test:reap", cmd, nil))
	}
	var stopperRan atomic.Bool
	unregister := RegisterStopper("test:reap", func() { stopperRan.Store(true) })
	defer unregister()

	var execCalls int
	orig := execSelf
	execSelf = func(binary string, args []string, env []string) error {
		execCalls++
		if !stopperRan.Load() {
			t.Error("exec invoked before the registered stopper ran")
		}
		for _, c := range kids {
			if c.Cmd().ProcessState == nil {
				t.Errorf("exec invoked with child %s not Wait()ed (ProcessState nil)", c.name)
			}
			if !c.Exited() {
				t.Errorf("exec invoked with child %s not exited", c.name)
			}
		}
		if n := registrySize(); n != 0 {
			t.Errorf("registry holds %d children at exec time", n)
		}
		if !strings.Contains(strings.Join(env, "\n"), IntentEnvKey+"=") {
			t.Error("exec invoked without the restart intent in env")
		}
		return errors.New("fake exec: process keeps running")
	}
	t.Cleanup(func() { execSelf = orig })

	err := ExecRestart(issue5753TargetFile(t), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "fake exec") {
		t.Fatalf("ExecRestart = %v, want the fake exec error", err)
	}
	if execCalls != 1 {
		t.Fatalf("exec called %d times, want 1", execCalls)
	}
	for _, c := range kids {
		if c.Cmd().ProcessState == nil {
			t.Fatalf("child %s never reaped", c.name)
		}
	}
}

// A child whose graceful stop makes it exit is reaped by that stop, not
// killed: the stop is the owner's own shutdown path (stdin EOF here, the
// shutdown request for LSP, SIGTERM to the group for jobs). cat(1) is the
// stand-in server: it exits the moment stdin closes. (Not the test binary:
// under -race its exit alone takes longer than the grace, which would turn
// this into a kill for reasons unrelated to the handoff.)
func TestReapChildrenBeforeExecPrefersGracefulStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cat(1) is the unix stand-in for a server that exits on stdin EOF")
	}
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip("no cat(1) on this host")
	}
	cmd := exec.Command(cat)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.ProcessState == nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	Track("test:graceful", cmd, func() { _ = stdin.Close() })

	sum := reapChildrenBeforeExec()
	if sum.children != 1 || sum.waited != 1 {
		t.Fatalf("summary = %+v, want children=1 waited=1", sum)
	}
	if sum.killed != 0 {
		t.Fatalf("killed = %d, want 0: the child exits on stdin EOF", sum.killed)
	}
	if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("child exit = %v, want a clean exit on EOF", cmd.ProcessState)
	}
}

// A child with no graceful stop is killed after the grace and reaped; a child
// its owner reaped before the handoff is not counted or touched.
func TestReapChildrenBeforeExecKillsStubbornChild(t *testing.T) {
	done, doneStdin := startHelper(t, "stdin")
	reaped := Track("test:already-done", done, nil)
	_ = doneStdin.Close()
	_ = reaped.Wait()

	stubborn, _ := startHelper(t, "sleep")
	Track("test:stubborn", stubborn, nil)

	sum := reapChildrenBeforeExec()
	if sum.children != 1 || sum.killed != 1 || sum.waited != 1 {
		t.Fatalf("summary = %+v, want children=1 killed=1 waited=1", sum)
	}
	if stubborn.ProcessState == nil {
		t.Fatal("stubborn child not reaped")
	}
	if n := registrySize(); n != 0 {
		t.Fatalf("registry holds %d children after the reap", n)
	}
}

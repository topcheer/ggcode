//go:build unix

package restart

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// forkExitImmediately forks a child through the raw syscall (no *exec.Cmd, so
// no goroutine owns it and nothing ever calls Wait) that exits at once - the
// shape of a leaked child: a zombie for the life of the process until someone
// reaps it with Wait4.
func forkExitImmediately(t *testing.T) int {
	t.Helper()
	bin, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true(1) on this host")
	}
	pid, err := syscall.ForkExec(bin, []string{bin}, nil)
	if err != nil {
		t.Fatalf("fork %s: %v", bin, err)
	}
	return pid
}

// waitUntilZombies waits until ps reports every child in state Z, so they are
// real unreaped zombies before the drain runs. (A WNOWAIT probe would be
// neater, but darwin's wait4 does not honour WNOWAIT - it reaps.) Without ps
// the children have had 200ms to exit, which /bin/true needs far less of.
func waitUntilZombies(t *testing.T, pids []int) {
	t.Helper()
	ps, err := exec.LookPath("ps")
	if err != nil {
		time.Sleep(200 * time.Millisecond)
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := exec.Command(ps, "-o", "pid=,stat=", "-p", joinInts(pids)).Output()
		if err == nil && countZombies(out) == len(pids) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("children did not all become zombies within 5s: ps said %q (%v)", out, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// countZombies counts the ps lines whose state column starts with Z.
func countZombies(out []byte) int {
	n := 0
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "Z") {
			n++
		}
	}
	return n
}

// The startup drain reaps every inherited zombie in one pass: 25 forked
// children nobody waits for are gone (ESRCH, not just signalled) afterwards,
// and the count says so.
func TestDrainInheritedZombiesReapsForkedChildren(t *testing.T) {
	const n = 25
	pids := make([]int, 0, n)
	for i := 0; i < n; i++ {
		pids = append(pids, forkExitImmediately(t))
	}
	waitUntilZombies(t, pids)

	reaped := reapInheritedZombies(drainMaxIter, drainBudget)
	if reaped != n {
		t.Fatalf("drain reaped %d, want exactly the %d forked zombies in one pass", reaped, n)
	}
	for _, pid := range pids {
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("pid %d still present after the drain (kill 0: %v)", pid, err)
		}
	}
	// A second pass finds nothing: ECHILD at once, not a loop.
	if again := reapInheritedZombies(drainMaxIter, drainBudget); again != 0 {
		t.Fatalf("second drain reaped %d, want 0", again)
	}
}

// The public entry runs once per process and keeps reporting the first count.
func TestDrainInheritedZombiesOncePerProcess(t *testing.T) {
	first := DrainInheritedZombies()
	if second := DrainInheritedZombies(); second != first {
		t.Fatalf("second call returned %d, want the first call's %d", second, first)
	}
}

// The real handoff, end to end through a real exec: stage 1 (a child of this
// test) starts 12 tracked server-like children and leaves 10 zombies nobody
// owns, then ExecRestart's into the same test binary as stage 2 (same pid, the
// way the TUI restarts). Stage 2 is the "new image": none of the 12 may be
// left (killed and reaped before the exec, so not even zombies) and the
// startup drain must reap exactly the 10 inherited ones.
func TestRestartRealExecReapsChildren(t *testing.T) {
	switch os.Getenv("GGCODE_TEST_REAP_STAGE") {
	case "":
		// Stage 0: run stage 1 as a child so the exec happens off the test
		// process and its output can be read.
		issue5753IsolatedDir(t)
		cmd := exec.Command(os.Args[0], "-test.run=^TestRestartRealExecReapsChildren$", "-test.v")
		cmd.Env = append(os.Environ(), "GGCODE_TEST_REAP_STAGE=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("stage 2 (post-exec image) failed: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "REAP_OK") {
			t.Fatalf("stage 2 did not report REAP_OK:\n%s", out)
		}
		t.Logf("real-process check passed:\n%s", filterReapLines(out))

	case "1":
		const servers = 12
		var pids []int
		for i := 0; i < servers; i++ {
			c, _ := startHelper(t, "sleep")
			Track("test:server", c, nil)
			pids = append(pids, c.Process.Pid)
		}
		const zombies = 10
		for i := 0; i < zombies; i++ {
			_ = forkExitImmediately(t)
		}
		// Replace the stage marker in place: a second entry would lose to the
		// inherited first one in getenv and the new image would run stage 1
		// again, forever.
		env := withEnvValue(os.Environ(), "GGCODE_TEST_REAP_STAGE=2")
		env = withEnvValue(env, "GGCODE_TEST_REAP_PIDS="+joinInts(pids))
		env = withEnvValue(env, "GGCODE_TEST_REAP_ZOMBIES="+strconv.Itoa(zombies))
		if err := ExecRestart(os.Args[0], []string{"-test.run=^TestRestartRealExecReapsChildren$", "-test.v"}, env); err != nil {
			fmt.Fprintf(os.Stderr, "REAP_FAIL: exec returned: %v\n", err)
			os.Exit(1)
		}

	case "2":
		var fail []string
		for _, pid := range parseInts(os.Getenv("GGCODE_TEST_REAP_PIDS")) {
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				fail = append(fail, fmt.Sprintf("server pid %d survived the restart (kill 0: %v)", pid, err))
			}
		}
		wantZombies, _ := strconv.Atoi(os.Getenv("GGCODE_TEST_REAP_ZOMBIES"))
		if got := DrainInheritedZombies(); got < wantZombies {
			fail = append(fail, fmt.Sprintf("startup drain reaped %d, want the %d inherited zombies", got, wantZombies))
		} else {
			fmt.Printf("REAP_DRAIN=%d\n", got)
		}
		if len(fail) > 0 {
			fmt.Fprintf(os.Stderr, "REAP_FAIL: %s\n", strings.Join(fail, "; "))
			os.Exit(1)
		}
		fmt.Println("REAP_OK")
		os.Exit(0)
	}
}

// withEnvValue sets KEY=VALUE in env, replacing an existing entry for KEY.
func withEnvValue(env []string, kv string) []string {
	key := kv[:strings.Index(kv, "=")+1]
	for i, cur := range env {
		if strings.HasPrefix(cur, key) {
			env[i] = kv
			return env
		}
	}
	return append(env, kv)
}

func joinInts(pids []int) string {
	parts := make([]string, 0, len(pids))
	for _, pid := range pids {
		parts = append(parts, strconv.Itoa(pid))
	}
	return strings.Join(parts, ",")
}

func parseInts(s string) []int {
	var out []int
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			continue
		}
		if n, err := strconv.Atoi(part); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func filterReapLines(out []byte) string {
	var lines []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "REAP_") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

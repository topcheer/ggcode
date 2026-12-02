//go:build !windows

package session

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// 锁持有者状态探测(把"被其他实例锁定"变成可行动提示的数据源):
//  1. 非法 PID → 空串
//  2. 自己 → 非空且不是挂起态
//  3. 不存在的 PID → 空串
//  4. 被 SIGSTOP 挂起的子进程 → 状态以 T 开头、LockHolderSuspended=true;
//     SIGCONT 之后恢复为非挂起态(即 Ctrl-Z 挂起的 TUI 恢复 fg 后的场景)。
func TestLockHolderState(t *testing.T) {
	if got := LockHolderState(0); got != "" {
		t.Fatalf("pid 0: want empty, got %q", got)
	}
	if got := LockHolderState(-1); got != "" {
		t.Fatalf("pid -1: want empty, got %q", got)
	}
	if got := LockHolderState(os.Getpid()); got == "" || LockHolderSuspended(os.Getpid()) {
		t.Fatalf("self: want running state, got %q", got)
	}
	if got := LockHolderState(2147483646); got != "" {
		t.Fatalf("nonexistent pid: want empty, got %q", got)
	}

	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot spawn sleep: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	pid := cmd.Process.Pid
	waitFor := func(want func(bool) bool, what string) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if want(LockHolderSuspended(pid)) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%s: state never reflected (last %q)", what, LockHolderState(pid))
	}

	if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Skipf("cannot SIGSTOP: %v", err)
	}
	waitFor(func(s bool) bool { return s }, "after SIGSTOP")
	if st := LockHolderState(pid); st == "" || st[0] != 'T' {
		t.Fatalf("stopped child: want state starting with T, got %q", st)
	}

	if err := cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatalf("SIGCONT: %v", err)
	}
	waitFor(func(s bool) bool { return !s }, "after SIGCONT")
}

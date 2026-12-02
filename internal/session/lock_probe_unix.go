//go:build !windows

package session

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ProbeLockHolderPID 非侵入探测会话锁持有者:non-blocking flock 试锁,成功=无锁
// (立即释放返回 0);失败=他实例持有,读锁文件 PID 返回。
// webui /api/sessions 锁定态标识用——只读语义,不改变任何锁状态。
func ProbeLockHolderPID(storeDir, sessionID string) int {
	lockPath := LockFilePath(storeDir, sessionID)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return readLockPIDFromFile(f)
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN) // 试锁成功即释放
	return 0
}

// LockHolderState 返回锁持有者进程的 ps 状态列(如 "Ss+", "T");进程已不存在或
// ps 不可用返回 ""。flock 由内核随进程退出自动释放,所以"被锁定"意味着持有者
// 仍然活着——常见误判是持有者被 Ctrl-Z 挂起(状态 T),TUI 从屏幕消失看似崩溃,
// 其实锁仍然有效。调用方据此把提示变成可行动的信息(fg / kill -CONT)。
func LockHolderState(pid int) string {
	if pid <= 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// LockHolderSuspended 报告持有者是否处于挂起(stopped)状态。
func LockHolderSuspended(pid int) bool {
	st := LockHolderState(pid)
	return st != "" && (st[0] == 'T' || st[0] == 't')
}

package tui

import (
	"strings"
	"testing"
)

// /sessions 选择器对锁定会话的提示必须可行动:
// 1) 不知道持有者 → 原有的通用提示(zh/en)
// 2) 知道持有者且未挂起 → 带 PID
// 3) 挂起态在 session 包单测中覆盖(LockHolderSuspended),这里只验证文案分支。
func TestInspectorLockedMessage(t *testing.T) {
	for _, lang := range []Language{LangEnglish, LangZhCN} {
		base := inspectorText(lang, "session_locked")
		if got := inspectorLockedMessage(lang, 0); got != base {
			t.Errorf("lang %s pid 0: want %q, got %q", lang, base, got)
		}
		if got := inspectorLockedMessage(lang, -7); got != base {
			t.Errorf("lang %s pid -7: want %q, got %q", lang, base, got)
		}
		// PID 1 (launchd/init) is never suspended on unix; a live PID must surface.
		withPID := inspectorLockedMessage(lang, 1)
		if !strings.Contains(withPID, "PID 1") {
			t.Errorf("lang %s pid 1: want holder PID in message, got %q", lang, withPID)
		}
		if strings.Contains(withPID, "%") {
			t.Errorf("lang %s pid 1: unresolved format verb in %q", lang, withPID)
		}
	}
	// Suspended branch formatting (all three %d must resolve to the same PID).
	susp := inspectorText(LangEnglish, "session_locked_suspended", 4242, 4242, 4242)
	if strings.Count(susp, "4242") != 3 || strings.Contains(susp, "%") {
		t.Errorf("suspended message: want PID three times and no verbs, got %q", susp)
	}
}

package tui2

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// sessionLockMarker prefixes locked session rows. A narrow glyph keeps width
// accounting aligned across sidebar, picker and test screens.
const sessionLockMarker = "\u2298"

func fillSessionLockTemplate(template string, pids ...int) string {
	for _, pid := range pids {
		template = strings.Replace(template, "%d", strconv.Itoa(pid), 1)
	}
	return template
}

// sessionLockMessage formats the user-facing warning for a lock holder. The
// suspended branch is actionable: a Ctrl-Z'd TUI still owns the flock, so the
// user must fg / kill -CONT / kill -KILL it rather than assume a crash.
func (s *Shell) sessionLockMessage(pid int, suspended bool) string {
	if pid <= 0 {
		return s.trUI("This session is locked by another instance")
	}
	if suspended {
		return fillSessionLockTemplate(s.trUI("Locked by a SUSPENDED instance (PID %d): `fg` in its terminal or `kill -CONT %d` to resume it, `kill -KILL %d` to stop it"), pid, pid, pid)
	}
	return fillSessionLockTemplate(s.trUI("This session is locked by another instance (PID %d)"), pid)
}

func (s *Shell) sessionSummaryLockMessage(sess SessionSummary) string {
	return s.sessionLockMessage(sess.LockHolderPID, sess.LockHolderSuspended)
}

func (s *Shell) sessionLockBadge(sess SessionSummary) string {
	if !sess.Locked {
		return ""
	}
	label := s.trUI("locked")
	if sess.LockHolderPID <= 0 {
		return label
	}
	if sess.LockHolderSuspended {
		return fmt.Sprintf("%s (%s PID %d)", label, s.trUI("suspended"), sess.LockHolderPID)
	}
	return fmt.Sprintf("%s (PID %d)", label, sess.LockHolderPID)
}

func (s *Shell) notifySessionLocked(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	s.toast(msg, s.theme.Warning)
	s.SetStatus(msg)
}

// sessionSelectBlocked applies the pre-switch checks: an optional host lock
// callback is authoritative (it acquires the new lock before releasing the
// old one), while standalone shells fall back to the summary lock flag.
func (s *Shell) sessionSelectBlocked(picked SessionSummary) (string, bool) {
	if check := s.opts.BeforeSessionSelect; check != nil {
		if err := check(picked.ID); err != nil {
			var lockErr *SessionLockError
			if errors.As(err, &lockErr) {
				return s.sessionLockMessage(lockErr.PID, lockErr.Suspended), true
			}
			return "Cannot switch session: " + err.Error(), true
		}
		return "", false
	}
	if picked.Locked {
		return s.sessionSummaryLockMessage(picked), true
	}
	return "", false
}

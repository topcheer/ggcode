package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// shortSession names a session the way a human can tell it from another:
// ids read 20261229-125618-d3665e2772c6c57e, and the date prefix tells
// nothing apart (journey 2026-12-29: two sessions both "20261229") - the
// hash tail does.
func shortSession(id string) string {
	if i := strings.LastIndexByte(id, '-'); i >= 0 && i+1 < len(id) {
		id = id[i+1:]
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// tui2SessionLocks owns the single session flock held by a running opentui
// shell. It mirrors the REPL lock discipline: acquire the next session before
// releasing the previous one, so a failed switch keeps the current session
// protected instead of leaving both unprotected.
type tui2SessionLocks struct {
	mu        sync.Mutex
	storeDir  string
	lock      *session.SessionLock
	sessionID string
}

// newTUI2SessionLocks seeds the manager with the lock root already acquired
// for an unlocked --resume/auto-load session (nil when a fresh session will be
// created). The caller hands ownership to the manager.
func newTUI2SessionLocks(storeDir string, initial *session.SessionLock) *tui2SessionLocks {
	m := &tui2SessionLocks{storeDir: storeDir}
	if initial != nil && initial.Acquired() {
		m.lock = initial
		m.sessionID = initial.SessionID()
	}
	return m
}

func (m *tui2SessionLocks) currentSessionID() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lock != nil && m.lock.Acquired() {
		return m.sessionID
	}
	return ""
}

// switchTo acquires sessionID's lock, then releases the previously held lock.
// Switching to the already-held session is a no-op. When another instance
// holds the lock it returns *tui2.SessionLockError carrying the holder PID and
// suspend state, and the current lock stays held.
func (m *tui2SessionLocks) switchTo(sessionID string) error {
	if m == nil || sessionID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lock != nil && m.lock.Acquired() && m.sessionID == sessionID {
		return nil
	}
	if m.storeDir == "" {
		return nil
	}
	next, err := session.TryAcquireSessionLock(m.storeDir, sessionID)
	if err != nil {
		return fmt.Errorf("session lock check failed: %w", err)
	}
	if next == nil || !next.Acquired() {
		pid := 0
		if next != nil {
			pid = next.HolderPID()
		}
		return &tui2.SessionLockError{
			PID:       pid,
			Suspended: pid > 0 && session.LockHolderSuspended(pid),
		}
	}
	prev := m.lock
	m.lock = next
	m.sessionID = sessionID
	if prev != nil && prev.Acquired() {
		prev.Release()
	}
	return nil
}

// release drops the current lock (normal exit, restart/exec handoff).
func (m *tui2SessionLocks) release() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lock != nil {
		m.lock.Release()
		m.lock = nil
	}
	m.sessionID = ""
}

// lockSeatSession puts ses under a seat's flock. A session another holder
// has is never opened by a newcomer (two writers on one transcript are never
// wanted) - the seat starts a fresh session instead, exactly as `ggcode
// --resume` falls back to a new session under a held lock - and the returned
// notice says why (" 正被另一个实例使用（PID n），已改为新会话 x"). A lock
// check that fails outright takes the same fallback. The seat holds the lock
// of the session it ends up with.
// lockSeatSession returns the session the seat may use and, when it is
// not the requested one, why: requested is the session it was asked for,
// held says another instance holds it (reason is a *tui2.SessionLockError
// carrying the holder's PID), otherwise the lock check itself failed. The
// seat composes the notice in the human's language.
func lockSeatSession(locks *tui2SessionLocks, ses *session.Session, fresh func() *session.Session) (next, requested *session.Session, held bool, reason error) {
	if locks == nil || ses == nil {
		return ses, nil, false, nil
	}
	err := locks.switchTo(ses.ID)
	if err == nil {
		return ses, nil, false, nil
	}
	debug.Log("peers", "seat session lock %s: %v", ses.ID, err)
	locks.release()
	next = fresh()
	if err := locks.switchTo(next.ID); err != nil {
		debug.Log("peers", "seat session lock %s: %v", next.ID, err)
	}
	var lockErr *tui2.SessionLockError
	if errors.As(err, &lockErr) && lockErr.PID > 0 {
		return next, ses, true, lockErr
	}
	return next, ses, false, err
}

// annotate fills lock flags on session summaries. The active session and the
// session locked by this shell are never marked locked. Non-blocking probe:
// unlocked sessions without a lock file are left untouched.
func (m *tui2SessionLocks) annotate(summaries []tui2.SessionSummary, activeID string) {
	if m == nil || m.storeDir == "" || len(summaries) == 0 {
		return
	}
	m.mu.Lock()
	ownID := ""
	if m.lock != nil && m.lock.Acquired() {
		ownID = m.sessionID
	}
	m.mu.Unlock()
	for i := range summaries {
		id := summaries[i].ID
		summaries[i].Locked = false
		summaries[i].LockHolderPID = 0
		summaries[i].LockHolderSuspended = false
		if id == "" || id == activeID || id == ownID {
			continue
		}
		if !session.IsSessionLocked(m.storeDir, id) {
			continue
		}
		pid := session.ProbeLockHolderPID(m.storeDir, id)
		summaries[i].Locked = true
		summaries[i].LockHolderPID = pid
		summaries[i].LockHolderSuspended = pid > 0 && session.LockHolderSuspended(pid)
	}
}

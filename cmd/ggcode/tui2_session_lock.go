package main

import (
	"fmt"
	"sync"

	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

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

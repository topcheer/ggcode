package main

import (
	"errors"
	"os"
	"testing"

	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

func lockFileExists(t *testing.T, dir, id string) bool {
	t.Helper()
	_, err := os.Stat(session.LockFilePath(dir, id))
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("stat lock file %s: %v", id, err)
	return false
}

func TestTUI2SessionLocksSwitchReleasesPrevious(t *testing.T) {
	dir := t.TempDir()
	m := newTUI2SessionLocks(dir, nil)
	t.Cleanup(m.release)

	if err := m.switchTo("s1"); err != nil {
		t.Fatalf("switchTo s1: %v", err)
	}
	if !lockFileExists(t, dir, "s1") {
		t.Fatal("s1 lock file missing after acquire")
	}
	if got := m.currentSessionID(); got != "s1" {
		t.Fatalf("currentSessionID = %q, want s1", got)
	}

	if err := m.switchTo("s2"); err != nil {
		t.Fatalf("switchTo s2: %v", err)
	}
	if lockFileExists(t, dir, "s1") {
		t.Fatal("s1 lock should be released after switching to s2")
	}
	if !lockFileExists(t, dir, "s2") {
		t.Fatal("s2 lock file missing after switch")
	}

	// A conflicting holder (another instance) must block the switch without
	// releasing the lock we still hold on s2.
	holder, err := session.TryAcquireSessionLock(dir, "s3")
	if err != nil || !holder.Acquired() {
		t.Fatalf("setup holder lock: %v (acquired=%v)", err, holder != nil && holder.Acquired())
	}
	t.Cleanup(holder.Release)
	err = m.switchTo("s3")
	var lockErr *tui2.SessionLockError
	if !errors.As(err, &lockErr) {
		t.Fatalf("switchTo locked s3 = %v, want *tui2.SessionLockError", err)
	}
	if lockErr.PID == 0 {
		t.Fatalf("lock error missing holder PID: %+v", lockErr)
	}
	if !lockFileExists(t, dir, "s2") {
		t.Fatal("s2 lock must stay held when switching to a locked session fails")
	}
	if got := m.currentSessionID(); got != "s2" {
		t.Fatalf("currentSessionID = %q, want s2 after failed switch", got)
	}

	holder.Release()
	if err := m.switchTo("s3"); err != nil {
		t.Fatalf("switchTo s3 after release: %v", err)
	}
	if lockFileExists(t, dir, "s2") {
		t.Fatal("s2 lock should be released after successful switch to s3")
	}
	if !lockFileExists(t, dir, "s3") {
		t.Fatal("s3 lock file missing after acquire")
	}

	m.release()
	if lockFileExists(t, dir, "s3") {
		t.Fatal("release should remove the held lock file")
	}
}

func TestTUI2SessionLocksAnnotateMarksOtherSessions(t *testing.T) {
	dir := t.TempDir()
	m := newTUI2SessionLocks(dir, nil)
	t.Cleanup(m.release)
	if err := m.switchTo("active"); err != nil {
		t.Fatalf("switchTo active: %v", err)
	}
	other, err := session.TryAcquireSessionLock(dir, "other")
	if err != nil || !other.Acquired() {
		t.Fatalf("setup other lock: %v (acquired=%v)", err, other != nil && other.Acquired())
	}
	t.Cleanup(other.Release)

	list := []tui2.SessionSummary{
		{ID: "active"},
		{ID: "other"},
		{ID: "free"},
	}
	m.annotate(list, "active")
	if list[0].Locked {
		t.Fatal("active session must not be marked locked by its own shell")
	}
	if !list[1].Locked || list[1].LockHolderPID != os.Getpid() {
		t.Fatalf("other session lock = %+v, want locked by pid %d", list[1], os.Getpid())
	}
	if list[2].Locked {
		t.Fatal("unlocked session was marked locked")
	}
}

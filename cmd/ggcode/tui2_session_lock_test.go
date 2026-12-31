package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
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

// A seat never opens a session another holder has (another Room, another
// instance, the home panel, a sibling seat): it starts a fresh one and the
// notice names the holder (owner question 2026-12-29: the same session in
// two Rooms). A free session is kept as it is.
func TestLockSeatSessionNeverOpensAHeldSession(t *testing.T) {
	// Not a slimming test: keep the one-time background migration out of the temp HOME.
	store, err := session.NewDefaultStore(session.NoSlimMigration)
	if err != nil {
		t.Skipf("no session store: %v", err)
	}
	ses := session.NewSession("vendor", "https://example.invalid", "model")
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	dir, _ := session.DefaultDir()
	other, err := session.TryAcquireSessionLock(dir, ses.ID)
	if err != nil || other == nil || !other.Acquired() {
		t.Fatalf("the other holder must hold the lock: %v", err)
	}
	locks := newTUI2SessionLocks(dir, nil)
	defer locks.release()
	fresh := 0
	got, requested, held, reason := lockSeatSession(locks, ses, func() *session.Session {
		fresh++
		return session.NewSession("vendor", "https://example.invalid", "model")
	})
	other.Release()
	if fresh != 1 || got == nil || got.ID == ses.ID {
		t.Fatalf("a held session must be replaced by a fresh one: fresh=%d got=%v", fresh, got)
	}
	if requested == nil || requested.ID != ses.ID || !held || reason == nil {
		t.Fatalf("the seat must report the requested session and the holder: requested=%v held=%v reason=%v", requested, held, reason)
	}
	// The notice the human reads: the zh catalog names the holder and the
	// new session (owner question 2026-12-29: the UI language, not a
	// hardcoded one).
	ui := zhUI()
	notice := seatLockNotice(ui.trf, "dev", requested, got, held, reason)
	if !strings.Contains(notice, "正被另一个实例使用") || !strings.Contains(notice, "PID") || !strings.Contains(notice, shortSession(got.ID)) {
		t.Fatalf("notice must name the holder and the new session: %q", notice)
	}
	if en := seatLockNotice(fmt.Sprintf, "dev", requested, got, held, reason); !strings.Contains(en, "another instance holds") || strings.Contains(en, "正被") {
		t.Fatalf("without a catalog the notice is English: %q", en)
	}
	if held := locks.currentSessionID(); held != got.ID {
		t.Fatalf("the seat must hold the fresh session's lock, holds %q", held)
	}
	// A free session is kept, without a notice.
	got, requested, held, reason = lockSeatSession(locks, ses, func() *session.Session {
		t.Fatal("a free session needs no fallback")
		return nil
	})
	if got == nil || got.ID != ses.ID || requested != nil || held || reason != nil {
		t.Fatalf("free session kept: got=%v requested=%v held=%v reason=%v", got, requested, held, reason)
	}
}

// Two sessions of one day differ in their hash tail, not in the date prefix
// the notice used to show.
func TestShortSessionNamesTheHashTail(t *testing.T) {
	if got := shortSession("20261229-125618-d3665e2772c6c57e"); got != "d3665e27" {
		t.Fatalf("shortSession = %q", got)
	}
	if got := shortSession("abc"); got != "abc" {
		t.Fatalf("shortSession(abc) = %q", got)
	}
}

package main

import (
	"os"
	"testing"

	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The spawn picker offers only sessions a newcomer may load: a session a
// holder has locked (a live agent's own - the Room host's wake-up session
// was offered, UX journey 2026-12-29) and the home panel's active one are
// left out; an unlocked one stays.
func TestLoadableSessionsSkipLockedAndActive(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	storeDir, err := session.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := session.TryAcquireSessionLock(storeDir, "locked")
	if err != nil || lock == nil {
		t.Fatalf("lock: %v", err)
	}
	defer lock.Release()
	in := []tui2.SessionSummary{{ID: "locked"}, {ID: "home"}, {ID: "free"}, {ID: ""}}
	got := loadableSessions(in, "home")
	if len(got) != 1 || got[0].ID != "free" {
		t.Fatalf("expected only the free session, got %+v", got)
	}
}

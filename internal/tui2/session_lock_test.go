package tui2

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestLockedSessionShowsMarkerAndBlocksSwitch(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var switched []string
	sh := New(Options{
		App: app, SessionName: "Active", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Active", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "s2", Title: "Remote", Detail: "demo", Locked: true, LockHolderPID: 4242, UpdatedAt: time.Now()},
		},
		ActiveSessionID: "s1",
		OnSessionSelect: func(id string) error {
			mu.Lock()
			switched = append(switched, id)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	waitText(t, app, sim, "\u2298 Remote")
	waitText(t, app, sim, "locked (PID 4242)")

	// Clicking the locked sidebar row must warn instead of switching.
	clickText(t, sim, app, "\u2298 Remote")
	waitText(t, app, sim, "This session is locked by another instance")
	waitText(t, app, sim, "(PID 4242)")
	if got := uiEval(t, app, func() string { return sh.activeSess }); got != "s1" {
		t.Fatalf("active session changed to %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(switched) != 0 {
		t.Fatalf("OnSessionSelect called for locked session: %v", switched)
	}
}

func TestSessionPickerLockedKeepsPanelOpenAndShowsSuspendedHint(t *testing.T) {
	sim := newSim(t, 120, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var switched []string
	sh := New(Options{
		App: app, SessionName: "Active", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Active", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "s2", Title: "Locked elsewhere", Detail: "demo", Locked: true, LockHolderPID: 777, LockHolderSuspended: true, UpdatedAt: time.Now()},
		},
		ActiveSessionID: "s1",
		BeforeSessionSelect: func(id string) error {
			if id == "s2" {
				return &SessionLockError{PID: 777, Suspended: true}
			}
			return nil
		},
		OnSessionSelect: func(id string) error {
			mu.Lock()
			switched = append(switched, id)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/sessions")
	waitText(t, app, sim, "Sessions (2)")
	waitText(t, app, sim, "\u2298 Locked elsewhere")

	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "picker stays open after blocked switch", func() bool {
		return sh.sessionsPanel != nil
	})
	waitText(t, app, sim, "Locked by a SUSPENDED instance (PID 777)")
	if got := uiEval(t, app, func() string { return sh.activeSess }); got != "s1" {
		t.Fatalf("active session changed to %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(switched) != 0 {
		t.Fatalf("OnSessionSelect called for locked session: %v", switched)
	}
}

func TestSessionLockMessageLocalization(t *testing.T) {
	s := &Shell{language: "en"}
	if got := s.sessionLockMessage(4242, false); !strings.Contains(got, "locked by another instance (PID 4242)") {
		t.Fatalf("en lock message = %q", got)
	}
	s.language = "zh"
	if got := s.sessionLockMessage(4242, false); got != "该会话已被其他实例锁定（PID 4242）" {
		t.Fatalf("zh lock message = %q", got)
	}
	suspended := s.sessionLockMessage(4242, true)
	if !strings.Contains(suspended, "PID 4242") || !strings.Contains(suspended, "kill -CONT 4242") || !strings.Contains(suspended, "kill -KILL 4242") {
		t.Fatalf("zh suspended message = %q", suspended)
	}
}

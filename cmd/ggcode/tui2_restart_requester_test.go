package main

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/cron"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// fakeRestartShell is the UI loop the requester drives in tests: Post runs
// inline, Running is what the test says, notes and execs are counted.
type fakeRestartShell struct {
	mu      sync.Mutex
	running bool
	notes   []string
	execs   int
	debug   bool
}

func (f *fakeRestartShell) Running() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

func (f *fakeRestartShell) Post(fn func()) { fn() }

func (f *fakeRestartShell) AppendSystemNote(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, text)
}

func (f *fakeRestartShell) setRunning(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = v
}

func (f *fakeRestartShell) execCount() (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.execs, f.debug
}

func (f *fakeRestartShell) noteList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.notes...)
}

// newTestRequester arms a requester on the fake with a fast poll so the
// turn-end and hard-cap paths finish in milliseconds.
func newTestRequester(f *fakeRestartShell, hardCap time.Duration) *tui2RestartRequester {
	return &tui2RestartRequester{
		sh: f,
		restartNow: func(debugMode bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.execs++
			f.debug = debugMode
		},
		hardCap: hardCap,
		poll:    5 * time.Millisecond,
	}
}

// The Room hears about a seat's arm before the exec: the announce callback
// gets the requesting agent's name and the reason.
func TestRestartRequesterAnnouncesToTheRoom(t *testing.T) {
	f := &fakeRestartShell{}
	rq := newTestRequester(f, time.Minute)
	rq.name = "vc_dev"
	var gotFrom, gotText string
	rq.announce = func(from, text string) { gotFrom, gotText = from, text }
	rq.RequestRestart("binary updated to fix #123", false)
	if gotFrom != "vc_dev" || !strings.Contains(gotText, "binary updated to fix #123") || !strings.Contains(gotText, "vc_dev") {
		t.Fatalf("announce = (%q, %q)", gotFrom, gotText)
	}
}

func waitForRestartExec(t *testing.T, f *fakeRestartShell, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := f.execCount(); n >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	n, _ := f.execCount()
	t.Fatalf("execs = %d, want %d", n, want)
}

// TestRestartRequesterWaitsForTheTurnThenExecs: the arm announces the reason
// in the transcript, never execs behind a running turn, and execs shortly
// after the turn returns (the grace tick lets the post-turn flush land).
func TestRestartRequesterWaitsForTheTurnThenExecs(t *testing.T) {
	f := &fakeRestartShell{running: true}
	rq := newTestRequester(f, time.Minute)
	rq.RequestRestart("binary updated to fix #123", false)
	notes := f.noteList()
	if len(notes) != 1 || !strings.Contains(notes[0], "binary updated to fix #123") {
		t.Fatalf("the arm must announce the reason once, got %q", notes)
	}
	time.Sleep(40 * time.Millisecond)
	if n, _ := f.execCount(); n != 0 {
		t.Fatalf("execs = %d behind a running turn, want 0", n)
	}
	f.setRunning(false)
	waitForRestartExec(t, f, 1)
	if n, _ := f.execCount(); n != 1 {
		t.Fatalf("execs = %d, want exactly 1", n)
	}
}

// TestRestartRequesterIdleArmExecsAfterGrace: with no turn in flight the exec
// still waits for the grace tick instead of cutting the tool result's own
// post-turn work.
func TestRestartRequesterIdleArmExecsAfterGrace(t *testing.T) {
	f := &fakeRestartShell{}
	rq := newTestRequester(f, time.Minute)
	rq.RequestRestart("startup config fix", true)
	if n, _ := f.execCount(); n != 0 {
		t.Fatal("the exec must not run synchronously inside RequestRestart")
	}
	waitForRestartExec(t, f, 1)
	if n, debug := f.execCount(); n != 1 || !debug {
		t.Fatalf("execs = %d debug = %v, want 1 with debug on", n, debug)
	}
}

// TestRestartRequesterHardCapCutsABusyTurn: a turn that never goes idle is
// cut at the hard cap, with a transcript notice naming the wait.
func TestRestartRequesterHardCapCutsABusyTurn(t *testing.T) {
	f := &fakeRestartShell{running: true}
	rq := newTestRequester(f, 30*time.Millisecond)
	rq.RequestRestart("stuck turn", false)
	waitForRestartExec(t, f, 1)
	notes := f.noteList()
	if len(notes) != 2 || !strings.Contains(notes[1], "hard cap") {
		t.Fatalf("the hard cap must be announced, got %q", notes)
	}
}

// TestWireOpenTUIRestartTool: the registry's builtin is hidden until wired;
// wiring gives it the requester (Available turns true, the tool reaches the
// model), the smoke gate and, when given, the resume-nudge scheduler; a nil
// scheduler leaves the nudge off; a registry without the tool is left alone.
func TestWireOpenTUIRestartTool(t *testing.T) {
	reg := toolpkg.NewRegistry()
	if err := reg.Register(&toolpkg.RestartTool{}); err != nil {
		t.Fatal(err)
	}
	rt, ok := reg.Get("restart")
	if !ok {
		t.Fatal("the restart builtin must be in the registry")
	}
	rtt, ok := rt.(*toolpkg.RestartTool)
	if !ok {
		t.Fatalf("registry tool is %T, want *toolpkg.RestartTool", rt)
	}
	if rtt.Available() {
		t.Fatal("an unwired restart tool must stay hidden from the model")
	}
	f := &fakeRestartShell{}
	wireOpenTUIRestartTool(reg, f, nil, func(bool) { f.mu.Lock(); f.execs++; f.mu.Unlock() }, "home", nil)
	rt, _ = reg.Get("restart")
	rtt, ok = rt.(*toolpkg.RestartTool)
	if !ok {
		t.Fatalf("registry tool is %T, want *toolpkg.RestartTool", rt)
	}
	if !rtt.Available() {
		t.Fatal("the wired restart tool must be available to the model")
	}
	if rtt.Requester == nil || rtt.Smoke == nil {
		t.Fatalf("requester = %v smoke = %v, want both wired", rtt.Requester, rtt.Smoke != nil)
	}
	if rtt.Nudger != nil {
		t.Fatalf("a nil scheduler must leave the resume nudge off, got %v", rtt.Nudger)
	}
	if rq, ok := rtt.Requester.(*tui2RestartRequester); !ok || rq.sh != f || rq.restartNow == nil || rq.hardCap != tui2RestartHardCap || rq.poll != tui2RestartPoll {
		t.Fatalf("requester = %#v, want the open TUI's on the given shell with the production timings", rtt.Requester)
	}

	sched := cron.NewScheduler(func(string, bool) {}, t.TempDir())
	t.Cleanup(sched.Shutdown)
	wireOpenTUIRestartTool(reg, f, sched, func(bool) {}, "home", nil)
	rt, _ = reg.Get("restart")
	if rtt = rt.(*toolpkg.RestartTool); rtt.Nudger == nil {
		t.Fatal("a scheduler must arm the resume nudge")
	}

	empty := toolpkg.NewRegistry()
	wireOpenTUIRestartTool(empty, f, sched, func(bool) {}, "home", nil)
	if _, present := empty.Get("restart"); present {
		t.Fatal("wiring must not register the tool where the host has none")
	}
	wireOpenTUIRestartTool(nil, f, sched, func(bool) {}, "home", nil)
	wireOpenTUIRestartTool(reg, nil, sched, func(bool) {}, "home", nil)
}

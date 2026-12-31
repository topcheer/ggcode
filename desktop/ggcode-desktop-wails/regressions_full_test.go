// full regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"runtime"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// ---- from zz_issue2095_test.go ----

func TestShowOSNotificationReportsQueueFull(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("unix queue path")
	}

	nm := &NotificationManager{
		lastShown: make(map[string]time.Time),
		unixQueue: make(chan unixToast, 32),
	}

	for i := 0; i < cap(nm.unixQueue); i++ {
		if !nm.enqueueUnixToast("fill", "x") {
			t.Fatalf("queue filled prematurely at %d", i)
		}
	}
	if nm.showOSNotification("title", "body") {
		t.Fatal("showOSNotification must report rejection when the unix queue is full (rollback contract #2095)")
	}
}

// ---- from zz_issue701_test.go ----

func TestIssue701EnqueueUIEventNonBlockingOnFullBuffer(t *testing.T) {
	debug.Init()
	a := NewApp()
	a.startEventLoop()
	if a.streamEvents == nil {
		t.Fatal("startEventLoop should create streamEvents")
	}

	a2 := NewApp()
	a2.streamOnce.Do(func() {})
	a2.streamEvents = make(chan uiEvent, 2)

	done := make(chan struct{})
	go func() {
		defer close(done)

		for i := 0; i < 100; i++ {
			a2.enqueueUIEvent("test:event", i)
		}
	}()

	select {
	case <-done:

	case <-time.After(3 * time.Second):
		t.Fatal("enqueueUIEvent blocked on a full buffer — emitter deadlock (#701)")
	}
}

func TestIssue701EventLoopSurvivesPanickingEvent(t *testing.T) {
	debug.Init()

	panicked := make(chan struct{})
	safego.Run("zz-test-panic", func() {
		defer close(panicked)
		panic("boom")
	})
	select {
	case <-panicked:
	case <-time.After(2 * time.Second):
		t.Fatal("panicking closure did not run")
	}

	a := NewApp()
	a.startEventLoop()

	deadline := time.After(3 * time.Second)
	for i := 0; i < 50; i++ {
		a.enqueueUIEvent("test:drain", i)
	}
	for {
		if len(a.streamEvents) == 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("event loop did not drain the buffer (len=%d) — consumer dead?", len(a.streamEvents))
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// ---- from zz_issue706_test.go ----

func TestIssue706_InteractiveEventNotDroppedOnFullBuffer(t *testing.T) {
	debug.Init()
	a := NewApp()
	a.streamOnce.Do(func() {})
	a.streamEvents = make(chan uiEvent, 1)

	a.enqueueUIEvent("chat:stream", map[string]string{"t": "token"})

	a.enqueueUIEvent("chat:stream", map[string]string{"t": "dropped"})
	if len(a.streamEvents) != 1 {
		t.Fatalf("stream data should still be droppable on full buffer, len=%d", len(a.streamEvents))
	}

	for _, name := range []string{"ask_user:request", "approval:request", "ask_user:cancel", "approval:cancel", "pending_consumed"} {
		done := make(chan struct{})
		go func(n string) {
			defer close(done)
			a.enqueueUIEvent(n, nil)
		}(name)
		select {
		case <-done:

		case <-time.After(3 * time.Second):
			t.Fatalf("interactive event %q blocked or died on full buffer — no lossless bypass (#706)", name)
		}

		if ev := <-a.streamEvents; ev.name != "chat:stream" {
			t.Fatalf("unexpected event %q in buffer", ev.name)
		}
		a.enqueueUIEvent("chat:stream", nil)
	}
}

func TestIssue706_InteractiveUIEventClassification(t *testing.T) {
	interactive := []string{
		"ask_user:request", "approval:request",
		"ask_user:cancel", "approval:cancel", "pending_consumed",
	}
	for _, n := range interactive {
		if !interactiveUIEvent(n) {
			t.Errorf("interactiveUIEvent(%q) = false, want true", n)
		}
	}
	droppable := []string{"chat:stream", "run_done", "error", "session:changed", "log:append"}
	for _, n := range droppable {
		if interactiveUIEvent(n) {
			t.Errorf("interactiveUIEvent(%q) = true, want false (regenerable/non-interactive)", n)
		}
	}
}

func TestIssue706_RequestAndCancelBothSurviveFullBuffer(t *testing.T) {
	debug.Init()
	a := NewApp()
	a.streamOnce.Do(func() {})
	a.streamEvents = make(chan uiEvent, 1)
	a.enqueueUIEvent("chat:stream", nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.enqueueUIEvent("ask_user:request", map[string]string{"requestID": "r1"})
		a.enqueueUIEvent("ask_user:cancel", map[string]string{"requestID": "r1"})
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("request+cancel pair did not both survive a full buffer — agent would hang on the no-timeout ask (#706)")
	}
}

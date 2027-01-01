package im

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestBindingWatcher_AutoMutesStaleOwnership(t *testing.T) {
	origInterval := bindingWatcherInterval
	bindingWatcherInterval = 100 * time.Millisecond
	t.Cleanup(func() { bindingWatcherInterval = origInterval })

	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")
	store, err := NewJSONFileBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	mgr.SetBindingStore(store)
	mgr.BindSession(SessionBinding{Workspace: "/ws1", SessionID: "session-A"})

	binding := ChannelBinding{
		Workspace: "/ws1",
		Adapter:   "test-adapter",
		Platform:  "test",
		ChannelID: "ch1",
		BoundAt:   time.Now(),
	}
	binding.LastSessionID = "session-A"
	if _, err := mgr.BindChannel(binding); err != nil {
		t.Fatal(err)
	}

	mgr.StartBindingWatcher()
	defer mgr.StopBindingWatcher()

	if mgr.IsMuted("test-adapter") {
		t.Fatal("binding should not be muted initially")
	}

	if err := store.UpdateSessionID("/ws1", "test-adapter", "session-B"); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timeout: binding was not auto-muted")
		case <-time.After(500 * time.Millisecond):
		}
		if mgr.IsMuted("test-adapter") {
			break
		}
	}

	if !mgr.IsMuted("test-adapter") {
		t.Fatal("binding should be muted after session ownership changed")
	}
}

func TestBindingWatcher_NoMuteWhenSameSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")
	store, err := NewJSONFileBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	mgr.SetBindingStore(store)
	mgr.BindSession(SessionBinding{Workspace: "/ws1", SessionID: "session-A"})

	binding := ChannelBinding{
		Workspace: "/ws1",
		Adapter:   "test-adapter",
		Platform:  "test",
		ChannelID: "ch1",
		BoundAt:   time.Now(),
	}
	binding.LastSessionID = "session-A"
	mgr.BindChannel(binding)

	origInterval := bindingWatcherInterval
	bindingWatcherInterval = 100 * time.Millisecond
	t.Cleanup(func() { bindingWatcherInterval = origInterval })

	mgr.StartBindingWatcher()
	defer mgr.StopBindingWatcher()

	store.Save(binding)

	time.Sleep(500 * time.Millisecond)

	if mgr.IsMuted("test-adapter") {
		t.Fatal("binding should NOT be muted when session ID matches")
	}
}

func TestBindingWatcher_SkipsAlreadyMuted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")
	store, err := NewJSONFileBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	mgr.SetBindingStore(store)
	mgr.BindSession(SessionBinding{Workspace: "/ws1", SessionID: "session-A"})

	binding := ChannelBinding{
		Workspace: "/ws1",
		Adapter:   "test-adapter",
		Platform:  "test",
		ChannelID: "ch1",
		BoundAt:   time.Now(),
	}
	binding.LastSessionID = "session-A"
	mgr.BindChannel(binding)

	mgr.MuteBinding("test-adapter")

	origInterval := bindingWatcherInterval
	bindingWatcherInterval = 100 * time.Millisecond
	t.Cleanup(func() { bindingWatcherInterval = origInterval })

	mgr.StartBindingWatcher()
	defer mgr.StopBindingWatcher()

	store.UpdateSessionID("/ws1", "test-adapter", "session-B")

	time.Sleep(500 * time.Millisecond)

	if !mgr.IsMuted("test-adapter") {
		t.Fatal("binding should still be muted")
	}
}

func TestBindingWatcher_RestartOnBindSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")
	store, err := NewJSONFileBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	mgr.SetBindingStore(store)
	mgr.BindSession(SessionBinding{Workspace: "/ws1", SessionID: "session-A"})

	mgr.StartBindingWatcher()

	mgr.mu.RLock()
	firstCtx := mgr.bindingWatcherCtx
	mgr.mu.RUnlock()
	if firstCtx == nil {
		t.Fatal("watcher should be running")
	}

	var wg sync.WaitGroup
	wg.Add(1)
	mgr.SetOnUpdate(func(_ StatusSnapshot) {
		wg.Done()
	})
	mgr.BindSession(SessionBinding{Workspace: "/ws1", SessionID: "session-A2"})
	wg.Wait()

	select {
	case <-firstCtx.Done():

	case <-time.After(2 * time.Second):
		t.Fatal("old watcher context was not cancelled")
	}

	mgr.mu.RLock()
	secondCancel := mgr.bindingWatcherCancel
	mgr.mu.RUnlock()
	if secondCancel == nil {
		t.Fatal("new watcher should be running after BindSession")
	}

	mgr.StopBindingWatcher()

	mgr.SetOnUpdate(nil)
	_ = context.Background()
}

// The store moves a chat to a session a Room agent runs here (another run
// rewrote its owner; the agent's own adapter re-bound it under the home
// session at start): the watcher adopts the owner, lifts a foreign mute and
// starts the adapter. A human's mute (same owner) is never lifted.
func TestBindingWatcher_AdoptsAChatMovedToAnAgentSession(t *testing.T) {
	// BindSession starts the watcher itself, and StartBindingWatcher captures
	// the interval at that moment; a later override leaves that watcher at the
	// 3 s default while this test polls for 3 s - a coin flip on CI (every run
	// took 3.3 s either way). So the test cadence goes first, as in the tests
	// above.
	origInterval := bindingWatcherInterval
	bindingWatcherInterval = 50 * time.Millisecond
	t.Cleanup(func() { bindingWatcherInterval = origInterval })

	dir := t.TempDir()
	store, err := NewJSONFileBindingStore(filepath.Join(dir, "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	mgr.SetBindingStore(store)
	mgr.BindSession(SessionBinding{Workspace: "/ws-home", SessionID: "home"})
	if _, err := mgr.BindChannel(ChannelBinding{Workspace: "/ws-home", Adapter: "tg", Platform: "test", ChannelID: "ch1", BoundAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	started := make(chan string, 4)
	mgr.SetOnRestart(func(name string) error {
		started <- name
		return nil
	})
	if err := mgr.BindAgentSession("/ws-agent", "agent-s", nil); err != nil {
		t.Fatal(err)
	}
	// Already running since BindSession (idempotent); stopped by the defer.
	mgr.StartBindingWatcher()
	defer mgr.StopBindingWatcher()

	// The store says the chat is the agent's now; the manager still holds
	// the home as its owner.
	if err := store.UpdateSessionID("/ws-home", "tg", "agent-s"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		owned := false
		for _, b := range mgr.CurrentBindings() {
			if b.Adapter == "tg" && b.LastSessionID == "agent-s" && !b.Muted {
				owned = true
			}
		}
		if owned {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, b := range mgr.CurrentBindings() {
		if b.Adapter == "tg" && (b.LastSessionID != "agent-s" || b.Muted) {
			t.Fatalf("the chat must follow the store to the agent's session unmuted, got owner %q muted %v", b.LastSessionID, b.Muted)
		}
	}
	select {
	case name := <-started:
		if name != "tg" {
			t.Fatalf("the adopted chat's adapter must start, got %q", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the adopted chat's adapter must start")
	}
	// A human's mute on the same owner is the human's: the watcher lifts nothing.
	if err := mgr.MuteBinding("tg"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if !mgr.IsMuted("tg") {
		t.Fatal("a mute on an unchanged owner must stay")
	}
}

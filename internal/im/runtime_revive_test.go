package im

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// StartUnstartedOwnedAdapters is the /im save host's revive (#6214): once the
// edited adapter is started, every binding this session owns that has no
// running adapter is restarted too. Pinned on the real Manager (#6208
// re-review, D3): a muted binding, a binding another live session owns and an
// adapter that already runs are skipped, and a second call does not start an
// adapter again. Run under -race.
func TestStartUnstartedOwnedAdaptersRevivesOnlyUnstartedOwnedBindings(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{SessionID: "s1", Workspace: "/tmp"})
	// name -> LastSessionID; "" is a binding nobody has claimed yet (owned).
	bindings := map[string]string{
		"running":   "s1",
		"unstarted": "s1",
		"muted":     "s1",
		"foreign":   "other-session",
		"fresh":     "",
	}
	for name, lastSession := range bindings {
		if _, err := mgr.BindChannel(ChannelBinding{Workspace: "/tmp", Platform: PlatformQQ, Adapter: name, ChannelID: "ch-" + name}); err != nil {
			t.Fatalf("bind %s: %v", name, err)
		}
		mgr.mu.Lock()
		b := mgr.currentBindings[name]
		b.LastSessionID = lastSession
		b.Muted = name == "muted"
		mgr.mu.Unlock()
	}
	// "running" has a live adapter: startConfiguredAdapter registers its
	// cancel synchronously, which is what the revive reads.
	_, cancelRunning := context.WithCancel(context.Background())
	defer cancelRunning()
	mgr.RegisterAdapterCancel("running", cancelRunning)

	var mu sync.Mutex
	var restarted []string
	mgr.SetOnRestart(func(name string) error {
		// The real restart takes m.mu (RegisterAdapterCancel); the revive must
		// call this outside its own lock or the save deadlocks.
		mgr.mu.RLock()
		_ = len(mgr.adapterCancels)
		mgr.mu.RUnlock()
		mu.Lock()
		restarted = append(restarted, name)
		mu.Unlock()
		return nil
	})
	revive := func() []string {
		t.Helper()
		done := make(chan struct{})
		go func() {
			mgr.StartUnstartedOwnedAdapters()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("StartUnstartedOwnedAdapters did not return: onRestart must run outside m.mu")
		}
		mu.Lock()
		defer mu.Unlock()
		out := slices.Clone(restarted)
		slices.Sort(out) // the bindings are iterated in map order
		restarted = nil
		return out
	}

	if got := revive(); !slices.Equal(got, []string{"fresh", "unstarted"}) {
		t.Fatalf("revived %v, want exactly the unstarted owned pair [fresh unstarted] (muted / foreign / running skipped)", got)
	}

	// "unstarted" is running now (its cancel is registered like the real
	// start does): the second revive must not start it again.
	_, cancelUnstarted := context.WithCancel(context.Background())
	defer cancelUnstarted()
	mgr.RegisterAdapterCancel("unstarted", cancelUnstarted)
	if got := revive(); !slices.Equal(got, []string{"fresh"}) {
		t.Fatalf("second revive started %v, want only the still-unstarted [fresh]", got)
	}
}

// A restart that fails is logged, not fatal: the other candidates still get
// their restart, and a failed one stays unstarted so the next revive retries
// it.
func TestStartUnstartedOwnedAdaptersContinuesAfterAFailedRestart(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{SessionID: "s1", Workspace: "/tmp"})
	for _, name := range []string{"a", "b"} {
		if _, err := mgr.BindChannel(ChannelBinding{Workspace: "/tmp", Platform: PlatformQQ, Adapter: name, ChannelID: "ch-" + name}); err != nil {
			t.Fatalf("bind %s: %v", name, err)
		}
	}
	var mu sync.Mutex
	var restarted []string
	mgr.SetOnRestart(func(name string) error {
		mu.Lock()
		defer mu.Unlock()
		restarted = append(restarted, name)
		if name == "a" {
			return context.DeadlineExceeded
		}
		return nil
	})
	mgr.StartUnstartedOwnedAdapters()
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(restarted)
	if strings.Join(restarted, ",") != "a,b" {
		t.Fatalf("restarted %v, want both candidates attempted", restarted)
	}
}

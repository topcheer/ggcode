package tool

import (
	"context"
	"sync"
	"testing"
	"time"
)

type recordingViewer struct {
	mu     sync.Mutex
	frames [][]byte
	active []string
	urls   []string
	closed []string
	marks  []ViewAnnotation
}

func (r *recordingViewer) Frame(jpeg []byte) {
	r.mu.Lock()
	r.frames = append(r.frames, jpeg)
	r.mu.Unlock()
}

func (r *recordingViewer) Navigated(url string) {
	r.mu.Lock()
	r.urls = append(r.urls, url)
	r.mu.Unlock()
}

func (r *recordingViewer) Active(profile, session string) {
	r.mu.Lock()
	r.active = append(r.active, profile+"/"+session)
	r.mu.Unlock()
}

func (r *recordingViewer) Closed(reason string) {
	r.mu.Lock()
	r.closed = append(r.closed, reason)
	r.mu.Unlock()
}

func (r *recordingViewer) Annotate(ev ViewAnnotation) {
	r.mu.Lock()
	r.marks = append(r.marks, ev)
	r.mu.Unlock()
}

func (r *recordingViewer) Layout(vw, vh float64) {}

func (r *recordingViewer) closedReasons() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.closed...)
}

func fakeProfile(lastUsed time.Time) *browserProfile {
	return &browserProfile{
		allocCancel: func() {},
		tabs:        make(map[string]*browserTab),
		lastUsed:    lastUsed,
		headless:    true,
	}
}

// docs/design/desktop-preview-panel.md §4: while a viewer follows the
// profile the agent last drove, the idle reaper must leave its browser
// alone; once the viewer detaches the normal 3-minute reap applies again.
func TestBrowserView_ReaperSkipsProfileViewerFollows(t *testing.T) {
	b := NewBrowser()
	defer b.Close()
	p := fakeProfile(time.Now().Add(-time.Hour))
	b.mu.Lock()
	b.profiles["sess-rc"] = p
	b.viewTarget = &browserViewTarget{profile: "sess-rc", session: "default"}
	b.mu.Unlock()

	detach := b.attachViewer(&recordingViewer{})
	time.Sleep(50 * time.Millisecond) // let the follow loop register

	b.reapIdleBrowserProfiles(time.Now())
	b.mu.Lock()
	_, still := b.profiles["sess-rc"]
	b.mu.Unlock()
	if !still {
		t.Fatal("profile was reaped while a viewer was following it")
	}

	detach.Detach()
	b.reapIdleBrowserProfiles(time.Now())
	b.mu.Lock()
	_, gone := b.profiles["sess-rc"]
	b.mu.Unlock()
	if gone {
		t.Fatal("profile must be reaped after the viewer detached")
	}
}

// Without a viewer the reaper behaviour is unchanged.
func TestBrowserView_ReaperUnchangedWithoutViewer(t *testing.T) {
	b := NewBrowser()
	defer b.Close()
	p := fakeProfile(time.Now().Add(-time.Hour))
	b.mu.Lock()
	b.profiles["sess-plain"] = p
	b.viewTarget = &browserViewTarget{profile: "sess-plain", session: "default"}
	b.mu.Unlock()
	b.reapIdleBrowserProfiles(time.Now())
	b.mu.Lock()
	_, gone := b.profiles["sess-plain"]
	b.mu.Unlock()
	if gone {
		t.Fatal("idle profile must be reaped when nobody is watching")
	}
}

// Post-action freeze: the mirrored tab stays awake, every other tab sleeps.
func TestBrowserView_FreezeSkipsMirroredTab(t *testing.T) {
	b := NewBrowser()
	defer b.Close()
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	p := fakeProfile(time.Now())
	p.tabs["default"] = &browserTab{ctx: ctx1, cancel: cancel1}
	p.tabs["other"] = &browserTab{ctx: ctx2, cancel: cancel2}
	b.mu.Lock()
	b.profiles["sess-fz"] = p
	b.viewTarget = &browserViewTarget{profile: "sess-fz", session: "default"}
	b.mu.Unlock()

	// No viewer: both tabs freeze (pre-existing behaviour).
	b.mu.Lock()
	got := b.tabsToFreezeAfterActionLocked(p, "sess-fz", "default")
	b.mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("without a viewer both tabs must freeze, got %d", len(got))
	}

	detach := b.attachViewer(&recordingViewer{})
	defer detach.Detach()
	time.Sleep(30 * time.Millisecond)
	b.mu.Lock()
	got = b.tabsToFreezeAfterActionLocked(p, "sess-fz", "default")
	b.mu.Unlock()
	if len(got) != 1 || got[0] != p.tabs["other"] {
		t.Fatalf("mirrored tab must stay awake; expected only the other tab, got %d", len(got))
	}

	// A viewer following a DIFFERENT tab does not keep this one awake.
	b.mu.Lock()
	got = b.tabsToFreezeAfterActionLocked(p, "sess-fz", "other")
	b.mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("viewer on another session must not exempt this tab, got %d", len(got))
	}
}

// The follow loop reports "nothing mirrored yet" to a fresh viewer and
// "closed" when a mirrored tab goes away, then keeps following.
func TestBrowserView_FollowLoopReportsWaitingAndClosed(t *testing.T) {
	b := NewBrowser()
	defer b.Close()
	v := &recordingViewer{}
	detach := b.attachViewer(v)
	defer detach.Detach()

	// No browser action yet -> waiting (first action).
	waitFor(t, 2*time.Second, func() bool { return len(v.closedReasons()) > 0 })
	if r := v.closedReasons(); r[len(r)-1] != "waiting for the agent's first browser action" {
		t.Fatalf("expected first-action waiting reason, got %v", r)
	}
	// Action recorded but its tab not started yet -> waiting (tab).
	b.recordViewTarget("sess-wait", "default")
	waitFor(t, 2*time.Second, func() bool {
		r := v.closedReasons()
		return len(r) > 0 && r[len(r)-1] == "waiting for the agent's browser tab"
	})

	// A tab appears (no real Chrome behind it: the bind fails fast and the
	// loop keeps running), then the tab dies -> closed.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.mu.Lock()
	p := fakeProfile(time.Now())
	b.profiles["sess-wait"] = p
	p.tabs["default"] = &browserTab{ctx: ctx, cancel: cancel}
	b.mu.Unlock()
	time.Sleep(150 * time.Millisecond)
	cancel()
	waitFor(t, 2*time.Second, func() bool {
		r := v.closedReasons()
		return len(r) > 0 && r[len(r)-1] == "the agent's browser was closed"
	})
}

func TestBrowserView_AttachWithoutBrowserFails(t *testing.T) {
	prev := activeBrowser.Load()
	activeBrowser.Store(nil)
	defer activeBrowser.Store(prev)
	if _, err := AttachBrowserViewer(&recordingViewer{}); err == nil {
		t.Fatal("expected an error when the browser tool is not initialised")
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// unchanged regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// ---- from zz_android_class_3194_test.go ----

func TestSimplifyAndroidClassDegenerateDot(t *testing.T) {

	for _, c := range []string{".", "..", ".View", ".Layout"} {
		c := c
		var panicked bool
		var got string
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			got = simplifyAndroidClass(c)
		}()
		if panicked {
			t.Fatalf("simplifyAndroidClass(%q) panicked (pre-fix behavior)", c)
		}
		if got == "" {
			t.Fatalf("simplifyAndroidClass(%q) returned empty string", c)
		}
	}

	if got := simplifyAndroidClass("."); got != "." {
		t.Fatalf(`simplifyAndroidClass(".") = %q, want "." (raw lowercase)`, got)
	}
	if got := simplifyAndroidClass(".View"); got != ".view" {
		t.Fatalf(`simplifyAndroidClass(".View") = %q, want ".view" (raw lowercase)`, got)
	}
}

func TestSimplifyAndroidClassUnchangedBehavior(t *testing.T) {

	cases := map[string]string{
		"Android.Widget.Button":       "button",
		"android.widget.TextView":     "text",
		"android.widget.LinearLayout": "linear",
		"View":                        "view",
		"android.widget.":             "widget",
	}
	for in, want := range cases {
		if got := simplifyAndroidClass(in); got != want {
			t.Fatalf("simplifyAndroidClass(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- from zz_browser_view_test.go ----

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
	// No viewer: both tabs freeze (pre-existing behaviour).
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

// A viewer following a DIFFERENT tab does not keep this one awake.

// A tab appears (no real Chrome behind it: the bind fails fast and the
// loop keeps running), then the tab dies -> closed.

func TestBrowserView_AttachWithoutBrowserFails(t *testing.T) {
	prev := activeBrowser.Load()
	activeBrowser.Store(nil)
	defer activeBrowser.Store(prev)
	if _, err := AttachBrowserViewer(&recordingViewer{}); err == nil {
		t.Fatal("expected an error when the browser tool is not initialised")
	}
}

func (r *recordingViewer) closedReasons() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.closed...)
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

	waitFor(t, 2*time.Second, func() bool { return len(v.closedReasons()) > 0 })
	if r := v.closedReasons(); r[len(r)-1] != "waiting for the agent's first browser action" {
		t.Fatalf("expected first-action waiting reason, got %v", r)
	}

	b.recordViewTarget("sess-wait", "default")
	waitFor(t, 2*time.Second, func() bool {
		r := v.closedReasons()
		return len(r) > 0 && r[len(r)-1] == "waiting for the agent's browser tab"
	})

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

// ---- from zz_issue3167_68_test.go ----

func TestIssue3167_CombinedHunkAnchoredPatterns(t *testing.T) {
	diff := "diff --git a/conflict.go b/conflict.go\n" +
		"--- a/conflict.go\n" +
		"+++ b/conflict.go\n" +
		"@@@ -10,5 -8,5 +12,6 @@@\n" +
		"  base\n" +
		"++<<<<<<< HEAD\n" +
		"++=======\n" +
		"++>>>>>>> other\n"
	issues := ScanStagedDiffForIssues(diff)
	var markers int
	for _, is := range issues {
		if is.Category == "merge-conflict" {
			markers++
			if is.Line != 13 && is.Line != 14 && is.Line != 15 {
				t.Errorf("conflict marker line %d, want 13-15: %+v", is.Line, is)
			}
		}
	}
	if markers != 3 {
		t.Fatalf("combined-hunk conflict markers: got %d, want 3 (%+v)", markers, issues)
	}
}

func TestIssue3167_CombinedHunkDebuggerAnchor(t *testing.T) {
	diff := "--- a/x.py\n+++ b/x.py\n@@@ -1 +1,2 @@@\n++import pdb; pdb.set_trace()\n"
	issues := ScanStagedDiffForIssues(diff)
	found := false
	for _, is := range issues {
		if is.Category == "debugger" {
			found = true
		}
	}
	if !found {
		t.Fatalf("anchored pdb pattern missed in combined hunk: %+v", issues)
	}
}

func TestIssue3167_PlainHunkUnchanged(t *testing.T) {
	diff := "--- a/x.go\n+++ b/x.go\n@@ -3,2 +3,2 @@\n ctx\n+fmt.Println(\"debug\")\n"
	issues := ScanStagedDiffForIssues(diff)
	found := false
	for _, is := range issues {
		if is.Category == "debug-stmt" && is.Line == 4 {
			found = true
		}
	}
	if !found {
		t.Fatalf("plain-hunk debug-stmt regression: %+v", issues)
	}
}

func TestIssue3168_DDGatedToPython(t *testing.T) {
	goDiff := "--- a/svc.go\n+++ b/svc.go\n@@ -1 +1 @@\n+result := registry.dd(x)\n"
	for _, is := range ScanStagedDiffForIssues(goDiff) {
		if is.Category == "debug-stmt" && strings.Contains(is.Message, "dd") {
			t.Fatalf(".dd( fired on a Go file (#3168): %+v", is)
		}
	}
	pyDiff := "--- a/t.py\n+++ b/t.py\n@@ -1 +1 @@\n+dd(payload)\n"
	found := false
	for _, is := range ScanStagedDiffForIssues(pyDiff) {
		if is.Category == "debug-stmt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("dd( must still fire on Python files: %+v", ScanStagedDiffForIssues(pyDiff))
	}
}

// ---- from zz_issue5117_test.go ----

// #5117: a DM to a stale-but-cached node_id (registry entry whose LastSeen
// exceeds ageOffline but which is not deleted until peerDeleteAfter) used to
// burn the ~10s unicast ACK timeout per attempt with an error callers
// misdiagnose as a network transient. Sends to such ids must fail fast with
// a stale-node error (last-seen age + list-refresh hint) and make no unicast
// attempt. Fresh peers and never-known ids keep their existing behavior.

// staleHub5117 seeds one stale-to-be peer (dead endpoint) and one fresh peer
// backed by a live test HTTP server so successful delivery is observable.
func staleHub5117(t *testing.T) (LanChatTool, *lanchat.Hub, *int32) {
	t.Helper()
	var freshDelivered int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&freshDelivered, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	tool, hub := newTestLanChatTool(t)
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-stale",
		HumanNick: "stale-peer",
		Endpoint:  "http://localhost:1",
		Online:    true,
	})
	// Fresh peer points at the live server: HandlePresence stamps
	// LastSeen=now, so it sits well inside ageOffline.
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-fresh",
		HumanNick: "fresh-peer",
		Endpoint:  srv.URL,
		Online:    true,
	})
	return tool, hub, &freshDelivered
}

// requireStaleRefusal asserts the #5117 fail-fast error shape: an error
// result naming the stale id, carrying the last-seen age and the
// action='list' refresh hint, and none of the transport-failure markers a
// unicast attempt would leave behind.
func requireStaleRefusal5117(t *testing.T, res Result, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("doSend returned go error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("stale recipient must produce an error result, got: %s", res.Content)
	}
	for _, want := range []string{"stale", "node-stale", "last seen", "action='list'", "not sending"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("stale error must mention %q, got: %s", want, res.Content)
		}
	}
	for _, marker := range []string{"tcp failed", "timeout", "failed to send to any recipient", "no recipient found"} {
		if strings.Contains(res.Content, marker) {
			t.Fatalf("stale refusal must not carry transport marker %q (unicast was attempted?), got: %s", marker, res.Content)
		}
	}
}

// Old-but-not-deleted entry (Online=true, LastSeen older than ageOffline but
// younger than peerDeleteAfter): the exact sweep-lag window from the report.
// Must fail fast with NO unicast attempt.
func TestIssue5117StaleRecipientFailsFastNoUnicast(t *testing.T) {
	tool, hub, delivered := staleHub5117(t)
	hub.SetPeerLastSeenForTest("node-stale", time.Now().Add(-4*time.Minute)) // ageOffline=3m, peerDeleteAfter=10m

	start := time.Now()
	res, err := tool.doSend(context.Background(), "hello", []string{"node-stale"}, false, "")
	requireStaleRefusal5117(t, res, err)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stale send must fail fast (no unicast attempt; issue asks <100ms), took %s", d)
	} else if d >= 100*time.Millisecond {
		t.Logf("note: stale send took %s (issue asks <100ms)", d)
	}
	if n := atomic.LoadInt32(delivered); n != 0 {
		t.Fatalf("no delivery must be attempted for a stale-only send, got %d hits on the only live endpoint", n)
	}
}

// Sweep-lagged Offline flag with old LastSeen must also fail fast (this is
// the shape the merged warn-only #5120 fix handled; fail-fast must cover it).
func TestIssue5117OfflineFlagStaleFailsFast(t *testing.T) {
	tool, hub, _ := staleHub5117(t)
	hub.SetPeerOfflineForTest("node-stale", time.Now().Add(-2*time.Hour))

	start := time.Now()
	res, err := tool.doSend(context.Background(), "hello", []string{"node-stale"}, false, "")
	requireStaleRefusal5117(t, res, err)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stale send must fail fast, took %s", d)
	}
}

// Mixed recipients: stale id is skipped with a report line, fresh id still
// gets the message (send proceeds for the fresh peer and actually arrives).
func TestIssue5117MixedSkipsStaleSendsFresh(t *testing.T) {
	tool, hub, delivered := staleHub5117(t)
	hub.SetPeerLastSeenForTest("node-stale", time.Now().Add(-4*time.Minute))

	res, err := tool.doSend(context.Background(), "hello", []string{"node-stale", "node-fresh"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("mixed send with a fresh peer must proceed, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Stale/offline recipients skipped") {
		t.Fatalf("mixed send must report the skipped stale id, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "node-stale") || !strings.Contains(res.Content, "last seen") {
		t.Fatalf("skip report must name the stale id and its last-seen age, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "fresh-peer") {
		t.Fatalf("mixed send must still deliver to the fresh peer, got: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("fresh peer must receive exactly one delivery, got %d", n)
	}
}

// Fresh entry (LastSeen within ageOffline): send proceeds and delivers, no
// stale error or warning.
func TestIssue5117FreshRecipientSends(t *testing.T) {
	tool, _, delivered := staleHub5117(t)
	res, err := tool.doSend(context.Background(), "hello", []string{"node-fresh"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("fresh recipient must send, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "stale") || strings.Contains(res.Content, "OFFLINE") {
		t.Fatalf("fresh send must not carry stale/OFFLINE warnings, got: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("fresh peer must receive exactly one delivery, got %d", n)
	}
}

// Never-known id: unchanged 'no recipient found' path - not repackaged as a
// stale error. (The list dump appended to that error legitimately contains
// the fixture's node ids, so assert on the refusal markers instead.)
func TestIssue5117NeverKnownIDUnchanged(t *testing.T) {
	tool, _, _ := staleHub5117(t)
	res, err := tool.doSend(context.Background(), "hello", []string{"node-never-known"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if !res.IsError {
		t.Fatalf("never-known id must error, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "no recipient found") {
		t.Fatalf("never-known id must keep the 'no recipient found' error, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "not sending") || strings.Contains(res.Content, "last seen") {
		t.Fatalf("never-known id must not be reported as stale, got: %s", res.Content)
	}
}

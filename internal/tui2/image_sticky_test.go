package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/imageproto"
	"github.com/topcheer/go-opentui/opentui"
)

type stickyLockRecorder struct {
	tcell.Screen
	mu    sync.Mutex
	calls []string
}

func (r *stickyLockRecorder) Show() {}
func (r *stickyLockRecorder) LockRegion(x, y, w, h int, lock bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := "unlock"
	if lock {
		state = "lock"
	}
	r.calls = append(r.calls, state)
}
func (r *stickyLockRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func TestStickyImageScreenKeepsLocksUntilImageMoves(t *testing.T) {
	rec := &stickyLockRecorder{}
	sticky := newStickyImageScreen(rec)
	desired := []core.Rect{{X: 2, Y: 3, W: 8, H: 4}}
	sticky.rectsFn = func() []core.Rect { return desired }

	// opentui's lock/unlock pair after flush must leave the region locked.
	sticky.LockRegion(2, 3, 8, 4, true)
	sticky.LockRegion(2, 3, 8, 4, false)
	if got := rec.snapshot(); len(got) != 1 || got[0] != "lock" {
		t.Fatalf("after flush calls = %v, want only lock", got)
	}
	if sticky.lockedCount() != 1 {
		t.Fatalf("locked count = %d, want 1", sticky.lockedCount())
	}

	// A redraw with the same image bounds must keep the image cells locked.
	sticky.Show()
	if got := rec.snapshot(); len(got) != 1 {
		t.Fatalf("same-frame redraw calls = %v, want no unlock", got)
	}

	// When the image disappears, Show unlocks first so the underlying tcell
	// redraw repaints the old image region.
	desired = nil
	sticky.Show()
	if sticky.lockedCount() != 0 {
		t.Fatalf("locked count = %d after image removed, want 0", sticky.lockedCount())
	}
	if got := rec.snapshot(); len(got) != 2 || got[1] != "unlock" {
		t.Fatalf("after removal calls = %v, want lock, unlock", got)
	}
}

func TestStickyITerm2ImagePersistsAcrossFrames(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 80, 24)
	tty := &nativeFakeTTY{}
	fs := &nativeFakeScreen{Screen: sim, tty: tty}
	sticky := newStickyImageScreen(fs)
	app := opentui.New(opentui.Options{Screen: sticky, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "iterm-sticky", Backend: &fakeBackend{},
		ImageProtocol: imageproto.ITerm2, sticky: sticky,
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	ref := ImageRef{Path: path, Label: "dot.png", Source: "preview"}
	uiEval(t, app, func() bool { sh.OpenImagePreview(ref); return true })
	waitForUI(t, app, "iTerm2 preview flush", func() bool {
		return strings.Contains(tty.String(), "\x1b]1337;File=inline=1")
	})
	if n := sticky.lockedCount(); n == 0 {
		t.Fatal("iTerm2 image cells were not locked after flush")
	}

	// Further frames must not unlock/redraw over the inline image.
	for i := 0; i < 3; i++ {
		uiEval(t, app, func() bool { app.RenderFrame(); return true })
		if n := sticky.lockedCount(); n == 0 {
			t.Fatalf("image lock released on redraw %d", i)
		}
	}
	for _, call := range fs.lockSnapshot() {
		if strings.HasSuffix(call, ":false") {
			t.Fatalf("underlying LockRegion(false) called while image visible: %v", fs.lockSnapshot())
		}
	}

	// Closing the preview must release the lock so tcell can repaint the area.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "preview closes", func() bool { return sh.imagePreview == nil })
	waitForUI(t, app, "stale image lock released", func() bool { return sticky.lockedCount() == 0 })
}

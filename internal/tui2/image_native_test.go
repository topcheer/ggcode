package tui2

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/imageproto"
	"github.com/topcheer/go-opentui/opentui"
)

type nativeFakeTTY struct {
	mu  sync.Mutex
	buf bytes.Buffer
	ws  tcell.WindowSize
}

func (f *nativeFakeTTY) Start() error        { return nil }
func (f *nativeFakeTTY) Stop() error         { return nil }
func (f *nativeFakeTTY) Drain() error        { return nil }
func (f *nativeFakeTTY) NotifyResize(func()) {}
func (f *nativeFakeTTY) WindowSize() (tcell.WindowSize, error) {
	return f.ws, nil
}
func (f *nativeFakeTTY) Read([]byte) (int, error) { return 0, io.EOF }
func (f *nativeFakeTTY) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Write(p)
}
func (f *nativeFakeTTY) Close() error { return nil }
func (f *nativeFakeTTY) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.String()
}
func (f *nativeFakeTTY) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf.Reset()
}

type nativeFakeScreen struct {
	tcell.Screen
	tty   *nativeFakeTTY
	mu    sync.Mutex
	locks []string
}

func (f *nativeFakeScreen) Tty() (tcell.Tty, bool) { return f.tty, true }
func (f *nativeFakeScreen) LockRegion(x, y, w, h int, lock bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locks = append(f.locks, fmt.Sprintf("%d,%d,%d,%d:%v", x, y, w, h, lock))
}
func (f *nativeFakeScreen) lockSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.locks...)
}

func TestSimulationScreenHalfBlockFallbackUnchanged(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("KITTY_WINDOW_ID", "1")
	t.Setenv("TMUX", "")

	path := writeTestPNG(t)
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Here\n\n![dot](" + path + ")"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "sim-halfblock", Backend: backend,
		ImageProtocol: imageproto.HalfBlock,
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "show the image")
	waitForUI(t, app, "image entry detected", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryImage && e.Image.Label == "dot.png" {
				return true
			}
		}
		return false
	})
	waitText(t, app, sim, "IMAGE")
	waitText(t, app, sim, "\u2580")
}

func TestNativeKittyOpenImagePreviewFlushesWidgetsImage(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("KITTY_WINDOW_ID", "1")
	t.Setenv("TMUX", "")

	sim := newSim(t, 80, 24)
	tty := &nativeFakeTTY{}
	fs := &nativeFakeScreen{Screen: sim, tty: tty}
	app := opentui.New(opentui.Options{Screen: fs, Mouse: true})
	sh := New(Options{App: app, SessionName: "native-preview", ImageProtocol: imageproto.Kitty})
	path := writeTestPNG(t)
	ref := ImageRef{Path: path, Label: "dot.png", Source: "preview"}
	sh.OpenImagePreview(ref)

	deadline := time.Now().Add(2 * time.Second)
	for {
		app.RenderFrame()
		sh.imageMu.Lock()
		_, ok := sh.imageEncoded[ref.cacheKey()]
		sh.imageMu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native image was not encoded in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	app.RenderFrame()

	got := tty.String()
	if !strings.Contains(got, "\x1b_Ga=T,f=100,t=d,c=") {
		t.Fatalf("missing Kitty APC after native preview flush: %q", got)
	}
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("missing cursor move: %q", got)
	}
	locks := fs.lockSnapshot()
	if len(locks) < 2 || !strings.HasSuffix(locks[0], ":true") || !strings.HasSuffix(locks[1], ":false") {
		t.Fatalf("locks = %v, want LockRegion(true) then LockRegion(false)", locks)
	}
}

func TestNativeKittyTranscriptAndPendingPreviewFlush(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("KITTY_WINDOW_ID", "1")
	t.Setenv("TMUX", "")

	path := writeTestPNG(t)
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(120, 40)
	t.Cleanup(sim.Fini)
	tty := &nativeFakeTTY{}
	fs := &nativeFakeScreen{Screen: sim, tty: tty}
	app := opentui.New(opentui.Options{Screen: fs, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Here\n\n![dot](" + path + ")"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "native-transcript", Backend: backend,
		ImageProtocol: imageproto.Kitty,
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "show the image")
	waitForUI(t, app, "image entry detected", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryImage && e.Image.Label == "dot.png" {
				return true
			}
		}
		return false
	})
	waitForUI(t, app, "transcript Kitty flush", func() bool {
		return strings.Contains(tty.String(), "\x1b_Ga=T,f=100,t=d,c=")
	})

	// Pending composer preview must also use the native path.
	tty.Reset()
	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "pending image attached", func() bool { return len(sh.pendingImages) == 1 })
	waitForUI(t, app, "pending preview Kitty flush", func() bool {
		return strings.Contains(tty.String(), "\x1b_Ga=T,f=100,t=d,c=")
	})
}

func TestNativeImagePlanITerm2AndTmuxPassthrough(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TMUX", "")

	path := writeTestPNG(t)
	ref := ImageRef{Path: path, Label: "dot.png", Source: "preview"}

	t.Run("iterm2", func(t *testing.T) {
		sim := newSim(t, 80, 24)
		tty := &nativeFakeTTY{}
		fs := &nativeFakeScreen{Screen: sim, tty: tty}
		app := opentui.New(opentui.Options{Screen: fs, Mouse: true})
		sh := New(Options{App: app, SessionName: "native-iterm", ImageProtocol: imageproto.ITerm2})
		sh.OpenImagePreview(ref)
		deadline := time.Now().Add(2 * time.Second)
		for {
			app.RenderFrame()
			sh.imageMu.Lock()
			_, ok := sh.imageEncoded[ref.cacheKey()]
			sh.imageMu.Unlock()
			if ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("image was not encoded in time")
			}
			time.Sleep(5 * time.Millisecond)
		}
		app.RenderFrame()
		if got := tty.String(); !strings.Contains(got, "\x1b]1337;File=inline=1") {
			t.Fatalf("missing iTerm2 OSC 1337 flush: %q", got)
		}
	})

	t.Run("tmux passthrough", func(t *testing.T) {
		sim := newSim(t, 80, 24)
		tty := &nativeFakeTTY{}
		fs := &nativeFakeScreen{Screen: sim, tty: tty}
		app := opentui.New(opentui.Options{Screen: fs, Mouse: true})
		sh := New(Options{
			App: app, SessionName: "native-tmux",
			ImageProtocol: imageproto.Kitty, ImageTmuxPassthrough: true,
		})
		sh.OpenImagePreview(ref)
		deadline := time.Now().Add(2 * time.Second)
		for {
			app.RenderFrame()
			sh.imageMu.Lock()
			_, ok := sh.imageEncoded[ref.cacheKey()]
			sh.imageMu.Unlock()
			if ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("image was not encoded in time")
			}
			time.Sleep(5 * time.Millisecond)
		}
		app.RenderFrame()
		if got := tty.String(); !strings.Contains(got, "\x1bPtmux;\x1b\x1b[") || !strings.Contains(got, "\x1b\x1b_Ga=T,f=100") {
			t.Fatalf("missing tmux-wrapped Kitty flush: %q", got)
		}
	})
}

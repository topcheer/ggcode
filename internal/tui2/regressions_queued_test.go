// queued regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gdamore/tcell/v2"
	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// ---- from zz_cancel_queue_test.go ----

// A cancelled run must not auto-start a queued (hidden) prompt: the prompt
// stays queued for the user's next submission, as in the legacy TUI
// (update_done.go: `!wasCanceled && !wasFailed`). PR-R2 made hidden prompts
// survive a cancel; without this gate they fired on their own right after.
func TestCancelledRunDoesNotAutoStartQueuedPrompt(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	var runs atomic.Int32
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		runs.Add(1)
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "cancel-queue", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "go")
	waitForUI(t, app, "turn running", func() bool { return sh.running })
	uiEval(t, app, func() bool {
		hidden := sh.appendEntry(&Entry{Kind: EntryUser, Text: "", Queued: true}, true)
		sh.queued = append(sh.queued, queuedPrompt{text: "scheduled digest", entry: hidden, hidden: true, origin: "cron"})
		sh.CancelRun()
		return true
	})
	// Either the cancelled turn settles (correct) or the queued prompt fires
	// on its own (the regression); do not wait on the first alone, or the
	// regression shows up as a timeout instead of the assertion below.
	waitForUI(t, app, "turn settles or queued prompt fires", func() bool { return !sh.running || runs.Load() > 1 })
	if got := runs.Load(); got != 1 {
		t.Fatalf("the queued prompt must not auto-start after a cancel: backend ran %d time(s)", got)
	}
	if sh.running {
		t.Fatalf("a new turn must not be running after the cancel")
	}

	if n := sh.queuedCount(); n != 1 {
		t.Fatalf("the hidden prompt must stay queued after a cancel, count = %d", n)
	}
	cronStarts := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "[cron] firing") {
				n++
			}
		}
		return n
	})
	if cronStarts != 0 {
		t.Fatalf("the queued prompt must not be announced as firing, saw %d cron start(s)", cronStarts)
	}
}

// ---- from zz_r2_quick_fixes_test.go ----

// S1#45: Anthropic's redacted-thinking placeholder never reaches the
// reasoning display; the real reasoning text around it still does.
func TestRedactedThinkingPlaceholderNotRendered(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "__redacted_thinking__"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "real thought"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "ANSWER"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "redacted", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitText(t, app, sim, "ANSWER")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	// Reasoning deltas are buffered and flushed asynchronously.
	waitForUI(t, app, "reasoning row", func() bool {
		for _, e := range reasoningEntries(sh) {
			if strings.Contains(e.Text, "real thought") {
				return true
			}
		}
		return false
	})

	saw := uiEval(t, app, func() string {
		var out string
		for _, e := range sh.entries {
			out += e.Text + "\n"
		}
		return out + sh.pendingReasoning
	})
	if strings.Contains(saw, "__redacted_thinking__") {
		t.Fatalf("redacted-thinking placeholder leaked into the transcript:\n%s", saw)
	}
}

// S1#34 + S1#29: Enter on an empty composer with a pasted image submits the
// image alone, and the "[Attached image path(s)]" hint names a file that
// exists on disk.
func TestImageOnlySubmitWritesTempFileAndSubmits(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	var gotPrompt string
	var gotContent []provider.ContentBlock
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		gotPrompt, gotContent = prompt, req.Content
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "SEEN"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "img-only", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	img := ggimage.Image{Data: []byte("png-bytes"), MIME: "image/png"}
	pending := uiEval(t, app, func() []attachedImage {
		sh.attachClipboardImages([]ggimage.Image{img})
		return sh.pendingImages
	})
	if len(pending) != 1 || pending[0].sourcePath == "" {
		t.Fatalf("clipboard image must be written to the cache dir, got %+v", pending)
	}
	path := pending[0].sourcePath
	if filepath.Dir(path) != clipboardImageCacheDir() {
		t.Fatalf("image written to %q, want a file under %q", path, clipboardImageCacheDir())
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "png-bytes" {
		t.Fatalf("cache file missing or wrong: err=%v data=%q", err, data)
	}
	t.Cleanup(func() { os.Remove(path) })

	// Enter on the empty composer.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "SEEN")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })

	if strings.TrimSpace(gotPrompt) != "" {
		t.Fatalf("an image-only turn has no prompt text, got %q", gotPrompt)
	}
	images, hintText := 0, ""
	for _, blk := range gotContent {
		switch blk.Type {
		case "image":
			images++
		case "text":
			hintText += blk.Text
		}
	}
	if !strings.Contains(hintText, "[Attached image path(s): "+path+"]") {
		t.Fatalf("the turn's text block must hint the written file, got %q", hintText)
	}
	if images != 1 {
		t.Fatalf("turn content must carry the image block, got %+v", gotContent)
	}
	shown := uiEval(t, app, func() string {
		var out string
		for _, e := range sh.entries {
			if e.Kind == EntryUser {
				out += e.Text + "\n"
			}
		}
		return out
	})
	if !strings.Contains(shown, pending[0].placeholder) {
		t.Fatalf("the user row must show the image placeholder, got %q", shown)
	}
}

// S1#72: cancelling a run puts the typed follow-ups (and their images) back
// into the composer; hidden scheduler prompts stay queued; the rows are
// marked cancelled.
func TestCancelRestoresQueuedPromptsAndImages(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	backend := &fakeBackend{}
	sh := New(Options{App: app, SessionName: "cancel-restore", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool {
		sh.running = true
		sh.Submit("one")
		sh.attachClipboardImages([]ggimage.Image{{Data: []byte("x"), MIME: "image/png"}})
		sh.Submit("two")
		// A scheduler-written prompt queued mid-run stays invisible.
		hidden := sh.appendEntry(&Entry{Kind: EntryUser, Text: "", Queued: true}, true)
		sh.queued = append(sh.queued, queuedPrompt{text: "scheduled digest", entry: hidden, hidden: true})
		sh.composer.SetValue("draft typed after")
		sh.cancelQueued()
		return true
	})

	if got, want := sh.composer.Value(), "one\n\ntwo\n\ndraft typed after"; got != want {
		t.Fatalf("composer = %q, want %q", got, want)
	}
	if len(sh.pendingImages) != 1 {
		t.Fatalf("queued images must be re-attached, got %d", len(sh.pendingImages))
	}
	if n := sh.queuedCount(); n != 1 {
		t.Fatalf("hidden prompt must stay queued, count = %d", n)
	}
	cancelled := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if e.Cancelled {
				n++
			}
		}
		return n
	})
	if cancelled != 2 {
		t.Fatalf("the two visible queued rows must be marked cancelled, got %d", cancelled)
	}
}

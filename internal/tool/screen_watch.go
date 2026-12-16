package tool

// Screen-change watching behind the screenshot tool's optional parameters:
//
//   wait_change_ms  wait up to N ms for the screen to change before capturing
//   since_seq       wait for a change relative to an earlier screenshot's seq
//   diff            attach a change summary against the previous frame
//
// Every watched capture registers its frame's coarse (96x60) grey thumbnail
// with a monotonic seq, so a follow-up call can say "wait until the screen
// changes since seq N" without a second protocol. The ChangeGate/DiffScore/
// ThumbRect logic comes from internal/screen.

import (
	"bytes"
	"context"
	"fmt"
	goimage "image"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen"
)

const (
	// screenWatchHistory is how many recent frames stay addressable by seq.
	screenWatchHistory = 16
	// screenWatchProbeMaxW caps the probe grab's long edge: 320 px is plenty
	// for a 96x60 thumbnail and keeps the SCK grab at the ~60 ms floor.
	screenWatchProbeMaxW = 320
	// screenWatchDefaultWait is used when since_seq is given without
	// wait_change_ms.
	screenWatchDefaultWait = 2000 * time.Millisecond
	// screenWatchPoll is the pause between probes; the probe itself costs
	// ~60 ms natively, so the effective period is ~110 ms.
	screenWatchPoll = 50 * time.Millisecond
	// screenWatchRectDelta is the per-cell grey delta that counts toward the
	// changed rectangle (above sensor noise, below a real UI change).
	screenWatchRectDelta = 10.0
)

type screenFrameRec struct {
	Seq   uint64
	At    time.Time
	Thumb []uint8
	W, H  int // display logical size when probed
}

type screenWatchRegistry struct {
	mu   sync.Mutex
	seq  uint64
	recs []screenFrameRec
}

var screenWatch = &screenWatchRegistry{}

// add registers a frame thumbnail and returns its seq (0 when the thumbnail
// is empty, i.e. the probe failed).
func (r *screenWatchRegistry) add(thumb []uint8, w, h int, at time.Time) uint64 {
	if len(thumb) == 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	r.recs = append(r.recs, screenFrameRec{Seq: r.seq, At: at, Thumb: thumb, W: w, H: h})
	if len(r.recs) > screenWatchHistory {
		r.recs = r.recs[len(r.recs)-screenWatchHistory:]
	}
	return r.seq
}

func (r *screenWatchRegistry) get(seq uint64) (screenFrameRec, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.recs {
		if rec.Seq == seq {
			return rec, true
		}
	}
	return screenFrameRec{}, false
}

func (r *screenWatchRegistry) latest() (screenFrameRec, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.recs) == 0 {
		return screenFrameRec{}, false
	}
	return r.recs[len(r.recs)-1], true
}

// screenWatchProbeFn is a seam for tests.
var screenWatchProbeFn = screenWatchProbe

// screenWatchProbe grabs the primary display small and reduces it to the
// shared 96x60 thumbnail. It returns the display's logical size alongside.
func screenWatchProbe(ctx context.Context) (thumb []uint8, w, h int, ok bool) {
	if t, lw, lh, nok := nativeFrameThumb(ctx, screenWatchProbeMaxW); nok {
		return t, lw, lh, true
	}
	// CLI fallback (no cgo / no Screen Recording permission / other OS).
	res, err := image.CaptureScreen(image.ScreenshotOptions{Format: "jpeg", Quality: 50, MaxWidth: screenWatchProbeMaxW})
	if err != nil {
		debug.Log("screen", "watch probe (CLI) failed: %v", err)
		return nil, 0, 0, false
	}
	img, _, derr := goimage.Decode(bytes.NewReader(res.Image.Data))
	if derr != nil {
		return nil, 0, 0, false
	}
	lw, lh := 0, 0
	if pw, ph, _, perr := desktopPrimaryLogicalSize(ctx); perr == nil {
		lw, lh = pw, ph
	}
	return screen.Thumbnail(img), lw, lh, true
}

// watchWaitResult is one wait-for-change outcome.
type watchWaitResult struct {
	Thumb    []uint8
	W, H     int
	Score    float64
	Rect     *screen.Rect
	Changed  bool
	TimedOut bool
	Waited   time.Duration
}

// screenWaitForChange polls the screen until its thumbnail differs from base
// by at least the keep threshold, or the wait elapses.
func screenWaitForChange(ctx context.Context, base []uint8, wait time.Duration) watchWaitResult {
	start := time.Now()
	deadline := start.Add(wait)
	for {
		thumb, w, h, ok := screenWatchProbeFn(ctx)
		if ok {
			score := screen.DiffScore(base, thumb)
			if score >= screen.ThumbDefaultThreshold {
				rect := screen.ThumbRect(base, thumb, w, h, screenWatchRectDelta)
				if rect == nil {
					rect = &screen.Rect{X: 0, Y: 0, W: w, H: h}
				}
				return watchWaitResult{Thumb: thumb, W: w, H: h, Score: score, Rect: rect, Changed: true, Waited: time.Since(start)}
			}
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return watchWaitResult{Thumb: thumb, W: w, H: h, TimedOut: true, Waited: time.Since(start)}
		}
		select {
		case <-ctx.Done():
			return watchWaitResult{Thumb: thumb, W: w, H: h, TimedOut: true, Waited: time.Since(start)}
		case <-time.After(screenWatchPoll):
		}
	}
}

// watchSummary renders the seq and change lines appended to a screenshot
// result when watching is active.
func watchSummary(seq uint64, base *screenFrameRec, thumb []uint8, w, h int, wait *watchWaitResult) string {
	var sb strings.Builder
	if seq > 0 {
		s := strconv.FormatUint(seq, 10)
		sb.WriteString("\nseq: " + s + " (pass since_seq=" + s + " to wait for the next change)")
	}
	switch {
	case wait != nil && wait.Changed:
		sb.WriteString("\nchange: detected after " + wait.Waited.Round(time.Millisecond).String())
		if wait.Rect != nil {
			sb.WriteString(" in rect " + rectString(*wait.Rect))
		}
		sb.WriteString(" (score " + strconv.FormatFloat(wait.Score, 'f', 1, 64) + ")")
	case wait != nil && wait.TimedOut:
		sb.WriteString("\nchange: none within " + wait.Waited.Round(time.Millisecond).String() + " (screen looks unchanged)")
	}
	if base != nil && len(thumb) > 0 {
		score := screen.DiffScore(base.Thumb, thumb)
		changed := score >= screen.ThumbDefaultThreshold
		sb.WriteString("\nsince seq " + strconv.FormatUint(base.Seq, 10) + ": changed=" + strconv.FormatBool(changed) +
			" score=" + strconv.FormatFloat(score, 'f', 1, 64))
		if changed {
			if rect := screen.ThumbRect(base.Thumb, thumb, w, h, screenWatchRectDelta); rect != nil {
				sb.WriteString(" rect=" + rectString(*rect))
			}
		}
	}
	return sb.String()
}

func rectString(r screen.Rect) string {
	return fmt.Sprintf("%d,%d %dx%d logical", r.X, r.Y, r.W, r.H)
}

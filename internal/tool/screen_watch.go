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
//
// Frames come from one of two sources: a one-shot probe grab, or the
// resident capture ring (screen_ring.go) when it is running. The two apply
// different compositor downscale filters, so thumbnails of the same still
// screen differ by up to ~2 on text-heavy content: pairs from different
// sources need a wider change margin (screenChangeThreshold).

import (
	"bytes"
	"context"
	"fmt"
	goimage "image"
	"math"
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
	// screenWatchCrossSourceFactor widens the change threshold for a pair of
	// frames from different sources (ring stream vs probe grab).
	screenWatchCrossSourceFactor = 2.5
)

// Frame sources recorded with a watched frame.
const (
	frameSourceProbe = "probe"
	frameSourceRing  = "ring"
)

type screenFrameRec struct {
	Seq   uint64
	At    time.Time
	Thumb []uint8
	W, H  int // display logical size when probed
	// Source is frameSourceProbe or frameSourceRing ("" = unknown).
	Source string
}

type screenWatchRegistry struct {
	mu   sync.Mutex
	seq  uint64
	recs []screenFrameRec
}

var screenWatch = &screenWatchRegistry{}

// add registers a frame thumbnail and returns its seq (0 when the thumbnail
// is empty, i.e. the probe failed).
func (r *screenWatchRegistry) add(rec screenFrameRec) uint64 {
	if len(rec.Thumb) == 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	rec.Seq = r.seq
	r.recs = append(r.recs, rec)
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

// screenChangeThreshold is the thumbnail difference that counts as a change
// between a base frame from baseSource and a frame from curSource.
func screenChangeThreshold(baseSource, curSource string) float64 {
	if baseSource != "" && curSource != "" && baseSource != curSource {
		return screen.ThumbDefaultThreshold * screenWatchCrossSourceFactor
	}
	return screen.ThumbDefaultThreshold
}

// screenWatchProbeFn is a seam for tests.
var screenWatchProbeFn = screenWatchProbeAt

// screenWatchProbe grabs the primary display small and reduces it to the
// shared 96x60 thumbnail. It returns the display's logical size alongside.
// A fresh frame from the resident ring stands in for the grab.
func screenWatchProbe(ctx context.Context) (thumb []uint8, w, h int, ok bool) {
	rec, ok := screenWatchProbeAt(ctx)
	if !ok {
		return nil, 0, 0, false
	}
	return rec.Thumb, rec.W, rec.H, true
}

// screenWatchProbeAt is screenWatchProbe as a record: the frame's time (the
// ring frame's capture time, or now for a fresh grab) and its source travel
// with it so later comparisons know which margin applies.
func screenWatchProbeAt(ctx context.Context) (screenFrameRec, bool) {
	if screenRingActive() {
		if f := ringFreshFrame(theScreenRing.snapshot()); f != nil {
			return screenFrameRec{
				At: f.Captured, Thumb: f.Thumb,
				W: int(math.Round(f.Display.WidthPt)), H: int(math.Round(f.Display.HeightPt)),
				Source: frameSourceRing,
			}, true
		}
	}
	if t, lw, lh, nok := nativeFrameThumb(ctx, screenWatchProbeMaxW); nok {
		return screenFrameRec{At: time.Now(), Thumb: t, W: lw, H: lh, Source: frameSourceProbe}, true
	}
	// CLI fallback (no cgo / no Screen Recording permission / other OS).
	res, err := image.CaptureScreen(image.ScreenshotOptions{Format: "jpeg", Quality: 50, MaxWidth: screenWatchProbeMaxW})
	if err != nil {
		debug.Log("screen", "watch probe (CLI) failed: %v", err)
		return screenFrameRec{}, false
	}
	img, _, derr := goimage.Decode(bytes.NewReader(res.Image.Data))
	if derr != nil {
		return screenFrameRec{}, false
	}
	lw, lh := 0, 0
	if pw, ph, _, perr := desktopPrimaryLogicalSize(ctx); perr == nil {
		lw, lh = pw, ph
	}
	return screenFrameRec{At: time.Now(), Thumb: screen.Thumbnail(img), W: lw, H: lh, Source: frameSourceProbe}, true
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
	// Source of Thumb (frameSourceProbe / frameSourceRing).
	Source string
}

// screenWaitForChange waits until the screen's thumbnail differs from base by
// at least the change threshold, or the wait elapses. With the resident ring
// running the wait parks on the ring's frames captured after base.At instead
// of polling probes.
func screenWaitForChange(ctx context.Context, base screenFrameRec, wait time.Duration) watchWaitResult {
	if ring, release, ok := screenRingAcquire(); ok {
		defer release()
		return ringWaitForChange(ctx, ring, base, wait)
	}
	start := time.Now()
	deadline := start.Add(wait)
	threshold := screenChangeThreshold(base.Source, frameSourceProbe)
	for {
		rec, ok := screenWatchProbeFn(ctx)
		if ok {
			score := screen.DiffScore(base.Thumb, rec.Thumb)
			if score >= threshold {
				rect := screen.ThumbRect(base.Thumb, rec.Thumb, rec.W, rec.H, screenWatchRectDelta)
				if rect == nil {
					rect = &screen.Rect{X: 0, Y: 0, W: rec.W, H: rec.H}
				}
				return watchWaitResult{Thumb: rec.Thumb, W: rec.W, H: rec.H, Score: score, Rect: rect, Changed: true, Waited: time.Since(start), Source: rec.Source}
			}
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return watchWaitResult{Thumb: rec.Thumb, W: rec.W, H: rec.H, TimedOut: true, Waited: time.Since(start), Source: rec.Source}
		}
		select {
		case <-ctx.Done():
			return watchWaitResult{Thumb: rec.Thumb, W: rec.W, H: rec.H, TimedOut: true, Waited: time.Since(start), Source: rec.Source}
		case <-time.After(screenWatchPoll):
		}
	}
}

// ringWaitForChange is screenWaitForChange on the resident ring: it returns
// at the first ring frame captured after base.At whose thumbnail differs from
// base, without grabbing the screen.
func ringWaitForChange(ctx context.Context, ring *screen.Capturer, base screenFrameRec, wait time.Duration) watchWaitResult {
	start := time.Now()
	threshold := screenChangeThreshold(base.Source, frameSourceRing)
	f := ring.Ring.WaitFor(ctx, func(f *screen.Frame) bool {
		return f.Captured.After(base.At) && screen.DiffScore(base.Thumb, f.Thumb) >= threshold
	}, wait)
	lw, lh := int(math.Round(ring.Display.WidthPt)), int(math.Round(ring.Display.HeightPt))
	if f == nil {
		var thumb []uint8
		if newest := ring.Ring.Newest(); newest != nil {
			thumb = newest.Thumb
			lw, lh = int(math.Round(newest.Display.WidthPt)), int(math.Round(newest.Display.HeightPt))
		}
		return watchWaitResult{Thumb: thumb, W: lw, H: lh, TimedOut: true, Waited: time.Since(start), Source: frameSourceRing}
	}
	score := screen.DiffScore(base.Thumb, f.Thumb)
	rect := screen.ThumbRect(base.Thumb, f.Thumb, lw, lh, screenWatchRectDelta)
	if rect == nil {
		rect = &screen.Rect{X: 0, Y: 0, W: lw, H: lh}
	}
	return watchWaitResult{Thumb: f.Thumb, W: lw, H: lh, Score: score, Rect: rect, Changed: true, Waited: time.Since(start), Source: frameSourceRing}
}

// watchSummary renders the seq and change lines appended to a screenshot
// result when watching is active. source is where thumb came from.
func watchSummary(seq uint64, base *screenFrameRec, thumb []uint8, w, h int, source string, wait *watchWaitResult) string {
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
		changed := score >= screenChangeThreshold(base.Source, source)
		sb.WriteString("\nsince seq " + strconv.FormatUint(base.Seq, 10) + ": changed=" + strconv.FormatBool(changed) +
			" score=" + strconv.FormatFloat(score, 'f', 1, 64))
		if base.Source != source && base.Source != "" && source != "" {
			sb.WriteString(" (cross-source " + base.Source + "/" + source + ": margin " +
				strconv.FormatFloat(screenChangeThreshold(base.Source, source), 'f', 1, 64) + ")")
		}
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

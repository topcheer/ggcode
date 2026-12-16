package screen

// Change-driven settle, ported from freefall (MIT):
// src/freefall/brain/loop.py (_settle).

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// SettleSlice is how often Settle re-checks the move detectors while waiting.
const SettleSlice = 200 * time.Millisecond

// SettleResult is the outcome of waiting for the screen to react.
type SettleResult struct {
	Frame    *Frame
	NoChange bool
	TimedOut bool
	Waited   time.Duration
}

// Settle waits for the first changed frame showing the screen after an action.
// postedAt is the session time the input was posted; clientT is the posting
// client's clock when a remote client posted it (nil locally). movedSince
// reports whether focus or the window count changed while waiting, which
// suppresses the no-change hint. The hint is produced for the commands where
// a silent miss is likely: click, double and a bare press return.
func Settle(ctx context.Context, ring *FrameRing, postedAt time.Time, clientT *time.Time, timeout time.Duration, lastCmd *Command, movedSince func() bool) SettleResult {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	if ring == nil || timeout <= 0 {
		return SettleResult{TimedOut: true}
	}
	deadline := start.Add(timeout)
	hintAllowed := lastCmd != nil && NoChangeHintEligible(*lastCmd)
	moved := false
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		slice := SettleSlice
		if remaining < slice {
			slice = remaining
		}
		if f := ring.WaitChangeAfter(ctx, postedAt, clientT, slice); f != nil {
			return SettleResult{Frame: f, Waited: time.Since(start)}
		}
		if ctx.Err() != nil {
			break
		}
		if movedSince != nil && movedSince() {
			moved = true
		}
	}
	return SettleResult{NoChange: hintAllowed && !moved, TimedOut: true, Waited: time.Since(start)}
}

// NoChangeHintEligible reports whether a silent miss deserves feedback: a
// click (or double) that changed nothing on screen, or a typed Return.
func NoChangeHintEligible(cmd Command) bool {
	switch strings.ToLower(strings.TrimSpace(cmd.Verb)) {
	case "click", "double":
		return true
	case "press":
		keys := pressKeys(cmd)
		return len(keys) == 1 && NormalizeKey(keys[0]) == "return"
	}
	return false
}

// Hint renders the planner feedback for a settled result: the no-change hint
// when the screen ignored the command, else the empty string.
func (r SettleResult) Hint(cmd Command) string {
	if r.Frame != nil || !r.NoChange {
		return ""
	}
	return fmt.Sprintf("No visible screen change after %s. Verify the target position or try a different control.", cmd.String())
}

package tool

// Batch (action "batch": run actions: [...] in order, stop at the first
// error, observe once) and wait_for (block until an element text or window
// title appears / disappears).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const desktopBatchCap = 20

func runDesktopBatch(ctx context.Context, top desktopParams) (Result, error) {
	if top.Action != "batch" && len(top.Actions) == 0 {
		return Result{IsError: true, Content: "batch requires actions: [ {action: ..., ...}, ... ] (or pass action=batch)"}, nil
	}
	if len(top.Actions) == 0 {
		return Result{IsError: true, Content: "batch requires a non-empty actions array"}, nil
	}
	lines := make([]string, 0, len(top.Actions))
	failed := false
	// The batch observes once at the end: hold the resident ring from the
	// first item so the last item's reaction is already in the ring when the
	// settle looks for it, and stamp each item's post time.
	observeParams := top
	observeParams.Action = "batch"
	observeParams.Ref = ""
	if top.DryRun {
		observeParams.Observe = "none"
	}
	if observeParams.Observe != "none" && top.SettleMs > 0 {
		if ring, release, ok := screenRingAcquire(); ok {
			observeParams.settle = &settleInput{ring: ring, release: release}
			defer release()
		}
	}
	for i, raw := range top.Actions {
		if observeParams.settle != nil {
			observeParams.settle.postedAt = time.Now()
		}
		var sp desktopParams
		if err := json.Unmarshal(raw, &sp); err != nil {
			lines = append(lines, fmt.Sprintf("%d. %s: invalid action object: %v", i+1, "?", err))
			failed = true
			break
		}
		if sp.Action == "" || sp.Action == "batch" {
			lines = append(lines, fmt.Sprintf("%d. items must be plain actions (no nested batch)", i+1))
			failed = true
			break
		}
		var named struct {
			Mode string `json:"mode"`
		}
		_ = json.Unmarshal(raw, &named)
		clampDesktopDefaults(&sp)
		// Items inherit the batch's mode (an item naming none gets the batch's,
		// whatever it is); a background or guide batch applies to every item,
		// and an item may still opt into the safer background mode inside a
		// drive batch.
		if named.Mode == "" || top.Mode == "background" || top.Mode == "guide" {
			sp.Mode = top.Mode
		}
		if sp.App == "" {
			sp.App = top.App // and the batch's target app
		}
		if pid, err := desktopTargetPIDFor(sp); err != nil {
			lines = append(lines, fmt.Sprintf("%d. app: %v", i+1, err))
			failed = true
			break
		} else {
			sp.appPID = pid
		}
		if top.Mode == "guide" && desktopGuideBlocks(sp.Action, sp.Open) {
			sp.DryRun = true // guide mode never acts; the item is described instead
			sp.Mode = top.Mode
		}
		sp.Observe = "none" // one observation for the whole batch
		sp.ConfirmRisky = top.ConfirmRisky
		if top.DryRun {
			sp.DryRun = true
		}
		label := desktopActionLabel(sp)
		res, err := runDesktopSingle(ctx, sp)
		if err != nil {
			lines = append(lines, fmt.Sprintf("%d. %s: error: %v", i+1, label, err))
			failed = true
			break
		}
		if res.IsError {
			lines = append(lines, fmt.Sprintf("%d. %s: %s", i+1, label, strings.TrimSpace(res.Content)))
			failed = true
			break
		}
		lines = append(lines, fmt.Sprintf("%d. %s: %s", i+1, label, strings.TrimSpace(res.Content)))
	}
	out := Result{Content: strings.Join(lines, "\n"), IsError: failed}
	if failed {
		out.Content += "\nBatch stopped at the first error; later items were not run."
		return out, nil
	}
	return annotateDesktopErrcode(observeDesktopAfter(ctx, observeParams, out)), nil
}

// desktopActionLabel is the one-line description of an action in the batch
// transcript (no secrets: typed text is truncated).
func desktopActionLabel(p desktopParams) string {
	parts := []string{p.Action}
	switch {
	case p.Ref != "":
		parts = append(parts, p.Ref)
	case p.X != 0 || p.Y != 0:
		parts = append(parts, fmt.Sprintf("(%d,%d)", p.X, p.Y))
	}
	switch p.Action {
	case "type":
		t := strings.TrimSpace(p.Text)
		if len(t) > 24 {
			t = t[:24] + "…"
		}
		parts = append(parts, fmt.Sprintf("%q", t))
	case "key_press", "key_combo", "hold_key", "menu_select", "launch_app", "quit_app", "find_and_click", "wait_and_click", "scroll":
		if t := strings.TrimSpace(p.Text); t != "" {
			parts = append(parts, fmt.Sprintf("%q", t))
		}
		if p.Action == "scroll" {
			parts = append(parts, p.Direction, fmt.Sprint(p.Amount))
		}
	}
	return strings.Join(parts, " ")
}

// waitForDesktop polls the frontmost accessibility tree until text appears
// or disappears, and/or the window title matches, or the timeout elapses.
func waitForDesktop(ctx context.Context, p desktopParams) (Result, error) {
	needle := strings.ToLower(strings.TrimSpace(p.Text))
	wantWindow := strings.ToLower(strings.TrimSpace(p.Window))
	if needle == "" && wantWindow == "" {
		return Result{}, fmt.Errorf("wait_for requires text (element label) and/or window (title substring)")
	}
	disappear := p.State == "disappear"
	timeout := time.Duration(p.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if timeout > desktopWaitForMax {
		timeout = desktopWaitForMax
	}
	start := time.Now()
	var lastWindow, lastMatch string
	for {
		info, err := desktopAppElements(ctx, minInt(p.MaxDepth, 6), p.appPID)
		if err != nil {
			return Result{}, fmt.Errorf("wait_for: %w", err)
		}
		lastWindow = info.Window
		windowOK := wantWindow == "" || strings.Contains(strings.ToLower(info.Window), wantWindow)
		match := ""
		if needle != "" {
			for _, e := range info.Elements {
				if e.hasFrame() && strings.Contains(strings.ToLower(e.Label), needle) {
					match = fmt.Sprintf("%s %q at (%d,%d)", shortDesktopRole(e.Role), e.Label, e.centerX(), e.centerY())
					break
				}
			}
		}
		lastMatch = match
		textOK := needle == "" || (disappear && match == "") || (!disappear && match != "")
		if windowOK && textOK {
			var sb strings.Builder
			state := "appeared"
			if disappear {
				state = "disappeared"
			}
			fmt.Fprintf(&sb, "OK: waited %s", time.Since(start).Round(time.Millisecond))
			if needle != "" {
				fmt.Fprintf(&sb, " until text %q %s", needle, state)
			}
			if wantWindow != "" {
				fmt.Fprintf(&sb, " until window title matched %q", wantWindow)
			}
			if match != "" {
				fmt.Fprintf(&sb, "\nMatch: %s", match)
			}
			if lastWindow != "" {
				fmt.Fprintf(&sb, "\nFrontmost window: %q", lastWindow)
			}
			return Result{Content: sb.String()}, nil
		}
		if time.Since(start) >= timeout {
			var sb strings.Builder
			fmt.Fprintf(&sb, "wait_for timed out after %s", timeout.Round(time.Millisecond))
			if needle != "" {
				fmt.Fprintf(&sb, " waiting for text %q to %s", needle, map[bool]string{true: "disappear", false: "appear"}[disappear])
			}
			if wantWindow != "" {
				fmt.Fprintf(&sb, " and window title to match %q", wantWindow)
			}
			if lastMatch != "" {
				fmt.Fprintf(&sb, "\nStill present: %s", lastMatch)
			}
			if lastWindow != "" {
				fmt.Fprintf(&sb, "\nFrontmost window: %q", lastWindow)
			}
			return Result{IsError: true, Content: sb.String()}, nil
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(desktopWaitForPoll):
		}
	}
}

const (
	desktopWaitForPoll = 250 * time.Millisecond
	desktopWaitForMax  = 60 * time.Second
)

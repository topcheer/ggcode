// Platform-neutral find_element / find_and_click / wait_and_click and
// snapshot_ui on top of desktopFrontmostElements, the frontmost-app element
// walk every native backend provides. The only platform-specific step is the
// click, passed in by the caller (mouseClick on macOS, winClick on Windows;
// Linux keeps its AT-SPI path in desktop_control_linux.go).
package tool

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// desktopClick is the platform's single left click at screen coordinates.
type desktopClick func(ctx context.Context, x, y int) (Result, error)

// snapshotUI returns the frontmost app's elements numbered with @d refs.
func snapshotUI(ctx context.Context, maxDepth int) (Result, error) {
	return snapshotUIFor(ctx, maxDepth, 0)
}

// snapshotUIFor is snapshotUI for the frontmost app (pid 0) or a given one;
// the walk keeps its element handles for background actions.
func snapshotUIFor(ctx context.Context, maxDepth, pid int) (Result, error) {
	info, err := desktopAppElements(ctx, maxDepth, pid)
	if err != nil {
		return Result{}, err
	}
	els := storeDesktopRefs(info.Elements)
	content, err := renderDesktopSnapshotJSON(els, info.Truncated)
	if err != nil {
		return Result{}, err
	}
	return Result{Content: content}, nil
}

// findElement returns the elements whose role/label/value contains the
// search text (case-insensitive), numbered with @d refs.
func findElement(ctx context.Context, searchText string, maxDepth int) (Result, error) {
	return findElementFor(ctx, searchText, maxDepth, 0)
}

// findElementFor is findElement for the frontmost app (pid 0) or a given one.
func findElementFor(ctx context.Context, searchText string, maxDepth, pid int) (Result, error) {
	info, err := desktopAppElements(ctx, maxDepth, pid)
	if err != nil {
		return Result{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(searchText))
	var matches []desktopElement
	for _, e := range info.Elements {
		hay := strings.ToLower(e.Role + " " + e.Label)
		if needle != "" && strings.Contains(hay, needle) {
			matches = append(matches, e)
		}
	}

	// Refs are per snapshot: number the full tree so a ref from a concurrent
	// snapshot_ui stays meaningful, then report the matching subset.
	all := storeDesktopRefs(info.Elements)
	// The element structs carry slices (actions), so the lookup keys on a
	// rendered identity instead of the struct value.
	byOriginal := make(map[string]string, len(all))
	for _, e := range all {
		byOriginal[desktopFindKey(e)] = e.Ref
	}
	for i := range matches {
		matches[i].Ref = byOriginal[desktopFindKey(matches[i])]
	}
	if len(matches) == 0 {
		return Result{Content: "[]"}, nil
	}
	content, err := renderDesktopSnapshotJSON(matches, info.Truncated)
	if err != nil {
		return Result{}, err
	}
	return Result{Content: content}, nil
}

// desktopFindKey identifies an element between two walks of the same tree.
func desktopFindKey(e desktopElement) string {
	return fmt.Sprintf("%s|%s|%v,%v,%v,%v|%d", e.Role, e.Label, e.X, e.Y, e.W, e.H, e.Depth)
}

// findAndClickWith finds the element by text and clicks its centre with the
// platform click.
func findAndClickWith(ctx context.Context, searchText string, maxDepth, index int, click desktopClick) (Result, error) {
	findRes, err := findElement(ctx, searchText, maxDepth)
	if err != nil {
		return Result{}, fmt.Errorf("find_element failed: %w", err)
	}

	matches, err := parseDesktopElementMatches(findRes.Content)
	if err != nil || len(matches) == 0 {
		// A click that never happened is a failure: the agent loop must record it
		// as an error, not "ok" (seen live: click "Submit" reported ok on a name
		// that was not in the tree and the planner believed the form was sent).
		return Result{IsError: true, Content: fmt.Sprintf("No UI element found matching %q", searchText)}, nil
	}

	m, ok := pickDesktopMatch(matches, index)
	if !ok {
		return Result{IsError: true, Content: fmt.Sprintf("%d framed matches for %q; index %d is out of range (index is 1-based, 0 = smallest)", countFramed(matches), searchText, index)}, nil
	}
	if m.Frame == nil {
		return Result{IsError: true, Content: fmt.Sprintf("Found %d matches for %q but none had clickable coordinates", len(matches), searchText)}, nil
	}

	cx := int(m.Frame.X + m.Frame.W/2)
	cy := int(m.Frame.Y + m.Frame.H/2)
	if _, err := click(ctx, cx, cy); err != nil {
		return Result{}, fmt.Errorf("click at (%d,%d) failed: %w", cx, cy, err)
	}
	return Result{Content: fmt.Sprintf("Found %q at (%d,%d) size %.0fx%.0f among %d match(es), clicked center (%d,%d)",
		m.Label, int(m.Frame.X), int(m.Frame.Y), m.Frame.W, m.Frame.H, countFramed(matches), cx, cy)}, nil
}

// waitAndClickWith polls findAndClickWith until the element shows up.
func waitAndClickWith(ctx context.Context, searchText string, maxDepth, timeoutMs, index int, click desktopClick) (Result, error) {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	pollInterval := 200 * time.Millisecond

	lastDetail := ""
	for first := true; first || time.Now().Before(deadline); first = false {
		res, err := findAndClickWith(ctx, searchText, maxDepth, index, click)
		if err == nil && !strings.Contains(res.Content, "No UI element") && !strings.Contains(res.Content, "none had clickable") {
			return res, nil
		}

		if err != nil {
			lastDetail = fmt.Sprintf(": last error: %v", err)
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
	return Result{IsError: true, Content: fmt.Sprintf("Timed out waiting for element %q after %dms%s", searchText, timeoutMs, lastDetail)}, nil
}

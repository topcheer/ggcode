//go:build darwin && cgo

package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

// waitForContent polls the native walk until the page's web area is exposed
// (Chromium builds its tree a moment after the accessibility announcement;
// a system notification's buttons must not count as page content). It
// reports false at the deadline; the run proceeds anyway.
func waitForContent(max time.Duration) bool {
	deadline := time.Now().Add(max)
	for {
		res, err := mac.AXTree(mac.AXOptions{MaxDepth: 12, MaxNodes: 700, ChildCap: 80, Budget: 2500 * time.Millisecond})
		if err == nil {
			for _, e := range res.Elements {
				if e.Role == "AXWebArea" {
					return true
				}
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// axProbe reports what the native accessibility walk sees right now: the
// permissions of this process, the frontmost app, the element count, the
// bound that stopped the walk and the roles it found (-probe).
func axProbe() string {
	res, err := mac.AXTree(mac.AXOptions{MaxDepth: 12, MaxNodes: 700, ChildCap: 80, Budget: 2500 * time.Millisecond})
	var b strings.Builder
	fmt.Fprintf(&b, "perms=%+v err=%v app=%q pid=%d elements=%d truncated=%v reason=%q\n", mac.Permissions(), err, res.App, res.PID, len(res.Elements), res.Truncated, res.TruncatedReason)
	roles := map[string]int{}
	for _, e := range res.Elements {
		roles[e.Role]++
	}
	fmt.Fprintf(&b, "roles=%v\n", roles)
	for i, e := range res.Elements {
		if i >= 12 {
			break
		}
		fmt.Fprintf(&b, "  %s %q depth=%d %.0f,%.0f %.0fx%.0f interactive=%v\n", e.Role, e.Label, e.Depth, e.X, e.Y, e.W, e.H, e.Interactive)
	}
	return b.String()
}

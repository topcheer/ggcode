// flight regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue2387_test.go ----

func TestIssue2387InFlightFlagCoversWindow(t *testing.T) {
	var a App
	if a.IsSharing() {
		t.Fatal("fresh app must not report sharing")
	}
	a.tunnelMu.Lock()
	a.tunnelStarting = true
	a.tunnelMu.Unlock()
	if !a.IsSharing() {
		t.Fatal("in-flight StartShare must count as sharing (#2387 false negative)")
	}
	a.clearTunnelState()
	if a.IsSharing() {
		t.Fatal("clearTunnelState must end an in-flight start")
	}
}

// ---- from zz_issue2396_test.go ----

func TestIssue2396GuardShortCircuitsInFlight(t *testing.T) {
	b, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "share start already in progress")
	if i < 0 {
		t.Fatal("in-flight branch must return busy, not fall through")
	}

	startShare := strings.Index(src, "func (a *App) StartShare()")
	thCall := strings.Index(src, "th.StartShare(agentruntime.ShareConfig{")
	if !(startShare < i && i < thCall) {
		t.Fatal("busy return must precede the relay call")
	}

	var a App
	a.tunnelStarting = true
	if !a.IsSharing() {
		t.Fatal("#2387 contract regressed: in-flight must count as sharing")
	}
}

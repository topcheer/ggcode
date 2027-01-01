package main

import (
	"fmt"
	"strings"
	"testing"
)

// The status bar's fleet badge shows only the counters that are not zero
// (owner report 2027-01-01: every seat's bar read "working 1, unread 0,
// approvals 0, Alt+R Room") and goes through the catalog, so it follows
// /lang like the rest of the bar.
func TestFleetBadgeHidesZeroCounters(t *testing.T) {
	cases := []struct {
		working, unread, approvals int
		want                       []string
	}{
		{1, 0, 0, []string{"◆ 1 working", "Alt+R Room"}},
		{0, 0, 0, []string{"Alt+R Room"}},
		{0, 2, 0, []string{"① 2 unread", "Alt+R Room"}},
		{0, 0, 1, []string{"⚠ 1 approvals", "Alt+R Room"}},
		{2, 3, 1, []string{"◆ 2 working", "① 3 unread", "⚠ 1 approvals", "Alt+R Room"}},
	}
	for _, c := range cases {
		want := strings.Join(c.want, fleetBadgeSep)
		if got := fleetBadgeText(plainTrf, c.working, c.unread, c.approvals); got != want {
			t.Errorf("fleetBadgeText(%d,%d,%d) = %q, want %q", c.working, c.unread, c.approvals, got, want)
		}
	}
	// Every segment is a catalog key: a lookup that records what it was asked
	// sees only the four keys of i18n_fleet_badge.go, in bar order.
	var asked []string
	trf := func(format string, args ...any) string {
		asked = append(asked, format)
		return fmt.Sprintf(format, args...)
	}
	got := fleetBadgeText(trf, 1, 1, 1)
	if !strings.Contains(got, "◆ 1 working") || !strings.HasSuffix(got, "Alt+R Room") {
		t.Fatalf("badge = %q", got)
	}
	wantKeys := []string{"◆ %d working", "① %d unread", "⚠ %d approvals", "Alt+R Room"}
	if strings.Join(asked, "|") != strings.Join(wantKeys, "|") {
		t.Fatalf("catalog keys asked: %v, want %v", asked, wantKeys)
	}
}

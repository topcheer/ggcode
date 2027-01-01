package main

import (
	"fmt"
	"strings"
)

// fleetBadgeSep joins the status bar badge's segments (U+00B7, the separator
// the Room header and the catalogs use).
const fleetBadgeSep = " \u00b7 "

// fleetBadgeText composes the fleet summary every seat's status bar carries:
// only the counters that are not zero, then the Room shortcut - "◆ 1 working
// - Alt+R Room", "① 2 unread - ⚠ 1 approvals - Alt+R Room" - and "Alt+R
// Room" alone when there is nothing to count. Every segment goes through trf
// (the UI's catalog lookup), so the badge follows /lang like the rest of the
// bar; it used to be an English fmt.Sprintf with all three counters whether
// or not they were zero (owner report 2027-01-01).
func fleetBadgeText(trf func(format string, args ...any) string, working, unread, approvals int) string {
	parts := make([]string, 0, 4)
	if working > 0 {
		parts = append(parts, trf("◆ %d working", working))
	}
	if unread > 0 {
		parts = append(parts, trf("① %d unread", unread))
	}
	if approvals > 0 {
		parts = append(parts, trf("⚠ %d approvals", approvals))
	}
	parts = append(parts, trf("Alt+R Room"))
	return strings.Join(parts, fleetBadgeSep)
}

// plainTrf is fleetBadgeText's formatter when no UI catalog is at hand.
func plainTrf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

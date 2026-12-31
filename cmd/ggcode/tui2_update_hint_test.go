package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/update"
)

// S6#60: the startup check's result reaches the shell as both the system row
// and the sidebar's persistent update hint; a check without a finding clears
// the hint (it mirrors the last check), and no shell is a no-op.
func TestLandOpenTUIUpdateSetsAndClearsTheSidebarHint(t *testing.T) {
	landOpenTUIUpdate(nil, update.CheckResult{HasUpdate: true})
	sh := tui2.New(tui2.Options{SessionName: "land-update"})
	landOpenTUIUpdate(sh, update.CheckResult{CurrentVersion: "v1.3.311", LatestVersion: "v1.3.312", HasUpdate: true})
	if cur, latest := sh.UpdateHint(); cur != "v1.3.311" || latest != "v1.3.312" {
		t.Fatalf("hint after a finding = %q -> %q, want v1.3.311 -> v1.3.312", cur, latest)
	}
	landOpenTUIUpdate(sh, update.CheckResult{CurrentVersion: "v1.3.311"})
	if cur, latest := sh.UpdateHint(); cur != "" || latest != "" {
		t.Fatalf("hint after a check without a finding = %q -> %q, want none", cur, latest)
	}
	var rows []string
	for _, item := range sh.TranscriptTail(10, 4000) {
		rows = append(rows, item.Text)
	}
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "Update available: v1.3.311 -> v1.3.312") {
		t.Fatalf("the finding's system row is missing; transcript:\n%s", joined)
	}
	if strings.Contains(joined, "up to date") {
		t.Fatalf("a check without a finding must not land a row; transcript:\n%s", joined)
	}
}

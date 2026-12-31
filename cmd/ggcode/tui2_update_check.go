package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/update"
	"github.com/topcheer/ggcode/internal/version"
)

// startOpenTUIUpdateCheck looks for a newer release once after the shell is
// up, off the UI thread, lands a finding as a system row and keeps it in the
// sidebar until the user runs /update (tui2 retirement S1#82 / S2#114 / S6#60).
// The legacy TUI checked hourly in the background and hinted in the sidebar;
// tui2 only ever checked on /update, so a user never learned of a release
// unless they ran it. GGCODE_NO_UPDATE_CHECK=1 skips the check (air-gapped
// machines).
func startOpenTUIUpdateCheck(sh *tui2.Shell, configPath, workingDir string) {
	if sh == nil || openTUIUpdateCheckDisabled(os.Getenv) {
		return
	}
	execPath, _ := os.Executable()
	current := version.Display()
	safego.Go("tui2-update-check", func() {
		res, err := checkOpenTUIUpdate(current, execPath, configPath, workingDir)
		if err != nil {
			return
		}
		landOpenTUIUpdate(sh, res)
	})
}

// landOpenTUIUpdate reports a finished check to the shell: the system row for
// a finding plus the sidebar's persistent update hint (S6#60), which stays
// until /update reviews or applies the release; a check without a finding
// clears it, so the hint always mirrors the last check. Separated from the
// goroutine so tests drive it directly.
func landOpenTUIUpdate(sh *tui2.Shell, res update.CheckResult) {
	if sh == nil {
		return
	}
	if note := openTUIUpdateNotice(res); note != "" {
		sh.AppendSystemNote(note)
	}
	if !res.HasUpdate {
		sh.SetUpdateHint("", "")
		return
	}
	sh.SetUpdateHint(res.CurrentVersion, res.LatestVersion)
}

// openTUIUpdateCheckDisabled reads the opt-out: any value but "", "0" and
// "false" skips the startup check.
func openTUIUpdateCheckDisabled(getenv func(string) string) bool {
	v := getenv("GGCODE_NO_UPDATE_CHECK")
	return v != "" && v != "0" && v != "false"
}

// checkOpenTUIUpdate is the one-shot check of startOpenTUIUpdateCheck,
// separated so tests can drive it without the goroutine.
func checkOpenTUIUpdate(current, execPath, configPath, workingDir string) (update.CheckResult, error) {
	svc := update.NewService(current, execPath, configPath, workingDir)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return svc.Check(ctx)
}

// openTUIUpdateNotice renders the system row for an available update (""
// when there is none).
func openTUIUpdateNotice(res update.CheckResult) string {
	if !res.HasUpdate {
		return ""
	}
	return fmt.Sprintf("Update available: %s -> %s (run /update to review and apply).", res.CurrentVersion, res.LatestVersion)
}

package tui2

import (
	"strings"
	"time"
)

// appendTurnSummary mirrors the legacy TUI's run-end transcript block: a
// metrics digest and changed-file summary after a successful run, followed by
// a wall-clock stamp for every outcome. The stamp is last so users returning
// later can see when the loop stopped.
func (s *Shell) appendTurnSummary(canceled, failed bool, at time.Time) {
	if !canceled && !failed {
		if provider, ok := s.backend.(TurnSummaryProvider); ok && provider != nil {
			lang := "en"
			if zhFamily(s.language) {
				lang = "zh-CN"
			}
			if digest := strings.TrimSpace(provider.TurnMetricsDigest(lang)); digest != "" {
				s.appendEntry(&Entry{Kind: EntrySystem, Text: digest, Done: true, panelOnly: true}, true)
			}
			if summary := strings.TrimSpace(provider.RunChangeSummary()); summary != "" {
				s.appendEntry(&Entry{Kind: EntrySystem, Text: summary, Done: true, panelOnly: true}, true)
			}
		}
	}
	s.appendRunFinishedStamp(at, canceled, failed)
}

func (s *Shell) appendRunFinishedStamp(at time.Time, canceled, failed bool) {
	if at.IsZero() {
		at = time.Now()
	}
	label := "Finished at"
	switch {
	case canceled:
		label = "Canceled at"
	case failed:
		label = "Failed at"
	}
	stamp := at.Format("2006-01-02 15:04:05")
	// The summary block is the panel's own record of the turn (see Entry.
	// panelOnly): the Room stream does not echo home's turn stats and stamps.
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI(label) + " " + stamp, Done: true, panelOnly: true}, true)
}

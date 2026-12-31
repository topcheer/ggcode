package main

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// openTUIResumeRecap is the startup row for a resumed session (the legacy
// REPL's session recap, tui2 retirement S2#89): title, size, last activity
// and the last assistant reply's first line, so a human who comes back knows
// where the conversation stood without scrolling.
func openTUIResumeRecap(ses *session.Session) string {
	if ses == nil {
		return ""
	}
	title := strings.TrimSpace(ses.Title)
	if title == "" {
		title = ses.ID
	}
	recap := fmt.Sprintf("Resumed session %q · %d messages", title, len(ses.Messages))
	if !ses.UpdatedAt.IsZero() {
		recap += fmt.Sprintf(" · last activity %s", ses.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
	if line := lastAssistantLine(ses.Messages); line != "" {
		recap += fmt.Sprintf(" · last reply: %s", line)
	}
	return recap + "."
}

// lastAssistantLine is the first line (capped at 120 runes) of the last
// assistant reply with text; "" when there is none.
func lastAssistantLine(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != "assistant" {
			continue
		}
		var b strings.Builder
		for _, blk := range m.Content {
			if blk.Type == "text" {
				b.WriteString(blk.Text)
				b.WriteByte('\n')
			}
		}
		line := strings.SplitN(strings.TrimSpace(b.String()), "\n", 2)[0]
		line = strings.TrimSpace(line)
		if line == "" {
			return ""
		}
		runes := []rune(line)
		if len(runes) > 120 {
			return string(runes[:120]) + "…"
		}
		return line
	}
	return ""
}

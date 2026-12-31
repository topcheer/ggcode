package tui2

import (
	"fmt"
	"strings"
)

// handleResumeSlash is /resume with or without an argument (audit finding: the
// dispatcher used to drop it). An id prefix or a title substring
// (case-insensitive) switches straight to the one session it names; several
// matches open the picker pre-filtered to the text so the human picks from
// what matched; no match says so. Without an argument the picker opens
// unfiltered, like /sessions.
func (s *Shell) handleResumeSlash(arg string) {
	text := strings.TrimSpace(arg)
	if text == "" {
		s.OpenSessions()
		return
	}
	matches := s.matchSessions(text)
	switch len(matches) {
	case 0:
		s.toast(fmt.Sprintf(s.trUI("No session matches %s"), text), s.theme.Warning)
		s.SetStatus(fmt.Sprintf(s.trUI("No session matches %s"), text))
	case 1:
		sess := matches[0]
		if sess.ID == s.activeSess {
			s.SetStatus(fmt.Sprintf(s.trUI("Already on %s"), sessionDisplayTitle(sess)))
			return
		}
		s.selectSession(sess.ID, false)
	default:
		s.openSessions(text)
		s.SetStatus(fmt.Sprintf(s.trUI("%d sessions match %s"), len(matches), text))
	}
}

// matchSessions returns the known sessions text names: an id prefix or a title
// substring, both case-insensitive, in sidebar order.
func (s *Shell) matchSessions(text string) []SessionSummary {
	q := strings.ToLower(strings.TrimSpace(text))
	var out []SessionSummary
	for _, sess := range s.sessions {
		if strings.HasPrefix(strings.ToLower(sess.ID), q) || strings.Contains(strings.ToLower(sess.Title), q) {
			out = append(out, sess)
		}
	}
	return out
}

// sessionDisplayTitle is a session's title or a placeholder for the status line.
func sessionDisplayTitle(sess SessionSummary) string {
	if title := strings.TrimSpace(sess.Title); title != "" {
		return title
	}
	return sess.ID
}

package tui2

import (
	"strings"
	"time"
)

// sidebarRow is either a one-line recency header or a two-line session row.
type sidebarRow struct {
	Header   string
	Session  SessionSummary
	IsHeader bool
}

// buildSidebarRows groups sessions into Pinned / Today / This week / Earlier
// while preserving the caller's order inside each group.
func (s *Shell) buildSidebarRows(sessions []SessionSummary) []sidebarRow {
	now := time.Now()
	groups := []struct {
		label string
		match func(SessionSummary) bool
	}{
		{"Pinned", func(sess SessionSummary) bool { return sess.Pinned }},
		{"Today", func(sess SessionSummary) bool {
			return !sess.Pinned && !sess.UpdatedAt.IsZero() && now.Sub(sess.UpdatedAt) < 24*time.Hour
		}},
		{"This week", func(sess SessionSummary) bool {
			return !sess.Pinned && !sess.UpdatedAt.IsZero() &&
				now.Sub(sess.UpdatedAt) >= 24*time.Hour && now.Sub(sess.UpdatedAt) < 7*24*time.Hour
		}},
		{"Earlier", func(sess SessionSummary) bool {
			return !sess.Pinned && (sess.UpdatedAt.IsZero() || now.Sub(sess.UpdatedAt) >= 7*24*time.Hour)
		}},
	}
	rows := make([]sidebarRow, 0, len(sessions)+len(groups))
	for _, group := range groups {
		var matches []SessionSummary
		for _, sess := range sessions {
			if group.match(sess) {
				matches = append(matches, sess)
			}
		}
		if len(matches) == 0 {
			continue
		}
		rows = append(rows, sidebarRow{Header: s.trUI(group.label), IsHeader: true})
		for _, sess := range matches {
			rows = append(rows, sidebarRow{Session: sess})
		}
	}
	return rows
}

// sessionMatchesFilter reports whether a session matches every whitespace-
// separated token in query. Matching is case-insensitive across the title,
// preview, detail, and tags so a fragment like "img draft" still finds a
// session titled "Image draft cleanup".
func sessionMatchesFilter(sess SessionSummary, query string) bool {
	query = strings.TrimSpace(query)
	if query == "" {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		sess.Title, sess.Preview, sess.Detail, strings.Join(sess.Tags, " "),
	}, " "))
	for _, token := range strings.Fields(query) {
		if !strings.Contains(hay, strings.ToLower(token)) {
			return false
		}
	}
	return true
}

// filteredSessions returns the sessions currently shown in the sidebar.
func (s *Shell) filteredSessions() []SessionSummary {
	if s.sidebarFilterText == "" {
		return append([]SessionSummary(nil), s.sessions...)
	}
	out := make([]SessionSummary, 0, len(s.sessions))
	for _, sess := range s.sessions {
		if sessionMatchesFilter(sess, s.sidebarFilterText) {
			out = append(out, sess)
		}
	}
	return out
}

// filterSidebarSessions is the sidebar filter input's OnChange callback.
func (s *Shell) filterSidebarSessions(query string) {
	s.sidebarFilterText = strings.ToLower(strings.TrimSpace(query))
	s.rebuildSidebar()
	if s.sidebarFilterText != "" && s.sidebarList != nil {
		s.sidebarList.ScrollToIndex(0)
	}
}

// FocusSidebarFilter moves focus to the sidebar session filter. If the
// sidebar is hidden, it is shown first so the filter is never focused while
// invisible.
func (s *Shell) FocusSidebarFilter() {
	if s == nil || s.sidebarFilter == nil || s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	if !s.sidebarShown {
		s.ToggleSidebar()
	}
	s.app.Focus(s.sidebarFilter.Node)
}

// selectFilteredSession switches to the only visible session when the filter
// has narrowed the list to one entry. This makes "type, Enter" a fast path.
func (s *Shell) selectFilteredSession() {
	if s.sidebarFilterText == "" {
		return
	}
	sessions := s.filteredSessions()
	if len(sessions) != 1 {
		return
	}
	if s.SelectSession(sessions[0].ID) && s.composer != nil {
		s.app.Focus(s.composer.Node)
	}
}

// clearSidebarFilter resets the filter and refreshes the list. With refocus
// set, focus returns to the composer after clearing.
func (s *Shell) clearSidebarFilter(refocus bool) {
	if s == nil {
		return
	}
	if s.sidebarFilter != nil {
		s.sidebarFilter.SetValue("")
	}
	s.sidebarFilterText = ""
	s.rebuildSidebar()
	if refocus && s.composer != nil {
		s.app.Focus(s.composer.Node)
	}
}

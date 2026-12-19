package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenSessionSearch opens a cross-session content search panel. The query can
// be supplied on the command line (/search needle) or typed into the panel.
func (s *Shell) OpenSessionSearch(query string) {
	if s.searchPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.SessionSearch == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Session search is unavailable in this session."}, true)
		s.SetStatus("Session search unavailable")
		return
	}
	if s.searchCache == nil {
		s.searchCache = make(map[string][]SessionSearchHit)
	}
	if s.searchInflight == nil {
		s.searchInflight = make(map[string]bool)
	}
	query = strings.TrimSpace(query)
	var p *listPanelState
	p = s.openListPanel(listPanelConfig{
		ID:          "search.panel",
		Title:       "Search sessions",
		Placeholder: "Search message text across all sessions (min 2 chars)\u2026",
		Width:       94,
		Items: func(q string) []widgets.SelectItem {
			q = strings.TrimSpace(q)
			if len([]rune(q)) < 2 {
				return []widgets.SelectItem{{ID: "hint", Label: "Type at least 2 characters to search all sessions"}}
			}
			if s.searchInflight == nil {
				s.searchInflight = make(map[string]bool)
			}
			hits, ok := s.searchCache[q]
			if !ok {
				if !s.searchInflight[q] {
					s.searchInflight[q] = true
					provider := s.opts.SessionSearch
					// safego.Go only adds panic recovery; the provider still runs off
					// the UI thread and the result is still applied through s.ui.
					safego.Go("tui2-session-search", func() {
						defer func() {
							if r := recover(); r != nil {
								// A panicking search provider must not leave this
								// query stuck as "Searching sessions…" forever.
								s.ui(func() {
									if s.searchInflight != nil {
										delete(s.searchInflight, q)
									}
									if s.searchCache == nil {
										s.searchCache = make(map[string][]SessionSearchHit)
									}
									// Cache an empty result so refreshing the panel
									// does not immediately re-run the panicking
									// provider; changing the query retries.
									s.searchCache[q] = []SessionSearchHit{}
									if s.searchPanel != nil && s.searchPanel == p {
										p.refresh(false)
									}
								})
								panic(r)
							}
						}()
						res := provider(q, 80)
						s.ui(func() {
							delete(s.searchInflight, q)
							if s.searchCache == nil {
								s.searchCache = make(map[string][]SessionSearchHit)
							}
							if len(s.searchCache) >= 24 {
								s.searchCache = make(map[string][]SessionSearchHit)
							}
							s.searchCache[q] = res
							if s.searchPanel != nil && s.searchPanel == p {
								p.refresh(false)
							}
						})
					})
				}
				return []widgets.SelectItem{{ID: "searching", Label: "Searching sessions\u2026", Description: q}}
			}
			items := make([]widgets.SelectItem, 0, len(hits))
			for i, h := range hits {
				label := h.Title
				if strings.TrimSpace(label) == "" {
					label = h.SessionID
				}
				if h.Role != "" {
					label += " \u00b7 " + h.Role
				}
				items = append(items, widgets.SelectItem{
					ID:          fmt.Sprintf("hit:%d", i),
					Label:       label,
					Description: compactOneLine(h.Snippet, 70),
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok || !strings.HasPrefix(item.ID, "hit:") {
				return ""
			}
			var n int
			if _, err := fmt.Sscanf(item.ID, "hit:%d", &n); err != nil {
				return ""
			}
			q := strings.TrimSpace(pl.filter.Value())
			hits := s.searchCache[q]
			if n < 0 || n >= len(hits) {
				return ""
			}
			h := hits[n]
			lines := []string{"session: " + h.Title}
			if h.Role != "" {
				lines = append(lines, "role: "+h.Role)
			}
			if h.Timestamp != "" {
				lines = append(lines, "time: "+h.Timestamp)
			}
			lines = append(lines, "snippet: "+compactOneLine(h.Snippet, 150))
			return strings.Join(lines, "\n")
		},
		Hint: func(n int) string {
			q := ""
			if p != nil && p.filter != nil {
				q = strings.TrimSpace(p.filter.Value())
			}
			if len([]rune(q)) >= 2 && s.searchInflight[q] {
				return s.trUI("searching… · esc close")
			}
			if n == 0 {
				return s.trUI("no matches · esc close")
			}
			return fmt.Sprintf("%d matches \u00b7 enter open session \u00b7 esc close", n)
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.openSearchHit(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Open session" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.openSearchHit(pl, item)
					}
				},
			},
		},
		OnClose: func() {
			s.searchPanel = nil
			s.searchCache = nil
			s.searchInflight = nil
		},
	})
	s.searchPanel = p
	if query != "" && p != nil && p.filter != nil {
		p.filter.SetValue(query)
		p.refresh(true)
	}
}

func (s *Shell) openSearchHit(pl *listPanelState, item widgets.SelectItem) {
	if !strings.HasPrefix(item.ID, "hit:") {
		return
	}
	var n int
	if _, err := fmt.Sscanf(item.ID, "hit:%d", &n); err != nil {
		return
	}
	q := strings.TrimSpace(pl.filter.Value())
	hits := s.searchCache[q]
	if n < 0 || n >= len(hits) {
		return
	}
	hit := hits[n]
	pl.close()
	if hit.SessionID == s.activeSess {
		s.SetStatus("Already in " + hit.Title)
		return
	}
	s.SelectSession(hit.SessionID)
	if s.activeSess == hit.SessionID {
		s.toast("Opened "+hit.Title, s.theme.Success)
	}
}

package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// toggleBookmarkLatest bookmarks or unbookmarks the newest assistant response.
// It is the keyboard/slash entry point for the bookmark list.
func (s *Shell) toggleBookmarkLatest() {
	s.bookmarkLatest("")
}

// bookmarkLatest bookmarks the newest assistant response. A non-empty note is
// saved as a user annotation and forces the bookmark on.
func (s *Shell) bookmarkLatest(note string) {
	note = strings.TrimSpace(note)
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind != EntryAssistant || strings.TrimSpace(e.Text) == "" {
			continue
		}
		if note != "" {
			e.Bookmarked = true
			e.BookmarkNote = note
			s.list.Refresh(i)
			s.toast(s.trUI("Bookmarked response"), s.theme.Accent)
			return
		}
		e.Bookmarked = !e.Bookmarked
		if !e.Bookmarked {
			e.BookmarkNote = ""
		}
		s.list.Refresh(i)
		if e.Bookmarked {
			s.toast(s.trUI("Bookmarked response"), s.theme.Accent)
		} else {
			s.toast(s.trUI("Bookmark removed"), s.theme.Muted)
		}
		return
	}
	s.toast(s.trUI("No assistant response to bookmark"), s.theme.Warning)
}

// jumpToEntry scrolls the transcript so the requested entry is visible.
func (s *Shell) jumpToEntry(index int) {
	if index < 0 || index >= len(s.entries) || s.list == nil {
		return
	}
	s.list.ScrollToIndex(index)
	s.list.Refresh(index)
	s.updateTranscriptVisibility()
	s.app.RequestRender()
}

// OpenBookmarks shows the bookmarked assistant responses and jumps back to the
// selected entry.
func (s *Shell) OpenBookmarks() {
	if s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	type bookmark struct {
		index int
		entry *Entry
	}
	bookmarks := make([]bookmark, 0, 4)
	for i, e := range s.entries {
		if e.Bookmarked {
			bookmarks = append(bookmarks, bookmark{index: i, entry: e})
		}
	}
	if len(bookmarks) == 0 {
		s.toast(s.trUI("No bookmarks yet"), s.theme.Muted)
		return
	}
	visible := func(query string) []bookmark {
		q := strings.ToLower(strings.TrimSpace(query))
		if q == "" {
			return bookmarks
		}
		out := make([]bookmark, 0, len(bookmarks))
		for _, b := range bookmarks {
			if strings.Contains(strings.ToLower(b.entry.Text), q) {
				out = append(out, b)
			}
		}
		return out
	}
	var panel *listPanelState
	panel = s.openListPanel(listPanelConfig{
		ID:          "bookmarks",
		Title:       "Bookmarks",
		ListTitle:   "Saved responses",
		Placeholder: "Filter bookmarks…",
		Width:       92,
		Items: func(query string) []widgets.SelectItem {
			items := make([]widgets.SelectItem, 0, len(bookmarks))
			for _, b := range visible(query) {
				label := strings.TrimSpace(b.entry.BookmarkNote)
				if label == "" {
					label = strings.ReplaceAll(strings.TrimSpace(b.entry.Text), "\n", " ")
				}
				if label == "" {
					label = "Assistant response"
				}
				items = append(items, widgets.SelectItem{
					ID:          fmt.Sprintf("bookmark-%d", b.index),
					Label:       label,
					Description: fmt.Sprintf("Entry %d", b.index+1),
					Data:        b.index,
				})
			}
			return items
		},
		Detail: func(p *listPanelState, index int) string {
			recs := visible(p.filter.Value())
			if index < 0 || index >= len(recs) {
				return ""
			}
			if note := strings.TrimSpace(recs[index].entry.BookmarkNote); note != "" {
				return s.trUI("Note") + ": " + note + "\n\n" + recs[index].entry.Text
			}
			return recs[index].entry.Text
		},
		Hint: func(count int) string {
			if count == 0 {
				return s.trUI("No matching bookmarks · esc close")
			}
			return fmt.Sprintf("%d bookmarks · enter jump · esc close", count)
		},
		OnSelect: func(p *listPanelState, item widgets.SelectItem, index int) {
			if idx, ok := item.Data.(int); ok {
				s.jumpToEntry(idx)
			}
			if panel != nil && panel.dlg != nil {
				panel.dlg.Close()
			}
		},
	})
}

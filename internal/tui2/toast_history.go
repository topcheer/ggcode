package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

const toastHistoryLimit = 50

// toastRecord is one transient notification kept for the history panel.
type toastRecord struct {
	Message string
	Fg      core.Color
	At      time.Time
}

// recordToast appends a toast to the in-memory history, newest last.
func (s *Shell) recordToast(msg string, fg core.Color) {
	if s == nil || msg == "" {
		return
	}
	s.toastMu.Lock()
	s.toastHistory = append(s.toastHistory, toastRecord{Message: msg, Fg: fg, At: time.Now()})
	if len(s.toastHistory) > toastHistoryLimit {
		s.toastHistory = append([]toastRecord(nil), s.toastHistory[len(s.toastHistory)-toastHistoryLimit:]...)
	}
	s.toastMu.Unlock()
}

// toastHistorySnapshot returns a newest-first copy of the toast history.
func (s *Shell) toastHistorySnapshot() []toastRecord {
	s.toastMu.Lock()
	defer s.toastMu.Unlock()
	out := make([]toastRecord, len(s.toastHistory))
	copy(out, s.toastHistory)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func filterToastRecords(records []toastRecord, query string) []toastRecord {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return records
	}
	out := make([]toastRecord, 0, len(records))
	for _, r := range records {
		if strings.Contains(strings.ToLower(r.Message), q) {
			out = append(out, r)
		}
	}
	return out
}

// OpenToastHistory shows the recent transient notifications that would
// otherwise disappear after a few seconds.
func (s *Shell) OpenToastHistory() {
	if s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	history := s.toastHistorySnapshot()
	visible := func(query string) []toastRecord {
		return filterToastRecords(history, query)
	}
	s.toastPanel = s.openListPanel(listPanelConfig{
		ID:          "toast-history",
		Title:       "Notification history",
		ListTitle:   "Recent notifications",
		Placeholder: "Filter notifications…",
		Width:       92,
		Items: func(query string) []widgets.SelectItem {
			recs := visible(query)
			items := make([]widgets.SelectItem, 0, len(recs))
			for i, r := range recs {
				items = append(items, widgets.SelectItem{
					ID:          fmt.Sprintf("toast-%d", i),
					Label:       r.Message,
					Description: r.At.Format("15:04:05"),
				})
			}
			return items
		},
		Detail: func(p *listPanelState, index int) string {
			recs := visible(p.filter.Value())
			if index < 0 || index >= len(recs) {
				return ""
			}
			r := recs[index]
			return r.Message + "\n\n" + r.At.Format("2006-01-02 15:04:05")
		},
		Hint: func(count int) string {
			if count == 0 {
				return s.trUI("No notifications yet · esc close")
			}
			return fmt.Sprintf("%d notifications · enter copy · esc close", count)
		},
		OnSelect: func(p *listPanelState, item widgets.SelectItem, index int) {
			if s.app.CopyText(item.Label) {
				s.SetStatus("Copied notification")
			}
		},
		OnClose: func() { s.toastPanel = nil },
	})
}

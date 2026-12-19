package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSessionSearchPanelAsyncFilterAndOpen(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var queries []string
	selected := ""
	opts := Options{
		App: app, SessionName: "Current", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Current", Detail: "demo · now"},
			{ID: "s2", Title: "Old deploy session", Detail: "demo · 1h ago"},
		},
		ActiveSessionID: "s1",
		OnSessionSelect: func(id string) error {
			mu.Lock()
			selected = id
			mu.Unlock()
			return nil
		},
		SessionSearch: func(query string, limit int) []SessionSearchHit {
			mu.Lock()
			queries = append(queries, query)
			mu.Unlock()
			if strings.Contains(query, "needle") {
				return []SessionSearchHit{
					{SessionID: "s2", Title: "Old deploy session", Role: "assistant", Snippet: "found needle in deploy logs", Timestamp: "2026-12-01 10:00"},
					{SessionID: "s2", Title: "Old deploy session", Role: "user", Snippet: "please look for needle", Timestamp: "2026-12-01 09:59"},
				}
			}
			if strings.Contains(query, "logs") {
				return []SessionSearchHit{
					{SessionID: "s2", Title: "Old deploy session", Role: "assistant", Snippet: "deploy logs attached", Timestamp: "2026-12-01 10:01"},
				}
			}
			return nil
		},
	}
	sh := New(opts)
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/search needle")
	waitText(t, app, sim, "Search sessions")
	waitText(t, app, sim, "Old deploy session · assistant")
	waitText(t, app, sim, "found needle in deploy logs")
	// The panel starts with the inline query prefilled.
	waitForUI(t, app, "query prefilled", func() bool {
		return sh.searchPanel != nil && sh.searchPanel.filter.Value() == "needle"
	})

	// Refine the query inside the panel and wait for the async second search.
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	sim.InjectKeyBytes([]byte("logs"))
	waitText(t, app, sim, "deploy logs attached")
	waitForUI(t, app, "second query cached", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(queries) >= 2
	})

	// Enter opens the matching session.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "session opened from search", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return selected == "s2" && sh.searchPanel == nil
	})
}

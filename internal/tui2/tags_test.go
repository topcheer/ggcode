package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSessionTagsSlashAndSidebar(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var calls []string
	tags := []string{"existing"}
	sh := New(Options{
		App: app, SessionName: "Tagged", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Tagged", Detail: "demo · now", UpdatedAt: time.Now(), Tags: append([]string(nil), tags...)},
			{ID: "s2", Title: "Other", Detail: "demo · 1h ago", UpdatedAt: time.Now(), Tags: []string{"archive"}},
		},
		ActiveSessionID: "s1",
		OnSessionTags: func(id string, add, remove []string) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, fmt.Sprintf("%s +%v -%v", id, add, remove))
			cur := append([]string(nil), tags...)
			cur = append(cur, add...)
			for _, r := range remove {
				kept := cur[:0]
				for _, t := range cur {
					if !strings.EqualFold(t, r) {
						kept = append(kept, t)
					}
				}
				cur = kept
			}
			tags = normalizeSessionTags(cur)
			return append([]string(nil), tags...), nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	waitText(t, app, sim, "#existing")

	typeAndEnter(sim, "/tag urgent backend")
	waitText(t, app, sim, "#existing #urgent #b")
	waitForUI(t, app, "tag callback", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 1 || calls[0] != "s1 +[urgent backend] -[]" {
			return false
		}
		sess := sh.activeSession()
		if strings.Join(sess.Tags, ",") != "existing,urgent,backend" {
			return false
		}
		return strings.Contains(sh.entries[len(sh.entries)-1].Text, "Session tags: existing, urgent, backend")
	})

	typeAndEnter(sim, "/untag urgent")
	waitForUI(t, app, "untag callback", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 2 || calls[1] != "s1 +[] -[urgent]" {
			return false
		}
		sess := sh.activeSession()
		if strings.Join(sess.Tags, ",") != "existing,backend" {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return strings.Contains(last.Text, "Session tags: existing, backend")
	})

	typeAndEnter(sim, "/tags")
	waitForUI(t, app, "show tags", func() bool {
		last := sh.entries[len(sh.entries)-1]
		return strings.Contains(last.Text, "Session tags: existing, backend")
	})

	// Session picker filters by tags and shows them in details.
	typeAndEnter(sim, "/sessions")
	waitText(t, app, sim, "Sessions (2)")
	sim.InjectKeyBytes([]byte("archive"))
	waitForUI(t, app, "filter sessions by tag", func() bool {
		return sh.sessionsPanel != nil && len(sh.sessionsPanel.sel.Items) == 1
	})
	waitText(t, app, sim, "Other")
	waitText(t, app, sim, "tags: archive")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "sessions closed", func() bool { return sh.sessionsPanel == nil })
}

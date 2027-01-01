package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

// seatIDSnapshot is roomTestSnapshot with alpha known by its seat id (the LAN
// identity every surface shows, owner ruling 2027-01-01): the host names the
// agent by it and clears the role the view would append (the id is its
// nick_role already).
func seatIDSnapshot() RoomSnapshot {
	snap := roomTestSnapshot()
	for i := range snap.Agents {
		if snap.Agents[i].Name == "alpha" {
			snap.Agents[i].Name, snap.Agents[i].Role = "DapperPanda_developer_agent", ""
		}
	}
	for i := range snap.Messages {
		if snap.Messages[i].From == "alpha" {
			snap.Messages[i].From = "DapperPanda_developer_agent"
		}
	}
	return snap
}

// TestRoomViewShowsSeatIDs: the stream's speaker labels and the AGENTS blocks
// render a seat by its id as the host names it - no roster role appended -
// and the callbacks hand the id back for the host to resolve. The roster name
// never shows.
func TestRoomViewShowsSeatIDs(t *testing.T) {
	v, app, sim, cb := newRoomView(t, seatIDSnapshot())
	text := waitText(t, app, sim, "AGENTS")
	flat := strings.ReplaceAll(text, " ", "")
	roomWantAll(t, flat,
		// Stream: the speaker label is the whole id, no "_dev" role tail.
		"DapperPanda_developer_agent  onit,runninggotestnow",
		// The AGENTS block names the seat by its id (the block yields the tail
		// to the badge).
		"●0:12  DapperPanda_developer_age",
		// The host, the human and a roster-named agent read as before.
		"room_host  welcometotheroom", "human  @alphapleasecheckthebuild", "beta_dev  @humancanyoureviewmyPR?",
	)
	if strings.Contains(flat, "alpha_dev") {
		t.Fatalf("the roster name must not show as a speaker (the human's @alpha mention and the workspace dir stay as they are):\n%s", text)
	}
	// Selection and the callbacks carry the id the host resolves.
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab focuses the agents list", func() bool { return app.Focused() == v.agents })
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "▼ moves to the seat", func() bool { return v.SelectedAgent() == "DapperPanda_developer_agent" })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "enter opens the seat by its id", func() bool { return cb.has("open", "DapperPanda_developer_agent") })
}

// TestRoomViewMentionCompletesSeatIDs: the @mention completion offers the ids
// the AGENTS list shows, so what the human types is what the Room resolves.
func TestRoomViewMentionCompletesSeatIDs(t *testing.T) {
	v, app, sim, _ := newRoomView(t, seatIDSnapshot())
	value := func() string {
		done := make(chan string, 1)
		app.Post(func() { done <- v.composer.Value() })
		return <-done
	}
	waitValue := func(step, want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if got := value(); got == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: composer = %q, want %q", step, value(), want)
	}
	uiEval(t, app, func() bool { v.Focus(); return true })
	sim.InjectKeyBytes([]byte("@dapper"))
	waitValue("typed", "@dapper")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("Tab", "@DapperPanda_developer_agent")
}

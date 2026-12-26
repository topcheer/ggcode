package swarm

import "testing"

// Text streamed in the last batch interval before a shutdown must not reach
// the UI after the shutdown event (#6334): every consumer reads a
// teammate_text as "working", so a shut-down or removed teammate would come
// back as a ghost. Only live teammates may still speak.
func TestFlushStreamBatchDropsShutDownTeammates(t *testing.T) {
	m := newTestManager()
	snap := m.CreateTeam("t", "leader")
	m.mu.Lock()
	team := m.teams[snap.ID]
	m.mu.Unlock()
	team.mu.Lock()
	team.Teammates["tm-live"] = &Teammate{ID: "tm-live", Status: TeammateIdle}
	team.Teammates["tm-down"] = &Teammate{ID: "tm-down", Status: TeammateShuttingDown}
	team.mu.Unlock()

	var got []Event
	m.SetOnUpdate(func(ev Event) { got = append(got, ev) })
	m.emit(Event{Type: "teammate_text", TeamID: snap.ID, TeammateID: "tm-live", Result: "live"})
	m.emit(Event{Type: "teammate_text", TeamID: snap.ID, TeammateID: "tm-down", Result: "late"})
	m.emit(Event{Type: "teammate_reasoning", TeamID: snap.ID, TeammateID: "tm-down", Result: "late r"})
	m.emit(Event{Type: "teammate_text", TeammateID: "tm-gone", Result: "late"})
	m.FlushStreamBatch()
	if len(got) != 1 || got[0].TeammateID != "tm-live" || got[0].Result != "live" {
		t.Fatalf("flush delivered %+v, want only the live teammate's text", got)
	}

	// Buffers dropped when a teammate is removed never flush.
	m.emit(Event{Type: "teammate_text", TeammateID: "tm-live", Result: "buffered"})
	m.dropStreamBuffers("tm-live")
	m.FlushStreamBatch()
	if len(got) != 1 {
		t.Fatalf("dropped buffers flushed: %+v", got[1:])
	}
}

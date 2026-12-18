package main

import (
	"fmt"
	"testing"
)

func cappedEventIDs(n int) []roomEvent {
	evs := make([]roomEvent, n)
	for i := range evs {
		evs[i] = roomEvent{sessionID: "sess-1", eventID: fmt.Sprintf("ev-%06d", i), typ: "encrypted", eventHash: fmt.Sprintf("h%d", i)}
	}
	return evs
}

// The room history is the relay's replay buffer for disconnected clients.
// It used to grow for the whole life of a share session; it is now a
// bounded suffix of the newest maxRoomHistoryEvents.
func TestRoomHistoryCapped(t *testing.T) {
	r := newRoom("token-cap")
	for _, ev := range cappedEventIDs(maxRoomHistoryEvents + 500) {
		r.appendEvent(ev)
	}
	if len(r.history) != maxRoomHistoryEvents {
		t.Fatalf("history len = %d, want cap %d", len(r.history), maxRoomHistoryEvents)
	}
	if first := r.history[0].eventID; first != fmt.Sprintf("ev-%06d", 500) {
		t.Fatalf("oldest retained event = %s, want ev-000500 (the oldest are dropped)", first)
	}
	if last := r.history[len(r.history)-1].eventID; last != fmt.Sprintf("ev-%06d", maxRoomHistoryEvents+499) {
		t.Fatalf("newest event = %s, want the last appended", last)
	}

	// The dedup window (last 50) still works inside the retained suffix.
	if r.appendEvent(r.history[len(r.history)-1]) {
		t.Fatal("re-appending the newest event must be a dedup, not a new entry")
	}
	if len(r.history) != maxRoomHistoryEvents {
		t.Fatalf("history len after dedup = %d, want %d", len(r.history), maxRoomHistoryEvents)
	}

	// A cursor the relay no longer holds yields the whole retained suffix,
	// the same as a cursor it never knew.
	if got := r.eventsAfter("ev-000000"); len(got) != maxRoomHistoryEvents {
		t.Fatalf("eventsAfter(dropped cursor) = %d events, want the whole suffix", len(got))
	}
	if got := r.eventsAfter("ev-001200"); len(got) != 299 || got[0].eventID != "ev-001201" {
		t.Fatalf("eventsAfter(retained cursor) = %d events starting at %s, want 299 from ev-001201", len(got), got[0].eventID)
	}

	// The projection hash covers exactly the retained suffix.
	if h := r.projectionHashLocked(len(r.history)); h == "" {
		t.Fatal("projection hash of a full capped window must not be empty")
	}
}

func TestRoomHydrateTrimsToCap(t *testing.T) {
	r := newRoom("token-hydrate")
	hydrated, n := r.hydrateLocked(persistedRoomState{sessionID: "sess-1", history: cappedEventIDs(maxRoomHistoryEvents + 1)})
	if !hydrated || n != maxRoomHistoryEvents {
		t.Fatalf("hydrate = (%t, %d), want (true, %d)", hydrated, n, maxRoomHistoryEvents)
	}
	if r.history[0].eventID != "ev-000001" {
		t.Fatalf("hydrated oldest = %s, want ev-000001", r.history[0].eventID)
	}
}

// A relay restart must not restore an unbounded event log from SQLite only
// to trim it in memory afterwards.
func TestRelayStoreLoadRoomNewestOnly(t *testing.T) {
	store := newStoreForTest(t)
	token := "token-1234567890abcdef"
	for i := 0; i < maxRoomHistoryEvents+300; i++ {
		persistTestEvent(t, store, token, "sess-1", fmt.Sprintf("ev-%07d", i))
	}
	state, err := store.loadRoom(token)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.history) != maxRoomHistoryEvents {
		t.Fatalf("restored history len = %d, want %d", len(state.history), maxRoomHistoryEvents)
	}
	if state.history[0].eventID != fmt.Sprintf("ev-%07d", 300) || state.history[len(state.history)-1].eventID != fmt.Sprintf("ev-%07d", maxRoomHistoryEvents+299) {
		t.Fatalf("restored window = [%s..%s], want the newest %d in ascending order", state.history[0].eventID, state.history[len(state.history)-1].eventID, maxRoomHistoryEvents)
	}
}

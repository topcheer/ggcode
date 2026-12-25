//go:build !integration

package tunnel

import (
	"encoding/json"
	"testing"
	"time"
)

func cappedRelayEvents() []GatewayMessage {
	return []GatewayMessage{
		{SessionID: "sess-local", EventID: "ev-000000001", Type: EventSessionInfo, Data: mustMarshalJSON(SessionInfoData{Workspace: "/tmp/project", Version: "dev"})},
		{SessionID: "sess-local", EventID: "ev-000000002", Type: EventText, StreamID: "msg-1", Data: mustMarshalJSON(TextData{ID: "msg-1", Chunk: "partial"})},
		{SessionID: "sess-local", EventID: "ev-000000003", Type: EventTextDone, StreamID: "msg-1", Data: mustMarshalJSON(TextData{ID: "msg-1", Done: true})},
		{SessionID: "sess-local", EventID: "ev-000000004", Type: EventStatus, Data: mustMarshalJSON(StatusData{Status: "ready"})},
		{SessionID: "sess-local", EventID: "ev-000000005", Type: EventActivity, Data: mustMarshalJSON(ActivityData{Activity: "idle"})},
	}
}

func TestProjectionHashSuffixMatchesPrefixOfRelayBuffer(t *testing.T) {
	events := cappedRelayEvents()
	// The relay hashes exactly the events it holds, so its capped buffer
	// (the newest 3) must hash like our suffix of 3 and like a prefix of
	// the relay's own buffer.
	if ProjectionHashSuffix(events, 3) != ProjectionHashPrefix(events[2:], 3) {
		t.Fatal("suffix hash must equal the relay's prefix hash over the same events")
	}
	if ProjectionHashSuffix(events, 0) != "" || ProjectionHashSuffix(events, 99) != ProjectionHash(events) {
		t.Fatal("suffix of 0 is empty; suffix >= len is the full projection hash")
	}
	if ProjectionHashSuffix(events, 3) == ProjectionHashPrefix(events, 3) {
		t.Fatal("suffix and prefix of a 5-event history must differ")
	}
}

func TestRelayHoldsNewestSuffix(t *testing.T) {
	events := cappedRelayEvents()
	base := RelayConnectedState{HistoryCount: 3, LastEventID: "ev-000000005", ProjectionHash: ProjectionHashSuffix(events, 3)}
	if !relayHoldsNewestSuffix(base, events) {
		t.Fatal("relay holding our newest 3 events must be recognised as a suffix")
	}
	for name, info := range map[string]RelayConnectedState{
		"count equals ours":  {HistoryCount: 5, LastEventID: "ev-000000005", ProjectionHash: ProjectionHash(events)},
		"count zero":         {HistoryCount: 0, LastEventID: "", ProjectionHash: ""},
		"last event differs": {HistoryCount: 3, LastEventID: "ev-000000004", ProjectionHash: ProjectionHashSuffix(events, 3)},
		"prefix, not suffix": {HistoryCount: 3, LastEventID: "ev-000000005", ProjectionHash: ProjectionHashPrefix(events, 3)},
		"no hash":            {HistoryCount: 3, LastEventID: "ev-000000005", ProjectionHash: ""},
	} {
		if relayHoldsNewestSuffix(info, events) {
			t.Errorf("%s: must not be trusted as a suffix", name)
		}
	}
	if relayHoldsNewestSuffix(base, nil) {
		t.Error("no local events: nothing to match")
	}
}

// A relay that capped its room buffer reports fewer events than the desktop
// holds. That is not divergence: the plan must be trusted (incremental
// active_session, no replay), not reset (replace_history plus a full
// re-upload) on every reconnect of a long session.
func TestBrokerHandleRelayConnectedTrustsCappedRelayHistory(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	live := mustTestRelayClient("wss://test.local")
	defer live.Close()
	b.session.client = live
	b.sessionID = "sess-local"
	events := cappedRelayEvents()
	b.SetReplayProvider(func() []GatewayMessage { return events })
	b.SetSnapshotProvider(func() BrokerSnapshot {
		return BrokerSnapshot{SessionInfo: SessionInfoData{Workspace: "/tmp/project", Version: "dev"}}
	})

	b.handleRelayConnected(RelayConnectedState{
		Role:           "server",
		SessionID:      "sess-local",
		AuthorityEpoch: b.AuthorityEpoch(),
		HistoryCount:   3,
		LastEventID:    "ev-000000005",
		ProjectionHash: ProjectionHashSuffix(events, 3),
	})
	time.Sleep(50 * time.Millisecond)

	select {
	case raw := <-live.sendCh:
		var msg struct {
			Type       string `json:"type"`
			ResumeMode string `json:"resume_mode"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.ResumeMode == ActiveSessionModeReplaceHistory {
			t.Fatalf("capped relay history must not trigger replace_history: %+v", msg)
		}
	default:
		t.Fatal("expected active_session to be sent to relay")
	}
	if msgs := d.drain(); len(msgs) != 0 {
		t.Fatalf("capped relay history needs no replay, got %+v", msgs)
	}
}

// Contrast: a relay history that is neither a prefix nor a suffix of ours
// is real divergence and still resets.
func TestBrokerHandleRelayConnectedStillResetsOnDivergentHistory(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	live := mustTestRelayClient("wss://test.local")
	defer live.Close()
	b.session.client = live
	b.sessionID = "sess-local"
	events := cappedRelayEvents()
	b.SetReplayProvider(func() []GatewayMessage { return events })
	b.SetSnapshotProvider(func() BrokerSnapshot {
		return BrokerSnapshot{SessionInfo: SessionInfoData{Workspace: "/tmp/project", Version: "dev"}}
	})

	b.handleRelayConnected(RelayConnectedState{
		Role:           "server",
		SessionID:      "sess-local",
		AuthorityEpoch: b.AuthorityEpoch(),
		HistoryCount:   3,
		LastEventID:    "ev-000000005",
		ProjectionHash: "not-our-history",
	})
	time.Sleep(50 * time.Millisecond)

	select {
	case raw := <-live.sendCh:
		var msg struct {
			ResumeMode string `json:"resume_mode"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.ResumeMode != ActiveSessionModeReplaceHistory {
			t.Fatalf("divergent relay history must reset with replace_history, got %+v", msg)
		}
	default:
		t.Fatal("expected active_session to be sent to relay")
	}
	if msgs := d.drain(); len(msgs) == 0 {
		t.Fatal("divergent relay history must replay our events")
	}
}

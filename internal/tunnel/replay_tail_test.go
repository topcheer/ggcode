//go:build !integration

package tunnel

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func syntheticReplayEvents(n int, chunk string) []GatewayMessage {
	events := make([]GatewayMessage, n)
	for i := range events {
		events[i] = GatewayMessage{
			SessionID: "sess-local",
			EventID:   fmt.Sprintf("ev-%09d", i+1),
			Type:      EventText,
			StreamID:  "msg-1",
			Data:      mustMarshalJSON(TextData{ID: "msg-1", Chunk: chunk}),
		}
	}
	return events
}

func replayedEvents(msgs []GatewayMessage) []GatewayMessage {
	var out []GatewayMessage
	for _, msg := range msgs {
		if strings.HasPrefix(msg.EventID, "ev-") {
			out = append(out, msg)
		}
	}
	return out
}

func replayEventBytes(events []GatewayMessage) int {
	total := 0
	for _, msg := range events {
		total += gatewayMessageSize(msg)
	}
	return total
}

// waitReplayDone drains the outbound queue until the join replay finishes.
func waitReplayDone(t *testing.T, d *drainHelper) []GatewayMessage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var all []GatewayMessage
	for time.Now().Before(deadline) {
		all = append(all, d.drain()...)
		for _, msg := range all {
			if msg.Type == EventReplayDone {
				return all
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for replay_done; got %d messages", len(all))
	return nil
}

func TestReplayTailKeepsNewestEventsWithinBound(t *testing.T) {
	events := syntheticReplayEvents(500, "chunk")

	tail := replayTail(events, 200, 1<<20)
	if len(tail) != 200 {
		t.Fatalf("kept %d events, want 200", len(tail))
	}
	if tail[0].EventID != "ev-000000301" || tail[len(tail)-1].EventID != "ev-000000500" {
		t.Fatalf("tail is not the newest 200 in order: first=%s last=%s", tail[0].EventID, tail[len(tail)-1].EventID)
	}

	if all := replayTail(events, 0, 0); len(all) != 500 {
		t.Fatalf("unbounded replayTail kept %d events, want all 500", len(all))
	}
	if none := replayTail(nil, 200, 1<<20); len(none) != 0 {
		t.Fatalf("replayTail(nil) = %d events, want none", len(none))
	}
}

func TestReplayTailStopsAtByteBudget(t *testing.T) {
	events := syntheticReplayEvents(100, strings.Repeat("x", 2000))
	const budget = 20 * 1024

	tail := replayTail(events, 1000, budget)
	if len(tail) == 0 || len(tail) == len(events) {
		t.Fatalf("byte budget did not trim the replay: kept %d of %d", len(tail), len(events))
	}
	if got := replayEventBytes(tail); got > budget {
		t.Fatalf("kept %d bytes, budget %d", got, budget)
	}
	nextOlder := events[len(events)-len(tail)-1]
	if got := replayEventBytes(tail) + gatewayMessageSize(nextOlder); got <= budget {
		t.Fatalf("tail is not tight: the next older event (%d bytes) would still fit under %d", got, budget)
	}
	if tail[len(tail)-1].EventID != events[len(events)-1].EventID {
		t.Fatalf("tail does not end at the newest event: %s", tail[len(tail)-1].EventID)
	}
}

func TestReplayTailKeepsOversizedNewestEventAlone(t *testing.T) {
	events := syntheticReplayEvents(3, "small")
	events[2].Data = mustMarshalJSON(TextData{ID: "msg-1", Chunk: strings.Repeat("y", 4096)})

	tail := replayTail(events, 10, 1024)
	if len(tail) != 1 || tail[0].EventID != "ev-000000003" {
		t.Fatalf("oversized newest event must be delivered alone, got %d events", len(tail))
	}
}

func TestReplayTailStripsToolBlobs(t *testing.T) {
	long := strings.Repeat("a", 1000)
	events := []GatewayMessage{
		{SessionID: "sess-local", EventID: "ev-000000001", Type: EventToolCall, StreamID: "msg-1", Data: mustMarshalJSON(ToolCallData{ToolID: "t1", ToolName: "read_file", DisplayName: "Read", Args: long, Detail: long})},
		{SessionID: "sess-local", EventID: "ev-000000002", Type: EventToolResult, StreamID: "msg-1", Data: mustMarshalJSON(ToolResultData{ToolID: "t1", ToolName: "read_file", Result: strings.Repeat("r", 10*1024), Summary: "read ok", Payload: strings.Repeat("p", 2048), PayloadMode: "text"})},
		{SessionID: "sess-local", EventID: "ev-000000003", Type: EventSubagentToolCall, StreamID: "msg-1", Data: mustMarshalJSON(SubagentToolCallData{AgentID: "agent-1", ToolID: "t2", ToolName: "grep", Args: long})},
		{SessionID: "sess-local", EventID: "ev-000000004", Type: EventSubagentToolResult, StreamID: "msg-1", Data: mustMarshalJSON(SubagentToolResultData{AgentID: "agent-1", ToolID: "t2", ToolName: "grep", Result: strings.Repeat("r", 4096)})},
		{SessionID: "sess-local", EventID: "ev-000000005", Type: EventText, StreamID: "msg-1", Data: mustMarshalJSON(TextData{ID: "msg-1", Chunk: long})},
	}

	tail := replayTail(events, 100, 1<<20)
	if len(tail) != len(events) {
		t.Fatalf("kept %d events, want %d", len(tail), len(events))
	}

	var call ToolCallData
	if err := json.Unmarshal(tail[0].Data, &call); err != nil {
		t.Fatal(err)
	}
	if call.ToolID != "t1" || call.ToolName != "read_file" || call.DisplayName != "Read" {
		t.Fatalf("tool_call identity lost: %+v", call)
	}
	if utf8.RuneCountInString(call.Args) != replayToolTextMaxRunes+3 || utf8.RuneCountInString(call.Detail) != replayToolTextMaxRunes+3 {
		t.Fatalf("tool_call args/detail not truncated: args=%d detail=%d", utf8.RuneCountInString(call.Args), utf8.RuneCountInString(call.Detail))
	}

	var result ToolResultData
	if err := json.Unmarshal(tail[1].Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Result != "" || result.Payload != "" || result.PayloadMode != "" {
		t.Fatalf("tool_result body leaked into the replay: result=%d payload=%d mode=%q", len(result.Result), len(result.Payload), result.PayloadMode)
	}
	if result.ToolID != "t1" || result.ToolName != "read_file" || result.Summary != "read ok" {
		t.Fatalf("tool_result identity lost: %+v", result)
	}

	var subCall map[string]json.RawMessage
	if err := json.Unmarshal(tail[2].Data, &subCall); err != nil {
		t.Fatal(err)
	}
	if string(subCall["agent_id"]) != `"agent-1"` || string(subCall["tool_id"]) != `"t2"` {
		t.Fatalf("subagent_tool_call lost its agent/tool identity: %s", tail[2].Data)
	}
	var args string
	if err := json.Unmarshal(subCall["args"], &args); err != nil || utf8.RuneCountInString(args) != replayToolTextMaxRunes+3 {
		t.Fatalf("subagent_tool_call args not truncated: %d runes (%v)", utf8.RuneCountInString(args), err)
	}

	var subResult map[string]json.RawMessage
	if err := json.Unmarshal(tail[3].Data, &subResult); err != nil {
		t.Fatal(err)
	}
	if _, ok := subResult["result"]; ok {
		t.Fatalf("subagent_tool_result body leaked into the replay: %s", tail[3].Data)
	}
	if string(subResult["agent_id"]) != `"agent-1"` {
		t.Fatalf("subagent_tool_result lost its agent identity: %s", tail[3].Data)
	}

	if string(tail[4].Data) != string(events[4].Data) {
		t.Fatalf("a non-tool event was rewritten:\n got %s\nwant %s", tail[4].Data, events[4].Data)
	}

	// The provider's events are the hash inputs and must stay untouched.
	var original ToolResultData
	if err := json.Unmarshal(events[1].Data, &original); err != nil {
		t.Fatal(err)
	}
	if len(original.Result) != 10*1024 || len(original.Payload) != 2048 {
		t.Fatalf("replayTail mutated the provider's events: result=%d payload=%d", len(original.Result), len(original.Payload))
	}
}

func TestBrokerClientJoinReplayIsBounded(t *testing.T) {
	events := syntheticReplayEvents(500, "chunk")
	events[498] = GatewayMessage{
		SessionID: "sess-local",
		EventID:   "ev-000000499",
		Type:      EventToolResult,
		StreamID:  "msg-1",
		Data:      mustMarshalJSON(ToolResultData{ToolID: "tool-1", ToolName: "read_file", Result: strings.Repeat("x", 64*1024)}),
	}

	t.Run("defaults", func(t *testing.T) {
		b, d := newBrokerForTest()
		defer b.Stop()
		b.sessionID = "sess-local"
		b.SetReplayProvider(func() []GatewayMessage { return events })
		b.SetSnapshotProvider(func() BrokerSnapshot {
			return BrokerSnapshot{
				SessionInfo: SessionInfoData{Workspace: "/tmp/project", Version: "dev"},
				Status:      StatusData{Status: StatusIdle},
			}
		})

		b.handleRelayConnected(RelayConnectedState{Role: "client", SessionID: "sess-local", AuthorityEpoch: b.AuthorityEpoch()})
		msgs := waitReplayDone(t, d)
		replayed := replayedEvents(msgs)
		if len(replayed) == 0 {
			t.Fatalf("a client joining an empty room received no replay: %+v", msgs)
		}
		if len(replayed) > DefaultJoinReplayMaxEvents {
			t.Fatalf("join replayed %d events, bound %d", len(replayed), DefaultJoinReplayMaxEvents)
		}
		if got := replayEventBytes(replayed); got > DefaultJoinReplayMaxBytes {
			t.Fatalf("join replayed %d bytes, bound %d", got, DefaultJoinReplayMaxBytes)
		}
		if last := replayed[len(replayed)-1].EventID; last != "ev-000000500" {
			t.Fatalf("join replay ends at %s, want the newest event", last)
		}
		assertNoToolBodies(t, replayed)
	})

	t.Run("custom bounds", func(t *testing.T) {
		b, d := newBrokerForTest()
		defer b.Stop()
		b.sessionID = "sess-local"
		b.SetReplayProvider(func() []GatewayMessage { return events })
		b.SetSnapshotProvider(func() BrokerSnapshot {
			return BrokerSnapshot{SessionInfo: SessionInfoData{Workspace: "/tmp/project"}, Status: StatusData{Status: StatusIdle}}
		})
		const maxEvents, maxBytes = 1000, 16 * 1024
		b.SetJoinReplayBounds(maxEvents, maxBytes)

		b.handleRelayConnected(RelayConnectedState{Role: "client", SessionID: "sess-local", AuthorityEpoch: b.AuthorityEpoch()})
		replayed := replayedEvents(waitReplayDone(t, d))
		if len(replayed) == 0 || len(replayed) >= maxEvents {
			t.Fatalf("byte-bounded join replayed %d events, want between 1 and %d", len(replayed), maxEvents-1)
		}
		if got := replayEventBytes(replayed); got > maxBytes {
			t.Fatalf("join replayed %d bytes, bound %d", got, maxBytes)
		}
		assertNoToolBodies(t, replayed)
	})
}

func assertNoToolBodies(t *testing.T, replayed []GatewayMessage) {
	t.Helper()
	sawToolResult := false
	for _, msg := range replayed {
		if msg.Type != EventToolResult && msg.Type != EventSubagentToolResult {
			continue
		}
		sawToolResult = true
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(msg.Data, &fields); err != nil {
			t.Fatalf("%s data is not an object: %v", msg.Type, err)
		}
		if _, ok := fields["result"]; ok {
			t.Fatalf("%s event %s carries a result body in the join replay", msg.Type, msg.EventID)
		}
		if _, ok := fields["payload"]; ok {
			t.Fatalf("%s event %s carries a payload in the join replay", msg.Type, msg.EventID)
		}
	}
	if !sawToolResult {
		t.Fatalf("the bounded join replay dropped every tool_result instead of stripping it")
	}
}

func TestBrokerTrustedReconnectIgnoresJoinBounds(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	b.sessionID = "sess-local"
	b.clientProjectionSeeded.Store(true)
	events := syntheticReplayEvents(300, "chunk")
	b.SetReplayProvider(func() []GatewayMessage { return events })
	b.SetJoinReplayBounds(5, 100)

	b.handleRelayConnected(RelayConnectedState{
		Role:           "client",
		SessionID:      "sess-local",
		AuthorityEpoch: b.AuthorityEpoch(),
		HistoryCount:   len(events),
		LastEventID:    events[len(events)-1].EventID,
		ProjectionHash: ProjectionHash(events),
	})
	time.Sleep(50 * time.Millisecond)
	if msgs := d.drain(); len(msgs) != 0 {
		t.Fatalf("a trusted reconnect must not be reseeded by the join bounds, got %d messages", len(msgs))
	}

	b.PushSystemMessage("still here")
	time.Sleep(50 * time.Millisecond)
	msgs := d.drain()
	if len(msgs) != 1 || msgs[0].EventID != "ev-000000301" {
		t.Fatalf("expected the live event to continue the relay history, got %+v", msgs)
	}
}

// hasType reports whether msgs carries a frame of the given type.
func hasType(msgs []GatewayMessage, typ string) bool {
	for _, m := range msgs {
		if m.Type == typ {
			return true
		}
	}
	return false
}

// D7 (D4 M14 pin gap, PR #6233 review rounds 1-2): a trusted plan's suffix is
// empty, so the diverted trusted path replays nothing - and with a snapshot
// provider set the generic path would otherwise emit snapshot_reset plus a
// snapshot. Two arms, both with a provider whose snapshot has history:
//
//   - seeded trusted reconnect: the short-circuit before the replay goroutine
//     emits no frame at all (no session_info / active_session / replay_done),
//     and a live event then continues the relay history;
//   - unseeded fresh join whose relay history is complete: the in-goroutine
//     trusted branch sends replay_done and seeds the projection, without
//     snapshot_reset and without the snapshot.
func TestBrokerTrustedReconnectSendsReplayDoneWithoutSnapshotReset(t *testing.T) {
	provider := func() BrokerSnapshot {
		return BrokerSnapshot{
			SessionInfo: SessionInfoData{Workspace: "/tmp/project", Version: "dev"},
			History:     []HistoryEntry{{Role: "user", Content: "hello from the snapshot"}},
		}
	}
	trustedConnect := func(b *Broker, events []GatewayMessage) {
		b.handleRelayConnected(RelayConnectedState{
			Role:           "client",
			SessionID:      "sess-local",
			AuthorityEpoch: b.AuthorityEpoch(),
			HistoryCount:   len(events),
			LastEventID:    events[len(events)-1].EventID,
			ProjectionHash: ProjectionHash(events),
		})
	}

	t.Run("seeded trusted reconnect replays nothing", func(t *testing.T) {
		b, d := newBrokerForTest()
		defer b.Stop()
		b.sessionID = "sess-local"
		b.clientProjectionSeeded.Store(true)
		events := syntheticReplayEvents(5, "chunk")
		b.SetReplayProvider(func() []GatewayMessage { return events })
		b.SetSnapshotProvider(provider)

		trustedConnect(b, events)
		b.waitProjectionSync()
		if msgs := d.drain(); len(msgs) != 0 {
			t.Fatalf("a seeded trusted reconnect must emit no frame (no session_info / active_session / snapshot_reset / snapshot / replay_done), got %v", msgTypes(msgs))
		}
		b.PushSystemMessage("still here")
		time.Sleep(50 * time.Millisecond)
		msgs := d.drain()
		if len(msgs) != 1 || msgs[0].EventID != "ev-000000006" {
			t.Fatalf("expected the live event to continue the relay history, got %+v", msgs)
		}
	})

	t.Run("fresh trusted join sends replay_done without a snapshot reset", func(t *testing.T) {
		b, d := newBrokerForTest()
		defer b.Stop()
		b.sessionID = "sess-local"
		events := syntheticReplayEvents(5, "chunk")
		b.SetReplayProvider(func() []GatewayMessage { return events })
		b.SetSnapshotProvider(provider)

		trustedConnect(b, events)
		b.waitProjectionSync()
		msgs := d.drain()
		if !hasType(msgs, EventReplayDone) {
			t.Fatalf("a trusted fresh join must end with replay_done, got %v", msgTypes(msgs))
		}
		if hasType(msgs, EventSnapshotReset) {
			t.Fatalf("a trusted fresh join must not reset the projection, got %v", msgTypes(msgs))
		}
		for _, m := range msgs {
			if strings.Contains(string(m.Data), "hello from the snapshot") {
				t.Fatalf("a trusted fresh join must not send the snapshot, got %s", m.Data)
			}
		}
		if !b.clientProjectionSeeded.Load() {
			t.Fatal("the trusted branch must seed the client projection")
		}
	})
}

func msgTypes(msgs []GatewayMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Type)
	}
	return out
}

package agentruntime

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tunnel"
)

func recordingFrames(mobile *recordingTransport) []tunnel.GatewayMessage {
	mobile.mu.Lock()
	defer mobile.mu.Unlock()
	return append([]tunnel.GatewayMessage(nil), mobile.sent...)
}

func waitRecordingFrames(t *testing.T, mobile *recordingTransport, n int) []tunnel.GatewayMessage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(recordingFrames(mobile)) >= n {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return recordingFrames(mobile)
}

func framesOfType(msgs []tunnel.GatewayMessage, typ string) []tunnel.GatewayMessage {
	var out []tunnel.GatewayMessage
	for _, m := range msgs {
		if m.Type == typ {
			out = append(out, m)
		}
	}
	return out
}

// D4 (S4#43 S4#54): the result mapper empties tool output and maps the final
// result / error text on the result-bearing events, while stream deltas are
// never touched.
func TestPushTunnelSwarmEventMappedBoundsResults(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()
	mobile := &recordingTransport{}
	broker.SetP2PTransport(mobile)
	cur := func() *tunnel.Broker { return broker }
	mapper := func(ev swarm.Event, text string) string {
		if ev.Type == "teammate_tool_result" {
			return ""
		}
		return "bounded:" + text
	}

	PushTunnelSwarmEventMapped(cur, nil, swarm.Event{
		Type: "teammate_tool_result", TeammateID: "tm-1", ToolID: "tc-1", CurrentTool: "bash",
		Result: strings.Repeat("BODY ", 1000),
	}, nil, nil, mapper)
	PushTunnelSwarmEventMapped(cur, nil, swarm.Event{
		Type: "teammate_idle", TeammateID: "tm-1", TeammateName: "researcher", Result: "final result",
	}, nil, nil, mapper)
	PushTunnelSwarmEventMapped(cur, nil, swarm.Event{
		Type: "teammate_error", TeammateID: "tm-2", TeammateName: "writer", Error: errors.New("boom"),
	}, nil, nil, mapper)

	// tool_result, complete (idle), complete (error); reasoning_done is a
	// control frame the transport does not see, and the idle "done" text only
	// flushes deltas buffered earlier, of which there are none here.
	msgs := waitRecordingFrames(t, mobile, 3)
	toolResults := framesOfType(msgs, tunnel.EventSubagentToolResult)
	if len(toolResults) != 1 {
		t.Fatalf("tool_result frames = %d, want 1 (%v)", len(toolResults), mobile.types())
	}
	var tr tunnel.SubagentToolResultData
	if err := json.Unmarshal(toolResults[0].Data, &tr); err != nil {
		t.Fatal(err)
	}
	if tr.ToolID != "tc-1" || tr.Result != "" || tr.Summary != "" || tr.Payload != "" || strings.Contains(string(toolResults[0].Data), "BODY") {
		t.Fatalf("tool result leaked its body: %+v (%s)", tr, toolResults[0].Data)
	}
	completes := framesOfType(msgs, tunnel.EventSubagentComplete)
	if len(completes) != 2 {
		t.Fatalf("complete frames = %d, want 2 (%v)", len(completes), mobile.types())
	}
	wantSummaries := []string{"bounded:final result", "bounded:boom"}
	for i, c := range completes {
		var cd tunnel.SubagentCompleteData
		if err := json.Unmarshal(c.Data, &cd); err != nil {
			t.Fatal(err)
		}
		if cd.Summary != wantSummaries[i] {
			t.Fatalf("complete %d summary = %q, want %q", i, cd.Summary, wantSummaries[i])
		}
	}
	if completes[0].Data == nil || strings.Contains(string(completes[0].Data), "BODY") {
		t.Fatalf("complete frame carries the tool body: %s", completes[0].Data)
	}
}

// D7 (D4 round 2 / round 4 survivor): a teammate that goes idle with no
// Result and no Error pushed an empty completion summary, so desktop hosts
// showed a blank "completed" row - the "mapper fallback" only existed on the
// tui2 side. Four idle events: blank result, real error, real result, and an
// error whose text is empty (the "failed" branch - #6248 review item 3: that
// branch had no pin, so `"failed"` could drift unnoticed).
func TestPushTunnelSwarmEventTeammateIdleSummaryNeverEmpty(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()
	mobile := &recordingTransport{}
	broker.SetP2PTransport(mobile)
	cur := func() *tunnel.Broker { return broker }

	PushTunnelSwarmEvent(cur, nil, swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", TeammateName: "silent", Result: "   "}, nil, nil)
	PushTunnelSwarmEvent(cur, nil, swarm.Event{Type: "teammate_idle", TeammateID: "tm-2", TeammateName: "failed", Error: errors.New("boom")}, nil, nil)
	PushTunnelSwarmEvent(cur, nil, swarm.Event{Type: "teammate_idle", TeammateID: "tm-3", TeammateName: "done", Result: "done"}, nil, nil)
	PushTunnelSwarmEvent(cur, nil, swarm.Event{Type: "teammate_idle", TeammateID: "tm-4", TeammateName: "blank-error", Error: errors.New("")}, nil, nil)

	completes := framesOfType(waitRecordingFrames(t, mobile, 4), tunnel.EventSubagentComplete)
	if len(completes) != 4 {
		t.Fatalf("complete frames = %d, want 4 (%v)", len(completes), mobile.types())
	}
	want := []struct {
		id, summary string
		success     bool
	}{
		{"tm-1", "finished without a final message", true},
		{"tm-2", "boom", false},
		{"tm-3", "done", true},
		{"tm-4", "failed", false},
	}
	for i, c := range completes {
		var cd tunnel.SubagentCompleteData
		if err := json.Unmarshal(c.Data, &cd); err != nil {
			t.Fatal(err)
		}
		if cd.Summary != want[i].summary || cd.Success != want[i].success {
			t.Errorf("complete %d = %+v, want summary %q success=%v", i, cd, want[i].summary, want[i].success)
		}
	}
}

// The legacy entry point (desktop) keeps the verbatim result text.
func TestPushTunnelSwarmEventKeepsVerbatimResults(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()
	mobile := &recordingTransport{}
	broker.SetP2PTransport(mobile)
	cur := func() *tunnel.Broker { return broker }

	PushTunnelSwarmEvent(cur, nil, swarm.Event{
		Type: "teammate_tool_result", TeammateID: "tm-1", ToolID: "tc-1", CurrentTool: "bash", Result: "full body",
	}, nil, nil)
	PushTunnelSwarmEvent(cur, nil, swarm.Event{
		Type: "teammate_idle", TeammateID: "tm-1", TeammateName: "researcher", Result: "full result",
	}, nil, nil)

	msgs := waitRecordingFrames(t, mobile, 2)
	var tr tunnel.SubagentToolResultData
	if err := json.Unmarshal(framesOfType(msgs, tunnel.EventSubagentToolResult)[0].Data, &tr); err != nil {
		t.Fatal(err)
	}
	if tr.Result != "full body" {
		t.Fatalf("tool result = %q, want the verbatim body", tr.Result)
	}
	var cd tunnel.SubagentCompleteData
	if err := json.Unmarshal(framesOfType(msgs, tunnel.EventSubagentComplete)[0].Data, &cd); err != nil {
		t.Fatal(err)
	}
	if cd.Summary != "full result" || !cd.Success {
		t.Fatalf("complete = %+v, want the verbatim result", cd)
	}
}

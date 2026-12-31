package agentruntime

import (
	"encoding/json"
	"testing"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// A tool call reaches the phone as a subagent_tool_call frame carrying the
// display name and detail the host mappers produced, followed by a running
// status frame. (The teammate_idle / tool_result / error branches are pinned
// with assertions in swarm_tunnel_mapped_test.go.)
func TestPushTunnelSwarmEventHandlesToolCall(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()
	mobile := &recordingTransport{}
	broker.SetP2PTransport(mobile)

	PushTunnelSwarmEvent(
		func() *tunnel.Broker { return broker },
		nil,
		swarm.Event{
			Type:        "teammate_tool_call",
			TeammateID:  "tm-1",
			ToolID:      "tool-1",
			CurrentTool: "bash",
			ToolArgs:    "echo hi",
		},
		func(toolName, args string) string { return "Bash" },
		func(toolName, args string) string { return "echo hi" },
	)

	msgs := waitRecordingFrames(t, mobile, 2)
	calls := framesOfType(msgs, tunnel.EventSubagentToolCall)
	if len(calls) != 1 {
		t.Fatalf("tool_call frames = %d, want 1 (%v)", len(calls), mobile.types())
	}
	var call tunnel.SubagentToolCallData
	if err := json.Unmarshal(calls[0].Data, &call); err != nil {
		t.Fatal(err)
	}
	if call.AgentID != "tm-1" || call.ToolID != "tool-1" || call.ToolName != "bash" ||
		call.DisplayName != "Bash" || call.Args != "echo hi" || call.Detail != "echo hi" {
		t.Fatalf("tool_call frame = %+v, want tm-1/tool-1/bash with display name %q and detail %q", call, "Bash", "echo hi")
	}
	statuses := framesOfType(msgs, tunnel.EventSubagentStatus)
	if len(statuses) != 1 {
		t.Fatalf("status frames = %d, want 1 (%v)", len(statuses), mobile.types())
	}
	var st tunnel.SubagentStatusData
	if err := json.Unmarshal(statuses[0].Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.AgentID != "tm-1" || st.Status != tunnel.StatusRunning || st.Message != "bash" {
		t.Fatalf("status frame = %+v, want tm-1 running %q", st, "bash")
	}
}

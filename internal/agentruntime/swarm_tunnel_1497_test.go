package agentruntime

import (
	"encoding/json"
	"testing"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// #1497: a teammate's reasoning must reach the phone. Chunks are buffered per
// message id (sa-<teammate>-reasoning) and flushed as one subagent_reasoning
// frame when the next event closes the reasoning stream - here the idle
// transition, which every result-bearing branch starts with.
func TestSwarmTunnelReasoningForwarded1497(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()
	mobile := &recordingTransport{}
	broker.SetP2PTransport(mobile)
	cur := func() *tunnel.Broker { return broker }

	PushTunnelSwarmEvent(cur, nil, swarm.Event{
		Type:       "teammate_reasoning",
		TeammateID: "tm-1",
		Result:     "thinking hard about the task",
	}, nil, nil)
	PushTunnelSwarmEvent(cur, nil, swarm.Event{
		Type:       "teammate_idle",
		TeammateID: "tm-1",
		Result:     "done",
	}, nil, nil)

	reasoning := framesOfType(waitRecordingFrames(t, mobile, 2), tunnel.EventSubagentReasoning)
	if len(reasoning) != 1 {
		t.Fatalf("reasoning frames = %d, want 1 (%v)", len(reasoning), mobile.types())
	}
	var rd tunnel.SubagentReasoningData
	if err := json.Unmarshal(reasoning[0].Data, &rd); err != nil {
		t.Fatal(err)
	}
	if rd.AgentID != "tm-1" || rd.ID != "sa-tm-1-reasoning" || rd.Chunk != "thinking hard about the task" {
		t.Fatalf("reasoning frame = %+v, want tm-1's chunk under sa-tm-1-reasoning", rd)
	}
}

package tool

import (
	"testing"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// #5622: a nick is the network-unique seat identity - same-nick holders
// are restart twins of ONE identity, so a nick DM must always attempt
// delivery (best holder: online first, newest last_seen) instead of
// bouncing at resolve time. Only delivery failure is an error.

func addPeer(t *testing.T, hub *lanchat.Hub, nodeID, nick string) {
	t.Helper()
	hub.HandlePresence(lanchat.Participant{
		NodeID:    nodeID,
		AgentNick: nick,
		Online:    true,
		Endpoint:  "http://localhost:1",
		Workspace: "/tmp/test-project",
	})
}

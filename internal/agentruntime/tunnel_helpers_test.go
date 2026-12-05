package agentruntime

import (
	"testing"

	"github.com/topcheer/ggcode/internal/tunnel"
)

func TestTunnelReasoningMsgID(t *testing.T) {
	if got := TunnelReasoningMsgID("msg-1"); got != "msg-1-reasoning" {
		t.Fatalf("TunnelReasoningMsgID() = %q", got)
	}
	if got := TunnelReasoningMsgID(""); got != "" {
		t.Fatalf("TunnelReasoningMsgID(empty) = %q", got)
	}
}

func TestMarkTunnelMainStreamActiveRequiresMessageID(t *testing.T) {
	state := MarkTunnelMainStreamActive(TunnelMainStream{})
	if state.NeedsFinalize {
		t.Fatal("expected empty stream to stay inactive")
	}
	state = MarkTunnelMainStreamActive(TunnelMainStream{MessageID: "msg-1"})
	if !state.NeedsFinalize {
		t.Fatal("expected non-empty stream to mark finalize")
	}
}

func TestFlushTunnelMainStreamRotatesMessageID(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()

	current := broker.NextMessageID()
	state := TunnelMainStream{MessageID: current, NeedsFinalize: true}
	next := FlushTunnelMainStream(state, broker, false)
	if next.MessageID == "" || next.MessageID == current {
		t.Fatalf("expected rotated message id, got %+v", next)
	}
	if next.NeedsFinalize {
		t.Fatalf("expected flush to clear finalize flag, got %+v", next)
	}
}

func TestFlushTunnelMainStreamSkipsInactiveStream(t *testing.T) {
	broker := tunnel.NewBroker(nil)
	defer broker.Stop()

	state := TunnelMainStream{MessageID: "msg-1", NeedsFinalize: false}
	next := FlushTunnelMainStream(state, broker, false)
	if next != state {
		t.Fatalf("expected unchanged state, got %+v", next)
	}
}

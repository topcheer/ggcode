package tui2

import "github.com/topcheer/ggcode/internal/provider"

// Agent event fan-out (workstream 5b1). The TUI2 shell already mirrors
// sub-agent and swarm-teammate progress into its own surfaces through
// HandleAgentUpdate; these helpers turn the same callbacks into the
// provider.StreamEvent contract every other frontend already consumes, so a
// WebUI hosted by TUI2 can render live sub-agent output without a new wire
// format.

// SubagentDeltaEvent builds a subagent_delta event for one live text or
// reasoning chunk. kind is "text" or "reasoning" (provider.SubagentEvent
// contract); deltas repeat by design and are never deduped.
func SubagentDeltaEvent(id, kind, text string) provider.StreamEvent {
	return provider.StreamEvent{
		Type:     provider.StreamEventSubagentDelta,
		Subagent: &provider.SubagentEvent{ID: id, Kind: kind, Text: text},
	}
}

// SubagentDoneEvent builds the subagent_done event that closes an agent's
// stream in remote frontends. Pure mapping: exactly-once delivery is enforced
// by Shell.emitAgentEvent, not here.
func SubagentDoneEvent(id, result string, isError bool) provider.StreamEvent {
	return provider.StreamEvent{
		Type:     provider.StreamEventSubagentDone,
		Subagent: &provider.SubagentEvent{ID: id, Result: result, IsError: isError},
	}
}

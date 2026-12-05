package agentruntime

import (
	"fmt"

	"github.com/topcheer/ggcode/internal/tunnel"
)

func TunnelSubagentTextID(agentID string) string {
	if agentID == "" {
		return ""
	}
	return fmt.Sprintf("sa-%s", agentID)
}

func TunnelSubagentReasoningID(agentID string) string {
	if agentID == "" {
		return ""
	}
	return fmt.Sprintf("sa-%s-reasoning", agentID)
}

func PushTunnelSubagentText(currentBroker func() *tunnel.Broker, agentID, text string) {
	if currentBroker == nil {
		return
	}
	if broker := currentBroker(); broker != nil {
		broker.PushReasoningDone(TunnelSubagentReasoningID(agentID))
		broker.PushSubagentText(agentID, TunnelSubagentTextID(agentID), text, false)
	}
}

func PushTunnelSubagentReasoning(currentBroker func() *tunnel.Broker, agentID, text string) {
	if currentBroker == nil {
		return
	}
	if broker := currentBroker(); broker != nil {
		if chunk := tunnel.NormalizeReasoningChunk(text); chunk != "" {
			broker.PushSubagentReasoning(agentID, TunnelSubagentReasoningID(agentID), chunk, false)
		}
	}
}

func PushTunnelSubagentToolCall(currentBroker func() *tunnel.Broker, agentID, toolID, toolName, displayName, args, detail string) {
	if currentBroker == nil {
		return
	}
	if broker := currentBroker(); broker != nil {
		broker.PushReasoningDone(TunnelSubagentReasoningID(agentID))
		broker.PushSubagentToolCall(agentID, toolID, toolName, displayName, args, detail)
	}
}

func PushTunnelSubagentToolResult(currentBroker func() *tunnel.Broker, agentID, toolID, toolName, displayName, detail, result string, isError bool) {
	if currentBroker == nil {
		return
	}
	if broker := currentBroker(); broker != nil {
		broker.PushReasoningDone(TunnelSubagentReasoningID(agentID))
		broker.PushSubagentToolResult(agentID, toolID, toolName, displayName, detail, result, isError)
	}
}

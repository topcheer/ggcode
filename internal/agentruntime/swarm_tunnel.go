package agentruntime

import (
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tunnel"
)

func PushTunnelSwarmEvent(
	currentBroker func() *tunnel.Broker,
	mgr *swarm.Manager,
	ev swarm.Event,
	displayName func(string, string) string,
	detail func(string, string) string,
) {
	PushTunnelSwarmEventMapped(currentBroker, mgr, ev, displayName, detail, nil)
}

// PushTunnelSwarmEventMapped is PushTunnelSwarmEvent with an optional mapper
// for the result text on the result-bearing events: teammate_tool_result's
// tool output, teammate_idle's final result and teammate_error's message. A
// host that must not put result bodies on the wire (tui2, D4 S4#43/S4#54)
// passes a mapper that bounds or empties them; nil keeps the verbatim text
// every other caller relies on. Stream deltas (teammate_text / reasoning)
// are progress and are never mapped.
func PushTunnelSwarmEventMapped(
	currentBroker func() *tunnel.Broker,
	mgr *swarm.Manager,
	ev swarm.Event,
	displayName func(string, string) string,
	detail func(string, string) string,
	result func(swarm.Event, string) string,
) {
	if currentBroker == nil {
		return
	}
	broker := currentBroker()
	if broker == nil {
		return
	}
	resultText := func(text string) string {
		if result == nil {
			return text
		}
		return result(ev, text)
	}

	subagentTunnelReasoningMsgID := func(agentID string) string {
		return fmt.Sprintf("sa-%s-reasoning", agentID)
	}

	switch ev.Type {
	case "teammate_tool_call":
		broker.PushReasoningDone(subagentTunnelReasoningMsgID(ev.TeammateID))
		d := ""
		if detail != nil {
			d = detail(ev.CurrentTool, ev.ToolArgs)
		}
		name := ev.CurrentTool
		if displayName != nil {
			name = displayName(ev.CurrentTool, ev.ToolArgs)
		}
		broker.PushSubagentToolCall(ev.TeammateID, ev.ToolID, ev.CurrentTool, name, ev.ToolArgs, d)
		broker.PushSubagentStatus(ev.TeammateID, tunnel.StatusRunning, ev.CurrentTool)

	case "teammate_tool_result":
		broker.PushReasoningDone(subagentTunnelReasoningMsgID(ev.TeammateID))
		broker.PushSubagentToolResult(ev.TeammateID, ev.ToolID, ev.CurrentTool, "", "", resultText(ev.Result), ev.IsError)

	case "teammate_reasoning":

		if chunk := tunnel.NormalizeReasoningChunk(ev.Result); chunk != "" {
			broker.PushSubagentReasoning(ev.TeammateID, subagentTunnelReasoningMsgID(ev.TeammateID), chunk, false)
		}

	case "teammate_text":
		broker.PushReasoningDone(subagentTunnelReasoningMsgID(ev.TeammateID))
		msgID := fmt.Sprintf("tm-%s", ev.TeammateID)
		broker.PushSubagentText(ev.TeammateID, msgID, ev.Result, false)

	case "teammate_spawned":
		color := ""
		if mgr != nil {
			if snap, ok := mgr.TeammateSnapshot(ev.TeammateID); ok {
				color = snap.Color
			}
		}
		broker.PushSubagentSpawn(ev.TeammateID, ev.TeammateName, "teammate", color, ev.TeamID)

	case "teammate_working":
		broker.PushSubagentStatus(ev.TeammateID, tunnel.StatusRunning, ev.TeammateName)

		if mgr != nil {
			if snap, ok := mgr.TeammateSnapshot(ev.TeammateID); ok {
				if msgID, text, ok2 := workingTaskStartMessage(snap); ok2 {
					broker.PushSubagentText(ev.TeammateID, msgID, text, false)
				}
			}
		}

	case "teammate_idle":
		broker.PushReasoningDone(subagentTunnelReasoningMsgID(ev.TeammateID))
		final := resultText(ev.Result)
		if final != "" {
			msgID := fmt.Sprintf("tm-%s", ev.TeammateID)
			broker.PushSubagentText(ev.TeammateID, msgID, final, true)
		}
		success := ev.Error == nil
		summary := final
		if ev.Error != nil {
			summary = resultText(ev.Error.Error())
		}
		// Never push an empty completion: an idle teammate with no Result and
		// no Error (or a mapper that emptied both) would show hosts a blank
		// "completed" row. tui2's mapper fallback (cmd/ggcode
		// tui2_subagent_tunnel.go) covers its side; this path serves the rest.
		// The two fallbacks are English literals - the same never-localised
		// class as the cron transcript rows (#6248 review item 2); the host
		// that renders them is the mobile app (connection_provider.dart
		// `subagent_complete`), so cataloguing them belongs to that class's
		// pass, not here. Both branches are pinned by
		// TestPushTunnelSwarmEventTeammateIdleSummaryNeverEmpty.
		if strings.TrimSpace(summary) == "" {
			if ev.Error != nil {
				summary = "failed"
			} else {
				summary = "finished without a final message"
			}
		}
		broker.PushSubagentComplete(ev.TeammateID, ev.TeammateName, summary, success)

	case "teammate_shutdown":
		broker.PushSubagentComplete(ev.TeammateID, ev.TeammateName, "shutdown", true)

	case "teammate_error":
		errMsg := ""
		if ev.Error != nil {
			errMsg = ev.Error.Error()
		}
		errMsg = resultText(errMsg)
		broker.PushSubagentComplete(ev.TeammateID, ev.TeammateName, errMsg, false)
	}
}

func workingTaskStartMessage(snap swarm.TeammateSnapshot) (msgID string, text string, ok bool) {
	task := strings.TrimSpace(snap.CurrentTask)
	if task == "" {
		return "", "", false
	}
	h := fnv.New32a()
	h.Write([]byte(task))
	msgID = fmt.Sprintf("tm-%s-task-%d-%08x", snap.ID, len(snap.Events), h.Sum32())
	return msgID, "[task started] " + task, true
}

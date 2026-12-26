package main

import (
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// Mobile mirror of sub-agent / teammate activity (D4 / U10, S4#43 S4#54).
// desktop already forwards the manager callbacks to the tunnel's subagent_*
// frames; under tui2 nothing did, so a phone never learned that agents were
// spawned, what they were doing, or how they ended. The hooks below run right
// after the TUI update inside the callbacks wireOpenTUIRuntime installs (the
// managers keep one callback per hook). Result bodies never go on the wire:
// tool results are closed with an empty result, a finished agent is summed
// up in one bounded, redacted line.

const (
	// tunnelSummaryMaxRunes bounds the one-line summary of a finished agent.
	tunnelSummaryMaxRunes = 240
	// tunnelToolArgsMaxRunes bounds the tool arguments/detail forwarded for
	// a sub-agent or teammate tool call.
	tunnelToolArgsMaxRunes = 200
)

// boundedTunnelSummary turns a finished agent's final text into the single
// line the phone receives instead of the result body: share credentials
// redacted (the Share URL row's rule), whitespace collapsed, cut at
// tunnelSummaryMaxRunes.
func boundedTunnelSummary(text string) string {
	collapsed := strings.Join(strings.Fields(tui2.RedactProjection(text)), " ")
	if r := []rune(collapsed); len(r) > tunnelSummaryMaxRunes {
		collapsed = string(r[:tunnelSummaryMaxRunes])
	}
	return collapsed
}

// subagentTunnelProjection holds the per-session state of the mirror: the
// share broker getter (nil broker = no share = every hook is a no-op), the
// swarm manager once it exists, and the last tool announced per agent so
// only tool changes produce a status.
type subagentTunnelProjection struct {
	mu       sync.Mutex
	cur      func() *tunnel.Broker
	swarmMgr *swarm.Manager
	seen     map[string]string // agent ID -> CurrentTool announced at first sight or last change
}

// wireOpenTUISubagentTunnel builds the projection the runtime callbacks call
// into. The swarm manager may be attached later (setSwarmMgr) once
// wireOpenTUIRuntime created it; only teammate events need it.
func wireOpenTUISubagentTunnel(swarmMgr *swarm.Manager, cur func() *tunnel.Broker) *subagentTunnelProjection {
	return &subagentTunnelProjection{swarmMgr: swarmMgr, cur: cur, seen: map[string]string{}}
}

// current returns the broker getter; nil means no share is possible.
func (p *subagentTunnelProjection) current() func() *tunnel.Broker {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

func (p *subagentTunnelProjection) broker() *tunnel.Broker {
	cur := p.current()
	if cur == nil {
		return nil
	}
	return cur()
}

// setSwarmMgr attaches the swarm manager; safe while teammate events flow.
func (p *subagentTunnelProjection) setSwarmMgr(mgr *swarm.Manager) {
	p.mu.Lock()
	p.swarmMgr = mgr
	p.mu.Unlock()
}

func (p *subagentTunnelProjection) swarmManager() *swarm.Manager {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.swarmMgr
}

// subagentTerminalStatus reports whether sa carries a terminal status: the
// manager notifies the terminal update right after onComplete, which already
// sent the complete frame and dropped the first-sight memory.
func subagentTerminalStatus(st subagent.Status) bool {
	switch st {
	case subagent.StatusCompleted, subagent.StatusFailed, subagent.StatusCancelled:
		return true
	}
	return false
}

// onUpdate announces an agent at first sight, then every tool change as a
// running status. Without a share nothing is marked as seen, so the first
// update after a share starts is still announced as a spawn. A terminal
// update announces nothing: the complete frame was sent by onComplete, and
// the spawn that a "first sight" after that delete produced was a duplicate.
func (p *subagentTunnelProjection) onUpdate(sa *subagent.SubAgent) {
	broker := p.broker()
	if broker == nil || sa == nil || sa.ID == "" {
		return
	}
	p.mu.Lock()
	if subagentTerminalStatus(sa.Status) {
		p.mu.Unlock()
		return
	}
	last, seen := p.seen[sa.ID]
	p.seen[sa.ID] = sa.CurrentTool
	p.mu.Unlock()
	if !seen {
		broker.PushSubagentSpawn(sa.ID, sa.Name, "", "", "")
		return
	}
	if sa.CurrentTool != "" && sa.CurrentTool != last {
		broker.PushSubagentStatus(sa.ID, tunnel.StatusRunning, sa.CurrentTool)
	}
}

// onStreamText / onReasoning forward progress deltas only.
func (p *subagentTunnelProjection) onStreamText(id, text string) {
	agentruntime.PushTunnelSubagentText(p.current(), id, text)
}

func (p *subagentTunnelProjection) onReasoning(id, text string) {
	agentruntime.PushTunnelSubagentReasoning(p.current(), id, text)
}

// onToolCall forwards the call with bounded arguments.
func (p *subagentTunnelProjection) onToolCall(id, toolID, toolName, displayName, args, detail string) {
	agentruntime.PushTunnelSubagentToolCall(p.current(), id, toolID, toolName, displayName,
		daemonTruncateRunes(args, tunnelToolArgsMaxRunes, "…"),
		daemonTruncateRunes(detail, tunnelToolArgsMaxRunes, "…"))
}

// onToolResult closes the phone's tool row with an empty result - the body
// stays in the terminal - and reports the tool as done.
func (p *subagentTunnelProjection) onToolResult(id, toolID, toolName, displayName, detail, result string, isError bool) {
	broker := p.broker()
	if broker == nil {
		return
	}
	agentruntime.PushTunnelSubagentToolResult(p.current(), id, toolID, toolName, displayName,
		daemonTruncateRunes(detail, tunnelToolArgsMaxRunes, "…"), "", isError)
	broker.PushSubagentStatus(id, tunnel.StatusRunning, toolName+" done")
}

// onComplete sends the bounded, redacted summary instead of the result body.
func (p *subagentTunnelProjection) onComplete(sa *subagent.SubAgent) {
	broker := p.broker()
	if broker == nil || sa == nil || sa.ID == "" {
		return
	}
	summary := sa.Result
	if summary == "" && sa.Error != nil {
		summary = sa.Error.Error()
	}
	success := sa.Error == nil && sa.Status != subagent.StatusFailed && sa.Status != subagent.StatusCancelled
	if strings.TrimSpace(summary) == "" {
		// The summary is never empty (D4 decision b): a phone that only sees
		// an agent vanish learns nothing, so the status itself is the line.
		switch {
		case sa.Status == subagent.StatusCancelled:
			summary = "cancelled"
		case !success:
			summary = "failed"
		default:
			summary = "finished without a final message"
		}
	}
	// The agent is done: its first-sight memory has no further use. onUpdate
	// inserts under p.mu from other goroutines (runner, stream batcher), so the
	// delete takes the same lock - an unlocked delete is a fatal map race.
	p.mu.Lock()
	delete(p.seen, sa.ID)
	p.mu.Unlock()
	broker.PushSubagentComplete(sa.ID, sa.Name, boundedTunnelSummary(summary), success)
}

// onSwarmEvent mirrors teammate activity through the shared swarm mapper.
// Tool results are emptied and final results / errors bounded by the same
// rule as sub-agents; stream deltas pass through as progress.
func (p *subagentTunnelProjection) onSwarmEvent(ev swarm.Event) {
	// Tool arguments are forwarded verbatim by the shared mapper (desktop
	// contract); tui2 bounds them before handing the event over.
	ev.ToolArgs = daemonTruncateRunes(ev.ToolArgs, tunnelToolArgsMaxRunes, "…")
	agentruntime.PushTunnelSwarmEventMapped(p.current(), p.swarmManager(), ev,
		func(toolName, args string) string { return tool.DescribeTool(toolName, args).DisplayName },
		func(toolName, args string) string {
			return daemonTruncateRunes(tool.DescribeTool(toolName, args).Detail, tunnelToolArgsMaxRunes, "…")
		},
		func(ev swarm.Event, text string) string {
			if ev.Type == "teammate_tool_result" {
				return ""
			}
			if strings.TrimSpace(text) == "" {
				// Decision b holds for teammates too: the completion summary is
				// never empty - the status itself is the line.
				switch {
				case ev.Type != "teammate_idle" && ev.Type != "teammate_error":
					return ""
				case ev.Type == "teammate_error" || ev.Error != nil:
					return "failed"
				default:
					return "finished without a final message"
				}
			}
			return boundedTunnelSummary(text)
		})
}

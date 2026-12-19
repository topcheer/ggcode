package main

import (
	"sync"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// tunnelRunState projects the agent's busy/idle state onto the mobile share,
// the way the legacy TUI's daemonTunnelShareController.HandleStreamEvent
// does. tui2 never pushed a status, so a connected phone kept the "ready"
// header from the join snapshot forever, whatever the agent was doing.
type tunnelRunState struct {
	mu     sync.Mutex
	status string
	msg    string
}

func (r *tunnelRunState) push(host *agentruntime.TunnelHost, status, message string) {
	if host == nil {
		return
	}
	r.mu.Lock()
	if r.status == status && r.msg == message {
		r.mu.Unlock()
		return
	}
	r.status, r.msg = status, message
	r.mu.Unlock()
	host.PushStatus(status, message)
}

// event derives the run state from a stream event: any output means the agent
// is working; done/error return it to idle.
func (r *tunnelRunState) event(host *agentruntime.TunnelHost, ev provider.StreamEvent) {
	switch ev.Type {
	case provider.StreamEventText, provider.StreamEventReasoning,
		provider.StreamEventToolCallDone, provider.StreamEventToolResult,
		provider.StreamEventSystem:
		r.push(host, tunnel.StatusBusy, "")
	case provider.StreamEventDone:
		r.push(host, tunnel.StatusIdle, "done")
	case provider.StreamEventError:
		r.push(host, tunnel.StatusIdle, "error")
	}
}

// prompt marks the share busy when a real agent turn starts (not when a
// slash or shell command is merely submitted).
func (r *tunnelRunState) prompt(host *agentruntime.TunnelHost) {
	r.push(host, tunnel.StatusBusy, "")
}

// idle returns the share to idle (turn complete, failed or cancelled).
func (r *tunnelRunState) idle(host *agentruntime.TunnelHost, message string) {
	r.push(host, tunnel.StatusIdle, message)
}

// complete closes a turn. A failure already published by OnTurnError must not
// be overwritten by the unconditional OnTurnComplete done notification: the
// phone should keep the error until the next turn actually starts.
func (r *tunnelRunState) complete(host *agentruntime.TunnelHost) {
	r.mu.Lock()
	keepError := r.status == tunnel.StatusIdle && r.msg == "error"
	r.mu.Unlock()
	if keepError {
		return
	}
	r.idle(host, "done")
}

// snapshot reports the current state for a client that joins while a turn is
// already in flight. The broker snapshot used to hard-code idle/ready, so a
// phone joining mid-run saw a stalled header until the next stream event.
func (r *tunnelRunState) snapshot() tunnel.StatusData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == "" {
		return tunnel.StatusData{Status: tunnel.StatusIdle, Message: "ready"}
	}
	return tunnel.StatusData{Status: r.status, Message: r.msg}
}

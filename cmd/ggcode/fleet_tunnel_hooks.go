package main

import (
	"fmt"

	"github.com/topcheer/ggcode/internal/permission"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// Mobile share of the fleet (peer-agents tasks.md #19): the host side of the
// tunnel broker's fleet seam (internal/tunnel/broker_fleet.go). The broker
// gets the fleet faces the phone's fleet actions need (Room post / focus /
// prompt / approvals / spawn / session search), every agent's approval is
// mirrored as a per-agent card (agentApprovalBridge, fleet_im.go) and every
// fleet frame reaches it whole, cursor included (the fleet sink in
// startFleet, fleet_ui.go).

// wireFleetTunnel gives broker the fleet faces: the Room / roster source,
// the session search for the spawn picker and the per-agent approval
// resolver. Idempotent per broker; a broker that appears after startFleet
// (the share is started from the TUI later) is wired the same way through
// deps.onShareBroker and tunnelBroker.
func (h *peerHost) wireFleetTunnel(broker *tunnel.Broker) {
	if h == nil || broker == nil || h.fleet == nil {
		return
	}
	h.tunnelMu.Lock()
	if h.wiredTunnel == broker {
		h.tunnelMu.Unlock()
		return
	}
	h.wiredTunnel = broker
	h.tunnelMu.Unlock()
	broker.SetFleetSource(h.fleet)
	// A slash typed in the phone's Room composer runs on the host as in the
	// TUI: the fleet's commands, then the home shell, whose answer is echoed
	// to the Room (never a prompt for the Room host LLM).
	broker.SetFleetCommandFn(func(text string) error {
		if h.ui == nil {
			return fmt.Errorf("fleet UI not ready")
		}
		return h.ui.CommandFromRemote("tunnel", text)
	})
	if lister, ok := h.store.(toolpkg.SessionLister); ok {
		broker.SetFleetSessionLister(lister)
	}
	broker.SetFleetApprovalResolver(seatApprovalResolver{h: h})
}

// tunnelBroker returns the broker of the active mobile share, wired; nil
// without one (every mirror is then a no-op, like the subagent mirror).
func (h *peerHost) tunnelBroker() *tunnel.Broker {
	if h == nil || h.deps.shareBroker == nil {
		return nil
	}
	br := h.deps.shareBroker()
	h.wireFleetTunnel(br)
	return br
}

// seatApprovalResolver implements tunnel.ApprovalResolver: the phone's answer
// to an agent's card goes to that agent's own shell (its panel, or the home
// shell for home) by request id.
type seatApprovalResolver struct{ h *peerHost }

func (r seatApprovalResolver) ResolveApproval(agent, id, decision string) bool {
	sh := r.h.agentShell(agent)
	if sh == nil {
		return false
	}
	switch decision {
	case tunnel.DecisionAllow:
		return sh.ResolveApprovalByID(id, permission.Allow, false)
	case tunnel.DecisionAlwaysAllow:
		return sh.ResolveApprovalByID(id, permission.Allow, true)
	case tunnel.DecisionDeny:
		return sh.ResolveApprovalByID(id, permission.Deny, false)
	}
	return false
}

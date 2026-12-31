package main

import (
	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/webui"
)

// openTUIA2ADiscoverFn is the hosted WebUI's /api/a2a/discover source: the
// LAN registry's cached instances, mapped to the WebUI record exactly as the
// daemon's SetA2ADiscoverFn does (daemon.go). A nil registry (A2A disabled
// or its start failed) yields nil, which the handler serves as [].
func openTUIA2ADiscoverFn(reg *a2a.Registry) func() []webui.A2ADiscoveredInstance {
	return func() []webui.A2ADiscoveredInstance {
		if reg == nil {
			return nil
		}
		instances := reg.CachedInstances()
		result := make([]webui.A2ADiscoveredInstance, 0, len(instances))
		for _, inst := range instances {
			result = append(result, webui.A2ADiscoveredInstance{
				ID:        inst.ID,
				Workspace: inst.Workspace,
				Endpoint:  inst.Endpoint,
				Status:    inst.Status,
				StartedAt: inst.StartedAt,
			})
		}
		return result
	}
}

// openTUITunnelStatusSnapshot is the hosted WebUI's /api/tunnel/status body:
// the mobile share snapshot under "share" and the /et tunnel under "et" -
// the nested shape web/src/api/tunnel.ts reads (and the daemon's
// SetTunnelStatusFn). The TUI used to pass the flat share map, so the
// browser's share and /et panels always read as inactive.
func openTUITunnelStatusSnapshot(shareHost *agentruntime.TunnelHost, etCtl *webui.TunnelCtl) map[string]any {
	share := map[string]any{"active": false, "starting": false, "connected": false}
	if shareHost != nil {
		share = shareHost.ShareStatusSnapshot()
	}
	etURL := ""
	if etCtl != nil {
		etURL = etCtl.TunnelURL()
	}
	return map[string]any{
		"share": share,
		"et": map[string]any{
			"active": etURL != "",
			"url":    etURL,
		},
	}
}

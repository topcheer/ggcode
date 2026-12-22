package main

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/permission"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/webui"
)

// openTUIRuntimeStatus is the `runtime` tool's live provider under tui2
// (tui2-retirement S6#64): without it the tool answered from its nil-provider
// fallback, so the model reasoned about a degraded runtime (no session id,
// mode, vendor, IM or mobile state). Same values the legacy REPL exposed
// through tuiRuntimeProvider.
type openTUIRuntimeStatus struct {
	cfg     *config.Config
	ag      *agent.Agent
	policy  permission.PermissionPolicy
	session func() string
	imMgr   *im.Manager
	// mobile and etunnel are read through closures because the share host
	// and the tunnel control are created after the registry is wired.
	mobile  func() toolpkg.RuntimeMobileInfo
	etunnel func() toolpkg.RuntimeEtunnelInfo
}

// wireOpenTUIRuntimeTool replaces the built-in `runtime` tool with one that
// carries the live provider (the legacy REPL's SetRuntimeStatusProvider).
func wireOpenTUIRuntimeTool(registry *toolpkg.Registry, status *openTUIRuntimeStatus) {
	if registry == nil || status == nil {
		return
	}
	t, ok := registry.Get("runtime")
	if !ok {
		return
	}
	rt, ok := t.(toolpkg.RuntimeTool)
	if !ok {
		return
	}
	rt.Provider = status
	registry.Unregister("runtime")
	registry.Register(rt)
}

func (p *openTUIRuntimeStatus) RuntimeSessionID() string {
	if p.session == nil {
		return ""
	}
	return p.session()
}

func (p *openTUIRuntimeStatus) RuntimePermissionMode() string {
	if p.policy != nil {
		return p.policy.Mode().String()
	}
	return ""
}

func (p *openTUIRuntimeStatus) RuntimeVendor() string {
	if p.cfg != nil {
		return p.cfg.Vendor
	}
	return ""
}

func (p *openTUIRuntimeStatus) RuntimeEndpoint() string {
	if p.cfg != nil {
		return p.cfg.Endpoint
	}
	return ""
}

func (p *openTUIRuntimeStatus) RuntimeModel() string {
	if p.cfg != nil {
		return p.cfg.Model
	}
	return ""
}

func (p *openTUIRuntimeStatus) RuntimeLanguage() string {
	if p.cfg != nil {
		return p.cfg.Language
	}
	return ""
}

func (p *openTUIRuntimeStatus) RuntimeContextWindow() int {
	if p.ag != nil && p.ag.ContextManager() != nil {
		return p.ag.ContextManager().ContextWindow()
	}
	return 0
}

func (p *openTUIRuntimeStatus) RuntimeMaxTokens() int {
	if p.ag != nil && p.ag.ContextManager() != nil {
		return p.ag.ContextManager().OutputReserve()
	}
	return 0
}

func (p *openTUIRuntimeStatus) RuntimeIMAdapters() []toolpkg.RuntimeIMAdapterInfo {
	if p.imMgr == nil {
		return nil
	}
	snap := p.imMgr.Snapshot()
	channels := make(map[string]string, len(snap.CurrentBindings))
	for _, b := range snap.CurrentBindings {
		channels[b.Adapter] = b.ChannelID
	}
	var result []toolpkg.RuntimeIMAdapterInfo
	for _, a := range snap.Adapters {
		result = append(result, toolpkg.RuntimeIMAdapterInfo{
			Name:     a.Name,
			Platform: string(a.Platform),
			Online:   a.Healthy,
			Muted:    a.Status == "muted",
			Channel:  channels[a.Name],
		})
	}
	return result
}

func (p *openTUIRuntimeStatus) RuntimeMobile() toolpkg.RuntimeMobileInfo {
	if p.mobile == nil {
		return toolpkg.RuntimeMobileInfo{}
	}
	return p.mobile()
}

func (p *openTUIRuntimeStatus) RuntimeEtunnel() toolpkg.RuntimeEtunnelInfo {
	if p.etunnel == nil {
		return toolpkg.RuntimeEtunnelInfo{}
	}
	return p.etunnel()
}

// openTUIMobileInfo reads the share host the way the legacy provider did:
// the online broker's session and the share info's connect URL / room.
func openTUIMobileInfo(host *agentruntime.TunnelHost) toolpkg.RuntimeMobileInfo {
	var info toolpkg.RuntimeMobileInfo
	if host == nil {
		return info
	}
	if broker := host.OnlineBroker(); broker != nil {
		info.Connected = broker.SessionID() != ""
		info.SessionID = broker.SessionID()
	}
	if shareInfo := host.GetShareInfo(); shareInfo != nil {
		info.RelayURL = shareInfo.ConnectURL
		info.ConnectCode = shareInfo.RoomID
	}
	return info
}

// openTUIEtunnelInfo reads the standalone etunnel share channel (/et):
// the public https URL mapping this session's webui, plus the configured
// subdomain.
func openTUIEtunnelInfo(ctl *webui.TunnelCtl, cfg *config.Config) toolpkg.RuntimeEtunnelInfo {
	var info toolpkg.RuntimeEtunnelInfo
	if ctl != nil {
		if u := ctl.TunnelURL(); u != "" {
			info.Active = true
			info.URL = u
		}
	}
	if cfg != nil {
		info.Subdomain = cfg.ETunnel.Subdomain
	}
	return info
}

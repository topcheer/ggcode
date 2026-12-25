package agentruntime

import (
	"fmt"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

func ResolveCurrentSelection(cfg *config.Config) (*config.ResolvedEndpoint, provider.Provider, error) {
	if cfg == nil {
		return nil, nil, fmt.Errorf("config is nil")
	}
	return ResolveSelection(cfg, cfg.Vendor, cfg.Endpoint, cfg.Model)
}

// ResolveSelection resolves one explicit selection - vendor, endpoint and
// model - and builds its provider, with the configured fallback chain behind
// it, exactly as ResolveCurrentSelection does for the configured selection.
// The configuration is only read: which selection is active stays as it was,
// so two sessions of one process may each run their own selection.
func ResolveSelection(cfg *config.Config, vendor, endpoint, model string) (*config.ResolvedEndpoint, provider.Provider, error) {
	if cfg == nil {
		return nil, nil, fmt.Errorf("config is nil")
	}
	resolved, err := cfg.ResolveEndpointSelection(vendor, endpoint, model)
	if err != nil {
		return nil, nil, err
	}
	if resolved.APIKey == "" {
		if resolved.AuthType == "oauth" {
			return nil, nil, fmt.Errorf("no login configured for vendor %q endpoint %q", resolved.VendorID, resolved.EndpointID)
		}
		return nil, nil, fmt.Errorf("no api key configured for vendor %q endpoint %q", resolved.VendorID, resolved.EndpointID)
	}
	prov, err := provider.NewProvider(resolved)
	if err != nil {
		return nil, nil, err
	}

	if cfg.Fallback.IsConfigured() || len(cfg.Fallbacks) > 0 {
		prov = wrapWithFallback(cfg, prov, resolved)
	}

	return resolved, prov, nil
}

// UsageCostUSD prices a usage at the rate its model is billed at. The second
// result is false when the model has no metered rate (unknown, or covered by
// a subscription): such usage has no per-token price to add up.
func UsageCostUSD(vendor, endpoint, model string, usage provider.TokenUsage) (float64, bool) {
	return cost.ResolveRate(vendor, endpoint, model).CostUSD(
		usage.DisplayInputTokens(), usage.OutputTokens, usage.CacheRead, usage.CacheWrite)
}

func ActivateCurrentSelection(cfg *config.Config, vendor, endpoint, model string) (*config.ResolvedEndpoint, provider.Provider, error) {
	if cfg == nil {
		return nil, nil, fmt.Errorf("config is nil")
	}

	if vendor == "" {
		vendor = cfg.Vendor
	}
	if endpoint == "" {
		endpoint = cfg.Endpoint
	}
	if vendor != "" || endpoint != "" || model != "" {

		oldVendor, oldEndpoint, oldModel := cfg.Vendor, cfg.Endpoint, cfg.Model
		var oldSel string
		if vc, ok := cfg.Vendors[vendor]; ok {
			if ep, ok2 := vc.Endpoints[endpoint]; ok2 {
				oldSel = ep.SelectedModel
			}
		}
		if err := cfg.SetActiveSelection(vendor, endpoint, model); err != nil {
			return nil, nil, err
		}
		resolved, prov, rerr := ResolveCurrentSelection(cfg)
		if rerr != nil {
			cfg.Vendor, cfg.Endpoint, cfg.Model = oldVendor, oldEndpoint, oldModel
			if vc, ok := cfg.Vendors[vendor]; ok {
				if ep, ok2 := vc.Endpoints[endpoint]; ok2 {
					ep.SelectedModel = oldSel
					vc.Endpoints[endpoint] = ep
					cfg.Vendors[vendor] = vc
				}
			}
			return nil, nil, rerr
		}
		return resolved, prov, nil

	}
	return ResolveCurrentSelection(cfg)
}

// providerHandoverMu makes ApplyProviderToAgent's read-SetProvider-retire
// sequence one hand-over on an agent (F3 #6280 note 4). Package-level on
// purpose: the section it guards is three mutex-guarded field updates with no
// I/O, so serialising the hand-overs of every agent in the process costs
// nothing measurable, while a per-agent lock would exist for this one caller.
// It is taken and released inside the hand-over only - never held across the
// per-apply limits / vision / probe calls that follow, and never by a caller
// that could re-enter ApplyProviderToAgent.
var providerHandoverMu sync.Mutex

func ApplyProviderToAgent(agentInst *agent.Agent, prov provider.Provider, resolved *config.ResolvedEndpoint) {
	if agentInst == nil || prov == nil || resolved == nil {
		return
	}

	if _, alreadyWrapped := prov.(*provider.TapeProvider); !alreadyWrapped {
		prov = provider.WrapLLMTapeFromEnv(prov)
	}

	if _, alreadyFaulted := prov.(*provider.FaultProvider); !alreadyFaulted {
		prov = provider.WrapLLMFaultFromEnv(prov)
	}

	// A record tape the new provider supersedes is not closed here (F2 #6274
	// note 3): a sub-agent spawned before the switch runs on the provider it
	// was started with (internal/tool/spawn_agent.go captures the parent's
	// provider at spawn and runs the child on it), and the interactive core
	// keeps the provider for MCP sampling until the next SetConfigAgent
	// (interactive_core.go SetConfigAgent), so the handle may still be written
	// through. It is retired on the agent instead and released with the current
	// tape by CloseLLMTape, whose contract is that the sub-agents are cancelled
	// first. The same tape re-applied is not superseded.
	//
	// The read-SetProvider-retire sequence is one hand-over (F3 #6280 note 4):
	// two concurrent applies on one agent could both read the same current
	// provider and both set their own, and the provider the first one set was
	// then superseded by the second without anyone having read it as "current"
	// - never retired, its tape open until process exit. Under the hand-over
	// lock every apply reads what the previous one set. Not held across the
	// resolved-limits / vision / probe calls below: they are per-apply state,
	// not part of the hand-over.
	providerHandoverMu.Lock()
	cur := agentInst.Provider()
	agentInst.SetProvider(prov)
	if cur != prov {
		if prev := llmTapeOf(cur); prev != nil && prev != llmTapeOf(prov) {
			agentInst.RetireProvider(cur)
		}
	}
	providerHandoverMu.Unlock()
	ApplyResolvedLimitsToAgent(agentInst, resolved)
	agentInst.SetSupportsVision(resolved.SupportsVision)
	agentInst.SetProbeKey(provider.MakeProbeKey(resolved.VendorID, resolved.BaseURL, resolved.Model))

	agentInst.SetMemoryToolEnabled(resolved.Protocol == "anthropic" && resolved.MemoryTool)

	if ss, ok := prov.(provider.SessionIDSetter); ok {
		ss.SetSessionID(agentInst.SessionID())
	}
}

// CloseLLMTape releases the record file of the LLM tape ApplyProviderToAgent
// wrapped around the agent's provider (GGCODE_LLM_TAPE=record:<path>), for an
// owner that tears its agent down and has nothing running on it afterwards:
// the desktop ChatBridge at Close, where the sub-agents that may share the
// provider are cancelled first, and the CLI front-ends' process-final
// InteractiveRuntimeCore.Close (pipe, TUI, daemon; F3 #6280 note 5). Not the
// ACP front-end: it binds no agent to its core - one agent per session in
// the handler's loops plus the sub-agents, so the single configAgent slot
// does not fit - and its record tapes live for the process lifetime, released
// at exit (F4 #6286 note 2; docs/guide/acp.md "Record Tapes"). The
// tapes earlier applies wrapped, superseded by later ones and retired on the
// agent (F2 #6274 note 3), are released with it: left open they outlived every
// switch until process exit. It is not wired into Agent.Close itself (#6260:
// a provider may be shared with running sub-agents - and no front-end calls
// that Close). A no-op for a nil agent, an agent without a provider and when
// the env feature built no tape; the fault layer is looked through, and a
// second call is a no-op on an already-closed tape.
func CloseLLMTape(agentInst *agent.Agent) {
	if agentInst == nil {
		return
	}
	closeLLMTapeOf(agentInst.Provider())
	for _, retired := range agentInst.TakeRetiredProviders() {
		closeLLMTapeOf(retired)
	}
}

// llmTapeOf is the record tape in a provider chain - the TapeProvider itself
// or the one under the fault layer, which wraps outside the tape - and nil when
// the chain holds none.
func llmTapeOf(prov provider.Provider) *provider.TapeProvider {
	if fp, ok := prov.(*provider.FaultProvider); ok {
		prov = fp.InnerProvider()
	}
	tp, _ := prov.(*provider.TapeProvider)
	return tp
}

func closeLLMTapeOf(prov provider.Provider) {
	tp := llmTapeOf(prov)
	if tp == nil {
		return
	}
	if err := tp.Close(); err != nil {
		debug.Log("provider", "GGCODE_LLM_TAPE record: releasing the tape on agent teardown: %v", err)
	}
}

func ApplySessionTokenBudget(agentInst *agent.Agent, cfg *config.Config) {
	if agentInst == nil || cfg == nil {
		return
	}

	agentInst.SetSessionTokenBudget(cfg.SessionTokenBudget)
}

func ApplySessionCostLimit(agentInst *agent.Agent, cfg *config.Config) {
	if agentInst == nil || cfg == nil {
		return
	}
	limit := cfg.SessionCostLimitUSD
	var in, out, cr, cw float64
	if limit > 0 {

		pt := cost.DefaultPricingTable()
		var rate cost.ModelRate
		if r, ok := pt.Get(cfg.Vendor, cfg.Model); ok {
			rate = r
		} else if cost.IsCodingPlanEndpoint(cfg.Endpoint) {
			rate = cost.ModelRate{Type: cost.PricingSubscription, Plan: "Coding Plan"}
		} else if plan := cost.IsSubscriptionVendor(cfg.Vendor); plan != "" {
			rate = cost.ModelRate{Type: cost.PricingSubscription, Plan: plan}
		}
		if rate.IsMetered() {
			in, out, cr, cw = rate.InputPerM, rate.OutputPerM, rate.CacheReadPerM, rate.CacheWritePerM
		} else {
			debug.Log("session-cost-limit", "limit set but model %s/%s is %s — accumulating $0", cfg.Vendor, cfg.Model, rate.Type)
		}
	}
	agentInst.SetSessionCostLimit(limit, in, out, cr, cw)
}

func ApplySessionTimeBudget(agentInst *agent.Agent, cfg *config.Config) {
	if agentInst == nil || cfg == nil {
		return
	}

	agentInst.SetSessionTimeBudget(cfg.SessionTimeBudget)
}

func ApplyToolCallBudget(agentInst *agent.Agent, cfg *config.Config) {
	if agentInst == nil || cfg == nil {
		return
	}

	agentInst.SetToolCallBudget(cfg.ToolCallBudget)
}

func ApplySessionTimeout(agentInst *agent.Agent, cfg *config.Config, isAutopilot bool) {
	if agentInst == nil || cfg == nil {
		return
	}
	timeout := agent.EffectiveSessionTimeout(cfg.SessionTimeout, isAutopilot)
	agentInst.SetSessionTimeout(timeout)
}

func SyncVendorEndpointToGlobal(cfg *config.Config, vendor, endpoint string) {
	if cfg == nil || vendor == "" || endpoint == "" {
		return
	}
	if cfg.UpsertVendorEndpoint(vendor, endpoint) {
		_ = cfg.SaveScoped("global")
	}
}

func wrapWithFallback(cfg *config.Config, primary provider.Provider, primaryResolved *config.ResolvedEndpoint) provider.Provider {
	var fallbacks []provider.Provider
	var descs []string

	appendEntry := func(fb config.FallbackConfig) {
		fbResolved, err := cfg.ResolveEndpoint(fb.Vendor, fb.Endpoint)
		if err != nil {
			debug.Log("provider", "fallback skipped: cannot resolve %s/%s: %v", fb.Vendor, fb.Endpoint, err)
			return
		}
		if fbResolved.APIKey == "" {
			debug.Log("provider", "fallback skipped: no API key for %s/%s", fb.Vendor, fb.Endpoint)
			return
		}

		fbResolved.Model = fb.Model
		fbProv, err := provider.NewProvider(fbResolved)
		if err != nil {
			debug.Log("provider", "fallback skipped: cannot create provider: %v", err)
			return
		}
		fallbacks = append(fallbacks, fbProv)
		descs = append(descs, fmt.Sprintf("%s/%s/%s", fbResolved.VendorID, fbResolved.EndpointID, fbResolved.Model))
	}

	for _, fb := range cfg.FallbackChain() {
		appendEntry(fb)
	}
	if len(fallbacks) == 0 {
		return primary
	}

	chain := append([]provider.Provider{primary}, fallbacks...)
	primaryDesc := fmt.Sprintf("%s/%s/%s", primaryResolved.VendorID, primaryResolved.EndpointID, primaryResolved.Model)
	desc := strings.Join(append([]string{primaryDesc}, descs...), " -> ")
	debug.Log("provider", "fallback chain enabled: %s", desc)
	return provider.NewCascadeProvider(chain, desc)
}

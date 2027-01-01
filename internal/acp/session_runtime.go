package acp

import (
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// processRuntime is what one ACP process shares by all its sessions: the
// application's runtime core - the configured MCP servers, plugins, memory
// stores and the skills of the directory the process serves - next to the
// directory the core was built for.
type processRuntime struct {
	core       *agentruntime.InteractiveRuntimeCore
	workingDir string
}

// SessionRuntime is what one session runs on besides its agent, so that an
// ACP session has what an interactive one has: the same tools, skills,
// memory, MCP servers, plugins and sub-agents.
//
// registry is the session's tool scope, a scope of the process registry: the
// session sees everything the process provides, and what it holds itself -
// its MCP servers, the tools bound to its agent, the dispatchers its loops
// install - stays its own. The provider is the one the session's model
// selection resolves to; a client's model choice replaces it, also for a
// turn in flight.
//
// A runtime is built before the session goes live and is read-only from then
// on, except for the provider.
type SessionRuntime struct {
	registry      *tool.Registry
	commands      *commands.Manager
	globalMemory  *memory.AutoMemory
	projectMemory *memory.AutoMemory
	subAgents     *subagent.Manager
	workingDir    string
	core          *agentruntime.InteractiveRuntimeCore
	cfg           *config.Config
	onUsage       func(provider.TokenUsage)

	mu       sync.Mutex
	provider provider.Provider
	resolved *config.ResolvedEndpoint

	// policyMu guards policyProvider and checkpointSinkProvider: the sources of
	// the permission policy a sub-agent inherits and of the checkpoint stack its
	// edits record in. The loop of the session sets them once it has built the
	// session's policy and agent; a spawn reads them, so a mode switch that
	// happened in between is followed by children created afterwards.
	policyMu               sync.RWMutex
	policyProvider         func() permission.PermissionPolicy
	checkpointSinkProvider func() *checkpoint.Manager
}

// SetRuntime hands the handler the application's runtime core, built for
// workingDir. Sessions then run on it (see SessionRuntime); without one they
// have the bare tools and the plain system prompt.
func (h *Handler) SetRuntime(core *agentruntime.InteractiveRuntimeCore, workingDir string) {
	h.process = &processRuntime{core: core, workingDir: workingDir}
}

func (s *Session) setRuntime(rt *SessionRuntime) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtime = rt
}

// Runtime is what the session runs on; nil until the handler set it up.
func (s *Session) Runtime() *SessionRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtime
}

// Provider is the provider the session's next agent runs on, and the endpoint
// it was built from.
func (r *SessionRuntime) Provider() (provider.Provider, *config.ResolvedEndpoint) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.provider, r.resolved
}

// SetProvider makes prov the session's provider, built from resolved. The
// session's agents - its sub-agents, its skill tool - are bound to the
// provider: a runtime that had none gets them now.
func (r *SessionRuntime) SetProvider(prov provider.Provider, resolved *config.ResolvedEndpoint) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.provider = prov
	r.resolved = resolved
	r.mu.Unlock()
	r.registerAgents()
}

// Resolved is the endpoint the session's provider runs against.
func (r *SessionRuntime) Resolved() *config.ResolvedEndpoint {
	_, resolved := r.Provider()
	return resolved
}

// SetPermissionPolicyProvider makes fn the source of the permission policy a
// sub-agent inherits. The session's loop sets it once it built the policy;
// the sub-agent factory reads it when it spawns a child, so a mode the user
// switched to reaches the children created afterwards.
func (r *SessionRuntime) SetPermissionPolicyProvider(fn func() permission.PermissionPolicy) {
	if r == nil {
		return
	}
	r.policyMu.Lock()
	r.policyProvider = fn
	r.policyMu.Unlock()
}

// permissionPolicy is the policy a sub-agent created now inherits. It is nil
// when no loop has set a provider yet - before the session's first turn, say -
// and the caller then keeps the legacy behavior: a child without an
// agent-level policy. The provider is called outside the lock because the
// policy it reads belongs to the loop, not to this runtime.
func (r *SessionRuntime) permissionPolicy() permission.PermissionPolicy {
	if r == nil {
		return nil
	}
	r.policyMu.RLock()
	fn := r.policyProvider
	r.policyMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// SetCheckpointSinkProvider makes fn the source of the checkpoint manager a
// sub-agent records its edits in (#6377 follow-up). The session's loop sets it
// once it built the session's agent; the sub-agent factory reads it when it
// spawns a child. A child owns no manager of its own - before the saver was
// scoped to the acting agent its writes reached this stack through the global
// hook - so without the sink they would record nowhere. The sink grants the
// child no undo rights over the session's stack.
func (r *SessionRuntime) SetCheckpointSinkProvider(fn func() *checkpoint.Manager) {
	if r == nil {
		return
	}
	r.policyMu.Lock()
	r.checkpointSinkProvider = fn
	r.policyMu.Unlock()
}

// checkpointSink is the manager a sub-agent created now records in: nil when
// no loop has set a provider yet or the session's agent has no manager, and
// the child then records nowhere, as before. Called outside the lock, like
// permissionPolicy.
func (r *SessionRuntime) checkpointSink() *checkpoint.Manager {
	if r == nil {
		return nil
	}
	r.policyMu.RLock()
	fn := r.checkpointSinkProvider
	r.policyMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// Close stops what belongs to this session alone.
func (r *SessionRuntime) Close() {
	if r == nil {
		return
	}
	if r.subAgents != nil {
		r.subAgents.Shutdown()
	}
}

// newSessionRuntime builds what a session runs on: a tool scope over the
// process registry and, when the process has the runtime core, the session's
// skills, memory, sub-agents and provider.
func (h *Handler) newSessionRuntime(session *Session) *SessionRuntime {
	base := h.toolRegistry
	if base == nil {
		base = tool.NewRegistry()
	}
	rt := &SessionRuntime{registry: base.NewScope(), workingDir: session.CWD}
	if h.process == nil || h.process.core == nil {
		return rt
	}
	rt.core = h.process.core
	rt.cfg = h.cfg
	rt.onUsage = func(usage provider.TokenUsage) { h.recordUsage(session, usage) }
	h.attachCore(rt, session.CWD)

	// The session runs on its own selection when the client made one, else on
	// the one the process configuration selects; either comes with the
	// fallback chain. A selection that does not resolve (a stored one whose
	// endpoint lost its credentials, say) leaves the session on what the
	// process started with.
	resolved, prov, err := h.resolveSelection(session)
	if err != nil {
		debug.Log("acp", "session %s: model selection did not resolve: %v", session.ID, err)
		resolved, _ = h.cfg.ResolveActiveEndpoint()
		prov = h.prov
	}
	rt.SetProvider(prov, resolved)
	return rt
}

// resolveSelection resolves the selection a session runs on: the one the
// client chose for it, else the one the process configuration selects.
func (h *Handler) resolveSelection(session *Session) (*config.ResolvedEndpoint, provider.Provider, error) {
	if sel := session.Selection(); sel != nil {
		return agentruntime.ResolveSelection(h.cfg, sel.Vendor, sel.Endpoint, sel.Model)
	}
	return agentruntime.ResolveCurrentSelection(h.cfg)
}

// recordUsage books one LLM response - a sub-agent's or a forked skill's -
// onto the session, at the rate of the model the session runs on.
func (h *Handler) recordUsage(session *Session, usage provider.TokenUsage) {
	vendor, endpoint, model := h.sessionModel(session)
	session.AddUsage(vendor, endpoint, model, usage)
}

// sessionModel is the vendor, endpoint and model the session currently runs
// on, as far as known.
func (h *Handler) sessionModel(session *Session) (vendor, endpoint, model string) {
	if rt := session.Runtime(); rt != nil {
		if _, resolved := rt.Provider(); resolved != nil {
			return resolved.VendorID, resolved.EndpointID, resolved.Model
		}
	}
	if sel := session.Selection(); sel != nil {
		return sel.Vendor, sel.Endpoint, sel.Model
	}
	if h.cfg != nil {
		return h.cfg.Vendor, h.cfg.Endpoint, h.cfg.Model
	}
	return "", "", ""
}

// attachCore connects the session to the shared runtime core. What the core
// holds for the directory the process serves is reused as it is; a session
// that lives elsewhere gets its own skills, project memory and memory tools.
func (h *Handler) attachCore(rt *SessionRuntime, cwd string) {
	core := rt.core
	ownDirectory := h.process.workingDir != "" && sameDirectory(h.process.workingDir, cwd)

	rt.commands = core.CommandManager
	if !ownDirectory || rt.commands == nil {
		rt.commands = commands.NewManager(cwd)
		if core.MCPManager != nil {
			rt.commands.SetExtraProviders(func() []*commands.Command {
				return agentruntime.BuildMCPSkillCommands(core.MCPManager.SnapshotMCP())
			})
		}
	}

	rt.globalMemory = core.AutoMemory
	rt.projectMemory = core.ProjectAutoMem
	if !ownDirectory {
		rt.projectMemory = memory.NewProjectAutoMemory(cwd)
		rt.registerMemoryTools()
	}
}

func sameDirectory(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// registerMemoryTools gives the scope memory tools that write this session's
// project memory. They take the place of the core's, which hold the process
// directory's.
func (r *SessionRuntime) registerMemoryTools() {
	_ = r.registry.Register(tool.NewSaveMemoryTool(r.globalMemory, r.projectMemory))
	_ = r.registry.Register(tool.NewDeleteMemoryTool(r.globalMemory, r.projectMemory))
	_ = r.registry.Register(tool.NewListMemoryTool(r.globalMemory, r.projectMemory))
	_ = r.registry.Register(tool.NewMemoryRecallTool(r.globalMemory, r.projectMemory))
}

// registerAgents gives the session its sub-agents and its skills: the
// sub-agent tool family, the skill tool and create_skill, all bound to the
// session's directory and to the session's provider.
func (rt *SessionRuntime) registerAgents() {
	prov, _ := rt.Provider()
	// Once a session has its agents they stay: a later provider switch reaches
	// them through the getter they already hold.
	if rt.commands == nil || rt.cfg == nil || prov == nil || rt.subAgents != nil {
		return
	}
	cfg := rt.cfg
	cwd := rt.workingDir

	providerGetter := func() provider.Provider {
		p, _ := rt.Provider()
		return p
	}
	// The models a sub-agent may be given are those of the endpoint the
	// session runs on.
	availableModels := func() []string {
		if _, resolved := rt.Provider(); resolved != nil && len(resolved.Models) > 0 {
			return resolved.Models
		}
		if vc, ok := cfg.Vendors[cfg.Vendor]; ok {
			if ep, ok := vc.Endpoints[cfg.Endpoint]; ok {
				return ep.Models
			}
		}
		return nil
	}
	agentFactory := func(p provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
		a := agent.NewAgent(p, tools.(*tool.Registry), systemPrompt, maxTurns)
		a.SetWorkingDir(cwd)
		// #6377 follow-up: the child's edits record on the session's stack.
		a.SetCheckpointRecordSink(rt.checkpointSink())
		// A sub-agent inherits the session's policy as it stands at spawn
		// time, so the mode the user switched to reaches children created
		// after it. No approval handler is installed: a policy Ask fails
		// closed, and only the session's own agent puts questions to the
		// client. Before the session's first turn there is no policy to
		// inherit; the child then keeps the legacy behavior and runs without
		// an agent-level gate.
		policy := rt.permissionPolicy()
		if policy == nil {
			debug.Log("acp", "session in %s: sub-agent spawned before a permission policy was available; it runs without an agent-level policy", cwd)
			return a
		}
		a.SetPermissionPolicy(policy)
		return a
	}
	promptBuilder := rt.subAgentPromptBuilder(cfg, cwd)

	mgr := agentruntime.NewSubAgentManager(cfg.SubAgents, rt.registry, prov, providerGetter, availableModels, cwd, rt.onUsage, nil, agentFactory, promptBuilder)
	_ = rt.registry.Register(tool.CancelAgentTool{Manager: mgr})
	rt.subAgents = mgr

	_ = rt.registry.Register(agentruntime.NewSkillTool(rt.commands, rt.core.MCPManager, prov, rt.registry, agentFactory, cwd, rt.onUsage, nil, promptBuilder))
	_ = rt.registry.Register(tool.CreateSkillTool{CommandMgr: rt.commands, WorkingDir: cwd})
}

// subAgentPromptBuilder builds the system prompt of the session's sub-agents
// from the session's own tool scope, skills and memory.
func (r *SessionRuntime) subAgentPromptBuilder(cfg *config.Config, cwd string) func(task, agentType string) string {
	return func(task, agentType string) string {
		return agentruntime.BuildSubAgentSystemPrompt(agentruntime.SubAgentPromptContext{
			Cfg:              cfg,
			WorkingDir:       cwd,
			Registry:         r.registry,
			CommandMgr:       r.commands,
			GlobalAutoMem:    r.globalMemory,
			ProjectAutoMem:   r.projectMemory,
			GitStatus:        func() string { return agentruntime.GitStatusSummary(cwd) },
			RemoteAgentsInfo: func() string { return "" },
		}, task, agentType)
	}
}

// expandSlashCommand expands "/name args" into the command's template when
// name is one of the user's slash commands, as the interactive app does when
// the user types it. Any other prompt is returned as it is.
//
// An ACP client sends a command the user picked as the prompt text itself
// (ACP "Slash Commands"), so the expansion has to happen here.
func (r *SessionRuntime) expandSlashCommand(prompt []ContentBlock) []ContentBlock {
	if r == nil || r.commands == nil || len(prompt) == 0 {
		return prompt
	}
	first := prompt[0]
	if (first.Type != "" && first.Type != "text") || !strings.HasPrefix(first.Text, "/") {
		return prompt
	}
	name, args := splitCommandText(strings.TrimPrefix(first.Text, "/"))
	cmd, ok := r.commands.UserSlashCommands()[name]
	if !ok || cmd == nil {
		return prompt
	}
	r.commands.RecordUsage(name)

	expanded := append([]ContentBlock(nil), prompt...)
	expanded[0].Text = cmd.Expand(map[string]string{"DIR": r.workingDir, "ARGS": args})
	return expanded
}

// splitCommandText separates a command's name from the text after it.
func splitCommandText(text string) (name, args string) {
	cut := strings.IndexFunc(text, unicode.IsSpace)
	if cut < 0 {
		return text, ""
	}
	return text[:cut], strings.TrimSpace(text[cut:])
}

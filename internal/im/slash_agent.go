package im

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/usage"
)

func BuildCrossSessionCostSummary() (string, error) {
	return "Cross-session cost totals are being rebuilt on the live usage pipeline (#2150). Session /cost is available.", nil
}

func (b *DaemonBridge) liveAgent() *agent.Agent {
	b.mu.Lock()
	a := b.agent
	b.mu.Unlock()
	return a
}

// AgentSlashDeps is the SlashDeps implementation over a live agent. The daemon
// bridge and the opentui frontend (cmd/ggcode) share it so the IM command
// registry - including the im.remote_dangerous_commands gate on /mode - behaves
// the same whichever frontend owns the session (#2185/#2205).
type AgentSlashDeps struct {
	// Agent returns the live agent, or nil when none is attached.
	Agent func() *agent.Agent
	// WorkingDir scopes the instance-config lookup for the /mode gate and git diff.
	WorkingDir string
	// RemoteDangerous overrides the im.remote_dangerous_commands config lookup
	// (tests). nil reads the instance config like the daemon does.
	RemoteDangerous *bool
	// SwitchModeFn, when set, applies /mode through the frontend's own switch
	// path so its UI shows the new mode; nil switches the agent's policy here.
	SwitchModeFn func(mode string) error
	// Etunnel, when set, backs /et; nil makes /et unavailable over IM.
	Etunnel func(args []string) (string, error)
}

func (d *AgentSlashDeps) agent() *agent.Agent {
	if d.Agent == nil {
		return nil
	}
	return d.Agent()
}

func (d *AgentSlashDeps) EtunnelControl(args []string) (string, error) {
	if d.Etunnel == nil {
		return "", fmt.Errorf("etunnel control not available in this mode")
	}
	return d.Etunnel(args)
}

// slashDeps is the AgentSlashDeps view of the daemon bridge; every SlashDeps
// method below delegates to it so both frontends run the same code.
func (b *DaemonBridge) slashDeps() *AgentSlashDeps {
	b.mu.Lock()
	dir := b.workingDir
	b.mu.Unlock()
	return &AgentSlashDeps{
		Agent:           b.liveAgent,
		WorkingDir:      dir,
		RemoteDangerous: b.remoteDangerousOverride,
		Etunnel:         b.EtunnelControl,
	}
}

func (b *DaemonBridge) SessionCostSummary() (string, error) {
	return b.slashDeps().SessionCostSummary()
}
func (b *DaemonBridge) SessionUsageSummary() (string, error) {
	return b.slashDeps().SessionUsageSummary()
}
func (b *DaemonBridge) CurrentMode() string            { return b.slashDeps().CurrentMode() }
func (b *DaemonBridge) SwitchMode(name string) error   { return b.slashDeps().SwitchMode(name) }
func (b *DaemonBridge) ToolList() (string, error)      { return b.slashDeps().ToolList() }
func (b *DaemonBridge) ModifiedFiles() (string, error) { return b.slashDeps().ModifiedFiles() }
func (b *DaemonBridge) GitDiff(args []string) (string, error) {
	return b.slashDeps().GitDiff(args)
}
func (b *DaemonBridge) RefusalSummary() (string, error)     { return b.slashDeps().RefusalSummary() }
func (b *DaemonBridge) ForgetRefusal(n int) (string, error) { return b.slashDeps().ForgetRefusal(n) }
func (b *DaemonBridge) ClearRefusals() (string, error)      { return b.slashDeps().ClearRefusals() }

func (b *DaemonBridge) remoteDangerousAllowed() bool { return b.slashDeps().remoteDangerousAllowed() }

func (d *AgentSlashDeps) SessionCostSummary() (string, error) {
	return BuildCrossSessionCostSummary()
}

func (d *AgentSlashDeps) SessionUsageSummary() (string, error) {

	cfg := config.LoadInstanceConfig(d.WorkingDir)
	if cfg == nil || cfg.Vendor == "" {
		return "usage: no active vendor", nil
	}
	baseURL, apiKey := "", ""
	if v, ok := cfg.Vendors[cfg.Vendor]; ok {
		if ep, ok := v.Endpoints[cfg.Endpoint]; ok {
			baseURL, apiKey = ep.BaseURL, ep.APIKey
		}
	}
	if apiKey == "" {
		return fmt.Sprintf("usage: %s (no API key resolved for the active endpoint)", cfg.Vendor), nil
	}

	probeID := imUsageService().Resolve(baseURL)
	if probeID == "" {
		return fmt.Sprintf("usage: %s (no usage probe for this endpoint)", cfg.Vendor), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := imUsageService().Get(ctx, probeID, baseURL, apiKey)
	return usage.RenderText(probeID, info, err), nil
}

var imUsageServiceOnce sync.Once
var imUsageServiceInst *usage.Service

func imUsageService() *usage.Service {
	imUsageServiceOnce.Do(func() {
		imUsageServiceInst = usage.DefaultService()
	})
	return imUsageServiceInst
}

func (d *AgentSlashDeps) CurrentMode() string {
	a := d.agent()
	if a == nil {
		return "(no agent attached)"
	}
	return a.PermissionPolicy().Mode().String()
}

func (d *AgentSlashDeps) SwitchMode(name string) error {

	if !permission.IsValidPermissionMode(name) {
		return fmt.Errorf("unknown permission mode %q (valid: supervised, bypass; legacy aliases auto/autopilot normalize)", name)
	}
	newMode := permission.ParsePermissionMode(name)
	if (newMode == permission.BypassMode || newMode == permission.AutopilotMode) &&
		!d.remoteDangerousAllowed() {
		return fmt.Errorf("switching to %s over IM requires the im.remote_dangerous_commands opt-in (config yaml) - refusing zero-confirmation privilege escalation (#2185/#2205)", newMode)
	}
	if d.SwitchModeFn != nil {
		return d.SwitchModeFn(newMode.String())
	}
	a := d.agent()
	if a == nil {
		return fmt.Errorf("no agent attached")
	}
	policy := a.PermissionPolicy()
	cp, ok := policy.(*permission.ConfigPolicy)
	if !ok {
		return fmt.Errorf("mode switching not supported by the active policy (%T)", policy)
	}
	cp.SetMode(newMode)
	return nil
}

func (d *AgentSlashDeps) remoteDangerousAllowed() bool {
	if d.RemoteDangerous != nil {
		return *d.RemoteDangerous
	}
	cfg := config.LoadInstanceConfig(d.WorkingDir)
	return cfg != nil && cfg.IM.RemoteDangerousCommands
}

func (d *AgentSlashDeps) ToolList() (string, error) {
	a := d.agent()
	if a == nil {
		return "No agent attached.", nil
	}
	reg := a.ToolRegistry()
	if reg == nil {
		return "Tool registry not available.", nil
	}
	tools := reg.List()
	if len(tools) == 0 {
		return "No tools registered.", nil
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name() < tools[j].Name() })
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Available tools (%d):\n\n", len(tools)))
	for _, t := range tools {
		desc := t.Description()
		if len(desc) > 120 {

			r := []rune(desc)
			if len(r) > 117 {
				desc = string(r[:117]) + "..."
			}
		}
		sb.WriteString(fmt.Sprintf("  %-20s %s\n", t.Name(), desc))
	}
	return sb.String(), nil
}

func (d *AgentSlashDeps) ModifiedFiles() (string, error) {
	a := d.agent()
	if a == nil {
		return "No agent attached.", nil
	}
	cpMgr := a.CheckpointManager()
	if cpMgr == nil {
		return "Checkpoints not available.", nil
	}
	files := cpMgr.ModifiedFiles()
	if len(files) == 0 {
		return "No files modified yet this session.", nil
	}
	totalEdits := 0
	for _, f := range files {
		totalEdits += f.Edits
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Modified files (%d, %d edits):\n\n", len(files), totalEdits))
	for _, f := range files {
		flag := ""
		if f.IsNew {
			flag = " (new)"
		}
		sb.WriteString(fmt.Sprintf("  %s - %d edits%s\n", f.Path, f.Edits, flag))
	}
	return sb.String(), nil
}

func SanitizeGitDiffArgs(args []string) []string {
	allowed := map[string]bool{
		"--cached": true, "--stat": true, "--numstat": true,
		"--shortstat": true, "--name-only": true, "--name-status": true,
	}
	var out []string
	pastSeparator := false
	for _, a := range args {
		if pastSeparator {
			out = append(out, a)
			continue
		}
		if a == "--" {
			pastSeparator = true
			out = append(out, a)
			continue
		}
		if allowed[a] {
			out = append(out, a)
			continue
		}

		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

func (d *AgentSlashDeps) GitDiff(args []string) (string, error) {
	dir := d.WorkingDir
	gitArgs := append([]string{"diff"}, SanitizeGitDiffArgs(args)...)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {

		first := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
		if first != "" {
			return "", fmt.Errorf("git diff: %v (%s)", err, first)
		}
		return "", fmt.Errorf("git diff: %v", err)
	}
	trimmed := strings.TrimRight(string(out), "\n")
	if trimmed == "" {

		return "No changes.", nil
	}
	return trimmed, nil
}

// RefusalSummary backs the IM /refusals command: the persisted user-refusal
// ledger exactly as the TUI command lists it.
func (d *AgentSlashDeps) RefusalSummary() (string, error) {
	a := d.agent()
	if a == nil {
		return "No agent attached.", nil
	}
	return a.RefusalSummary(), nil
}

// ForgetRefusal drops the 1-based entry the user picked from /refusals. This is
// the user-only surgical path: the tool gate blocks every agent write to the
// ledger file, and an IM turn records nothing by itself (entry-point inhibit).
func (d *AgentSlashDeps) ForgetRefusal(n int) (string, error) {
	a := d.agent()
	if a == nil {
		return "", fmt.Errorf("no agent attached")
	}
	if ex := a.ForgetRefusal(n); ex != "" {
		return fmt.Sprintf("Forgot refusal #%d: %q", n, ex), nil
	}
	return fmt.Sprintf("No refusal #%d - run /refusals to list entries.", n), nil
}

// ClearRefusals wipes the persisted refusal ledger on the user's explicit
// /refusals clear over IM (same semantics as the TUI command).
func (d *AgentSlashDeps) ClearRefusals() (string, error) {
	a := d.agent()
	if a == nil {
		return "", fmt.Errorf("no agent attached")
	}
	a.ClearRefusals()
	return "Refusal ledger cleared.", nil
}

var _ SlashDeps = (*DaemonBridge)(nil)

var _ = provider.TokenUsage{}

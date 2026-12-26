package agentruntime

import (
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/permission"
)

func InteractivePermissionMode(cfg *config.Config, bypass bool) permission.PermissionMode {
	return InteractivePermissionModeWithDefault(cfg, bypass, "")
}

func InteractivePermissionModeWithDefault(cfg *config.Config, bypass bool, defaultMode string) permission.PermissionMode {
	modeStr := defaultMode
	if cfg != nil && cfg.DefaultMode != "" {
		modeStr = cfg.DefaultMode
	}
	mode := permission.ParsePermissionMode(modeStr)
	if bypass {
		mode = permission.BypassMode
	}
	return mode
}

func BuildInteractivePermissionPolicy(cfg *config.Config, workingDir string, bypass bool) permission.PermissionPolicy {
	if cfg == nil {
		return nil
	}
	allowedDirs := cfg.ExpandAllowedDirs(workingDir)
	rules := make(map[string]permission.Decision)
	for toolName, perm := range cfg.ToolPerms {
		switch config.ToolPermission(perm) {
		case "allow":
			rules[toolName] = permission.Allow
		case "deny":
			rules[toolName] = permission.Deny
		default:
			rules[toolName] = permission.Ask
		}
	}
	mode := InteractivePermissionMode(cfg, bypass)
	policy := permission.NewConfigPolicyWithMode(rules, allowedDirs, mode)
	ApplyPersistedPermissionRules(policy, permission.RulesFilePath(config.ConfigDir()))
	return policy
}

// ApplyPersistedPermissionRules layers the persisted permission_rules.json
// (deny overrides, ask pins, command allow/deny patterns, "always allow")
// onto a built policy - the same layer for every entry point. A corrupt file
// fails closed: persisted deny rules and ask pins are mode-independent, so
// treating it as "no rules" would let a bypass session auto-run exactly the
// commands the user had forbidden; a cruise-mode policy drops to supervised
// (ask) for this session until the file is fixed. pipe mode used to skip this
// layer entirely, so a TUI-saved `deny` was silently ignored under `ggcode -p`
// (supervised mode allows an unruled tool).
func ApplyPersistedPermissionRules(policy *permission.ConfigPolicy, rulesPath string) {
	if policy == nil {
		return
	}
	if data, err := permission.LoadRulesStrict(rulesPath); err != nil {
		debug.Log("permission", "rules file %s is unusable (%v): persisted deny/ask rules are NOT applied; falling back to supervised (ask) mode - fix or delete the file to restore", rulesPath, err)
		if policy.Mode().IsCruiseMode() {
			policy.SetMode(permission.SupervisedMode)
		}
	} else {
		data.ApplyToPolicy(policy)
	}
}

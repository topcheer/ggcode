package tool

import (
	"sort"
	"testing"
)

// teammateExtraAllowedTools are collaboration tools that are blocked for a
// one-shot sub-agent but are the whole point of a teammate seat. Everything
// else a teammate may hold comes from childAllowedToolNames; TeammateDeniedTools
// wins over both. A new tool outside all three sets fails the audit.
var teammateExtraAllowedTools = map[string]bool{
	"send_message":        true,
	"teammate_results":    true,
	"report_to_leader":    true,
	"teammate_list":       true,
	"swarm_task_create":   true,
	"swarm_task_claim":    true,
	"swarm_task_complete": true,
	"swarm_task_list":     true,
	"task_create":         true,
	"task_get":            true,
	"task_list":           true,
	"task_update":         true,
	"task_stop":           true,
}

func teammateDeniedSet() map[string]bool {
	denied := make(map[string]bool, len(TeammateDeniedTools))
	for _, name := range TeammateDeniedTools {
		denied[name] = true
	}
	return denied
}

func teammateUnclassifiedTools(reg *Registry) []string {
	denied := teammateDeniedSet()
	var missing []string
	for _, name := range reg.ToolNames() {
		if denied[name] || childAllowedToolNames[name] || teammateExtraAllowedTools[name] {
			continue
		}
		missing = append(missing, name)
	}
	sort.Strings(missing)
	return missing
}

func TestTeammateToolBoundaryAudit(t *testing.T) {
	reg := NewRegistry()
	if err := RegisterBuiltinTools(reg, nil, t.TempDir(), nil, nil); err != nil {
		t.Fatalf("register builtins: %v", err)
	}
	// Sensitive tools live beside the builtins in the real session registry;
	// they must be classified as denied for teammates too.
	for _, tl := range sensitiveChildTools() {
		if _, exists := reg.Get(tl.Name()); exists {
			continue
		}
		if err := reg.Register(tl); err != nil {
			t.Fatalf("register %s: %v", tl.Name(), err)
		}
	}
	// Collaboration and board tools (registered by the CLI/desktop wiring).
	for name := range teammateExtraAllowedTools {
		if _, exists := reg.Get(name); exists {
			continue
		}
		if err := reg.Register(boundaryStubTool{name: name}); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}

	if missing := teammateUnclassifiedTools(reg); len(missing) > 0 {
		t.Fatalf("tools neither TeammateDeniedTools nor explicitly teammate-safe: %v (classify the tool in teammate_tools.go or the audit lists)", missing)
	}

	denied := teammateDeniedSet()
	for name := range childAllowedToolNames {
		if denied[name] {
			t.Errorf("tool %q is both teammate-allowed (child-safe surface) and teammate-denied", name)
		}
	}
	for name := range teammateExtraAllowedTools {
		if denied[name] {
			t.Errorf("collaboration tool %q is also in TeammateDeniedTools", name)
		}
	}

	teammateReg := TeammateRegistry(reg, nil)
	for _, tl := range sensitiveChildTools() {
		if _, ok := teammateReg.Get(tl.Name()); ok {
			t.Errorf("sensitive tool %q reached the teammate registry", tl.Name())
		}
	}
	for _, name := range []string{"send_message", "teammate_results", "report_to_leader", "teammate_list", "swarm_task_create", "swarm_task_claim", "swarm_task_complete", "swarm_task_list"} {
		if _, ok := teammateReg.Get(name); !ok {
			t.Errorf("collaboration tool %q must stay available to teammates", name)
		}
	}
}

func TestTeammateBoundaryAuditFlagsUnclassifiedTool(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(boundaryStubTool{name: "brand_new_session_tool"}); err != nil {
		t.Fatal(err)
	}
	missing := teammateUnclassifiedTools(reg)
	if len(missing) != 1 || missing[0] != "brand_new_session_tool" {
		t.Fatalf("unclassified tools = %v, want [brand_new_session_tool]", missing)
	}
}

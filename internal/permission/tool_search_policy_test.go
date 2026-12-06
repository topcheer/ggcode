package permission

import (
	"encoding/json"
	"testing"
)

// tool_search is not a registry entry, so only the policy's default decision
// stands between the search and the model. Deferred disclosure is on by
// default: an unconfigured policy must let the search through in every mode,
// or each search nags the user. An explicit user rule still wins.
func TestToolSearchAllowedInEveryMode(t *testing.T) {
	args := json.RawMessage(`{"query":"cloudflare d1"}`)
	for _, mode := range []PermissionMode{SupervisedMode, AutoMode, PlanMode, BypassMode, AutopilotMode} {
		d, err := NewConfigPolicyWithMode(nil, nil, mode).Check("tool_search", args)
		if err != nil || d != Allow {
			t.Fatalf("mode %v: got %v, %v; want Allow", mode, d, err)
		}
	}

	for _, tc := range []struct {
		mode PermissionMode
		rule Decision
		want Decision
	}{
		{SupervisedMode, Deny, Deny},
		{BypassMode, Deny, Deny},
		{PlanMode, Ask, Ask},
		{SupervisedMode, Allow, Allow},
	} {
		d, err := NewConfigPolicyWithMode(map[string]Decision{"tool_search": tc.rule}, nil, tc.mode).Check("tool_search", args)
		if err != nil || d != tc.want {
			t.Fatalf("mode %v with rule %v: got %v, %v; want %v", tc.mode, tc.rule, d, err, tc.want)
		}
	}
}

package agent

import (
	"encoding/json"
	"testing"
)

func TestCapturePlan_Empty(t *testing.T) {
	s := newPlanDriftState()
	s.capturePlan("")
	if s.captured {
		t.Error("empty plan should not set captured=true")
	}
}

// #plan-repair-verdict: `fired` is now only set after the terminal
// (abandon) verdict; monitoring escalates instead of fire-once. The
// silence contract is pinned on the verdict cap instead.

// cap reached: terminal verdict emitted

func TestExtractPlanFromArgs(t *testing.T) {
	args := json.RawMessage(`{"plan": "## Plan\n- Step 1\n- Step 2", "description": "test"}`)
	plan := extractPlanFromArgs(args)
	if plan == "" {
		t.Fatal("expected non-empty plan")
	}
	if !containsPD(plan, "Step 1") {
		t.Error("expected plan to contain 'Step 1'")
	}
}

func TestExtractPlanFromArgs_Invalid(t *testing.T) {
	args := json.RawMessage(`{invalid json}`)
	plan := extractPlanFromArgs(args)
	if plan != "" {
		t.Error("expected empty plan for invalid JSON")
	}
}

func TestExtractKeywords(t *testing.T) {
	kw := extractKeywords("Edit `configLoader.go` and update Settings struct")
	found := false
	for _, k := range kw {
		if k == "configloader.go" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected to find 'configloader.go' in keywords: %v", kw)
	}
}

func TestStripNumberedPrefix(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"1. Hello", "Hello"},
		{"2) World", "World"},
		{"10. Test item", "Test item"},
		{"No number", ""},
		{"1.", ""},
	}
	for _, tt := range tests {
		got := stripNumberedPrefix(tt.input)
		if got != tt.want {
			t.Errorf("stripNumberedPrefix(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func containsPD(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsStrPD(s, substr))
}

func containsStrPD(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestCapturePlan_BulletItems(t *testing.T) {
	s := newPlanDriftState()
	plan := `## Implementation Plan

- Add ` + "`plan_drift.go`" + ` to internal/agent/
- Wire planDrift into agent.go struct
- Write tests for plan drift detection
- Update docs/guide/ with plan drift info`

	s.capturePlan(plan)

	if !s.captured {
		t.Fatal("expected captured=true")
	}
	if len(s.items) != 5 {
		t.Fatalf("expected 5 items (1 heading + 4 bullets), got %d", len(s.items))
	}

	found := false
	for _, item := range s.items {
		for _, kw := range item.Keywords {
			if kw == "plan_drift.go" {
				found = true
			}
		}
	}
	if !found {
		t.Error("expected to find 'plan_drift.go' keyword")
	}
}

func TestCapturePlan_NumberedItems(t *testing.T) {
	s := newPlanDriftState()
	plan := `1. Create ParseSpec in specparser.go
2. Add ValidateSpec function
3. Wire SpecToTasks converter`

	s.capturePlan(plan)

	if len(s.items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(s.items))
	}
}

func TestCapturePlan_HeadingItems(t *testing.T) {
	s := newPlanDriftState()
	plan := `## Phase 1: Core Implementation
Content...
## Phase 2: Testing
Content...
## Phase 3: Documentation`

	s.capturePlan(plan)

	if len(s.items) != 3 {
		t.Fatalf("expected 3 heading items, got %d", len(s.items))
	}
}

func TestCapturePlan_SkipsNonActionable(t *testing.T) {
	s := newPlanDriftState()
	plan := `- Note: this is just context
- Summary: overview of work
- Estimated time: 2 hours`

	s.capturePlan(plan)

	if len(s.items) != 0 {
		t.Fatalf("expected 0 actionable items, got %d", len(s.items))
	}
}

func TestPlanDriftReset(t *testing.T) {
	s := newPlanDriftState()
	s.captured = true
	s.fired = true
	s.items = []planItem{{Text: "test"}}
	s.reset()
	if s.captured || s.fired || len(s.items) != 0 {
		t.Error("reset did not clear state")
	}
}

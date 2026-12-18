//go:build goolm

package provider

import (
	"encoding/json"
	"testing"
)

func TestResolveNoIndexToolCallSlot(t *testing.T) {

	mk := func() map[int]*ToolCallDelta {
		return map[int]*ToolCallDelta{
			0: {Index: 0, ID: "call_A", Name: "mkdir", Arguments: json.RawMessage(`{"path":"x"}`)},
		}
	}

	if got := resolveNoIndexToolCallSlot(nil, "", 0); got != 0 {
		t.Errorf("empty map + no ID: got slot %d, want 0", got)
	}
	if got := resolveNoIndexToolCallSlot(mk(), "call_A", 0); got != 0 {
		t.Errorf("same ID must reuse slot 0, got %d", got)
	}
	if got := resolveNoIndexToolCallSlot(mk(), "call_B", 0); got != 1 {
		t.Errorf("distinct ID must open a new slot, got %d, want 1", got)
	}

	unlabeled := map[int]*ToolCallDelta{0: {Index: 0}}
	if got := resolveNoIndexToolCallSlot(unlabeled, "call_A", 0); got != 0 {
		t.Errorf("unlabeled slot 0 must be claimable, got %d", got)
	}

	two := map[int]*ToolCallDelta{
		0: {Index: 0, ID: "call_A"},
		1: {Index: 1, ID: "call_B"},
	}
	if got := resolveNoIndexToolCallSlot(two, "call_C", 0); got != 2 {
		t.Errorf("third distinct ID must open slot 2, got %d", got)
	}
	// #722 kept the id-less fallback on slot 0. That is only correct for a
	// single index-less call: an index-less gateway streams one tool_call per
	// delta, so a continuation chunk (arguments only) belongs to the most
	// recently created/extended slot - with two parallel calls slot 0 merged
	// call_B's arguments into call_A and left call_B empty.
	if got := resolveNoIndexToolCallSlot(two, "", 0); got != 0 {
		t.Errorf("ID-less continuation with no last slot falls back to slot 0, got %d", got)
	}
	if got := resolveNoIndexToolCallSlot(two, "", 1); got != 1 {
		t.Errorf("ID-less continuation must extend the most recent slot, got %d, want 1", got)
	}
	if got := resolveNoIndexToolCallSlot(two, "", 7); got != 0 {
		t.Errorf("ID-less continuation with a flushed last slot falls back to slot 0, got %d", got)
	}
}

func TestOpenAIUsageBackfillCondition(t *testing.T) {

	cases := []struct {
		name        string
		usage       *TokenUsage
		outputChars int
		wantBackfil bool
	}{
		{"nil usage stays on estimation path", nil, 100, false},
		{"complete usage untouched", &TokenUsage{InputTokens: 10, OutputTokens: 20}, 100, false},
		{"prompt-only usage with output backfilled", &TokenUsage{InputTokens: 500, OutputTokens: 0}, 400, true},
		{"prompt-only usage without output untouched", &TokenUsage{InputTokens: 500, OutputTokens: 0}, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.usage != nil && tc.usage.OutputTokens == 0 && tc.outputChars > 0
			if got != tc.wantBackfil {
				t.Errorf("backfill = %v, want %v", got, tc.wantBackfil)
			}
		})
	}

	if est := estimateTokensFromChars(400); est <= 0 {
		t.Errorf("estimateTokensFromChars(400) = %d, want > 0", est)
	}
}

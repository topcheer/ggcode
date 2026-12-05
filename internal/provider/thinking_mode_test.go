package provider

import (
	"strings"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
)

func TestAdaptiveThinkingForModel(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"", false},
		{"gpt-4o", false},
		{"claude-3-7-sonnet-20250219", false},
		{"claude-sonnet-4-20250514", false},
		{"claude-sonnet-4-5-20250929", false},
		{"claude-opus-4-5", false},
		{"claude-haiku-4-5", false},
		{"claude-sonnet-4-6", true},
		{"claude-sonnet-4-6-20260101", true},
		{"claude-opus-4-6", true},
		{"claude-haiku-4-7", true},
		{"claude-opus-5", true},
		{"claude-sonnet-5-20260101", true},
		{"claude-5", true},
		{"claude-fable-5-1", true},
		{"claude-mythos-5-1", true},
		{"CLAUDE-OPUS-4-6", true},
	}
	for _, tc := range cases {
		if got := adaptiveThinkingForModel(tc.model); got != tc.want {
			t.Errorf("adaptiveThinkingForModel(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestAdaptiveEffort(t *testing.T) {
	for in, want := range map[string]string{
		"low": "low", "Medium": "medium", "HIGH": "high",
		"xhigh": "xhigh", " max ": "max", "": "", "ultra": "",
	} {
		if got := adaptiveEffort(in); got != want {
			t.Errorf("adaptiveEffort(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAdaptiveThinkingUnionSerialization(t *testing.T) {

	u := anthropic.ThinkingConfigParamUnion{
		OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{},
	}
	b, err := u.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"type":"adaptive"`) && !strings.Contains(s, `"type": "adaptive"`) {
		t.Fatalf("adaptive union must serialize type:adaptive, got %s", s)
	}
	if strings.Contains(s, "budget_tokens") {
		t.Fatalf("adaptive union must not carry budget_tokens, got %s", s)
	}
}

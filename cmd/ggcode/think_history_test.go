package main

import "testing"

func TestSplitAssistantThinkMarkup(t *testing.T) {
	cases := []struct {
		name          string
		in            string
		wantReasoning string
		wantVisible   string
	}{
		{name: "complete block", in: "plan the answer</think>DONE", wantReasoning: "plan the answer", wantVisible: "DONE"},
		{name: "with opening marker", in: "<think>plan</think>DONE", wantReasoning: "plan", wantVisible: "DONE"},
		{name: "no markup", in: "plain answer", wantVisible: "plain answer"},
		{name: "visible prefix before marker", in: "before<think>plan</think>DONE", wantReasoning: "plan", wantVisible: "beforeDONE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reasoning, visible := splitAssistantThink(tc.in)
			if reasoning != tc.wantReasoning {
				t.Fatalf("reasoning = %q, want %q", reasoning, tc.wantReasoning)
			}
			if visible != tc.wantVisible {
				t.Fatalf("visible = %q, want %q", visible, tc.wantVisible)
			}
		})
	}
}

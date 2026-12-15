package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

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

func TestMessagesFromSessionSplitsThinkMarkup(t *testing.T) {
	ses := &session.Session{Messages: []provider.Message{{
		Role:    "assistant",
		Content: []provider.ContentBlock{{Type: "text", Text: "plan the answer</think>DONE"}},
	}}}
	got := messagesFromSession(ses)
	if len(got) != 2 {
		t.Fatalf("messages = %+v, want reasoning + assistant", got)
	}
	if got[0].Role != "reasoning" || got[0].Text != "plan the answer" {
		t.Fatalf("reasoning message = %+v", got[0])
	}
	if got[1].Role != "assistant" || got[1].Text != "DONE" {
		t.Fatalf("assistant message = %+v", got[1])
	}
}

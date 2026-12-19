package wailskit

import (
	"context"
	"encoding/json"
	"testing"
)

// A cancelled run exits through Cancel -> finishRun(context.Canceled) without
// ever receiving the Done/Error stream event that used to be the only place
// clearing the trailing reasoning/assistant Streaming flags.
func TestFinishRunOnCancelClearsStreamingFlags(t *testing.T) {
	cases := []struct {
		name string
		hist []SessionMessage
	}{
		{"trailing reasoning", []SessionMessage{
			{Role: "user", Content: "q"},
			{Role: "assistant", Content: "partial", Streaming: false},
			{Role: "reasoning", Content: "thinking", Streaming: true},
		}},
		{"trailing assistant", []SessionMessage{
			{Role: "user", Content: "q"},
			{Role: "reasoning", Content: "thinking", Streaming: false},
			{Role: "assistant", Content: "partial", Streaming: true},
		}},
		{"assistant then pending tool", []SessionMessage{
			{Role: "user", Content: "q"},
			{Role: "assistant", Content: "partial", Streaming: false},
			{Role: "tool", ToolID: "t1", Streaming: true},
		}},
	}
	for _, tc := range cases {
		var reasoningDone int
		b := &ChatBridge{
			liveHistory: tc.hist,
			OnStreamEvent: func(eventType string, _ json.RawMessage) {
				if eventType == "reasoning_done" {
					reasoningDone++
				}
			},
		}
		b.Cancel()
		if !b.finished {
			t.Fatalf("%s: finishRun must mark the run finished", tc.name)
		}
		for i, m := range b.liveHistory {
			if m.Streaming {
				t.Fatalf("%s: entry %d (%s) still Streaming after cancel", tc.name, i, m.Role)
			}
		}
		wantReasoningDone := 0
		if tc.hist[len(tc.hist)-1].Role == "reasoning" {
			wantReasoningDone = 1
		}
		if reasoningDone != wantReasoningDone {
			t.Fatalf("%s: reasoning_done emitted %d times, want %d", tc.name, reasoningDone, wantReasoningDone)
		}
	}
}

func TestFinishRunOnCancelIsIdempotent(t *testing.T) {
	var runDone int
	b := &ChatBridge{
		liveHistory: []SessionMessage{{Role: "assistant", Content: "x", Streaming: true}},
		OnStreamEvent: func(eventType string, _ json.RawMessage) {
			if eventType == "run_done" {
				runDone++
			}
		},
	}
	b.finishRun(context.Canceled)
	b.finishRun(context.Canceled)
	if runDone != 1 {
		t.Fatalf("run_done emitted %d times, want 1", runDone)
	}
}

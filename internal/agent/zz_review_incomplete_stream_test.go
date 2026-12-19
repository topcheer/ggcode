package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// A stream that hit EOF before its completion marker must not look like a
// clean end of turn: the provider flags Done.Incomplete and the agent surfaces
// a visible marker while still delivering the partial output.
func TestStreamDoneIncompleteEmitsNotice(t *testing.T) {
	cases := []struct {
		name       string
		incomplete bool
		wantNotice int
	}{
		{"clean end", false, 0},
		{"incomplete end", true, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			mp := &mockProvider{streamEvents: [][]provider.StreamEvent{{
				{Type: provider.StreamEventText, Text: "partial answer"},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 3, OutputTokens: 2}, Incomplete: tc.incomplete},
			}}}
			a := NewAgent(mp, tool.NewRegistry(), "", 5)
			msgs := []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}}

			notices := 0
			sawDone := false
			resp, _, _, _, _, _, err := a.streamChatResponse(context.Background(), msgs, nil, func(ev provider.StreamEvent) {
				switch ev.Type {
				case provider.StreamEventSystem:
					if strings.Contains(ev.Text, "completion marker") {
						notices++
					}
				case provider.StreamEventDone:
					sawDone = true
				}
			})
			if err != nil {
				t.Fatalf("streamChatResponse: %v", err)
			}
			if !sawDone {
				t.Fatal("Done event was not forwarded to the UI")
			}
			if notices != tc.wantNotice {
				t.Fatalf("incomplete-stream notices = %d, want %d", notices, tc.wantNotice)
			}
			if resp == nil || len(resp.Message.Content) == 0 {
				t.Fatal("partial output must still be assembled into the response")
			}
		})
	}
}

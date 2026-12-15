package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/session"
)

func TestAgentBackendSessionStatsMarkdown(t *testing.T) {
	ses := session.NewSession("demo", "local", "demo-model")
	ses.Metrics = []metrics.MetricEvent{
		{Type: "llm", TurnIndex: 1, TTFT: 120 * time.Millisecond, Duration: 900 * time.Millisecond, ThinkTime: 200 * time.Millisecond, InputTokens: 1000, OutputTokens: 200},
		{Type: "tool", TurnIndex: 1, ToolName: "bash", ToolSuccess: true, ToolDuration: 300 * time.Millisecond},
		{Type: "tool", TurnIndex: 1, ToolName: "read_file", ToolSuccess: false, ToolError: "boom", ToolDuration: 100 * time.Millisecond},
	}
	b := NewAgentBackend(nil, nil)
	b.AttachSession(nil, ses)
	md := b.SessionStatsMarkdown()
	for _, want := range []string{"Session metrics", "Turns", "Tool calls", "bash", "read_file", "Recent turns", "slowest"} {
		if !strings.Contains(md, want) {
			t.Fatalf("stats markdown missing %q:\n%s", want, md)
		}
	}
	if got := NewAgentBackend(nil, nil).SessionStatsMarkdown(); got != "" {
		t.Fatalf("empty metrics should render empty report, got %q", got)
	}
}

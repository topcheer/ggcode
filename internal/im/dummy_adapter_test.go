package im

import (
	"sync"
	"testing"
)

func TestEvalMetrics_RecordEvent(t *testing.T) {
	m := NewEvalMetrics()

	m.RecordEvent(OutboundEvent{
		Kind: OutboundEventToolResult,
		ToolRes: &ToolResultInfo{
			ToolName: "bash",
			IsError:  false,
		},
	})
	if m.TotalToolCalls != 1 || m.ToolCalls["bash"] != 1 {
		t.Errorf("after bash success: TotalToolCalls=%d, bash=%d", m.TotalToolCalls, m.ToolCalls["bash"])
	}
	if m.ToolErrors != 0 {
		t.Errorf("ToolErrors=%d, want 0", m.ToolErrors)
	}

	m.RecordEvent(OutboundEvent{
		Kind: OutboundEventToolResult,
		ToolRes: &ToolResultInfo{
			ToolName: "bash",
			IsError:  true,
		},
	})
	if m.ToolErrors != 1 {
		t.Errorf("ToolErrors=%d, want 1", m.ToolErrors)
	}
	if m.ToolErrorsByTool["bash"] != 1 {
		t.Errorf("ToolErrorsByTool[\"bash\"]=%d, want 1", m.ToolErrorsByTool["bash"])
	}

	m.RecordEvent(OutboundEvent{
		Kind: OutboundEventText,
		Text: "🌙 Knight detected a pattern",
	})
	if m.KnightReports != 1 {
		t.Errorf("KnightReports=%d, want 1", m.KnightReports)
	}

	m.RecordEvent(OutboundEvent{
		Kind: OutboundEventText,
		Text: "Round complete: 5 tool calls (4 success, 1 failure)",
	})
	if m.Rounds != 1 {
		t.Errorf("Rounds=%d, want 1", m.Rounds)
	}

	m.RecordEvent(OutboundEvent{
		Kind:    OutboundEventToolResult,
		ToolRes: &ToolResultInfo{ToolName: "edit", IsError: true},
	})
	m.RecordEvent(OutboundEvent{
		Kind:    OutboundEventToolResult,
		ToolRes: &ToolResultInfo{ToolName: "edit", IsError: false},
	})
	if m.ReworkCount != 2 {
		t.Errorf("ReworkCount=%d, want 2 (1 from bash + 1 from edit)", m.ReworkCount)
	}
}

func TestEvalMetrics_Reset(t *testing.T) {
	m := NewEvalMetrics()
	m.TotalToolCalls = 5
	m.KnightReports = 2
	m.Reset()
	if m.TotalToolCalls != 0 || m.KnightReports != 0 {
		t.Errorf("Reset did not clear metrics: TotalToolCalls=%d, KnightReports=%d", m.TotalToolCalls, m.KnightReports)
	}
}

type captureBridge struct {
	mu   *sync.Mutex
	msgs *[]InboundMessage
}

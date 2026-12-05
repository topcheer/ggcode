package metrics

import (
	"testing"
	"time"
)

func TestAnalyzeWaterfall_Empty(t *testing.T) {
	result := AnalyzeWaterfall(nil)
	if result != nil {
		t.Errorf("expected nil for empty events, got %v", result)
	}
}

func TestAnalyzeWaterfall_SequentialTools(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	events := []MetricEvent{
		{TurnIndex: 1, Type: "tool", ToolName: "tool1", Timestamp: base.Add(2 * time.Second),
			ToolDuration: 2 * time.Second, ToolSuccess: true},
		{TurnIndex: 1, Type: "tool", ToolName: "tool2", Timestamp: base.Add(4 * time.Second),
			ToolDuration: 2 * time.Second, ToolSuccess: true},
	}

	result := AnalyzeWaterfall(events)
	if len(result) != 1 {
		t.Fatalf("expected 1 turn analysis, got %d", len(result))
	}
	w := result[0]
	if w.TurnIndex != 1 {
		t.Errorf("expected turn 1, got %d", w.TurnIndex)
	}
	if w.WallClock != 4*time.Second {
		t.Errorf("expected wall clock 4s, got %v", w.WallClock)
	}
	if w.TotalToolTime != 4*time.Second {
		t.Errorf("expected total tool time 4s, got %v", w.TotalToolTime)
	}

	if w.OverlapRatio != 0 {
		t.Errorf("expected overlap ratio 0 for sequential tools, got %v", w.OverlapRatio)
	}

	if len(w.ParallelToolGroups) != 0 {
		t.Errorf("expected 0 parallel groups, got %d", len(w.ParallelToolGroups))
	}

	if w.CriticalPathDuration != 4*time.Second {
		t.Errorf("expected critical path 4s, got %v", w.CriticalPathDuration)
	}
}

func TestAnalyzeWaterfall_ParallelTools(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	events := []MetricEvent{
		{TurnIndex: 1, Type: "tool", ToolName: "tool1", Timestamp: base.Add(3 * time.Second),
			ToolDuration: 3 * time.Second, ToolSuccess: true},
		{TurnIndex: 1, Type: "tool", ToolName: "tool2", Timestamp: base.Add(2 * time.Second),
			ToolDuration: 1 * time.Second, ToolSuccess: true},
	}

	result := AnalyzeWaterfall(events)
	w := result[0]

	if w.WallClock != 3*time.Second {
		t.Errorf("expected wall clock 3s, got %v", w.WallClock)
	}

	if w.TotalToolTime != 4*time.Second {
		t.Errorf("expected total tool time 4s, got %v", w.TotalToolTime)
	}

	if len(w.ParallelToolGroups) != 1 {
		t.Fatalf("expected 1 parallel group, got %d", len(w.ParallelToolGroups))
	}
	if len(w.ParallelToolGroups[0]) != 2 {
		t.Errorf("expected 2 tools in parallel group, got %d", len(w.ParallelToolGroups[0]))
	}

	if w.OverlapRatio <= 0 {
		t.Errorf("expected positive overlap ratio, got %v", w.OverlapRatio)
	}
}

func TestAnalyzeWaterfall_Bottleneck(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	events := []MetricEvent{
		{TurnIndex: 1, Type: "tool", ToolName: "fast", Timestamp: base.Add(100 * time.Millisecond),
			ToolDuration: 100 * time.Millisecond, ToolSuccess: true},
		{TurnIndex: 1, Type: "tool", ToolName: "slow", Timestamp: base.Add(5 * time.Second),
			ToolDuration: 5 * time.Second, ToolSuccess: true},
	}
	result := AnalyzeWaterfall(events)
	w := result[0]
	if w.BottleneckTool != "slow" {
		t.Errorf("expected bottleneck 'slow', got %q", w.BottleneckTool)
	}
	if w.BottleneckDuration != 5*time.Second {
		t.Errorf("expected bottleneck duration 5s, got %v", w.BottleneckDuration)
	}
}

func TestAnalyzeWaterfall_LLMTime(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	events := []MetricEvent{
		{TurnIndex: 1, Type: "llm", Timestamp: base.Add(3 * time.Second), Duration: 3 * time.Second},
		{TurnIndex: 1, Type: "tool", ToolName: "bash", Timestamp: base.Add(4 * time.Second),
			ToolDuration: 1 * time.Second, ToolSuccess: true},
	}
	result := AnalyzeWaterfall(events)
	w := result[0]
	if w.LLMTime != 3*time.Second {
		t.Errorf("expected LLM time 3s, got %v", w.LLMTime)
	}
	if w.TotalToolTime != 1*time.Second {
		t.Errorf("expected total tool time 1s, got %v", w.TotalToolTime)
	}
}

func TestAnalyzeWaterfall_MultipleTurns(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	events := []MetricEvent{
		{TurnIndex: 1, Type: "llm", Timestamp: base.Add(2 * time.Second), Duration: 2 * time.Second},
		{TurnIndex: 2, Type: "llm", Timestamp: base.Add(5 * time.Second), Duration: 3 * time.Second},
		{TurnIndex: 2, Type: "tool", ToolName: "grep", Timestamp: base.Add(6 * time.Second),
			ToolDuration: 1 * time.Second, ToolSuccess: true},
	}
	result := AnalyzeWaterfall(events)
	if len(result) != 2 {
		t.Fatalf("expected 2 turn analyses, got %d", len(result))
	}
	if result[0].TurnIndex != 1 {
		t.Errorf("expected first turn 1, got %d", result[0].TurnIndex)
	}
	if result[1].TurnIndex != 2 {
		t.Errorf("expected second turn 2, got %d", result[1].TurnIndex)
	}
}

func TestAnalyzeWaterfall_CriticalPathLongChain(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	events := []MetricEvent{
		{TurnIndex: 1, Type: "tool", ToolName: "a", Timestamp: base.Add(2 * time.Second),
			ToolDuration: 2 * time.Second, ToolSuccess: true},
		{TurnIndex: 1, Type: "tool", ToolName: "b", Timestamp: base.Add(4 * time.Second),
			ToolDuration: 2 * time.Second, ToolSuccess: true},
		{TurnIndex: 1, Type: "tool", ToolName: "c", Timestamp: base.Add(7 * time.Second),
			ToolDuration: 3 * time.Second, ToolSuccess: true},
	}
	result := AnalyzeWaterfall(events)
	w := result[0]

	if w.CriticalPathDuration != 7*time.Second {
		t.Errorf("expected critical path 7s, got %v", w.CriticalPathDuration)
	}
	if len(w.SequentialChain) != 3 {
		t.Errorf("expected 3 items in sequential chain, got %d", len(w.SequentialChain))
	}
}

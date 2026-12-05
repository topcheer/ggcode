package tool

import (
	"strings"
	"testing"
)

func TestCommandJobToolDescriptionsExplainPollingSemantics(t *testing.T) {
	if !strings.Contains(StartCommandTool{}.Description(), "read_command_output") {
		t.Fatalf("start_command description should explain polling, got %q", StartCommandTool{}.Description())
	}
	if !strings.Contains(ReadCommandOutputTool{}.Description(), "since_line") || !strings.Contains(ReadCommandOutputTool{}.Description(), "tail_lines") {
		t.Fatalf("read_command_output description should explain polling semantics, got %q", ReadCommandOutputTool{}.Description())
	}
	if !strings.Contains(WaitCommandTool{}.Description(), "since_line") {
		t.Fatalf("wait_command description should explain incremental polling, got %q", WaitCommandTool{}.Description())
	}
	if !strings.Contains(StopCommandTool{}.Description(), "completed") {
		t.Fatalf("stop_command description should mention completed jobs return an error, got %q", StopCommandTool{}.Description())
	}
	if !strings.Contains(WriteCommandInputTool{}.Description(), "completed job returns an error") {
		t.Fatalf("write_command_input description should explain completed jobs, got %q", WriteCommandInputTool{}.Description())
	}
	if !strings.Contains(ListCommandsTool{}.Description(), "completed jobs retained") {
		t.Fatalf("list_commands description should mention retained completed jobs, got %q", ListCommandsTool{}.Description())
	}

	readParams := string(ReadCommandOutputTool{}.Parameters())
	if !strings.Contains(readParams, "last 1-based Total lines value") || !strings.Contains(readParams, "cap also applies") {
		t.Fatalf("read_command_output schema should clarify since_line/tail_lines semantics: %s", readParams)
	}
	waitParams := string(WaitCommandTool{}.Parameters())
	if !strings.Contains(waitParams, "last 1-based Total lines value") || !strings.Contains(waitParams, "cap also applies") {
		t.Fatalf("wait_command schema should clarify since_line/tail_lines semantics: %s", waitParams)
	}
}

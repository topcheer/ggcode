package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---------- fakes ----------

type wdRunCommandTool struct{ executed *int }

func (wdRunCommandTool) Name() string                { return "run_command" }
func (wdRunCommandTool) Description() string         { return "fake run_command" }
func (wdRunCommandTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t wdRunCommandTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	*t.executed++
	return tool.Result{Content: "tests executed"}, nil
}

type wdEnterWorktreeTool struct{ dir string }

func (wdEnterWorktreeTool) Name() string                { return "enter_worktree" }
func (wdEnterWorktreeTool) Description() string         { return "enter worktree" }
func (wdEnterWorktreeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t wdEnterWorktreeTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "entered", SuggestedWorkingDir: t.dir}, nil
}

type wdReadFileTool struct {
	executed *int
	cur      *string
}

func (wdReadFileTool) Name() string                { return "read_file" }
func (wdReadFileTool) Description() string         { return "fake read_file" }
func (wdReadFileTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t wdReadFileTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	*t.executed++
	return tool.Result{Content: "content-v" + *t.cur}, nil
}

type wdEditFileTool struct{ cur *string }

func (wdEditFileTool) Name() string                { return "edit_file" }
func (wdEditFileTool) Description() string         { return "fake edit_file" }
func (wdEditFileTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t wdEditFileTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	*t.cur = "2"
	return tool.Result{Content: "edited"}, nil
}

func wdToolCall(id, name, args string) provider.ContentBlock {
	return provider.ToolUseBlock(id, name, []byte(args))
}

func wdToolResp(id, name, args string) *provider.ChatResponse {
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{wdToolCall(id, name, args)}},
		Usage:   provider.TokenUsage{InputTokens: 1, OutputTokens: 1},
	}
}

func wdDoneResp() *provider.ChatResponse {
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}},
		Usage:   provider.TokenUsage{InputTokens: 1, OutputTokens: 1},
	}
}

// chdirTemp switches the process cwd to dir for the test and restores the
// original cwd afterwards.
func chdirTemp(t *testing.T, dir string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
}

// ---------- HaltAgent batch: one tool_result per tool_use ----------

// A HaltAgent tool that is not last in its batch used to write two
// tool_result blocks per tool_use_id into the transcript: the halt branch
// called fillCancelledToolResults (which itself flushes the result slice
// when it cancelled anything) and then added the same slice again.
func TestHaltAgentBatchWritesOneToolResultPerCall(t *testing.T) {
	mp := &mockProvider{chatResp: &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("call_1", "halt", []byte(`{}`)),
			provider.ToolUseBlock("call_2", "count", []byte(`{}`)),
		}},
		Usage: provider.TokenUsage{InputTokens: 5, OutputTokens: 2},
	}}
	registry := tool.NewRegistry()
	var haltExecuted, countExecuted int
	if err := registry.Register(haltAgentTool{name: "halt", executed: &haltExecuted}); err != nil {
		t.Fatalf("register halt: %v", err)
	}
	if err := registry.Register(countingTool{name: "count", executed: &countExecuted}); err != nil {
		t.Fatalf("register count: %v", err)
	}
	a := NewAgent(mp, registry, "", 2)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run: %v", err)
	}
	// Concurrent batch (batch_concurrency.go): the sibling already started
	// when the halt result came back, so it may have run - never twice.
	if countExecuted > 1 {
		t.Fatalf("tool after HaltAgent executed %d times, want at most 1", countExecuted)
	}
	ids := map[string]int{}
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				ids[b.ToolID]++
			}
		}
	}
	if ids["call_1"] != 1 || ids["call_2"] != 1 {
		t.Fatalf("expected exactly one tool_result per tool_use, got %v", ids)
	}
}

// ---------- working-dir switch invalidates caches ----------

// The run_command cache key is built from the tool arguments only, so the
// same command in another worktree was served from the previous tree's
// cached output for up to 10 minutes after enter_worktree.
func TestCommandCacheInvalidatedOnWorkingDirSwitch(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	chdirTemp(t, dir1)

	executed := 0
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		wdToolResp("c1", "run_command", `{"command":"go test ./..."}`),
		wdToolResp("e1", "enter_worktree", `{}`),
		wdToolResp("c2", "run_command", `{"command":"go test ./..."}`),
		wdDoneResp(),
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(wdRunCommandTool{executed: &executed}); err != nil {
		t.Fatalf("register run_command: %v", err)
	}
	if err := registry.Register(wdEnterWorktreeTool{dir: dir2}); err != nil {
		t.Fatalf("register enter_worktree: %v", err)
	}
	a := NewAgent(mp, registry, dir1, 10)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if a.WorkingDir() != dir2 {
		t.Fatalf("working dir = %q, want the suggested %q", a.WorkingDir(), dir2)
	}
	if executed != 2 {
		t.Fatalf("second `go test ./...` in %s was served from the %s command cache: executions=%d, want 2", dir2, dir1, executed)
	}
}

// toolMemo validates read_file entries with os.Stat on the *relative* path
// from the tool arguments, i.e. against the process cwd at hit time. The
// same relative name in the new worktree with the same mtime/size made the
// memo serve the old tree's content.
func TestToolMemoInvalidatedOnWorkingDirSwitch(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	stamp := time.Unix(1_700_000_000, 0)
	for _, dir := range []string{dir1, dir2} {
		p := filepath.Join(dir, "a.go")
		if err := os.WriteFile(p, []byte("package a\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}
	chdirTemp(t, dir1)

	executed := 0
	cur := "1"
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		wdToolResp("r1", "read_file", `{"path":"a.go"}`),
		wdToolResp("e1", "enter_worktree", `{}`),
		wdToolResp("w1", "edit_file", `{"file_path":"a.go"}`),
		wdToolResp("r2", "read_file", `{"path":"a.go"}`),
		wdDoneResp(),
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(wdReadFileTool{executed: &executed, cur: &cur}); err != nil {
		t.Fatalf("register read_file: %v", err)
	}
	if err := registry.Register(wdEditFileTool{cur: &cur}); err != nil {
		t.Fatalf("register edit_file: %v", err)
	}
	if err := registry.Register(wdEnterWorktreeTool{dir: dir2}); err != nil {
		t.Fatalf("register enter_worktree: %v", err)
	}
	a := NewAgent(mp, registry, dir1, 10)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if executed != 2 {
		t.Fatalf("second read_file (after edit, in %s) served from toolMemo: executions=%d, want 2", a.WorkingDir(), executed)
	}
}

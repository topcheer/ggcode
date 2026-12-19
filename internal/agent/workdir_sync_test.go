package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// toolResultsByID collects the tool_result output of every tool call in the
// transcript, keyed by tool_use id.
func toolResultsByID(t *testing.T, a *Agent) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				out[b.ToolID] = b.Output + b.Text
			}
		}
	}
	return out
}

// End to end through the real run loop and the real builtin registry: after
// enter_worktree suggests a new tree, a tool registered BY VALUE (glob) and a
// tool on the early-returning file path (write_file) must both resolve their
// relative paths against the new tree. Before the registry-level rebind the
// per-call WorkingDir sync was a no-op for value registrations and never ran
// at all for write_file, so both still hit the tree current at registration.
func TestToolsFollowWorkingDirSwitch_ValueAndFileTools(t *testing.T) {
	// RegisterBuiltinTools builds the code index under the config dir.
	t.Setenv("HOME", t.TempDir())
	dir1, dir2 := t.TempDir(), t.TempDir()
	chdirTemp(t, dir1)
	for p, content := range map[string]string{
		filepath.Join(dir1, "old-only.txt"): "1",
		filepath.Join(dir2, "new-only.txt"): "2",
	} {
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	registry := tool.NewRegistry()
	if err := tool.RegisterBuiltinTools(registry, nil, dir1, nil, nil); err != nil {
		t.Fatalf("register builtin tools: %v", err)
	}
	// The session's scope shadows the real enter_worktree (which would create
	// a git worktree) with a fake that only suggests the new tree; the builtin
	// value/pointer tools stay inherited from the parent registry.
	scoped := registry.NewScope()
	if err := scoped.Register(wdEnterWorktreeTool{dir: dir2}); err != nil {
		t.Fatalf("register enter_worktree: %v", err)
	}

	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		wdToolResp("g1", "glob", `{"pattern":"*.txt"}`),
		wdToolResp("e1", "enter_worktree", `{}`),
		wdToolResp("g2", "glob", `{"pattern":"*.txt"}`),
		wdToolResp("w1", "write_file", `{"path":"written.txt","content":"x"}`),
		wdDoneResp(),
	}}
	a := NewAgent(mp, scoped, dir1, 10)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if a.WorkingDir() != dir2 {
		t.Fatalf("working dir = %q, want the suggested %q", a.WorkingDir(), dir2)
	}

	results := toolResultsByID(t, a)
	if !strings.Contains(results["g1"], "old-only.txt") || strings.Contains(results["g1"], "new-only.txt") {
		t.Errorf("glob before the switch must search %s, got %q", dir1, results["g1"])
	}
	if !strings.Contains(results["g2"], "new-only.txt") || strings.Contains(results["g2"], "old-only.txt") {
		t.Errorf("glob after the switch must search %s (value registration was never rebound), got %q", dir2, results["g2"])
	}
	if strings.Contains(results["w1"], "not allowed") {
		t.Errorf("write_file after the switch was refused: %q", results["w1"])
	}
	if _, err := os.Stat(filepath.Join(dir2, "written.txt")); err != nil {
		t.Errorf("write_file with a relative path after the switch must land in %s: %v (result %q)", dir2, err, results["w1"])
	}
	if _, err := os.Stat(filepath.Join(dir1, "written.txt")); err == nil {
		t.Errorf("write_file after the switch still landed in the previous tree %s", dir1)
	}
}

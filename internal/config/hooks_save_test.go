package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/topcheer/ggcode/internal/hooks"
)

// Save() merges the new YAML into the on-disk map and drops empty lists
// before that merge, so a hook event emptied in memory (the TUI's /hooks
// delete of its last hook) used to come back on the next load.
func TestSaveHooksDeleteLastHookPersists(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := &Config{FilePath: path, FirstRun: true}
	cfg.Hooks = hooks.HookConfig{
		PreToolUse:  []hooks.Hook{{Match: "*", Command: "echo hi"}},
		OnAgentStop: []hooks.Hook{{Match: "*", Command: "echo stop"}},
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("first save: %v", err)
	}

	cfg.Hooks.PreToolUse = nil
	cfg.Hooks.OnAgentStop[0].Disabled = true
	if err := cfg.Save(); err != nil {
		t.Fatalf("second save: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.Hooks.PreToolUse) != 0 {
		t.Fatalf("deleted pre_tool_use hook resurrected from disk: %+v", reloaded.Hooks.PreToolUse)
	}
	if len(reloaded.Hooks.OnAgentStop) != 1 || !reloaded.Hooks.OnAgentStop[0].Disabled {
		t.Fatalf("on_agent_stop after reload = %+v, want one disabled hook", reloaded.Hooks.OnAgentStop)
	}

	// The last hook of the whole section removes the section from disk.
	cfg.Hooks.OnAgentStop = nil
	if err := cfg.Save(); err != nil {
		t.Fatalf("third save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		t.Fatal("config file emptied")
	}
	reloaded, err = Load(path)
	if err != nil {
		t.Fatalf("second reload: %v", err)
	}
	if !reflect.DeepEqual(reloaded.Hooks, hooks.HookConfig{}) {
		t.Fatalf("hooks after deleting every one = %+v", reloaded.Hooks)
	}
}

package agentruntime

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/intentions"
	"github.com/topcheer/ggcode/internal/tool"
)

// S6#38: RegisterIntentionTools is nil-safe on every input and registers
// exactly the single `intention` tool (there is no intention_* family); the
// registered tool answers from the store it was given.
func TestRegisterIntentionToolsNilSafe(t *testing.T) {
	RegisterIntentionTools(nil, nil, nil)
	RegisterIntentionTools(tool.NewRegistry(), nil, nil)

	registry := tool.NewRegistry()
	store := intentions.NewStore(filepath.Join(t.TempDir(), "intentions.json"), "")
	RegisterIntentionTools(registry, store, nil)
	if got := registry.ToolNames(); len(got) != 1 || got[0] != "intention" {
		t.Fatalf("registered tools = %v, want exactly [intention]", got)
	}
	tl, ok := registry.Get("intention")
	if !ok {
		t.Fatal("intention tool missing")
	}
	res, err := tl.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || res.Content != "no active intentions" {
		t.Fatalf("list on the empty store = %+v, want \"no active intentions\"", res)
	}
	// Without an engine the observe action degrades to an error result.
	res, err = tl.Execute(context.Background(), json.RawMessage(`{"action":"observe","kind":"k","text":"t"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || res.Content != "intention: engine not available for observations" {
		t.Fatalf("observe without an engine = %+v, want the error result", res)
	}
}

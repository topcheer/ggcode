//go:build darwin

package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// TestScreenAgentLiveDryRun runs the real loop against the live desktop with a
// scripted planner in dry_run: the observation is a real AX snapshot, the plan
// goes through the real gate and dry-run previewer, and nothing is posted.
func TestScreenAgentLiveDryRun(t *testing.T) {
	if !mac.Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
	tool := newAgentTestTool("note looked around", "scroll down 2", "done nothing to do")
	// Real desktop underneath: only the planner is scripted.
	tool.observeFn, tool.probeFn = nil, nil
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"look at the screen","dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Log(res.Content)
	if res.IsError || !strings.Contains(res.Content, "status: done - nothing to do") {
		t.Fatalf("got %+v", res)
	}
	for _, want := range []string{"1. note looked around", "2. scroll down 2 (", "planned ", "gate: would run"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("transcript lacks %q: %q", want, res.Content)
		}
	}
	if len(*tool.prompts) != 3 || !strings.Contains((*tool.prompts)[0], "Observed") {
		t.Errorf("the planner did not see a real observation: %v", (*tool.prompts)[0])
	}
	tail := (*tool.prompts)[0]
	if len(tail) > 600 {
		tail = tail[len(tail)-600:]
	}
	t.Log("first planner prompt tail:\n" + tail)

	// The instant grammar needs no planner even on the real path.
	tool = newAgentTestTool()
	tool.chatFn = func(context.Context, provider.Provider, []provider.Message) (string, error) {
		t.Fatalf("instant grammar must not call the planner")
		return "", nil
	}
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"task":"reload","dry_run":true}`))
	if err != nil || !strings.Contains(res.Content, "1. press cmd+r (") {
		t.Fatalf("instant live dry_run: err=%v res=%+v", err, res)
	}
}

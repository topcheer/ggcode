// prompt regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_mcp_skill_commands_test.go ----

type stubPromptRuntime struct{ snapshots []tool.MCPServerSnapshot }

// MCP prompt skills come from an extra provider, not the file loader, so
// nothing sets Enabled for them unless BuildMCPSkillCommands does. With the
// zero value every "server:prompt" skill resolved to "is disabled".
func TestBuildMCPSkillCommands_AreEnabled(t *testing.T) {
	cmds := BuildMCPSkillCommands([]tool.MCPServerSnapshot{
		{Name: "appstore-connect", PromptNames: []string{"find-latest-build", "submit-for-review"}},
		{Name: "", PromptNames: []string{"orphan"}},
		{Name: "empty", PromptNames: []string{"  "}},
	})
	if len(cmds) != 2 {
		t.Fatalf("expected 2 commands (blank server/prompt names dropped), got %d", len(cmds))
	}
	for _, cmd := range cmds {
		if !cmd.Enabled {
			t.Errorf("MCP prompt skill %q must be Enabled", cmd.Name)
		}
		if cmd.Source != commands.SourceMCP || cmd.LoadedFrom != commands.LoadedFromMCP || !cmd.UserInvocable {
			t.Errorf("unexpected metadata on %q: %+v", cmd.Name, cmd)
		}
	}
	if cmds[0].Name != "appstore-connect:find-latest-build" || cmds[1].Name != "appstore-connect:submit-for-review" {
		t.Fatalf("unexpected names: %q, %q", cmds[0].Name, cmds[1].Name)
	}
}

func (s stubPromptRuntime) SnapshotMCP() []tool.MCPServerSnapshot { return s.snapshots }
func (s stubPromptRuntime) ReadResource(context.Context, string, string) (*tool.MCPResourceResult, error) {
	return nil, nil
}
func (s stubPromptRuntime) GetPrompt(_ context.Context, server, name string, _ map[string]interface{}) (*tool.MCPPromptResult, error) {
	return &tool.MCPPromptResult{
		Description: "stub",
		Messages:    []tool.MCPPromptMessage{{Role: "user", Text: "prompt body from " + server + ":" + name}},
	}, nil
}

// Production wiring (interactive_core.go): the command manager exposes MCP
// prompt skills through SetExtraProviders and the skill tool resolves names
// through that manager FIRST. The "is disabled" branch fired before the
// MCP fallback could run, so a connected server's prompts were unusable.
func TestSkillToolLoadsMCPPromptSkillThroughManager(t *testing.T) {
	snapshots := []tool.MCPServerSnapshot{{Name: "appstore-connect", PromptNames: []string{"find-latest-build"}}}
	mgr := commands.NewManager(t.TempDir())
	mgr.SetExtraProviders(func() []*commands.Command { return BuildMCPSkillCommands(snapshots) })

	skillTool := tool.SkillTool{Skills: mgr, Runtime: stubPromptRuntime{snapshots: snapshots}}
	res, err := skillTool.Execute(context.Background(), json.RawMessage(`{"skill":"appstore-connect:find-latest-build"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("MCP prompt skill must load, got error: %s", res.Content)
	}
	joined := res.Content
	for _, m := range res.FollowUpMessages {
		for _, b := range m.Content {
			joined += "\n" + b.Text
		}
	}
	if !strings.Contains(joined, "prompt body from appstore-connect:find-latest-build") {
		t.Fatalf("expected prompt content from the MCP runtime, got %q", joined)
	}

	// A name the user persisted as disabled must still be refused.
	mgr.SetEnabled("appstore-connect:find-latest-build", false)
	res, _ = skillTool.Execute(context.Background(), json.RawMessage(`{"skill":"appstore-connect:find-latest-build"}`))
	if !res.IsError || !strings.Contains(res.Content, "disabled") {
		t.Fatalf("persisted disabled state must still win, got %+v", res)
	}
}

// ---- from zz_selfmodel_prompt_test.go ----

// TestSubAgentPromptCarriesSelfModelCard pins the delegation-injection wiring
// (#feat-self-model): BuildSubAgentSystemPrompt / BuildTeammateSystemPrompt
// load the workspace self-model and embed the DelegationContext card.
func TestSubAgentPromptCarriesSelfModelCard(t *testing.T) {
	dir := t.TempDir()
	m := agent.LoadSelfModel(agent.SelfModelPath(dir))
	m.Record(agent.SelfModelPath(dir), "grep", true, "")
	m.Record(agent.SelfModelPath(dir), "grep", true, "")
	m.Record(agent.SelfModelPath(dir), "grep", true, "")
	const marker = "zzmarker-pivot-on-refactor"
	m.AddLimit(agent.SelfModelPath(dir), marker)

	ctx := SubAgentPromptContext{WorkingDir: dir}
	got := BuildSubAgentSystemPrompt(ctx, "do the thing", "")
	if !strings.Contains(got, "[agent self-model]") {
		t.Fatalf("sub-agent prompt must embed self-model card, got tail %q", tailFor(got))
	}
	if !strings.Contains(got, marker) {
		t.Fatal("sub-agent prompt must carry declared-limit text")
	}
	if !strings.Contains(got, "grep 100%") {
		t.Fatal("sub-agent prompt must carry strength stats")
	}

	team := BuildTeammateSystemPrompt(ctx, "worker", "team-1")
	if !strings.Contains(team, "[agent self-model]") || !strings.Contains(team, marker) {
		t.Fatal("teammate prompt must embed self-model card with limits")
	}
}

// TestSubAgentPromptNoCardWhenEmpty pins zero-signal behavior: no card
// section when the workspace has no self-model data.
func TestSubAgentPromptNoCardWhenEmpty(t *testing.T) {
	ctx := SubAgentPromptContext{WorkingDir: t.TempDir()}
	got := BuildSubAgentSystemPrompt(ctx, "task", "")
	if strings.Contains(got, "[agent self-model]") {
		t.Fatal("empty self-model must not inject a card")
	}
}

func tailFor(s string) string {
	if len(s) > 200 {
		return s[len(s)-200:]
	}
	_ = filepath.Separator
	_ = os.Getenv
	return s
}

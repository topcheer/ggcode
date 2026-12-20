package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/util"
)

func forkSkillToolForChildTest(t *testing.T, factoryCalls *int) SkillTool {
	t.Helper()
	return SkillTool{
		Skills: stubSkillLookup{
			"deploy": &commands.Command{
				Name:        "deploy",
				Template:    "Deploy with $ARGS",
				Context:     "fork",
				Description: "Deploy the app",
				Enabled:     true,
			},
			"plain": &commands.Command{
				Name:        "plain",
				Template:    "Plain guidance for $ARGS",
				Description: "Inline skill",
				Enabled:     true,
			},
		},
		Provider: fakeProvider{},
		Tools:    NewRegistry(),
		AgentFactory: func(provider.Provider, interface{}, string, int) subagent.AgentRunner {
			*factoryCalls++
			return fakeRunner{output: "forked result"}
		},
	}
}

// FR-007: a sub-agent (sa-*) or teammate (tm-*) may not fork a skill - the
// private sub-agent manager would sidestep the inherited policy and tool
// boundary. The same skill loaded inline keeps working.
func TestSkillToolRejectsForkModeForChildActors(t *testing.T) {
	for _, actor := range []string{"sa-7", "tm-3"} {
		calls := 0
		tl := forkSkillToolForChildTest(t, &calls)
		result, err := tl.Execute(util.WithActor(context.Background(), actor), []byte(`{"skill":"deploy","description":"run"}`))
		if err != nil {
			t.Fatalf("%s: Execute error: %v", actor, err)
		}
		if !result.IsError || !strings.Contains(result.Content, "fork execution") {
			t.Fatalf("%s: expected actionable fork rejection, got %+v", actor, result)
		}
		if calls != 0 {
			t.Fatalf("%s: AgentFactory was called %d time(s) for a rejected fork", actor, calls)
		}
	}
}

func TestSkillToolInlineStillWorksForChildActor(t *testing.T) {
	calls := 0
	tl := forkSkillToolForChildTest(t, &calls)
	result, err := tl.Execute(util.WithActor(context.Background(), "sa-7"), []byte(`{"skill":"plain","description":"load"}`))
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if result.IsError {
		t.Fatalf("inline skill should be available to a sub-agent, got %+v", result)
	}
	if calls != 0 {
		t.Fatal("inline skill must not invoke the fork factory")
	}
}

func TestSkillToolForkStillWorksForParentActor(t *testing.T) {
	calls := 0
	tl := forkSkillToolForChildTest(t, &calls)
	result, err := tl.Execute(context.Background(), []byte(`{"skill":"deploy","description":"run"}`))
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if result.IsError || result.Content != "forked result" {
		t.Fatalf("parent fork result = %+v", result)
	}
	if calls != 1 {
		t.Fatalf("AgentFactory calls = %d, want 1", calls)
	}
}

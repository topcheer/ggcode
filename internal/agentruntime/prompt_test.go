package agentruntime

import (
	"regexp"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tool"
)

func TestBuildSubAgentSystemPrompt_FullContext(t *testing.T) {

	reg := tool.NewRegistry()
	_ = tool.RegisterBuiltinTools(reg, nil, "/tmp/test-project", nil, nil)

	cfg := &config.Config{
		Language: "en",
	}
	ctx := SubAgentPromptContext{
		Cfg:              cfg,
		WorkingDir:       "/tmp/test-project",
		Registry:         reg,
		GitStatus:        func() string { return "## main\nM file.go" },
		RemoteAgentsInfo: func() string { return "" },
	}

	prompt := BuildSubAgentSystemPrompt(ctx, "review the code", "Explore")

	checks := []struct {
		name     string
		contains string
	}{
		{"working dir", "/tmp/test-project"},
		{"task", "review the code"},
		{"sub-agent constraint: inherited policy", "Permission policy is inherited from the parent session"},
		{"sub-agent constraint: no ask_user", "`ask_user` is not available"},
		{"sub-agent constraint: no spawn", "`spawn_agent` is not available"},
		{"VS16 emoji", "Variation Selector-16"},
		{"tool names present", "read_file"},
		{"git status", "## main"},
	}

	for _, c := range checks {
		if !strings.Contains(prompt, c.contains) {
			t.Errorf("%s: prompt missing expected text %q", c.name, c.contains)
		}
	}
}

func TestBuildSubAgentSystemPrompt_NilFields(t *testing.T) {
	ctx := SubAgentPromptContext{
		WorkingDir: "/tmp/test",
	}

	prompt := BuildSubAgentSystemPrompt(ctx, "do something", "")

	if !strings.Contains(prompt, "Permission policy is inherited from the parent session") {
		t.Error("prompt should contain the inherited-policy constraint even with nil fields")
	}
	if !strings.Contains(prompt, "do something") {
		t.Error("prompt should contain the task description")
	}
	if !strings.Contains(prompt, "`ask_user` is not available") {
		t.Error("prompt should contain ask_user exclusion constraint")
	}
}

func TestBuildTeammateSystemPrompt_FullContext(t *testing.T) {
	reg := tool.NewRegistry()
	_ = tool.RegisterBuiltinTools(reg, nil, "/tmp/test-project", nil, nil)

	cfg := &config.Config{Language: "en"}
	ctx := SubAgentPromptContext{
		Cfg:              cfg,
		WorkingDir:       "/tmp/test-project",
		TeamID:           "team-42",
		Registry:         reg,
		GitStatus:        func() string { return "## main" },
		RemoteAgentsInfo: func() string { return "" },
	}

	prompt := BuildTeammateSystemPrompt(ctx, "researcher", "review-team")

	checks := []struct {
		name     string
		contains string
	}{
		{"teammate name", `"researcher"`},
		{"team name", `"review-team"`},
		{"team id", `team_id="team-42"`},
		{"working dir", "/tmp/test-project"},
		{"teammate constraint: inherited policy", "Permission policy is inherited from the parent session"},
		{"teammate constraint: no ask_user", "`ask_user` is not available"},
		{"teammate constraint: no spawn_agent", "`spawn_agent`"},
		{"teammate constraint: no teammate_spawn", "`teammate_spawn`"},
		{"VS16 emoji", "Variation Selector-16"},
		{"tool names present", "read_file"},
		{"collaboration guidance", "task board"},
	}

	for _, c := range checks {
		if !strings.Contains(prompt, c.contains) {
			t.Errorf("%s: prompt missing expected text %q", c.name, c.contains)
		}
	}
}

func TestBuildTeammateSystemPrompt_NilFields(t *testing.T) {
	ctx := SubAgentPromptContext{
		WorkingDir: "/tmp/test",
	}

	prompt := BuildTeammateSystemPrompt(ctx, "coder", "dev-team")

	if !strings.Contains(prompt, `"coder"`) {
		t.Error("prompt should contain teammate name")
	}
	if !strings.Contains(prompt, `"dev-team"`) {
		t.Error("prompt should contain team name")
	}
	if !strings.Contains(prompt, "Permission policy is inherited from the parent session") {
		t.Error("prompt should contain the inherited-policy constraint")
	}
}

// FR-003: child prompts must not claim the run bypasses permissions; they
// must state that the parent policy is inherited and Ask calls fail closed.
func TestBuildChildPromptsDescribeInheritedPolicyAndFailClosedAsk(t *testing.T) {
	ctx := SubAgentPromptContext{WorkingDir: "/tmp/test"}

	sub := BuildSubAgentSystemPrompt(ctx, "task", "")
	team := BuildTeammateSystemPrompt(ctx, "coder", "dev-team")

	for name, prompt := range map[string]string{"sub-agent": sub, "teammate": team} {
		if strings.Contains(prompt, "Permission mode is bypass") {
			t.Errorf("%s prompt still claims bypass", name)
		}
		if !strings.Contains(prompt, "Permission policy is inherited from the parent session") {
			t.Errorf("%s prompt missing inherited-policy statement", name)
		}
		if !strings.Contains(prompt, "marks Ask is denied") {
			t.Errorf("%s prompt missing fail-closed Ask statement", name)
		}
	}
}

func TestBuildSubAgentSystemPrompt_NoSlashCommands(t *testing.T) {
	ctx := SubAgentPromptContext{
		WorkingDir: "/tmp/test",
	}

	prompt := BuildSubAgentSystemPrompt(ctx, "task", "")

	if strings.Contains(prompt, "## Custom Slash Commands") {
		t.Error("sub-agent prompt should not contain custom slash commands section")
	}
}

func TestBuildSubAgentSystemPrompt_WithMemory(t *testing.T) {
	withTestHome(t)

	cfg := &config.Config{Language: "en"}
	reg := tool.NewRegistry()
	_ = tool.RegisterBuiltinTools(reg, nil, "/tmp/test", nil, nil)

	autoMem := memory.NewAutoMemory()
	projectAutoMem := memory.NewProjectAutoMemory("/tmp/test-ggcode-project")

	ctx := SubAgentPromptContext{
		Cfg:            cfg,
		WorkingDir:     "/tmp/test",
		Registry:       reg,
		GlobalAutoMem:  autoMem,
		ProjectAutoMem: projectAutoMem,
	}

	prompt := BuildSubAgentSystemPrompt(ctx, "task", "")

	if !strings.Contains(prompt, "Permission policy is inherited from the parent session") {
		t.Error("prompt should contain the inherited-policy constraint")
	}
}

func TestBuildSubAgentSystemPrompt_DeterministicToolOrder(t *testing.T) {
	reg := tool.NewRegistry()
	_ = tool.RegisterBuiltinTools(reg, nil, "/tmp/test", nil, nil)

	ctx := SubAgentPromptContext{
		WorkingDir: "/tmp/test",
		Registry:   reg,
	}

	prompt1 := BuildSubAgentSystemPrompt(ctx, "task", "")
	prompt2 := BuildSubAgentSystemPrompt(ctx, "task", "")

	if prompt1 != prompt2 {
		t.Error("prompt should be deterministic (same tools should produce same order)")
	}
}

func TestBuildSubAgentSystemPrompt_MemoryFraming(t *testing.T) {
	withTestHome(t)

	// v2 amendment: pointer-only. The framing header can never appear;
	// assert the pointer section is the sole memory surface instead.
	cfg := &config.Config{Language: "en"}
	reg := tool.NewRegistry()
	_ = tool.RegisterBuiltinTools(reg, nil, "/tmp/test", nil, nil)

	autoMem := memory.NewAutoMemory()
	if err := autoMem.SaveMemory("build-process", "run make verify-ci"); err != nil {
		t.Fatal(err)
	}

	ctx := SubAgentPromptContext{
		Cfg:           cfg,
		WorkingDir:    "/tmp/test",
		Registry:      reg,
		GlobalAutoMem: autoMem,
	}

	prompt := BuildSubAgentSystemPrompt(ctx, "", "")

	if strings.Contains(prompt, "## Auto Memory") {
		t.Error("legacy auto-memory section must never render (pointer-only)")
	}
	if !strings.Contains(prompt, memoryRecallPointerSection) {
		t.Error("memory recall pointer must be the sole memory surface")
	}
}

func withTestHome(t *testing.T) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
}

func TestBuildSubAgentSystemPrompt_ExploreContract(t *testing.T) {
	reg := tool.NewRegistry()
	_ = tool.RegisterBuiltinTools(reg, nil, "/tmp/test-project", nil, nil)
	ctx := SubAgentPromptContext{Cfg: &config.Config{Language: "en"}, WorkingDir: "/tmp/test-project", Registry: reg}

	explore := BuildSubAgentSystemPrompt(ctx, "find the retry logic", "Explore")
	if !strings.Contains(explore, "## Output Contract (Explore)") || !strings.Contains(explore, "## Regions") {
		t.Error("Explore prompt missing output contract")
	}

	other := BuildSubAgentSystemPrompt(ctx, "fix the bug", "Plan")
	if strings.Contains(other, "## Output Contract (Explore)") {
		t.Error("non-Explore prompt must not carry the Explore contract")
	}
}

// #5339 / prefix-cache: the same-workspace roster carries live state (idle/busy
// flips, peers joining) and must never be part of the rebuilt system head - it
// rides the per-turn volatile tail instead (Agent.AddTurnContextSection). The
// head builder takes no roster input at all.
func TestBuildInteractiveSystemPromptOmitsSharedWorkspaceRoster(t *testing.T) {
	p := BuildInteractiveSystemPrompt(&config.Config{}, "/w", permission.SupervisedMode, nil, nil, nil, nil, "", "")
	if strings.Contains(p, "Shared workspace agents") {
		t.Fatal("live shared-workspace roster must not be part of the cached system head")
	}
}

// The #5446 ledger line goes through debug.Log, a variadic wrapper, so go
// vet's printf check does not cover it. A dropped argument shifts every later
// verb: this shipped once as `namedagents=%!d(string=overview=927 ...)
// snapshot{%!s(MISSING)}` and every check was green. The ring is written
// regardless of the debug switch, so the rendered line can be read back.
func TestPromptBudgetLedgerLineRendersCleanly(t *testing.T) {
	BuildInteractiveSystemPrompt(&config.Config{}, "/w", permission.SupervisedMode, nil, nil, nil, nil, "", "")
	// The ring files the entry under its internal category, not the log tag,
	// so locate it by the "[prompt-budget] " prefix of the rendered message.
	var msg string
	for _, e := range debug.RingHistory(200, "") {
		if strings.HasPrefix(e.Message, "[prompt-budget] ") {
			msg = e.Message
		}
	}
	if msg == "" {
		t.Fatal("no prompt-budget entry in the debug ring")
	}
	if strings.Contains(msg, "%!") {
		t.Fatalf("ledger line has malformed verbs: %s", msg)
	}
	ledger := regexp.MustCompile(`^\[prompt-budget\] total=\d+ \(~\d+tok\) base=\d+ skills=\d+ remote=\d+ automem=0 namedagents=\d+ snapshot\{(overview=\d+ modified=\d+ repoHead=\d+ commands=\d+ toolchain=\d+ SYMBOLS=\d+ deps=\d+)?\}$`)
	if !ledger.MatchString(msg) {
		t.Fatalf("ledger line does not match the 8-verb layout: %s", msg)
	}
}

// #5657: phase-loop discipline and the supervised mode hint must appear in
// EVERY mode (they used to be cruise-only / absent).
func TestBuildInteractiveSystemPromptModeHintsEveryMode(t *testing.T) {
	for _, mode := range []permission.PermissionMode{permission.SupervisedMode, permission.BypassMode, permission.AutoMode, permission.PlanMode} {
		p := BuildInteractiveSystemPrompt(&config.Config{}, "/w", mode, nil, nil, nil, nil, "", "")
		if !strings.Contains(p, "Phase loop (every mode)") {
			t.Fatalf("mode %v: phase-loop section missing", mode)
		}
		if mode == permission.SupervisedMode && !strings.Contains(p, "Current mode: supervised") {
			t.Fatal("supervised mode hint missing in supervised mode")
		}
		if mode == permission.BypassMode && strings.Contains(p, "Current mode: supervised") {
			t.Fatal("supervised hint must not leak into bypass")
		}
	}
}

// #5657 QA follow-up: plan mode is not supervised. Its policy DENIES explicit
// file-writing tools, so the supervised hint ("edit ... flow without user
// confirmation") would be factually wrong there. Plan mode must get an
// accurate plan-specific section instead.
func TestIssue5657PlanModeGetsPlanHintNotSupervised(t *testing.T) {
	p := BuildInteractiveSystemPrompt(&config.Config{}, "/w", permission.PlanMode, nil, nil, nil, nil, "", "")
	if strings.Contains(p, "Current mode: supervised") {
		t.Fatal("plan mode must not receive the supervised hint: plan policy denies write-file tools, so the hint would be factually wrong")
	}
	if !strings.Contains(p, "Current mode: plan") {
		t.Fatal("plan mode must get its own accurate mode section")
	}
	if !strings.Contains(p, "DENIED until the mode changes") {
		t.Fatal("plan hint must state the write-tool denial explicitly")
	}
	if !strings.Contains(p, "Phase loop (every mode)") {
		t.Fatal("phase-loop discipline must still appear in plan mode")
	}
	// Cruise modes keep their own section, untouched.
	b := BuildInteractiveSystemPrompt(&config.Config{}, "/w", permission.BypassMode, nil, nil, nil, nil, "", "")
	if !strings.Contains(b, "## Autopilot") {
		t.Fatal("bypass autopilot section must remain intact")
	}
}

// FR-007: the teammate prompt carries the team id only when one is known;
// an empty id must not render a dangling label.
func TestBuildTeammateSystemPromptTeamID(t *testing.T) {
	withID := BuildTeammateSystemPrompt(SubAgentPromptContext{WorkingDir: "/tmp/t", TeamID: "team-7"}, "w", "t")
	if !strings.Contains(withID, `team_id="team-7"`) {
		t.Fatal("prompt must include team_id when the context carries one")
	}
	withoutID := BuildTeammateSystemPrompt(SubAgentPromptContext{WorkingDir: "/tmp/t"}, "w", "t")
	if strings.Contains(withoutID, "team_id=") {
		t.Fatal("prompt must not mention a team_id when none is known")
	}
}

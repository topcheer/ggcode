package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
)

// guardACPRegistry hands out one shared fake client so the test can observe
// whether the delegate entrypoint closed it after a rejected spawn.
type guardACPRegistry struct {
	client *guardACPClient
}

func (r *guardACPRegistry) Available() []string { return []string{"copilot"} }

func (r *guardACPRegistry) AgentInfo(name string) (string, string, bool) {
	if name != "copilot" {
		return "", "", false
	}
	return "GitHub Copilot", "AI assistant", true
}

func (r *guardACPRegistry) SetWorkingDir(string) {}

func (r *guardACPRegistry) Get(context.Context, string) (ACPAgentClient, error) {
	return r.client, nil
}

type guardACPClient struct {
	closed       int
	promptCalls  int
	streamCalls  int
	promptAnswer string
	promptErr    error
}

func (c *guardACPClient) Prompt(context.Context, string) (*ACPPromptResult, error) {
	c.promptCalls++
	return &ACPPromptResult{Text: c.promptAnswer}, c.promptErr
}

func (c *guardACPClient) PromptStream(context.Context, string, func(ACPPromptEvent)) (*ACPPromptResult, error) {
	c.streamCalls++
	return &ACPPromptResult{Text: c.promptAnswer}, c.promptErr
}

func (c *guardACPClient) Close() error {
	c.closed++
	return nil
}

// saturatedManager returns a manager whose single concurrent slot is already
// taken, so the next Spawn comes back with a synthetic sa-limit-* ID.
func saturatedManager(t *testing.T) *subagent.Manager {
	t.Helper()
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 1})
	t.Cleanup(mgr.Shutdown)
	mgr.Spawn("blocker", "occupies the only slot", "", nil, context.Background())
	return mgr
}

func TestSpawnAgentToolRejectsSyntheticSpawn(t *testing.T) {
	mgr := saturatedManager(t)
	repo := initTestGitRepo(t)
	tl := SpawnAgentTool{Manager: mgr, WorkingDir: repo}

	input, _ := json.Marshal(map[string]string{
		"task":        "do the thing",
		"description": "do the thing",
		"isolation":   "worktree",
	})
	res, err := tl.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.IsError {
		t.Fatalf("rejected spawn must be an error result, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "concurrent sub-agent limit reached") {
		t.Fatalf("error must carry the manager reason, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "Sub-agent spawned") {
		t.Fatalf("rejected spawn must not report success: %s", res.Content)
	}
	if strings.Contains(res.Content, "Fix the git state") {
		t.Fatalf("git-state remedy must not be appended to a spawn rejection: %s", res.Content)
	}
	// The worktree is created after the synthetic check; a rejection must not
	// even create the .ggcode/worktrees directory.
	if _, statErr := os.Stat(filepath.Join(repo, ".ggcode", "worktrees")); !os.IsNotExist(statErr) {
		t.Fatalf("rejected spawn must not create a worktree (stat err = %v)", statErr)
	}
	if n := mgr.RunningCount(); n != 0 {
		t.Fatalf("no runner may start for a rejected spawn, running = %d", n)
	}
}

func TestUseNamedAgentRejectsSyntheticSpawn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := subagent.NewTemplateStore(filepath.Join(home, "workspace"))
	createTestTemplate(t, store, "reviewer", "Code reviewer", "You review code.")

	mgr := saturatedManager(t)
	tl := UseNamedAgentTool{Store: store, Manager: mgr}

	input, _ := json.Marshal(map[string]string{"name": "reviewer", "task": "review the diff"})
	res, err := tl.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.IsError {
		t.Fatalf("rejected spawn must be an error result, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "concurrent sub-agent limit reached") {
		t.Fatalf("error must carry the manager reason, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "started with ID") {
		t.Fatalf("rejected spawn must not report success: %s", res.Content)
	}
	if agents := mgr.List(); len(agents) != 2 {
		// blocker + the rejected spawn record only; no runner agent was created.
		t.Fatalf("expected blocker + rejected record, got %d agents", len(agents))
	}
}

func TestDelegateAsyncRejectsSyntheticSpawn(t *testing.T) {
	mgr := saturatedManager(t)
	client := &guardACPClient{promptAnswer: "should never run"}
	reg := &guardACPRegistry{client: client}
	tl := DelegateTool{Manager: reg, SubAgentManager: mgr}

	input, _ := json.Marshal(map[string]string{"agent": "copilot", "prompt": "do external work"})
	res, err := tl.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.IsError {
		t.Fatalf("rejected delegate must be an error result, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "concurrent sub-agent limit reached") {
		t.Fatalf("error must carry the manager reason, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "Started delegated agent") {
		t.Fatalf("rejected delegate must not report success: %s", res.Content)
	}
	if client.closed != 1 {
		t.Fatalf("rejected delegate must close the acquired client, closed = %d", client.closed)
	}
	if client.promptCalls != 0 || client.streamCalls != 0 {
		t.Fatalf("rejected delegate must not call the external agent (prompt=%d stream=%d)", client.promptCalls, client.streamCalls)
	}
}

func TestSpawnAgentLaunchSyntheticErrorIsNotWorktreeError(t *testing.T) {
	mgr := saturatedManager(t)
	repo := initTestGitRepo(t)
	tl := SpawnAgentTool{Manager: mgr, WorkingDir: repo}

	id, worktree, err := tl.Launch(context.Background(), LaunchOptions{
		Name:        "isolated",
		Task:        "task",
		DisplayTask: "task",
		Isolation:   "worktree",
	})
	if err == nil {
		t.Fatal("expected a rejection error")
	}
	if !subagent.IsSyntheticID(id) {
		t.Fatalf("expected a synthetic ID, got %q", id)
	}
	if worktree != "" {
		t.Fatalf("rejected launch must not return a worktree, got %q", worktree)
	}
	var isoErr isolationWorktreeError
	if errors.As(err, &isoErr) {
		t.Fatalf("synthetic rejection must not be classified as a worktree error: %v", err)
	}
}

func TestSpawnAgentLaunchRejectsDuplicateActiveTask(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 5})
	t.Cleanup(mgr.Shutdown)
	existing := mgr.Spawn("build the parser", "implement the parser", "implement the parser", nil, context.Background())

	tl := SpawnAgentTool{Manager: mgr}
	_, _, err := tl.Launch(context.Background(), LaunchOptions{
		Name:        "build the parser",
		Task:        "implement the parser",
		DisplayTask: "implement the parser",
	})
	if err == nil {
		t.Fatal("expected a duplicate rejection")
	}
	for _, want := range []string{existing, "already pending", "wait_agent", "task_output", "Do not spawn a duplicate"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("duplicate error must contain %q, got: %v", want, err)
		}
	}
	if agents := mgr.List(); len(agents) != 1 {
		t.Fatalf("duplicate must not consume a spawn slot, agents = %d", len(agents))
	}
}

func TestSpawnAgentExecuteRejectsDuplicateActiveTask(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 5})
	t.Cleanup(mgr.Shutdown)
	// No context and no acceptance criteria: the effective task equals the
	// input task, so the pre-spawned agent is an exact match.
	existing := mgr.Spawn("sub-agent", "implement the parser", "implement the parser", nil, context.Background())

	tl := SpawnAgentTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"task": "implement the parser"})
	res, err := tl.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.IsError {
		t.Fatalf("duplicate spawn must be an error result, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, existing) || strings.Contains(res.Content, "Sub-agent spawned") {
		t.Fatalf("expected the existing ID and no success text, got: %s", res.Content)
	}
}

func TestUseNamedAgentRejectsDuplicateActiveTask(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := subagent.NewTemplateStore(filepath.Join(home, "workspace"))
	createTestTemplate(t, store, "reviewer", "Code reviewer", "You review code.")

	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 5})
	t.Cleanup(mgr.Shutdown)
	existing := mgr.Spawn("reviewer", "review the diff", "review the diff", nil, context.Background())

	tl := UseNamedAgentTool{Store: store, Manager: mgr}
	input, _ := json.Marshal(map[string]string{"name": "reviewer", "task": "review the diff"})
	res, err := tl.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !res.IsError {
		t.Fatalf("duplicate named spawn must be an error result, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, existing) || strings.Contains(res.Content, "started with ID") {
		t.Fatalf("expected the existing ID and no success text, got: %s", res.Content)
	}
	if agents := mgr.List(); len(agents) != 1 {
		t.Fatalf("duplicate must not spawn another agent, agents = %d", len(agents))
	}
}

func TestActiveDuplicateErrorAllowsTerminalAndDifferentTask(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 5})
	t.Cleanup(mgr.Shutdown)
	id := mgr.Spawn("label", "same task", "same task", nil, context.Background())

	if err := activeDuplicateError(mgr, "same task", "label"); err == nil {
		t.Fatal("pending exact duplicate must be rejected")
	}
	if err := activeDuplicateError(mgr, "same task", "different label"); err != nil {
		t.Fatalf("different description must be allowed: %v", err)
	}
	if err := activeDuplicateError(mgr, "different task", "label"); err != nil {
		t.Fatalf("different task must be allowed: %v", err)
	}
	mgr.Complete(id, "done", nil)
	if err := activeDuplicateError(mgr, "same task", "label"); err != nil {
		t.Fatalf("terminal agent must not block a respawn: %v", err)
	}
}

package e2e_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func skipE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("ZAI_API_KEY") == "" && os.Getenv("GGCODE_ZAI_API_KEY") == "" {
		t.Skip("skipping E2E test: no API key set")
	}
	// The LLM e2e tests run for real here; keep them off the developer's
	// ~/.ggcode (the config package refuses a real-home access from tests).
	t.Setenv("HOME", t.TempDir())
}

func newProviderFromEnv(t *testing.T) provider.Provider {
	t.Helper()
	key := os.Getenv("ZAI_API_KEY")
	if key == "" {
		key = os.Getenv("GGCODE_ZAI_API_KEY")
	}
	if key == "" {
		t.Fatal("no API key for provider")
	}
	model := os.Getenv("ZAI_MODEL")
	if model == "" {
		model = "claude-sonnet-4-20250514"
	}
	// The key is a ZAI key (see skipE2E): route to ZAI's Anthropic-compatible
	// endpoint, never to api.anthropic.com, which rejects it with 401.
	baseURL := os.Getenv("GGCODE_E2E_BASE_URL")
	if baseURL == "" {
		baseURL = "https://open.bigmodel.cn/api/anthropic"
	}
	prov, err := provider.NewProvider(&config.ResolvedEndpoint{
		VendorID:   "anthropic",
		VendorName: "anthropic",
		Protocol:   "anthropic",
		BaseURL:    baseURL,
		APIKey:     key,
		Model:      model,
		MaxTokens:  1024,
	})
	if err != nil {
		t.Fatalf("create provider: %v", err)
	}
	return prov
}

// initE2EGitRepo creates a throwaway git repository with one commit for the
// worktree e2e tests (shared by the integration and integration_local files).
func initE2EGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(name string, args ...string) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %s: %v", name, args, string(out), err)
		}
	}
	run("git", "init")
	run("git", "config", "user.email", "e2e@test.com")
	run("git", "config", "user.name", "E2E Test")

	exec.Command("sh", "-c", "echo 'hello world' > README.md").Run()

	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello world\n"), 0644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	run("git", "add", "README.md")
	run("git", "commit", "--no-verify", "-m", "initial")

	exec.Command("rm", "-rf", filepath.Join(dir, ".git", "hooks")).Run()
	return dir
}

// e2eWorktreeLoop drives the worktree tools through a real LLM until it stops
// calling tools (shared by the integration and integration_local files).

func e2eWorktreeLoop(ctx context.Context, t *testing.T, prov provider.Provider, reg *tool.Registry, workDir string, userPrompt string) (string, string) {
	t.Helper()
	messages := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock(userPrompt)}},
	}

	defs := reg.ToDefinitions()
	currentDir := workDir

	for round := 0; round < 10; round++ {
		resp, err := prov.Chat(ctx, messages, defs)
		if err != nil {
			t.Fatalf("LLM chat round %d: %v", round, err)
		}

		var toolCalls []provider.ContentBlock
		var textParts []string
		for _, block := range resp.Message.Content {
			switch block.Type {
			case "text":
				textParts = append(textParts, block.Text)
			case "tool_use":
				toolCalls = append(toolCalls, block)
			}
		}

		if len(toolCalls) == 0 {
			return strings.Join(textParts, ""), currentDir
		}

		messages = append(messages, resp.Message)

		for _, tc := range toolCalls {
			tl, ok := reg.Get(tc.ToolName)
			if !ok {
				messages = append(messages, provider.Message{
					Role: "user",
					Content: []provider.ContentBlock{
						provider.ToolResultBlock(tc.ToolID, fmt.Sprintf("unknown tool: %s", tc.ToolName), true),
					},
				})
				continue
			}

			result, err := tl.Execute(ctx, tc.Input)
			if err != nil {
				messages = append(messages, provider.Message{
					Role: "user",
					Content: []provider.ContentBlock{
						provider.ToolResultBlock(tc.ToolID, fmt.Sprintf("execution error: %v", err), true),
					},
				})
				continue
			}

			if result.SuggestedWorkingDir != "" && !result.IsError {
				t.Logf("WorkingDir changed: %s -> %s (by %s)", currentDir, result.SuggestedWorkingDir, tc.ToolName)
				currentDir = result.SuggestedWorkingDir
			}

			messages = append(messages, provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{
					provider.ToolResultBlock(tc.ToolID, result.Content, result.IsError),
				},
			})
		}
	}

	return "max tool rounds reached", currentDir
}

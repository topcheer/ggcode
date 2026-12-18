package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/hooks"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ctxBlockProvider hangs inside ChatStream until the run context is cancelled
// and then surfaces the cancellation as the stream error (what a real provider
// returns when the HTTP request is torn down).
type ctxBlockProvider struct {
	entered chan struct{}
}

func (p *ctxBlockProvider) Name() string { return "ctxblock" }
func (p *ctxBlockProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}
func (p *ctxBlockProvider) ChatStream(ctx context.Context, _ []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	close(p.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}
func (p *ctxBlockProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

// stopHookReason runs one agent turn with an on_agent_stop hook that dumps its
// payload to a file and returns the stop.reason the hook observed.
func stopHookReason(t *testing.T, run func(a *Agent) error) string {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("on_agent_stop command hooks need a POSIX shell")
	}
	out := filepath.Join(t.TempDir(), "stop.json")
	registry := tool.NewRegistry()
	a := NewAgent(&mockProvider{}, registry, "", 2)
	a.SetHookConfig(hooks.HookConfig{OnAgentStop: []hooks.Hook{{
		Command: "sh -c 'printf %s \"$GGCODE_HOOK_PAYLOAD\" > " + out + "'",
	}}})

	runErr := run(a)
	t.Logf("run error: %v", runErr)

	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(out)
		if err == nil {
			var p struct {
				Stop struct {
					Reason string `json:"reason"`
					Error  string `json:"error"`
				} `json:"stop"`
			}
			if jsonErr := json.Unmarshal(data, &p); jsonErr == nil {
				t.Logf("on_agent_stop payload: stop.reason=%q stop.error=%q", p.Stop.Reason, p.Stop.Error)
				return p.Stop.Reason
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("on_agent_stop hook payload never written to %s", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The defer in RunStreamWithContent used to pass the named return `err` as a
// defer argument, which is evaluated at the defer statement (always nil), so
// failed and cancelled runs were reported to on_agent_stop as "completed".
func TestRunStreamStopHookReasonOnError(t *testing.T) {
	reason := stopHookReason(t, func(a *Agent) error {
		a.SetProvider(&mockProvider{streamErr: errors.New("boom: upstream 500")})
		return a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {})
	})
	if reason != "error" {
		t.Fatalf("on_agent_stop saw stop.reason=%q for a failed run, want \"error\"", reason)
	}
}

func TestRunStreamStopHookReasonOnCancel(t *testing.T) {
	prov := &ctxBlockProvider{entered: make(chan struct{})}
	reason := stopHookReason(t, func(a *Agent) error {
		a.SetProvider(prov)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- a.RunStream(ctx, "hi", func(provider.StreamEvent) {}) }()
		select {
		case <-prov.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("provider was never called")
		}
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			t.Fatal("RunStream did not return after context cancellation")
			return nil
		}
	})
	if reason != "cancelled" {
		t.Fatalf("on_agent_stop saw stop.reason=%q for a cancelled run, want \"cancelled\"", reason)
	}
}

func TestRunStreamStopHookReasonOnSuccess(t *testing.T) {
	reason := stopHookReason(t, func(a *Agent) error {
		a.SetProvider(&mockProvider{chatResp: &provider.ChatResponse{
			Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}},
			Usage:   provider.TokenUsage{InputTokens: 1, OutputTokens: 1},
		}})
		return a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {})
	})
	if reason != "completed" {
		t.Fatalf("on_agent_stop saw stop.reason=%q for a successful run, want \"completed\"", reason)
	}
}

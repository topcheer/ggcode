package agentruntime

// Adopted from the PR #6300 review probes (JollyFinch's mutation M7) as a
// permanent pin. Lives in agentruntime rather than beside the other trial_fork
// pins in internal/tool because the child here is a REAL agent.NewAgent and
// internal/agent imports internal/tool (import cycle). Drives a trial_fork
// Execute through the REAL handler path: subagent.Run installs the per-trial
// closure on a REAL agent.NewAgent child (the TUI's production child factory
// shape), the child's conversation loop emits usage once per provider stream,
// and the closure forwards to the tool's OnUsage. With two trials each making
// exactly two model calls (tool call, then final text) the sink must receive
// exactly four entries - one per nested model call, no double count through
// the manager path (RecordTokenUsage is counters-only). Pure addition: a
// double forward in the per-trial closure turns it RED ("sink got 8 entries
// ... want exactly 4").

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

type review6300Noop struct{}

func (review6300Noop) Name() string                { return "m7_noop" }
func (review6300Noop) Description() string         { return "reviewer probe: no-op tool" }
func (review6300Noop) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (review6300Noop) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "ok"}, nil
}

// review6300Provider: first stream of a trial (no tool_result yet) -> one tool
// call + Done(usage u1); later streams (a tool_result is present) -> text +
// Done(usage u2). Per-trial by message shape, so two concurrent trials sharing
// the provider each get exactly two model calls.
type review6300Provider struct {
	u1, u2 provider.TokenUsage
	calls  int32
}

func (*review6300Provider) Name() string { return "review-6300-m7" }
func (*review6300Provider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, os.ErrInvalid // trial children stream; Chat must not be reached
}
func (*review6300Provider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 1, nil
}

func hasToolResult(msgs []provider.Message) bool {
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				return true
			}
		}
	}
	return false
}

func (p *review6300Provider) ChatStream(_ context.Context, msgs []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	atomic.AddInt32(&p.calls, 1)
	ch := make(chan provider.StreamEvent, 4)
	if hasToolResult(msgs) {
		ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "done"}
		u := p.u2
		ch <- provider.StreamEvent{Type: provider.StreamEventDone, Usage: &u}
	} else {
		ch <- provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "m7-call-1", Name: "m7_noop", Arguments: []byte(`{}`)}}
		u := p.u1
		ch <- provider.StreamEvent{Type: provider.StreamEventDone, Usage: &u}
	}
	close(ch)
	return ch, nil
}

type review6300Collector struct {
	mu  sync.Mutex
	got []provider.TokenUsage
}

func (c *review6300Collector) cb(u provider.TokenUsage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, u)
}

func review6300GitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	if runtime.GOOS == "windows" {
		t.Skip("probe requires a POSIX shell")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "review@test.com")
	run("config", "user.name", "Review")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "--no-verify", "-m", "initial")
	return dir
}

func TestReview6300M7_TrialForkRealHandlerForwardsOncePerNestedModelCall(t *testing.T) {
	root := review6300GitRepo(t)
	u1 := provider.TokenUsage{InputTokens: 101, OutputTokens: 11, PromptTokensTotal: 101}
	u2 := provider.TokenUsage{InputTokens: 202, OutputTokens: 22, PromptTokensTotal: 202}
	prov := &review6300Provider{u1: u1, u2: u2}
	col := &review6300Collector{}

	reg := tool.NewRegistry()
	if err := reg.Register(review6300Noop{}); err != nil {
		t.Fatal(err)
	}
	tl := &tool.TrialForkTool{
		Provider:   prov,
		Tools:      reg,
		OnUsage:    col.cb,
		WorkingDir: root,
		// The production child shape (cmd/ggcode newOpenTUIChildAgent /
		// root.go skillAgentFactory): a plain agent.NewAgent, no usage
		// handler of its own - subagent.Run installs the per-trial closure.
		AgentFactory: func(p provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
			return agent.NewAgent(p, tools.(*tool.Registry), systemPrompt, maxTurns)
		},
	}
	in, _ := json.Marshal(tool.TrialForkInput{
		Goal:           "probe: run one tool then answer",
		Strategies:     []string{"approach one", "approach two"},
		TimeoutSeconds: 120,
	})
	res, err := tl.Execute(context.Background(), in)
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	t.Logf("M7 trial_fork result isError=%v (report irrelevant to the count); provider streams=%d sink=%d entries %v",
		res.IsError, atomic.LoadInt32(&prov.calls), len(col.got), col.got)

	if got := atomic.LoadInt32(&prov.calls); got != 4 {
		t.Fatalf("provider streams = %d, want 4 (2 trials x 2 model calls)", got)
	}
	if len(col.got) != 4 {
		t.Fatalf("sink got %d entries %v, want exactly 4 (one per nested model call, no double count)", len(col.got), col.got)
	}
	n1, n2 := 0, 0
	for _, u := range col.got {
		switch u {
		case u1:
			n1++
		case u2:
			n2++
		default:
			t.Fatalf("sink received an unexpected entry %v (want only %v and %v)", u, u1, u2)
		}
	}
	if n1 != 2 || n2 != 2 {
		t.Fatalf("sink got u1 x%d, u2 x%d; want 2 of each (one per model call per trial)", n1, n2)
	}
}

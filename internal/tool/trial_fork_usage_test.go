package tool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
)

// usageAwareTrialRunner is a forked trial that reports its one model call's
// usage through the handler subagent.Run installs on it - exactly what the
// real child agent does from its conversation loop (agent.emitUsage ->
// the installed handler). It satisfies the runner's usageHandlerSetter shape,
// so the test drives the production path end to end: subagent.Run ->
// SetUsageHandler -> trial_fork's per-trial closure -> res.Tokens + t.OnUsage.
type usageAwareTrialRunner struct {
	usage   provider.TokenUsage
	handler func(provider.TokenUsage)
}

func (r *usageAwareTrialRunner) SetUsageHandler(fn func(provider.TokenUsage)) { r.handler = fn }

func (r *usageAwareTrialRunner) RunStream(_ context.Context, prompt string, onEvent func(provider.StreamEvent), _ ...string) error {
	if r.handler == nil {
		return errors.New("subagent.Run installed no usage handler on the forked trial")
	}
	r.handler(r.usage)
	wt := trialWorktreeFromPrompt(prompt)
	if wt == "" {
		return errors.New("prompt has no WORKTREE line")
	}
	if err := os.WriteFile(filepath.Join(wt, "TRIAL_MARKER"), []byte("done\n"), 0o644); err != nil {
		return err
	}
	// Commit like trialStubRunner does, so the trial counts as usable work and
	// Execute takes the winner path (the usage assertions are what matter;
	// an error result would only distract).
	for _, args := range [][]string{
		{"-C", wt, "add", "-A"},
		{"-C", wt, "commit", "--no-verify", "-m", "trial work"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %v: %s", args, err, out)
		}
	}
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	return nil
}

// syncUsageCollector is usageCollector for callbacks that arrive from the
// trials' goroutines (two trials run concurrently under -race).
type syncUsageCollector struct {
	mu  sync.Mutex
	got []provider.TokenUsage
}

func (c *syncUsageCollector) cb(u provider.TokenUsage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, u)
}

func (c *syncUsageCollector) snapshot() []provider.TokenUsage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]provider.TokenUsage(nil), c.got...)
}

// TestTrialForkExecuteForwardsNestedUsage pins the forwarding through the
// tool's real Execute: each forked trial's model usage reaches OnUsage once,
// with every field, and the same closure feeds the report's per-trial token
// count. Before the wiring no front-end set OnUsage (#6292 review note f), so
// although the tool consumed it, every fork was free in /cost; dropping the
// forward in the per-trial closure must turn this RED.
func TestTrialForkExecuteForwardsNestedUsage(t *testing.T) {
	root := initTrialRepo(t)
	usage := provider.TokenUsage{InputTokens: 17, OutputTokens: 6, CacheRead: 2, CacheWrite: 1, PromptTokensTotal: 19}
	col := &syncUsageCollector{}
	tl := newTrialTool(root, col.cb)
	tl.AgentFactory = func(provider.Provider, interface{}, string, int) subagent.AgentRunner {
		return &usageAwareTrialRunner{usage: usage}
	}

	res, err := tl.Execute(context.Background(), trialInput(t, TrialForkInput{
		Goal:           "add a marker file",
		Strategies:     []string{"approach one", "approach two"},
		TimeoutSeconds: 120,
	}))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected success result, got error: %s", res.Content)
	}

	// Two trials, one model call each: two reports, every field, exactly once.
	want := []provider.TokenUsage{usage, usage}
	if got := col.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("sink got %v, want %v", got, want)
	}
	// The report's per-trial token line comes from the same closure
	// (res.Tokens), so the two consumers stay tied together.
	if n := strings.Count(res.Content, fmt.Sprintf("tokens: %d", usage.Total())); n != 2 {
		t.Errorf("report shows %d per-trial lines with tokens %d, want 2:\n%s", n, usage.Total(), res.Content)
	}
}

// TestTrialForkUsageCarriedByClones: Clone is a struct copy, so OnUsage rides
// along - as does Registry.Clone (TrialForkTool is a Cloner) and
// WithWorkingDir (a pointer registration is updated in place). A copy that
// dropped the field would leave a nested trial_fork uncounted while the root
// one is counted; a nil OnUsage clones as nil.
func TestTrialForkUsageCarriedByClones(t *testing.T) {
	col := &usageCollector{}
	tl := &TrialForkTool{OnUsage: col.cb}

	clone, ok := tl.Clone().(*TrialForkTool)
	if !ok || clone.OnUsage == nil {
		t.Fatalf("Clone dropped OnUsage (returned %T)", tl.Clone())
	}
	clone.OnUsage(provider.TokenUsage{InputTokens: 1})

	reg := NewRegistry()
	if err := reg.Register(&TrialForkTool{OnUsage: col.cb, WorkingDir: "x"}); err != nil {
		t.Fatalf("register trial_fork: %v", err)
	}
	scoped, ok := reg.Clone().Get("trial_fork")
	if !ok {
		t.Fatal("trial_fork missing from the cloned registry")
	}
	st, ok := scoped.(*TrialForkTool)
	if !ok || st.OnUsage == nil {
		t.Fatalf("Registry.Clone dropped trial_fork's OnUsage (registered as %T)", scoped)
	}
	st.OnUsage(provider.TokenUsage{InputTokens: 2})

	wd := reg.WithWorkingDir("trial_fork", t.TempDir())
	wt, ok := wd.(*TrialForkTool)
	if !ok || wt.OnUsage == nil {
		t.Fatalf("WithWorkingDir dropped trial_fork's OnUsage (returned %T)", wd)
	}
	wt.OnUsage(provider.TokenUsage{InputTokens: 3})

	if len(col.got) != 3 || col.got[0].InputTokens != 1 || col.got[1].InputTokens != 2 || col.got[2].InputTokens != 3 {
		t.Errorf("sink received %v, want input 1, 2, 3 from the three copies", col.got)
	}

	nilClone, ok := (&TrialForkTool{}).Clone().(*TrialForkTool)
	if !ok || nilClone.OnUsage != nil {
		t.Errorf("a nil OnUsage must clone as nil, got %+v", nilClone)
	}
}

// TestTrialForkExecuteNilUsageSink: a front-end without a usage ledger (pipe,
// daemon) registers a nil OnUsage; the per-trial closure still counts
// res.Tokens for the report and never dereferences the nil sink.
func TestTrialForkExecuteNilUsageSink(t *testing.T) {
	root := initTrialRepo(t)
	usage := provider.TokenUsage{InputTokens: 17, OutputTokens: 6}
	tl := newTrialTool(root, nil)
	tl.AgentFactory = func(provider.Provider, interface{}, string, int) subagent.AgentRunner {
		return &usageAwareTrialRunner{usage: usage}
	}
	res, err := tl.Execute(context.Background(), trialInput(t, TrialForkInput{
		Goal:           "add a marker file",
		Strategies:     []string{"approach one", "approach two"},
		TimeoutSeconds: 120,
	}))
	if err != nil || res.IsError {
		t.Fatalf("nil sink: err=%v isError=%v content=%q", err, res.IsError, res.Content)
	}
	if n := strings.Count(res.Content, fmt.Sprintf("tokens: %d", usage.Total())); n != 2 {
		t.Errorf("nil sink: report shows %d per-trial lines with tokens %d, want 2 (the report counter must not depend on the sink):\n%s", n, usage.Total(), res.Content)
	}
}

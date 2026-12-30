// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/util"
)

// ---- from zz_curator_dryrun_test.go ----

// ---- #5527 acceptance pins: curator dry-run rounds opt-in -------------------
//
// Five pins from the spec issue:
// 1. N=0 → byte-identical behavior (autonomy path untouched)
// 2. Round < N → store hash unchanged + audit records marked dry_run:true
// 3. Round == N+1 → auto-apply resumes, audit no longer marked
// 4. ForceDryRun → unbounded observe rounds; unset returns to schedule
// 5. Existing suite green (this file compiles/runs alongside unchanged pins)

// observeArchiveVerdict is a judge that wants to archive everything — the
// maximally mutating verdict, so any leaked apply in dry-run shows up as a
// file disappearing.
func observeArchiveVerdict(keys ...string) string {
	var vs []SweepVerdict
	for _, k := range keys {
		vs = append(vs, SweepVerdict{Key: k, Action: SweepArchive, Rationale: "dry-run probe: wants archive", Confidence: 0.95})
	}
	return verdictJSON(vs...)
}

func storeHash(t *testing.T, dir string) string {
	t.Helper()

	entries, _ := os.ReadDir(dir)
	var b strings.Builder
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			b.WriteString(e.Name())
			b.WriteByte(0)
			b.Write(data)
			b.WriteByte(0)
		}
	}
	return b.String()
}

func TestCuratorDryRun_TransitionToApplyAtN(t *testing.T) {
	am := newSweepStore(t, [2]string{"old-entry", "stale content"})
	stub := stubLLM(func(_ context.Context, _ string) (string, error) {
		return observeArchiveVerdict("old-entry"), nil
	})
	base := SweepOptions{DryRunRounds: 1, AuditBase: am.Dir()}

	if _, err := RunMemorySweep(context.Background(), am, stub, base); err != nil {
		t.Fatalf("dry round: %v", err)
	}
	if _, err := os.Stat(filepath.Join(am.Dir(), "old-entry.md")); err != nil {
		t.Fatal("dry round must not archive")
	}

	rep2, err := RunMemorySweep(context.Background(), am, stub, base)
	if err != nil {
		t.Fatalf("apply round: %v", err)
	}
	if rep2.DryRun {
		t.Fatal("round after window must not be dry")
	}
	if rep2.Applied != 1 {
		t.Fatalf("post-window round must apply, got %d", rep2.Applied)
	}
	if _, err := os.Stat(filepath.Join(am.Dir(), "old-entry.md")); !os.IsNotExist(err) {
		t.Fatal("archive verdict must apply after the window")
	}

	data, _ := os.ReadFile(filepath.Join(am.Dir(), "sweep-audit.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var rec1, rec2 sweepAuditRecord
	_ = json.Unmarshal([]byte(lines[0]), &rec1)
	_ = json.Unmarshal([]byte(lines[1]), &rec2)
	if !rec1.DryRun || rec2.DryRun {
		t.Fatalf("audit marker transition wrong: rec1.dry=%v rec2.dry=%v", rec1.DryRun, rec2.DryRun)
	}
}

func TestCuratorDryRun_ForcePinAndRelease(t *testing.T) {
	am := newSweepStore(t, [2]string{"keep-me", "content"})
	stub := stubLLM(func(_ context.Context, _ string) (string, error) {
		return observeArchiveVerdict("keep-me"), nil
	})

	for i := 0; i < 3; i++ {
		rep, err := RunMemorySweep(context.Background(), am, stub, SweepOptions{ForceDryRun: true, AuditBase: am.Dir()})
		if err != nil {
			t.Fatalf("forced dry round %d: %v", i, err)
		}
		if !rep.DryRun {
			t.Fatalf("force pin must keep rounds dry (round %d)", i)
		}
	}
	if _, err := os.Stat(filepath.Join(am.Dir(), "keep-me.md")); err != nil {
		t.Fatal("force pin must never mutate")
	}
	st := readSweepSlotState(filepath.Join(am.Dir(), "sweep-state.json"))
	if st.DryRoundsDone != 3 {
		t.Fatalf("force rounds must consume window slots, got %d", st.DryRoundsDone)
	}

	rep, err := RunMemorySweep(context.Background(), am, stub, SweepOptions{AuditBase: am.Dir()})
	if err != nil {
		t.Fatalf("release round: %v", err)
	}
	if rep.DryRun || rep.Applied != 1 {
		t.Fatalf("released round must apply normally: %+v", rep)
	}
}

func TestCuratorDryRun_DefaultOffIsByteIdentical(t *testing.T) {
	am := newSweepStore(t, [2]string{"e1", "content 1"})
	stub := stubLLM(func(_ context.Context, _ string) (string, error) {
		return observeArchiveVerdict("e1"), nil
	})
	rep, err := RunMemorySweep(context.Background(), am, stub, SweepOptions{AuditBase: am.Dir()})
	if err != nil {
		t.Fatalf("default round: %v", err)
	}
	if rep.DryRun || rep.Applied != 1 {
		t.Fatalf("default (zero flags) must behave exactly as before #5527: %+v", rep)
	}

	data, _ := os.ReadFile(filepath.Join(am.Dir(), "sweep-audit.jsonl"))
	if strings.Contains(string(data), "dry_run") {
		t.Fatal("default-off audit records must not carry a dry_run field (byte-identical format)")
	}
}

func TestCuratorDryRun_AuditFormatAligned(t *testing.T) {
	am := newSweepStore(t, [2]string{"x", "content x"})
	stub := stubLLM(func(_ context.Context, _ string) (string, error) {
		return observeArchiveVerdict("x"), nil
	})
	if _, err := RunMemorySweep(context.Background(), am, stub, SweepOptions{DryRunRounds: 1, AuditBase: am.Dir()}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(am.Dir(), "sweep-audit.jsonl"))
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &rec); err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"timestamp", "actor", "key", "action", "rationale", "dry_run"} {
		if _, ok := rec[k]; !ok {
			t.Fatalf("dry audit record missing key %q: %v", k, rec)
		}
	}
}

func TestCuratorDryRun_StoreUntouchedAndAuditMarked(t *testing.T) {
	am := newSweepStore(t, [2]string{"lesson-a", "content a"}, [2]string{"lesson-b", "content b"})
	before := storeHash(t, am.Dir())

	stub := stubLLM(func(_ context.Context, _ string) (string, error) {
		return observeArchiveVerdict("lesson-a", "lesson-b"), nil
	})
	rep, err := RunMemorySweep(context.Background(), am, stub, SweepOptions{
		DryRunRounds: 2, AuditBase: am.Dir(), Now: fixedNow(time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		t.Fatalf("dry round: %v", err)
	}
	if !rep.DryRun {
		t.Fatal("round inside window must be flagged DryRun")
	}
	if rep.Applied != 0 {
		t.Fatalf("dry round must apply nothing, applied %d", rep.Applied)
	}
	if after := storeHash(t, am.Dir()); after != before {
		t.Fatal("dry round must leave the store byte-identical")
	}

	data, _ := os.ReadFile(filepath.Join(am.Dir(), "sweep-audit.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("dry round must write one audit record per verdict, got %d", len(lines))
	}
	var rec sweepAuditRecord
	if err := json.Unmarshal([]byte(lines[1]), &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.DryRun {
		t.Fatal("audit record from a dry round must carry dry_run:true")
	}

	st := readSweepSlotState(filepath.Join(am.Dir(), "sweep-state.json"))
	if st.DryRoundsDone != 1 || st.CompletedRounds != 1 {
		t.Fatalf("round bookkeeping wrong: %+v", st)
	}
}

// ---- from zz_f5_trial_fork_usage_review_test.go ----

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

// ---- from zz_issue1030_truncate_test.go ----

func TestConfigTruncateRuneSafe(t *testing.T) {

	cjk := strings.Repeat("汉", 40)

	got := util.Truncate(cjk, 80)
	if !utf8.ValidString(got) {
		t.Errorf("util.Truncate(cjk, 80) invalid UTF-8: %q", got)
	}
	if want := 80; len([]rune(strings.TrimSuffix(got, "..."))) > want {
		t.Errorf("truncated runes exceed cap %d", want)
	}

	got60 := util.Truncate(cjk, 60)
	if !utf8.ValidString(got60) {
		t.Errorf("util.Truncate(cjk, 60) invalid UTF-8: %q", got60)
	}

	if got := util.Truncate("short", 80); got != "short" {
		t.Errorf("short input must pass through, got %q", got)
	}
}

// ---- from zz_issue1493_test.go ----

func TestIssue1493C_Depth2LoopRespectsDeadline(t *testing.T) {
	root := t.TempDir()

	l1 := filepath.Join(root, "a")
	l2 := filepath.Join(l1, "b1")
	if err := os.MkdirAll(l2, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		d := filepath.Join(l1, "b"+string(rune('0'+i%10))+string(rune('0'+i/10)))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "x.go"), []byte("package b\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	fresh, _ := collectGoPackageDirs(root, time.Now().Add(symbolMapTimeBudget))

	expired, trunc := collectGoPackageDirs(root, time.Now().Add(-time.Hour))
	if len(expired) > len(fresh) || !trunc {
		t.Fatalf("expired-deadline walk must be truncated and not out-harvest fresh (trunc=%v, %d vs %d)", trunc, len(expired), len(fresh))
	}
}

func TestIssue1493C_GiantPackageCapped(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < symbolMapMaxFilesPerPackage+40; i++ {
		name := filepath.Join(dir, "f"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+".go")
		if err := os.WriteFile(name, []byte("package giant\nfunc F"+string(rune('A'+i%26))+"() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	symbols, n, _ := extractPackageSymbols(dir)
	if n > symbolMapMaxFilesPerPackage {
		t.Fatalf("package cap failed: parsed %d files, cap is %d", n, symbolMapMaxFilesPerPackage)
	}
	if len(symbols) == 0 {
		t.Fatal("capped package must still yield symbols")
	}
}

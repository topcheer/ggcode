// empty regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_env_fingerprint_test.go ----

func TestComputeEnvFingerprintStable(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0644)
	os.WriteFile(filepath.Join(dir, "go.sum"), []byte("hash1\n"), 0644)

	old := goVersionCmd
	goVersionCmd = func() string { return "go1.27.4" }
	t.Cleanup(func() { goVersionCmd = old })

	h1 := computeEnvFingerprint(dir)
	h2 := computeEnvFingerprint(dir)
	if h1 != h2 || h1 == "" {
		t.Fatalf("fingerprint must be deterministic, got %q vs %q", h1, h2)
	}

	// Changing go.sum content must change the fingerprint.
	os.WriteFile(filepath.Join(dir, "go.sum"), []byte("hash2\n"), 0644)
	if h3 := computeEnvFingerprint(dir); h3 == h1 {
		t.Fatal("manifest change must shift the fingerprint")
	}

	// Changing toolchain must shift it too.
	goVersionCmd = func() string { return "go1.28.0" }
	if h4 := computeEnvFingerprint(dir); h4 == h1 {
		t.Fatal("toolchain change must shift the fingerprint")
	}
}

func TestCheckEnvDriftBaselineQuietThenWarnOnce(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0644)

	old := goVersionCmd
	goVersionCmd = func() string { return "go1.27.4" }
	t.Cleanup(func() { goVersionCmd = old })

	if msg := checkEnvDrift(dir); msg != "" {
		t.Fatalf("first run must establish baseline quietly, got %q", msg)
	}
	if msg := checkEnvDrift(dir); msg != "" {
		t.Fatalf("unchanged environment must stay quiet, got %q", msg)
	}

	// Toolchain drift -> warn once, and the baseline is updated so a
	// repeated check stays quiet.
	goVersionCmd = func() string { return "go1.28.0" }
	msg := checkEnvDrift(dir)
	if !strings.Contains(msg, "[env-drift]") || !strings.Contains(msg, "stale") {
		t.Fatalf("drift must warn, got %q", msg)
	}
	if msg2 := checkEnvDrift(dir); msg2 != "" {
		t.Fatalf("re-check after baseline update must be quiet, got %q", msg2)
	}

	// Persisted state survives "restart": re-reading from disk warns again
	// on further change without any in-memory state.
	goVersionCmd = func() string { return "go1.29.1" }
	if msg3 := checkEnvDrift(dir); !strings.Contains(msg3, "[env-drift]") {
		t.Fatalf("cross-restart drift must warn, got %q", msg3)
	}
}

func TestCheckEnvDriftEmptyDirQuiet(t *testing.T) {
	if msg := checkEnvDrift(t.TempDir()); msg != "" {
		t.Fatalf("fresh workspace must establish baseline quietly, got %q", msg)
	}
}

// ---- from zz_issue1677_case1a_test.go ----

func rnpParseFunc(t *testing.T, src string) *ast.FuncDecl {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", "package p\n"+src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			return fd
		}
	}
	t.Fatal("no func")
	return nil
}

func TestIssue1677CompositeAndGuardRecognized(t *testing.T) {
	fd := rnpParseFunc(t, `func f(x *T) {
	if x != nil && x.F != "" {
		for range *x {}
	}
}`)
	g := rnpCollectNilGuards(fd.Body)
	if len(g["x"]) == 0 {
		t.Fatal("composite `x != nil && ...` guard not collected (#1677-1a)")
	}
	gd := g["x"][0]
	if !gd.negated {
		t.Fatal("AND-context guard must record negated=true (then proves non-nil)")
	}
}

func TestIssue1677CompositeAndEqNilNoGuard(t *testing.T) {

	fd := rnpParseFunc(t, `func f(x *T, y bool) {
	if x == nil && y {
		for range *x {}
	}
}`)
	g := rnpCollectNilGuards(fd.Body)
	for _, gd := range g["x"] {
		if gd.negated {
			t.Fatalf("wrong polarity recorded: %+v", gd)
		}
	}
}

func TestIssue1677CompositeOrEarlyReturn(t *testing.T) {

	fd := rnpParseFunc(t, `func f(x *T, y bool) {
	if x == nil || y {
		return
	}
	for range *x {}
}`)
	g := rnpCollectNilGuards(fd.Body)
	guards := g["x"]
	if len(guards) == 0 {
		t.Fatal("OR-context `x == nil` arm not collected (#1677-1a)")
	}
	if guards[0].negated || !guards[0].terminates {
		t.Fatalf("OR EQL arm must be negated=false terminating: %+v", guards[0])
	}
}

func TestIssue1677CompositeOrNeqNilNoGuard(t *testing.T) {

	fd := rnpParseFunc(t, `func f(x *T, y bool) {
	if x != nil || y {
		for range *x {}
	}
}`)
	g := rnpCollectNilGuards(fd.Body)
	for _, gd := range g["x"] {
		if gd.negated {
			t.Fatalf("OR-context NEQ arm must not be a then-guard: %+v", gd)
		}
	}
}

func TestIssue1677SelectorDualCondition(t *testing.T) {

	fd := rnpParseFunc(t, `func f(p *P) {
	if p != nil && p.Field != nil {
		for range *p.Field {}
	}
}`)
	g := rnpCollectNilGuards(fd.Body)
	if len(g["p"]) == 0 {
		t.Fatal("selector dual-condition guard not collected (#1483 shape)")
	}
}

func TestIssue1677MixedSubtreeYieldsNothing(t *testing.T) {

	fd := rnpParseFunc(t, `func f(a, b, c *T) {
	if (a != nil || b != nil) && c != nil {
		for range *a {}
	}
}`)
	g := rnpCollectNilGuards(fd.Body)
	for _, gd := range g["a"] {
		if gd.negated {
			t.Fatalf("a inside OR subtree under AND must not be a then-guard: %+v", gd)
		}
	}
	if len(g["c"]) == 0 {
		t.Fatal("c != nil leaf under AND must be collected")
	}
}

func TestIssue1677AllLeavesCollectedEndToEnd(t *testing.T) {
	cases := []struct{ name, src string }{
		{"selector second arm", `package main

type P struct{ Field []int }

func f(p *P) {
	if p != nil && p.Field != nil {
		for range *p.Field {
		}
	}
}`},
		{"two idents second arm", `package main

type T struct{}

func f(a, b *T) {
	if a != nil && b != nil {
		for range *b {
		}
	}
}`},
		{"or early-return second arm", `package main

type T struct{}

func f(a, b *T) {
	if a == nil || b == nil {
		return
	}
	for range *b {
	}
}`},
	}
	for _, c := range cases {
		if w := checkRangeNilPtr("test.go", "", c.src); w != "" {
			t.Fatalf("%s: guarded range still warned: %s", c.name, w)
		}
	}
}

func TestIssue1677ParenthesizedChainAllLeaves(t *testing.T) {
	cases := []struct{ name, src string }{
		{"parenthesized nested AND", `package main

type P struct{ A, B []int }

func f(p *P) {
	if p != nil && (p.A != nil && p.B != nil) {
		for range *p.A {
		}
	}
}`},
		{"parenthesized single guard", `package main

type T struct{}

func f(p *T) {
	if (p != nil) {
		for range *p {
		}
	}
}`},
		{"parenthesized nested OR early-return", `package main

type T struct{}

func f(a, b *T) {
	if (a == nil || b == nil) {
		return
	}
	for range *b {
	}
}`},
	}
	for _, c := range cases {
		if w := checkRangeNilPtr("test.go", "", c.src); w != "" {
			t.Fatalf("%s: guarded range still warned: %s", c.name, w)
		}
	}
}

func TestIssue1677NoEmptyGuardRecords(t *testing.T) {
	fd := rnpParseFunc(t, `func f(a, b *T) {
	if a != nil && b == nil {
		for range *a {
		}
	}
}`)
	g := rnpCollectNilGuards(fd.Body)
	if _, ok := g[""]; ok {
		t.Fatal("empty-name guard record leaked into the table")
	}

	if _, ok := g["b"]; ok {
		t.Fatal("b == nil leaf under AND must not be a then-guard")
	}
	if len(g["a"]) == 0 {
		t.Fatal("a != nil leaf must be collected")
	}
}

// ---- from zz_issue3850_test.go ----

func TestIssue3850_AuditFiresOnceThenLatches(t *testing.T) {
	e := &workflowEngine{
		steps: map[string]WorkflowStep{
			"gen": {ID: "gen", Mode: "block", OnCommands: []string{"go generate*"}, ArtifactGlob: "gen.txt"},
		},
		order:     []string{"gen"},
		loaded:    true,
		startedAt: time.Now(),
	}

	first := e.outstandingMessageOnce()
	if first == "" || !strings.Contains(first, "gen") {
		t.Fatalf("first call should fire the audit naming step gen, got %q", first)
	}
	if !e.auditFired {
		t.Fatal("latch should be armed after first fire")
	}

	if second := e.outstandingMessageOnce(); second != "" {
		t.Fatalf("latched engine must not re-fire, got %q", second)
	}
}

func TestIssue3850_EmptySpecNeverFires(t *testing.T) {
	e := &workflowEngine{steps: map[string]WorkflowStep{}, order: nil, loaded: true, startedAt: time.Now()}
	if m := e.outstandingMessageOnce(); m != "" {
		t.Fatalf("empty spec must stay inert, got %q", m)
	}
	if e.auditFired {
		t.Fatal("latch must not arm on inert engine")
	}

	e2 := &workflowEngine{
		steps: map[string]WorkflowStep{
			"gen": {ID: "gen", Mode: "block", OnCommands: []string{"go generate*"}, ArtifactGlob: "gen.txt"},
		},
		order:     []string{"gen"},
		loaded:    true,
		startedAt: time.Now(),
	}
	e2.completed.Store("gen", struct{}{})
	if m := e2.outstandingMessageOnce(); m != "" {
		t.Fatalf("grounded step must not fire audit, got %q", m)
	}
	if e2.auditFired {
		t.Fatal("latch must not arm when nothing is outstanding")
	}
}

// ---- from zz_issue4201_test.go ----

func TestRunStreamTextWithZeroOutputTokensNotEmpty(t *testing.T) {
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{{
			{Type: provider.StreamEventText, Text: "Here is your answer."},
			{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 0}},
		}},
	}
	a := NewAgent(mp, tool.NewRegistry(), "", 5)
	defer a.Close()

	var texts []string
	err := a.RunStream(context.Background(), "say hi", func(event provider.StreamEvent) {
		if event.Type == provider.StreamEventSystem || event.Type == provider.StreamEventText {
			texts = append(texts, event.Text)
		}
	})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	if got := mp.streamCallCount(); got != 1 {
		t.Fatalf("expected exactly 1 stream call (no retry nudge), got %d", got)
	}
	joined := strings.Join(texts, "\n")
	if strings.Contains(joined, "previous response was empty") {
		t.Fatalf("normal text misread as empty response, nudge injected: %q", joined)
	}
	if !strings.Contains(joined, "Here is your answer.") {
		t.Fatalf("streamed text missing from output: %q", joined)
	}
}

func TestRunStreamGenuinelyEmptyStillRetried(t *testing.T) {
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			{{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 0}}},
			{{Type: provider.StreamEventText, Text: "recovered"},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 5}}},
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), "", 5)
	defer a.Close()

	err := a.RunStream(context.Background(), "say hi", func(event provider.StreamEvent) {})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	if got := mp.streamCallCount(); got != 2 {
		t.Fatalf("expected 2 stream calls (empty retry then recovery), got %d", got)
	}
}

// ---- from zz_issue4232_test.go ----

func TestRunStreamWatchdogCancelReportedAsFailure(t *testing.T) {
	watchdogErr := fmt.Errorf("stream idle-timeout: %w", context.Canceled)
	mp := &mockProvider{streamErr: watchdogErr}
	a := NewAgent(mp, tool.NewRegistry(), "", 5)
	defer a.Close()

	var gotErrEvent bool
	err := a.RunStream(context.Background(), "do something", func(event provider.StreamEvent) {
		if event.Type == provider.StreamEventError {
			gotErrEvent = true
			if event.Error == nil {
				t.Errorf("StreamEventError carried nil error; aborted run must surface a real error")
			}
		}
	})
	if err == nil {
		t.Fatalf("RunStream() = nil error; watchdog-cancelled stream must be reported as failure")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunStream() error = %v; want context.Canceled in chain", err)
	}
	if !gotErrEvent {
		t.Fatalf("no StreamEventError emitted for aborted stream")
	}
}

func TestRunStreamAllZeroUsageEmptyStillRetried(t *testing.T) {
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			{{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 0, OutputTokens: 0}}},
			{{Type: provider.StreamEventText, Text: "recovered"},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 0, OutputTokens: 4}}},
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), "", 5)
	defer a.Close()

	var texts []string
	err := a.RunStream(context.Background(), "say hi", func(event provider.StreamEvent) {
		if event.Type == provider.StreamEventText {
			texts = append(texts, event.Text)
		}
	})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	if got := mp.streamCallCount(); got != 2 {
		t.Fatalf("expected 2 stream calls (empty retry then recovery), got %d", got)
	}
	if !strings.Contains(strings.Join(texts, "\n"), "recovered") {
		t.Fatalf("recovery text missing from output: %v", texts)
	}
}

func TestRunStreamAllZeroUsageThreeEmptiesAbort(t *testing.T) {
	empty := []provider.StreamEvent{{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 0, OutputTokens: 0}}}
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{empty, empty, empty},
	}
	a := NewAgent(mp, tool.NewRegistry(), "", 5)
	defer a.Close()

	err := a.RunStream(context.Background(), "say hi", func(event provider.StreamEvent) {})
	if err == nil {
		t.Fatalf("RunStream() = nil; 3 consecutive empty responses on all-zero-usage gateway must abort, not silently succeed")
	}
	if !strings.Contains(err.Error(), "consecutive empty") {
		t.Fatalf("RunStream() error = %v; want consecutive-empty abort message", err)
	}
}

// ---- from zz_issue633_test.go ----

type discardCM struct {
	*ctxpkg.Manager
	threshold int
	tokens    int
}

func (d *discardCM) ApplyCompactResult(s ctxpkg.CompactSnapshot, r ctxpkg.CompactResult) (bool, int) {
	return false, d.tokens
}

func (d *discardCM) AutoCompactThreshold() int { return d.threshold }
func (d *discardCM) TokenCount() int           { return d.tokens }
func (d *discardCM) Messages() []provider.Message {
	return nil
}

func TestIssue633_LiveShrunkDiscardStillRefundsCooldown(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)
	dm := &discardCM{Manager: base, threshold: 100, tokens: 500}
	a.SetContextManager(dm)

	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		startTok: 500,
		snapshot: ctxpkg.CompactSnapshot{OrigLen: 3, Messages: make([]provider.Message, 3)},
		result:   ctxpkg.CompactResult{Changed: true, Messages: []provider.Message{{Role: "system"}}},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (apply rejected)")
	}
	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if !cd.IsZero() {
		t.Fatalf("live-shrunk discard must refund cooldown (#612), remaining=%s", time.Until(cd).Round(time.Second))
	}
}

func TestIssue633_NoChangeDiscardKeepsCooldown(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)
	dm := &discardCM{Manager: base, threshold: 100, tokens: 500}
	a.SetContextManager(dm)

	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		snapshot: ctxpkg.CompactSnapshot{},
		result:   ctxpkg.CompactResult{Changed: false},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (Changed=false)")
	}
	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if cd.IsZero() || !cd.Equal(future) {
		t.Fatalf("no-change discard must keep cooldown (#633), got %v want %v", cd, future)
	}
}

func TestIssue633_EmptyResultDiscardKeepsCooldown(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)
	dm := &discardCM{Manager: base, threshold: 100, tokens: 500}
	a.SetContextManager(dm)

	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		snapshot: ctxpkg.CompactSnapshot{OrigLen: 3, Messages: make([]provider.Message, 3)},
		result:   ctxpkg.CompactResult{Changed: true, Messages: nil},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (empty result)")
	}
	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if cd.IsZero() || !cd.Equal(future) {
		t.Fatalf("empty-result discard must keep cooldown (#633), got %v want %v", cd, future)
	}
}

// ---- from zz_mailbox_notify_test.go ----

func newMailboxTestAgent(t *testing.T) *Agent {
	t.Helper()
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{
				Role:    "assistant",
				Content: []provider.ContentBlock{{Type: "text", Text: "ok"}},
			},
			Usage: provider.TokenUsage{InputTokens: 5, OutputTokens: 1},
		},
	}
	ag := NewAgent(mp, tool.NewRegistry(), "system", 5)
	if ag == nil {
		t.Fatal("NewAgent returned nil")
	}
	return ag
}

func mailboxUserTexts(ag *Agent) []string {
	var out []string
	for _, m := range ag.contextManager.Messages() {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "Message(s) arrived") {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

func TestMailboxNotifyNoFeedNoop(t *testing.T) {
	ag := newMailboxTestAgent(t)
	if ag.injectMailboxMessages() {
		t.Fatal("no feed installed: must be a no-op")
	}
}

func TestMailboxNotifyEmptyFeedNoop(t *testing.T) {
	ag := newMailboxTestAgent(t)
	ag.SetMailboxFeed(func() []subagent.AgentMessage { return nil })
	if ag.injectMailboxMessages() {
		t.Fatal("empty drain must not inject")
	}
	if len(mailboxUserTexts(ag)) != 0 {
		t.Fatal("empty drain injected content")
	}
}

func TestMailboxNotifyInjectsPendingAsUserRole(t *testing.T) {
	ag := newMailboxTestAgent(t)
	ag.SetMailboxFeed(func() []subagent.AgentMessage {
		return []subagent.AgentMessage{
			{From: "main", Message: "pivot: use option B", Summary: "redirect"},
			{From: "reviewer", Message: "stop after the unit tests"},
		}
	})
	if !ag.injectMailboxMessages() {
		t.Fatal("pending mailbox messages must inject")
	}
	texts := mailboxUserTexts(ag)
	if len(texts) != 1 {
		t.Fatalf("want exactly one merged injection, got %d", len(texts))
	}
	txt := texts[0]
	for _, want := range []string{
		"from main", "redirect", "pivot: use option B",
		"from reviewer", "stop after the unit tests",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("injected block missing %q", want)
		}
	}

	// Consume-once: the channel drain has no baseline/dedup swallow, so a
	// later drain delivering new messages must inject again immediately.
	ag.SetMailboxFeed(func() []subagent.AgentMessage {
		return []subagent.AgentMessage{{From: "main", Message: "second batch"}}
	})
	if !ag.injectMailboxMessages() {
		t.Fatal("second drain must inject again (consume-once, no baseline swallow)")
	}
	if got := len(mailboxUserTexts(ag)); got != 2 {
		t.Fatalf("want 2 injections total, got %d", got)
	}
}

// TestConversationLoopDrainsMailboxEachIteration pins the loop wiring: the
// per-iteration injection block must drain the mailbox alongside the
// subagent-completions injection (same pattern as the #4515/#4516 pins).
func TestConversationLoopDrainsMailboxEachIteration(t *testing.T) {
	b, err := os.ReadFile("conversation_loop.go")
	if err != nil {
		t.Skip("source not readable in this environment")
	}
	s := string(b)
	compIdx := strings.Index(s, "a.injectSubagentCompletions()")
	mboxIdx := strings.Index(s, "a.injectMailboxMessages()")
	if compIdx < 0 || mboxIdx < 0 {
		t.Fatal("conversation loop lost an injection site (completions and/or mailbox)")
	}
	if mboxIdx < compIdx {
		t.Fatal("mailbox drain must run inside the per-iteration injection block")
	}
}

// ---- from zz_r414_userpromptfull_test.go ----

func TestR414_UserPromptFullUntruncated(t *testing.T) {
	long := strings.Repeat("x", 500) + " from now on always use pnpm"
	stats := newRunStats(long)

	if n := len(stats.UserPrompt); n == 0 || n > 220 {
		t.Fatalf("UserPrompt len=%d, want bounded ~200", n)
	}
	if !strings.HasPrefix(long, stats.UserPrompt[:100]) {
		t.Fatal("UserPrompt is not a prefix of the input")
	}
	if stats.UserPromptFull != long {
		t.Fatalf("UserPromptFull len=%d, want %d (full input)", len(stats.UserPromptFull), len(long))
	}
	if !strings.Contains(stats.UserPromptFull, "pnpm") {
		t.Fatal("UserPromptFull lost late-position content")
	}
	if strings.Contains(stats.UserPrompt, "pnpm") {
		t.Fatal("UserPrompt unexpectedly contains content past the truncation point")
	}
}

func TestR414_UserPromptFullNotSerialized(t *testing.T) {
	stats := newRunStats("never use tabs from now on" + strings.Repeat("y", 300))
	stats.UserPromptFull = "SECRET-TAIL-should-not-serialize"
	data, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "SECRET-TAIL") {
		t.Fatal("UserPromptFull leaked into JSON serialization")
	}
	if !strings.Contains(string(data), "UserPrompt") {
		t.Fatal("serialized form lost UserPrompt entirely (sanity)")
	}
}

func TestR414_NewRunStatsEmpty(t *testing.T) {
	stats := newRunStats("")
	if stats.UserPrompt != "" || stats.UserPromptFull != "" {
		t.Fatalf("empty input: UserPrompt=%q UserPromptFull=%q", stats.UserPrompt, stats.UserPromptFull)
	}
}

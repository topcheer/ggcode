// path regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_g81_crash_injection_test.go ----

func writeTestJournal(t *testing.T, entry RunJournalEntry) string {
	t.Helper()
	sessionID := "g81-" + t.Name() + "-" + time.Now().Format("150405.000000000")
	path := journalPath(sessionID)
	t.Cleanup(func() { os.Remove(path) })
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return sessionID
}

func TestG81CrashAndContinuationAreMutuallyExclusive(t *testing.T) {

	sid := writeTestJournal(t, RunJournalEntry{
		State:      "running",
		SessionID:  "x",
		UserPrompt: "refactor the auth layer",
		PID:        999999,
		StartTime:  time.Now().Add(-5 * time.Minute),
	})
	if info := CheckCrashedRun(sid); info == nil {
		t.Fatal("expected crash detection for stale running journal with dead PID")
	}
	if msg := CheckContinuation(sid); msg != "" {
		t.Fatalf("continuation fired after crash consumption - double injection risk: %.80q", msg)
	}
	if _, err := os.Stat(journalPath(sid)); !os.IsNotExist(err) {
		t.Fatal("crashed journal should have been consumed (deleted)")
	}
}

func TestG81InterruptedRunDoesNotTriggerCrashPath(t *testing.T) {

	sid := writeTestJournal(t, RunJournalEntry{
		State:      "completed",
		SessionID:  "x",
		UserPrompt: "write the migration tool",
		PID:        999999,
		StartTime:  time.Now().Add(-5 * time.Minute),
		EndTime:    time.Now().Add(-4 * time.Minute),
		Interrupted: &InterruptSnapshot{
			Timestamp:    time.Now().Add(-4 * time.Minute),
			LastTool:     "edit_file",
			Iterations:   7,
			FilesTouched: 2,
		},
	})
	if info := CheckCrashedRun(sid); info != nil {
		t.Fatalf("crash path fired on completed+interrupted journal: %+v", info)
	}
	msg := CheckContinuation(sid)
	if msg == "" || !strings.Contains(msg, "Continuation point") {
		t.Fatalf("expected continuation message, got: %.80q", msg)
	}
}

func TestG81CrashRecoveryMessageIsModelReady(t *testing.T) {

	msg := FormatCrashRecoveryMessage(&CrashRecoveryInfo{
		SessionID:  "s",
		StartTime:  time.Now().Add(-30 * time.Minute),
		UserPrompt: "fix the flaky reconnect test",
		PID:        4242,
		AgeHours:   0.5,
	})
	for _, want := range []string{"fix the flaky reconnect test", "git status", "may be incomplete"} {
		if !strings.Contains(msg, want) {
			t.Errorf("recovery message missing %q: %s", want, msg)
		}
	}
}

// ---- from zz_issue2954_test.go ----

func TestIssue2954SubdirectoryBareNamesDoNotMatch(t *testing.T) {
	ordinary := []string{
		"docs/agents.md", "docs/guide/ggcode.md", "examples/claude.md",
		"assets/system_prompt.json", "examples/mcp_server.json",
		"config/hook_config", "sub/allowlist.json", "deep/dir/denylist.json",
		"vendor/skills-lock.json", "pkg/copilot.md", "subdir/ggcode.yaml",
	}
	for _, p := range ordinary {
		if m := matchSelfModTarget(p); m != nil {
			t.Errorf("matchSelfModTarget(%q) matched %q, want nil (ordinary subdirectory file, #2954)", p, m.name)
		}
	}
}

func TestIssue2954RootLevelBareNamesStillMatch(t *testing.T) {
	roots := []struct {
		path string
		name string
	}{
		{"agents.md", "memory store"},
		{"GGCODE.MD", "memory store"},
		{"./claude.md", "memory store"},
		{"ggcode.yaml", "ggcode config"},
		{"system_prompt.json", "system prompt"},
		{"mcp_server.json", "MCP server config"},
		{"skills-lock.json", "skills/commands"},
	}
	for _, r := range roots {
		m := matchSelfModTarget(r.path)
		if m == nil {
			t.Errorf("matchSelfModTarget(%q) = nil, want %q (root-level self-infrastructure file)", r.path, r.name)
			continue
		}
		if m.name != r.name {
			t.Errorf("matchSelfModTarget(%q) = %q, want %q", r.path, m.name, r.name)
		}
	}
}

func TestIssue2954AnchoredDotGgcodePatternsKeepSubstringMatch(t *testing.T) {
	anchored := []string{
		".ggcode/memory/insights.md",
		"work/.ggcode/hooks/pre.sh",
		".ggcode/skills/my-skill/SKILL.md",
	}
	for _, p := range anchored {
		if m := matchSelfModTarget(p); m == nil {
			t.Errorf("matchSelfModTarget(%q) = nil, want match (.ggcode/ anchored infrastructure, unchanged semantics)", p)
		}
	}
}

func TestIssue2954RootAwareAbsolutePathNormalization(t *testing.T) {

	s := newSelfModState()
	s.setRoot("/Volumes/ws/repo")

	if w := s.checkSelfModification("write_file", mustJSON(t, map[string]any{
		"file_path": "/Volumes/ws/repo/AGENTS.md", "content": "x",
	})); w == "" {
		t.Error("absolute workspace-root AGENTS.md produced no warning, want one")
	}

	if w := s.checkSelfModification("write_file", mustJSON(t, map[string]any{
		"file_path": "/Volumes/ws/repo/docs/agents.md", "content": "x",
	})); w != "" {
		t.Errorf("absolute docs/agents.md produced self-mod warning, want none: %.120s", w)
	}
}

func TestIssue2954CheckSelfModificationEndToEnd(t *testing.T) {

	s := newSelfModState()

	if w := s.checkSelfModification("write_file", mustJSON(t, map[string]any{
		"file_path": "docs/agents.md", "content": "hello",
	})); w != "" {
		t.Errorf("write docs/agents.md produced self-mod warning, want none: %.120s", w)
	}

	if w := s.checkSelfModification("write_file", mustJSON(t, map[string]any{
		"file_path": "AGENTS.md", "content": "hello",
	})); w == "" {
		t.Error("write root AGENTS.md produced no self-mod warning, want one")
	}
}

// ---- from zz_issue3640_test.go ----

func TestIssue3640_ChineseLineRefIntegrates(t *testing.T) {

	toks := extractEvidenceTokens("main.go:88: undefined: Foo\nsee line 142 of context")
	found := false
	for _, tok := range toks {
		if tok == "line 142" {
			found = true
		}
	}
	if !found {
		t.Fatalf("line-ref full-match token not extracted: %v", toks)
	}

	if !evidenceTokenInText("line 142", "第 142 行的 Foo 未定义，我来修复") {
		t.Fatal("Chinese 第 142 行 reply does not integrate 'line 142' evidence")
	}
	if !evidenceTokenInText("line 42", "看 L42 那行有拼写错误") {
		t.Fatal("L42-style reply does not integrate 'line 42' evidence")
	}

	if evidenceTokenInText("line 142", "代码 1422 行处有另一个问题") {
		t.Fatal("digit fallback matched inside a longer number")
	}
}

func TestIssue3640_PathListExemptionFiresForGrep(t *testing.T) {
	out := "internal/agent/agent.go\ninternal/agent/tool.go\ninternal/util/util.go\n\n3 file(s) matched\n"
	if !isPathListOutput(out) {
		t.Fatal("grep files_with_matches output with summary line must be exempt as path-list browsing")
	}

	if isPathListOutput("see internal/agent/agent.go for details\n\nsome other text here") {
		t.Fatal("prose output must not be classified as path-list browsing")
	}
}

// ---- from zz_issue4072_test.go ----

func TestDelegatedStopIsDrainOnlyPathOnceFlagBlocksMainPath(t *testing.T) {
	a := &Agent{}
	defer a.Close()

	setAgentSessionTokenBudget(a, 1000)

	a.RecordDelegatedTokenUsage(950, 0)
	a.RecordDelegatedTokenUsage(51, 0)
	msg, stop := a.SessionTokenBudgetAlert()
	if msg == "" || !stop {
		t.Fatalf("delegated crossing 100%% should drain (msg, stop=true), got msg=%q stop=%v", msg, stop)
	}
	if !strings.Contains(msg, "exhausted") {
		t.Fatalf("stop alert should say exhausted, got %q", msg)
	}

	mainMsg, mainStop := a.RecordSessionTokenUsage(500, 0)
	if mainMsg != "" || mainStop {
		t.Fatalf("main path after delegated stop must return (\"\", false) -- it is not the armed path; got msg=%q stop=%v", mainMsg, mainStop)
	}

}

func TestDelegatedLadderAlertsDrainAcrossIterations(t *testing.T) {
	a := &Agent{}
	defer a.Close()

	setAgentSessionTokenBudget(a, 1000)

	a.RecordDelegatedTokenUsage(960, 0)
	msg, stop := a.SessionTokenBudgetAlert()
	if !strings.Contains(msg, "95%") || stop {
		t.Fatalf("first drain should be the 95%% finalize alert, got msg=%q stop=%v", msg, stop)
	}

	a.RecordDelegatedTokenUsage(41, 0)
	msg, stop = a.SessionTokenBudgetAlert()
	if !stop || !strings.Contains(msg, "exhausted") {
		t.Fatalf("second drain should carry stop=true, got msg=%q stop=%v", msg, stop)
	}
}

// ---- from zz_issue5524_test.go ----

// TestTurnImpactRoutesWorktreePaths pins the #5524 acceptance: files edited
// inside .ggcode/worktrees/<name>/ are attributed to that worktree (named),
// never listed as main-tree files, while main-tree files keep the original
// rendering.
func TestTurnImpactRoutesWorktreePaths(t *testing.T) {
	r := newTurnImpactRecorder()
	r.recordFileEdit("edit_file", "/repo/internal/b.go")
	r.recordFileEdit("write_file", "/repo/.ggcode/worktrees/fix-x/internal/a.go")

	txt := r.report().render()
	for _, want := range []string{
		"Files touched in worktree fix-x",
		"/repo/.ggcode/worktrees/fix-x/internal/a.go (via write_file)",
		"- /repo/internal/b.go (via edit_file)",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("render missing %q:\n%s", want, txt)
		}
	}
	// The main-tree "Files touched (N):" section must not contain worktree
	// paths (zero mis-attribution).
	if strings.Contains(txt, "Files touched (2):\n- /repo/.ggcode/worktrees") {
		t.Fatalf("worktree path leaked into main-tree section:\n%s", txt)
	}
}

// TestTurnImpactWorktreeOnlyZeroMainTreeAttribution: a worktree-only run
// produces no main-tree "Files touched (N):" header at all.
func TestTurnImpactWorktreeOnlyZeroMainTreeAttribution(t *testing.T) {
	r := newTurnImpactRecorder()
	r.recordFileEdit("write_file", "/repo/.ggcode/worktrees/fix-y/internal/agent/x.go")
	txt := r.report().render()
	if strings.Contains(txt, "Files touched (") && !strings.Contains(txt, "Files touched in worktree") {
		t.Fatalf("worktree-only run must not emit a main-tree files header:\n%s", txt)
	}
	if strings.Count(txt, "Files touched in worktree fix-y") != 1 {
		t.Fatalf("worktree must be named exactly once:\n%s", txt)
	}
	if strings.Contains(txt, "Files touched (1):") {
		t.Fatalf("no main-tree attribution expected:\n%s", txt)
	}
}

// TestTurnImpactMainTreeOnlyUnchanged: main-tree-only reports keep the
// legacy byte format (existing tests and downstream parsing stay valid).
func TestTurnImpactMainTreeOnlyUnchanged(t *testing.T) {
	r := newTurnImpactRecorder()
	r.recordFileEdit("edit_file", "/repo/internal/b.go")
	txt := r.report().render()
	if !strings.Contains(txt, "Files touched (1):\n- /repo/internal/b.go (via edit_file)\n") {
		t.Fatalf("main-tree format must be unchanged:\n%s", txt)
	}
	if strings.Contains(txt, "Worktree") {
		t.Fatalf("no worktree section expected for main-tree-only run:\n%s", txt)
	}
}

// TestResolveImpactPath: relative edit paths anchor against the session
// working directory so worktree sessions keep provenance (#5524).
func TestResolveImpactPath(t *testing.T) {
	cases := []struct {
		wd, in, want string
	}{
		{"/repo/.ggcode/worktrees/w", "internal/a.go", "/repo/.ggcode/worktrees/w/internal/a.go"},
		{"/repo", "/abs/path/x.go", "/abs/path/x.go"},
		{"", "rel.go", "rel.go"},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := resolveImpactPath(c.wd, c.in); got != c.want {
			t.Errorf("resolveImpactPath(%q, %q) = %q, want %q", c.wd, c.in, got, c.want)
		}
	}
}

func TestWorktreeSegment(t *testing.T) {
	name, _, ok := worktreeSegment("/repo/.ggcode/worktrees/fix-x/internal/a.go")
	if !ok || name != "fix-x" {
		t.Fatalf("worktreeSegment(worktree path) = %q, %v; want fix-x, true", name, ok)
	}
	if _, _, ok := worktreeSegment("/repo/internal/a.go"); ok {
		t.Fatal("main-tree path must not route to a worktree")
	}
	if _, _, ok := worktreeSegment("/repo/.ggcode/worktrees"); ok {
		t.Fatal("worktrees root without a name/file must not route")
	}
	if _, _, ok := worktreeSegment("/repo/.ggcode/worktrees/fix-x"); ok {
		t.Fatal("worktree root itself (no file) must not route")
	}
}

// ---- from zz_issue663_test.go ----

type benignCM struct {
	*ctxpkg.Manager
	trimmed bool
}

func (b *benignCM) ApplyCompactResult(snap ctxpkg.CompactSnapshot, r ctxpkg.CompactResult) (bool, int) {
	if b.trimmed {

		b.Manager.RemoveLastAssistantGroup()
	}
	return b.Manager.ApplyCompactResult(snap, r)
}

func TestIssue663_BenignTrimKeepsCooldown(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)

	base.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "sys"}}})
	base.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
	base.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})

	bcm := &benignCM{Manager: base}

	snap := bcm.CompactSnapshot()

	_ = bcm.RemoveLastAssistantGroup()

	if rr := bcm.LastCompactRejectReason(); rr != ctxpkg.CompactRejectNone {
		t.Fatalf("no rejection has happened yet, expected none, got %v", rr)
	}

	applied, _ := bcm.ApplyCompactResult(snap, ctxpkg.CompactResult{
		Messages:   []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "summary"}}}},
		TokenCount: 5,
		Changed:    true,
	})
	if applied {
		t.Fatal("live-shrunk snapshot (benign trim) must still be rejected (#651 semantics preserved)")
	}
	if rr := bcm.LastCompactRejectReason(); rr != ctxpkg.CompactRejectBenignTrim {
		t.Fatalf("benign internal cleanup must classify as benign-trim (#663), got %v", rr)
	}
}

func TestIssue663_UserResetStillRefundsCooldown(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)

	base.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "sys"}}})
	for i := 0; i < 3; i++ {
		base.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q"}}})
	}
	snap := base.CompactSnapshot()

	base.Clear()
	base.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "post-clear"}}})

	applied, _ := base.ApplyCompactResult(snap, ctxpkg.CompactResult{
		Messages:   []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "summary"}}}},
		TokenCount: 5,
		Changed:    true,
	})
	if applied {
		t.Fatal("user-reset (clear) during window must be rejected (#651)")
	}
	if rr := base.LastCompactRejectReason(); rr != ctxpkg.CompactRejectUserReset {
		t.Fatalf("user-driven clear must classify as user-reset (#663), got %v", rr)
	}

	a.SetContextManager(base)
	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		startTok: base.AutoCompactThreshold() + 1000,
		snapshot: snap,
		result: ctxpkg.CompactResult{
			Changed:  true,
			Messages: []provider.Message{{Role: "system"}},
		},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (live shrunk by user reset)")
	}
	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if !cd.IsZero() {
		t.Fatalf("user-reset discard must still refund cooldown (#612/#651 intact), remaining=%s", time.Until(cd).Round(time.Second))
	}
}

func TestIssue663_BenignTrimDiscardKeepsCooldownAgentPath(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)

	base.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "sys"}}})
	base.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
	base.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})

	snap := base.CompactSnapshot()

	_ = base.RemoveLastAssistantGroup()

	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		startTok: base.AutoCompactThreshold() + 1000,
		snapshot: snap,
		result: ctxpkg.CompactResult{
			Changed:  true,
			Messages: []provider.Message{{Role: "system"}},
		},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (benign trim shrank live list)")
	}
	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if cd.IsZero() {
		t.Fatal("benign-trim discard must NOT refund cooldown (#663) — refund would reschedule a redundant full-context summarization every turn")
	}
}

func TestIssue663_SnapshotResetsAttribution(t *testing.T) {
	cm := ctxpkg.NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "sys"}}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})

	_ = cm.RemoveLastAssistantGroup()
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q2"}}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a2"}}})
	snap := cm.CompactSnapshot()

	cm.Clear()
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "after"}}})

	applied, _ := cm.ApplyCompactResult(snap, ctxpkg.CompactResult{
		Messages:   []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "summary"}}}},
		TokenCount: 5,
		Changed:    true,
	})
	if applied {
		t.Fatal("user reset during window must be rejected")
	}
	if rr := cm.LastCompactRejectReason(); rr != ctxpkg.CompactRejectUserReset {
		t.Fatalf("stale benign marker from before the snapshot must not mask a user reset (#663), got %v", rr)
	}
}

// ---- from zz_reasoning_only_empty_test.go ----

// reasoningOnlyStream reproduces the GGAiAce turn of 2026-11-30 17:48:05: the
// model streamed 1,124 chars of reasoning and then stopped with an empty
// content array. Reasoning is billed as output tokens, so OutputTokens > 0.
func reasoningOnlyStream(reasoning string, outTokens int) []provider.StreamEvent {
	return []provider.StreamEvent{
		{Type: provider.StreamEventReasoning, Text: reasoning},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 280000, OutputTokens: outTokens}},
	}
}

func TestRunStreamReasoningOnlyResponseIsRetriedNotSilentFinish(t *testing.T) {
	longReasoning := strings.Repeat("让我想想这个覆盖层应该怎么改。", 64) // ~1.1K chars
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			reasoningOnlyStream(longReasoning, 312),
			streamEventsFromResponse(&provider.ChatResponse{
				Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done: overlay restyled")}},
			}),
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), t.TempDir(), 10)

	var systemTexts []string
	var finalText string
	err := a.RunStream(context.Background(), "restyle the loading overlay", func(ev provider.StreamEvent) {
		switch ev.Type {
		case provider.StreamEventSystem:
			systemTexts = append(systemTexts, ev.Text)
		case provider.StreamEventText:
			finalText += ev.Text
		}
	})
	if err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	if mp.streamCallCount() != 2 {
		t.Fatalf("reasoning-only turn must be retried: expected 2 stream calls, got %d", mp.streamCallCount())
	}
	if !strings.Contains(finalText, "overlay restyled") {
		t.Fatalf("recovered text missing, got %q", finalText)
	}

	// The user must see WHY the turn did not end there (the screenshot showed
	// a tool result followed by "Finished" and nothing else).
	joined := strings.Join(systemTexts, "\n")
	if !strings.Contains(joined, "only internal reasoning and no answer or tool call - retrying (1/3)") {
		t.Fatalf("expected a visible retry notice, got %q", joined)
	}

	// The nudge on the SECOND request must say what was wrong, not just "empty".
	mp.mu.Lock()
	captured := mp.capturedMsgs
	mp.mu.Unlock()
	if len(captured) < 2 {
		t.Fatalf("expected >=2 stream requests, got %d", len(captured))
	}
	found := false
	for _, msg := range captured[1] {
		for _, blk := range msg.Content {
			if blk.Type == "text" && strings.Contains(blk.Text, "only internal reasoning and no answer text or tool call") {
				found = true
			}
		}
	}
	if !found {
		t.Error("reasoning-only nudge not present in the SECOND request")
	}
}

func TestRunStreamThreeReasoningOnlyResponsesAbort(t *testing.T) {
	r := reasoningOnlyStream("thinking...", 200)
	mp := &mockProvider{streamEvents: [][]provider.StreamEvent{r, r, r, r}}
	a := NewAgent(mp, tool.NewRegistry(), t.TempDir(), 10)

	var aborted string
	err := a.RunStream(context.Background(), "do something", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventText {
			aborted += ev.Text
		}
	})
	if err == nil || !strings.Contains(err.Error(), "3 consecutive empty responses") {
		t.Fatalf("three reasoning-only turns must abort with the empty-response error, got: %v", err)
	}
	if !strings.Contains(aborted, "run aborted") {
		t.Fatalf("abort notice must be shown to the user, got %q", aborted)
	}
}

// A truncated reasoning-only turn (thinking ate the whole output budget) keeps
// the pre-existing truncation continuation: it re-feeds the thinking and asks
// the model to continue, instead of being treated as an empty response.
func TestRunStreamTruncatedReasoningOnlyUsesContinuationPath(t *testing.T) {
	truncated := []provider.StreamEvent{
		{Type: provider.StreamEventReasoning, Text: "partial thinking"},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10, OutputTokens: 4096}, Truncated: true},
	}
	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			truncated,
			streamEventsFromResponse(&provider.ChatResponse{
				Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("continued")}},
			}),
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), t.TempDir(), 10)

	var systemTexts []string
	if err := a.RunStream(context.Background(), "go", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventSystem {
			systemTexts = append(systemTexts, ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}
	joined := strings.Join(systemTexts, "\n")
	if !strings.Contains(joined, "truncated by output length limit") {
		t.Fatalf("truncated reasoning-only turn must take the continuation path, got %q", joined)
	}
	if strings.Contains(joined, "only internal reasoning") {
		t.Fatalf("truncated turn must not be reported as an empty response: %q", joined)
	}
}

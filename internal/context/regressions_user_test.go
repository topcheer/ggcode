// user regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package context

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue3675_user_source_test.go ----

func Test3675UserConstraintSourceFiltersRoles(t *testing.T) {
	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "don't modify the existing tests"}}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "we must not touch internal/config"}}},
		{Role: "tool", Content: []provider.ContentBlock{{Type: "text", Text: "// never call this without a lock"}}},
	}
	src := userConstraintSource(msgs)
	if !strings.Contains(src, "don't modify the existing tests") {
		t.Fatalf("user constraint missing from source: %q", src)
	}
	if strings.Contains(src, "internal/config") || strings.Contains(src, "without a lock") {
		t.Fatalf("assistant/tool text leaked into user source: %q", src)
	}
}

func Test3675AssistantReasoningNotCrownedBinding(t *testing.T) {
	payload := "=== CONVERSATION LOG ===\n[user] please add the feature\n[assistant] we must not touch internal/config - scope is UI only\n[user] don't modify the existing tests\n"
	userSrc := userConstraintSource([]provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "please add the feature\ndon't modify the existing tests"}}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "we must not touch internal/config - scope is UI only"}}},
	})
	summary := "## Task\nAdd feature.\n## Done\nAdded."
	out := applyFactRetention(summary, payload, userSrc)
	if !strings.Contains(out, "don't modify the existing tests") {
		t.Fatalf("user constraint not re-attached:\n%s", out)
	}
	if strings.Contains(out, "must not touch internal/config") {
		t.Fatalf("assistant self-talk crowned as binding constraint (#3675 regression):\n%s", out)
	}
}

func Test3675ToolEchoNotCrownedBinding(t *testing.T) {
	payload := "[tool] compile error: package must be imported as package y\n[user] keep it simple\n"
	userSrc := userConstraintSource([]provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "keep it simple"}}},
		{Role: "tool", Content: []provider.ContentBlock{{Type: "text", Text: "compile error: package must be imported as package y"}}},
	})
	out := applyFactRetention("## Task\nDone.", payload, userSrc)
	if strings.Contains(out, "imported as package y") {
		t.Fatalf("tool echo crowned as binding constraint:\n%s", out)
	}
}

// ---- from zz_issue3745_test.go ----

func TestIssue3745_EmptyUserTextDoesNotTruncate(t *testing.T) {
	m := NewManager(100000)
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "image", ImageMIME: "image/png", ImageData: "cHJvYmU="},
	}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "the reply that must survive"},
	}})
	before := len(m.Messages())
	if got := m.RemoveLastAssistantGroup(); got != "" {
		t.Fatalf("image-only input must return empty, got %q", got)
	}
	if len(m.Messages()) != before {
		t.Fatal("no recoverable user text => assistant reply must NOT be deleted")
	}
}

func TestIssue3745_CarrierSkippedInUserScan(t *testing.T) {
	m := NewManager(100000)
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "text", Text: "list the files"},
	}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "tool_use", ToolID: "t1", ToolName: "list_directory"},
	}})
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		provider.ToolResultBlock("t1", "file a\nfile b", false),
	}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "here are the files"},
	}})

	got := m.RemoveLastAssistantGroup()
	if got != "list the files" {
		t.Fatalf("carrier must be skipped, expected the real prompt, got %q", got)
	}
	if len(m.Messages()) != 1 {
		t.Fatalf("expected history truncated to the prompt, got %d messages", len(m.Messages()))
	}
}

func TestIssue3745_NormalPathUnchanged(t *testing.T) {
	m := NewManager(100000)
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "text", Text: "hello"},
	}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "hi"},
	}})
	if got := m.RemoveLastAssistantGroup(); got != "hello" {
		t.Fatalf("normal regenerate must keep returning the prompt, got %q", got)
	}
	if len(m.Messages()) != 1 {
		t.Fatal("normal path must still truncate")
	}
}

// ---- from zz_issue4188_test.go ----

func TestRemoveLastUserMessage(t *testing.T) {
	t.Run("removes trailing real user message", func(t *testing.T) {
		m := NewManager(128000)
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
		m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q2-with-image"}}})
		if !m.RemoveLastUserMessage() {
			t.Fatal("expected removal of trailing user message")
		}
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q2-textonly"}}})
		var userCount int
		for _, msg := range m.Messages() {
			if msg.Role == "user" {
				userCount++
			}
		}
		if userCount != 2 {
			t.Fatalf("user messages = %d, want 2 (q1 + projection)", userCount)
		}
	})

	t.Run("skips tool_result carriers", func(t *testing.T) {
		m := NewManager(128000)
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
		m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			{Type: "tool_result", ToolID: "t1"},
		}})
		if !m.RemoveLastUserMessage() {
			t.Fatal("carrier must be skipped, real user q1 still removable")
		}
		var userCount int
		for _, msg := range m.Messages() {
			if msg.Role == "user" {
				userCount++
			}
		}
		if userCount != 1 {
			t.Fatalf("remaining user messages = %d, want 1 (the carrier)", userCount)
		}
	})

	t.Run("no real user message is a no-op false", func(t *testing.T) {
		m := NewManager(128000)
		m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})
		if m.RemoveLastUserMessage() {
			t.Fatal("no user message present, must return false")
		}
	})
}

// ---- from zz_issue535_test.go ----

func TestIssue535_ReconcilePreservesUserBlocksInLateResultMessage(t *testing.T) {
	cm := NewManager(100000)

	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "tool_use", ToolID: "call_A", ToolName: "bash"},
	}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "still working"},
	}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "tool_result", ToolID: "call_A", Output: "late result"},
		{Type: "text", Text: "IMPORTANT user note"},
		{Type: "image", ImageMIME: "image/png", ImageData: "aGVsbG8="},
	}})

	if !cm.ReconcileToolCalls() {
		t.Fatal("expected ReconcileToolCalls to report changes")
	}

	msgs := cm.Messages()
	var userText, userImage, lateResult bool
	for _, msg := range msgs {
		for _, b := range msg.Content {
			if b.Text == "IMPORTANT user note" {
				userText = true
			}
			if b.Type == "image" && b.ImageData == "aGVsbG8=" {
				userImage = true
			}
			if b.Type == "tool_result" && b.ToolID == "call_A" {
				lateResult = true
			}
		}
	}
	if !userText {
		t.Error("user text block was lost by ReconcileToolCalls (Bug C)")
	}
	if !userImage {
		t.Error("user image block was lost by ReconcileToolCalls (Bug C)")
	}
	if !lateResult {
		t.Error("late tool_result should still be present (relocated)")
	}

	for i, msg := range msgs {
		if msg.Role == "assistant" && len(msg.Content) > 0 && msg.Content[0].Text == "still working" {
			for _, prev := range msgs[:i] {
				for _, b := range prev.Content {
					if b.Type == "tool_result" && b.ToolID == "call_A" {
						return
					}
				}
			}
			t.Error("relocated tool_result not placed before next assistant message")
		}
	}
}

func TestIssue535_ReconcileDropsPureToolResultMessage(t *testing.T) {
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "tool_use", ToolID: "call_1", ToolName: "bash"},
	}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "boundary"},
	}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "tool_result", ToolID: "call_1", Output: "out"},
	}})

	if !cm.ReconcileToolCalls() {
		t.Fatal("expected ReconcileToolCalls to report changes")
	}

	msgs := cm.Messages()
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages after reconcile, got %d: %+v", len(msgs), msgs)
	}
	count := 0
	for _, msg := range msgs {
		for _, b := range msg.Content {
			if b.Type == "tool_result" && b.ToolID == "call_1" {
				count++
			}
		}
	}
	if count != 1 {
		t.Errorf("expected exactly 1 relocated tool_result, got %d", count)
	}
}

func TestIssue535_TokenizerCyrillicNotPricedAsCJK(t *testing.T) {
	cyr := strings.Repeat("д", 1000)
	if got := EstimateTokens(cyr); got != 401 {
		t.Errorf("EstimateTokens(1000 Cyrillic) = %d, want 401 (2.5 chars/token)", got)
	}
	if got := EstimateTokens(cyr); float64(got) > 500 {
		t.Errorf("Cyrillic estimate %d exceeds 0.5 token/char floor", got)
	}
	if got := EstimateTokens(cyr); got >= 1000 {
		t.Errorf("Cyrillic still priced as CJK: got %d, want << 1000", got)
	}
}

func TestIssue535_TokenizerLatinExtendedTier(t *testing.T) {
	acc := strings.Repeat("é", 200)
	if got := EstimateTokens(acc); got != 67 {
		t.Errorf("EstimateTokens(200 Latin-ext) = %d, want 67 (3.0 chars/token)", got)
	}
	fr := strings.Repeat("a", 800) + strings.Repeat("é", 200)
	if got := EstimateTokens(fr); got != 295 {
		t.Errorf("EstimateTokens(800 ASCII + 200 é) = %d, want 295", got)
	}
}

func TestIssue535_TokenizerGreekTier(t *testing.T) {
	el := strings.Repeat("α", 500)
	if got := EstimateTokens(el); got != 251 {
		t.Errorf("EstimateTokens(500 Greek) = %d, want 251 (2.0 chars/token)", got)
	}
}

func TestIssue535_TokenizerCJKSemanticsUnchanged(t *testing.T) {
	if got := EstimateTokens("你好"); got != 3 {
		t.Errorf("EstimateTokens(你好) = %d, want 3 (#515: 1 token/char + 1)", got)
	}
	if got := EstimateTokens("你好世界"); got != 5 {
		t.Errorf("EstimateTokens(你好世界) = %d, want 5", got)
	}
	if got := EstimateTokens("hello你好"); got != 4 {
		t.Errorf("EstimateTokens(hello你好) = %d, want 4", got)
	}
	if got := EstimateTokens("한글"); got != 3 {
		t.Errorf("EstimateTokens(한글) = %d, want 3", got)
	}
	if got := EstimateTokens("hello world"); got != 4 {
		t.Errorf("EstimateTokens(ascii) = %d, want 4", got)
	}
}

func TestIssue535_TokenizerEmojiKeepsConservativeTier(t *testing.T) {
	e := strings.Repeat("🙂", 50)
	if got := EstimateTokens(e); got != 51 {
		t.Errorf("EstimateTokens(50 emoji) = %d, want 51 (1.0 chars/token)", got)
	}
}

func TestIssue535_EstimateTokensCalibratedScriptTiers(t *testing.T) {
	c := NewTokenCalibrator()
	if got := EstimateTokensCalibrated(strings.Repeat("д", 1000), c); got != 401 {
		t.Errorf("EstimateTokensCalibrated(1000 Cyrillic) = %d, want 401", got)
	}
	if got := EstimateTokensCalibrated(strings.Repeat("a", 800), c); got != 229 {
		t.Errorf("EstimateTokensCalibrated(800 ascii) = %d, want 229", got)
	}
	if got := EstimateTokensCalibrated(strings.Repeat("д", 100), nil); got != 41 {
		t.Errorf("EstimateTokensCalibrated(nil cal) = %d, want 41", got)
	}
}

func TestIssue535_EstimateMessagesTokensReasoningSensitivity(t *testing.T) {
	plain := []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "answer"},
	}}}
	withReasoning := []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "text", Text: "answer"},
		{Type: "text", Text: "", ReasoningContent: strings.Repeat("think ", 1000)},
	}}}
	a, b := estimateMessagesTokens(plain), estimateMessagesTokens(withReasoning)
	if b <= a {
		t.Errorf("reasoning content invisible to estimateMessagesTokens: plain=%d withReasoning=%d", a, b)
	}
	if b-a < 1700 {
		t.Errorf("reasoning undercounted: delta=%d, want ≥1700 (6000 chars @3.5)", b-a)
	}
}

// ---- from zz_issue5807_test.go ----

// TestIssue5807IdenticalHeadRewriteIsNoop pins the cache-awareness substrate:
// a byte-identical UpdateFirstSystemMessage call must not bump version or
// nonTailMutSeq, while a real head change must bump both exactly once (a
// head rewrite invalidates the whole prefix after it).
func TestIssue5807IdenticalHeadRewriteIsNoop(t *testing.T) {
	m := NewManager(100000)
	m.UpdateFirstSystemMessage(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: "stable head", Cache: true}},
	})
	v1, s1 := m.version, m.nonTailMutSeq

	m.UpdateFirstSystemMessage(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: "stable head"}},
	})
	if m.version != v1 || m.nonTailMutSeq != s1 {
		t.Fatalf("byte-identical head rewrite must not bump version/seq: %d/%d -> %d/%d", v1, s1, m.version, m.nonTailMutSeq)
	}

	m.UpdateFirstSystemMessage(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: "changed head", Cache: true}},
	})
	if m.version != v1+1 || m.nonTailMutSeq != s1+1 {
		t.Fatalf("changed head must bump version+nonTailMutSeq exactly once: %d/%d -> %d/%d", v1, s1, m.version, m.nonTailMutSeq)
	}
}

// TestIssue5807VolatileTailRotationKeepsSingleBreakpoint pins the breakpoint
// rotation: exactly one live volatile cache flag (the newest turn's), older
// tails keep their bytes but lose the flag, and whitespace-only volatile
// text degrades to a plain Add.
func TestIssue5807VolatileTailRotationKeepsSingleBreakpoint(t *testing.T) {
	m := NewManager(100000)
	m.UpdateFirstSystemMessage(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: "head", Cache: true}},
	})

	turn := func(text, volatile string) {
		m.AppendUserTurnWithVolatileTail(provider.Message{Role: "user"},
			[]provider.ContentBlock{{Type: "text", Text: text}}, volatile)
	}
	turn("first", "ctx for first")
	turn("second", "ctx for second")

	msgs := m.Messages()
	if len(msgs) != 3 {
		t.Fatalf("want head + 2 turns, got %d messages", len(msgs))
	}
	flagged := 0
	for _, msg := range msgs {
		if msg.Role != "user" {
			continue
		}
		for i, b := range msg.Content {
			if b.Type == "text" && i > 0 && b.Cache {
				flagged++
			}
		}
	}
	if flagged != 1 {
		t.Fatalf("exactly one live volatile breakpoint expected, got %d", flagged)
	}
	last := msgs[2]
	if len(last.Content) != 2 || last.Content[1].Text != "ctx for second" || !last.Content[1].Cache {
		t.Fatalf("newest turn must carry its volatile tail with the live flag: %+v", last.Content)
	}
	if msgs[1].Content[1].Cache || msgs[1].Content[1].Text != "ctx for first" {
		t.Fatalf("older volatile tail must keep bytes but drop the flag: %+v", msgs[1].Content)
	}

	turn("third", "   ")
	msgs = m.Messages()
	if last := msgs[len(msgs)-1]; len(last.Content) != 1 {
		t.Fatalf("whitespace-only volatile text must not append a trailing block: %+v", last.Content)
	}
}

// TestIssue5807RemoveLastUserMessageDropsVolatileTail pins tail-safety: the
// retry-path removal takes the turn and its volatile tail together, leaving
// earlier turns frozen.
func TestIssue5807RemoveLastUserMessageDropsVolatileTail(t *testing.T) {
	m := NewManager(100000)
	m.UpdateFirstSystemMessage(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: "head", Cache: true}},
	})
	for _, text := range []string{"first", "second"} {
		m.AppendUserTurnWithVolatileTail(provider.Message{Role: "user"},
			[]provider.ContentBlock{{Type: "text", Text: text}}, "ctx for "+text)
	}

	if !m.RemoveLastUserMessage() {
		t.Fatal("expected the last user turn to be removed")
	}
	msgs := m.Messages()
	if len(msgs) != 2 {
		t.Fatalf("want head + 1 remaining turn, got %d messages", len(msgs))
	}
	if msgs[1].Content[1].Text != "ctx for first" {
		t.Fatalf("turn-1 volatile tail must be intact after tail removal: %+v", msgs[1].Content)
	}
}

// ---- from zz_issue702_test.go ----

func TestIssue702a_OrphanCleanupClassifiesAsBenignTrim(t *testing.T) {
	m := newTestManager(t)

	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}})
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "tool_result", ToolID: "orphan-1", Output: strings.Repeat("orphan output ", 30)},
	}})

	snap := m.CompactSnapshot()

	m.ReconcileToolCalls()
	if len(m.messages) != 2 {
		t.Fatalf("orphan message must be removed, live len=%d", len(m.messages))
	}

	applied, _ := m.ApplyCompactResult(snap, CompactResult{
		Changed:  true,
		Messages: []provider.Message{{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "summary"}}}},
	})
	if applied {
		t.Fatal("live-shrunk snapshot must be rejected")
	}
	if got := m.LastCompactRejectReason(); got != CompactRejectBenignTrim {
		t.Fatalf("after orphan cleanup, reject must be benign-trim, got %v", got)
	}
}

func TestIssue702a_UserClearClassifiesAsUserReset(t *testing.T) {
	m := newTestManager(t)
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}})
	snap := m.CompactSnapshot()

	m.Clear()

	applied, _ := m.ApplyCompactResult(snap, CompactResult{
		Changed:  true,
		Messages: []provider.Message{{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "summary"}}}},
	})
	if applied {
		t.Fatal("live-shrunk snapshot must be rejected")
	}
	if got := m.LastCompactRejectReason(); got != CompactRejectUserReset {
		t.Fatalf("after user Clear, reject must be user-reset, got %v", got)
	}
}

type midChatMutatorProvider struct {
	stubProvider
	onChat func()
}

func (p midChatMutatorProvider) ChatStream(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return chatToStream(ctx, p.Chat, msgs, tools)
}

func (p midChatMutatorProvider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	if p.onChat != nil {
		p.onChat()
	}
	return p.stubProvider.Chat(ctx, msgs, tools)
}

func TestIssue702b_NoFalseChangedWhenVersionBumpsWithoutApply(t *testing.T) {
	m := newTestManager(t)

	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}})
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "tool_result", ToolID: "orphan-2", Output: strings.Repeat("orphan output ", 30)},
	}})

	prov := midChatMutatorProvider{onChat: func() { m.ReconcileToolCalls() }}

	changed, err := m.CheckAndSummarize(context.Background(), prov)
	if err != nil {
		t.Fatalf("CheckAndSummarize: %v", err)
	}
	if changed {
		t.Fatal("CheckAndSummarize must report changed=false when Summarize discarded its snapshot " +
			"(TOCTOU) and applied nothing — the version bump came from the benign mutation, not an applied summary")
	}
	for _, txt := range msgTexts(m) {
		if strings.Contains(txt, "stub summary") {
			t.Fatal("summary must not be applied on the TOCTOU-discard path")
		}
	}
}

func TestIssue702b_TrueChangeWhenApplied(t *testing.T) {
	m := NewManager(2000)
	for i := 0; i < 8; i++ {
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			{Type: "text", Text: strings.Repeat("question ", 80)},
		}})
		m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			{Type: "text", Text: strings.Repeat("answer ", 80)},
		}})
	}
	changed, err := m.CheckAndSummarize(context.Background(), stubProvider{})
	if err != nil {
		t.Fatalf("CheckAndSummarize: %v", err)
	}
	if !changed {
		t.Fatal("CheckAndSummarize must report changed=true when Summarize applied a summary")
	}
	if !strings.Contains(strings.Join(msgTexts(m), "\n"), "stub summary") {
		t.Fatal("summary message must be present after applied summarization")
	}
}

func msgTexts(m *Manager) []string {
	var out []string
	for _, msg := range m.Messages() {
		for _, b := range msg.Content {
			if b.Text != "" {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

func TestIssue702c_AnalyzeBudgetCJKNotUnderestimated(t *testing.T) {
	const runes = 200
	asciiMsg := provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "text", Text: strings.Repeat("a", runes)},
	}}
	cjkMsg := provider.Message{Role: "user", Content: []provider.ContentBlock{
		{Type: "text", Text: strings.Repeat("汉", runes)},
	}}

	asciiTokens := AnalyzeBudget([]provider.Message{asciiMsg}).TotalTokens
	cjkTokens := AnalyzeBudget([]provider.Message{cjkMsg}).TotalTokens

	if want := EstimateTokens(strings.Repeat("汉", runes)); cjkTokens != want {
		t.Fatalf("AnalyzeBudget CJK total = %d, want EstimateTokens = %d", cjkTokens, want)
	}
	if want := EstimateTokens(strings.Repeat("a", runes)); asciiTokens != want {
		t.Fatalf("AnalyzeBudget ASCII total = %d, want EstimateTokens = %d", asciiTokens, want)
	}
	if cjkTokens < asciiTokens*2 {
		t.Fatalf("CJK (%d tokens) must be ≥2x ASCII (%d tokens) for equal rune counts", cjkTokens, asciiTokens)
	}
}

func TestIssue702d_PinnedBudgetCountsRunes(t *testing.T) {
	p := newPinnedContext()

	cjk := strings.Repeat("汉", maxPinnedChars)
	for i := 0; i < 3; i++ {
		if _, err := p.Add(cjk); err != nil {
			t.Fatalf("item %d: rune-priced CJK item at the rune cap must be accepted: %v", i+1, err)
		}
	}

	id, err := p.Add(strings.Repeat("字", maxPinnedChars+50))
	if err != nil {
		t.Fatalf("over-cap item must be truncated-and-accepted: %v", err)
	}
	for _, item := range p.List() {
		if item.ID == id && len([]rune(item.Text)) != maxPinnedChars {
			t.Fatalf("over-cap item must be truncated to %d runes, got %d", maxPinnedChars, len([]rune(item.Text)))
		}
	}

	if _, err := p.Add("x"); err == nil {
		t.Fatal("total rune budget (8000) exceeded — Add must be rejected")
	}

	total := 0
	for _, item := range p.List() {
		total += len([]rune(item.Text))
	}
	if total != maxPinnedTotal {
		t.Fatalf("total pinned runes = %d, want exactly %d", total, maxPinnedTotal)
	}
}

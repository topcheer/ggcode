// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package context

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue3797_test.go ----

func TestIssue3797_TruncationRemovesFullTailCount(t *testing.T) {
	m := NewManager(100000)
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "go"}}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "r1"}}})
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.ToolResultBlock("t1", "o", false)}})
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.ToolResultBlock("t2", "o", false)}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "r2"}}})
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.ToolResultBlock("t3", "o", false)}})
	oldLen := len(m.Messages())

	if got := m.RemoveLastAssistantGroup(); got != "go" {
		t.Fatalf("prompt = %q", got)
	}
	remaining := len(m.Messages())
	wantRemoved := oldLen - remaining
	if wantRemoved != 5 {
		t.Fatalf("fixture: expected 5 removed messages, math says %d", wantRemoved)
	}
	if remaining != 1 {
		t.Fatalf("remaining = %d, want 1", remaining)
	}
}

// ---- from zz_issue4179_test.go ----

func TestSummarizeNoPlanResetsAppliedFlag(t *testing.T) {
	m := newTestManager(t)

	m.mu.Lock()
	m.lastSummarizeApplied = true
	m.mu.Unlock()

	if err := m.Summarize(context.Background(), nil); err != nil {
		t.Fatalf("Summarize on no-plan path: %v", err)
	}

	m.mu.Lock()
	applied := m.lastSummarizeApplied
	m.mu.Unlock()
	if applied {
		t.Fatal("no-plan early-exit must reset lastSummarizeApplied; stale true makes CheckAndSummarize misreport changed=true")
	}

	changed, err := m.CheckAndSummarize(context.Background(), nil)
	if err != nil {
		t.Fatalf("CheckAndSummarize: %v", err)
	}
	if changed {
		t.Fatal("CheckAndSummarize must return changed=false when nothing was applied")
	}
}

func TestClearResetsSummarizeAppliedFlag(t *testing.T) {
	m := newTestManager(t)

	m.mu.Lock()
	m.lastSummarizeApplied = true
	m.mu.Unlock()

	m.Clear()

	m.mu.Lock()
	applied := m.lastSummarizeApplied
	m.mu.Unlock()
	if applied {
		t.Fatal("Clear must reset lastSummarizeApplied")
	}
}

// ---- from zz_issue5002_earlycompact_test.go ----

// #5002 gap 2: an early compact ratio must move the auto-compact threshold
// earlier (min(window-reserve, ratio*window)) without affecting the disabled
// default, so single long-task sessions (sub-agents) can pre-compact at ~70%
// of the metadata-derived window instead of hitting the reactive overflow path.
func TestIssue5002EarlyCompactRatioLowersThreshold(t *testing.T) {
	m := NewManager(100000)
	base := m.AutoCompactThreshold()
	if base <= 0 || base >= 100000 {
		t.Fatalf("default threshold must be window-reserve in (0, window), got %d", base)
	}

	m.SetEarlyCompactRatio(0.70)
	early := m.AutoCompactThreshold()
	want := 70000 // 0.70 * 100000 < 100000 - reserve (~90%)
	if early != want {
		t.Fatalf("early ratio must pin threshold at ratio*window: got %d want %d", early, want)
	}
	if early >= base {
		t.Fatalf("early threshold (%d) must be lower than default (%d)", early, base)
	}
	if r := m.EarlyCompactRatio(); r != 0.70 {
		t.Fatalf("EarlyCompactRatio must report 0.70, got %v", r)
	}
}

func TestIssue5002EarlyCompactRatioDisabledByDefaultAndInvalid(t *testing.T) {
	m := NewManager(100000)
	if r := m.EarlyCompactRatio(); r != 0 {
		t.Fatalf("default early ratio must be disabled (0), got %v", r)
	}
	base := m.AutoCompactThreshold()

	// Invalid values must not enable an early trigger.
	m.SetEarlyCompactRatio(1.0) // >= 1 → disabled
	if m.AutoCompactThreshold() != base {
		t.Fatalf("ratio >= 1 must keep threshold at default: got %d want %d", m.AutoCompactThreshold(), base)
	}
	if r := m.EarlyCompactRatio(); r != 0 {
		t.Fatalf("ratio >= 1 must clamp to disabled (0), got %v", r)
	}
	m.SetEarlyCompactRatio(-0.5) // negative → disabled
	if m.AutoCompactThreshold() != base {
		t.Fatalf("negative ratio must keep threshold at default: got %d want %d", m.AutoCompactThreshold(), base)
	}
	m.SetEarlyCompactRatio(0) // explicit disable
	if m.AutoCompactThreshold() != base {
		t.Fatalf("ratio 0 must keep threshold at default: got %d want %d", m.AutoCompactThreshold(), base)
	}

	// Re-enabling after disable works (last-set wins).
	m.SetEarlyCompactRatio(0.5)
	if got, want := m.AutoCompactThreshold(), 50000; got != want {
		t.Fatalf("re-enable must set threshold to ratio*window: got %d want %d", got, want)
	}
}

func TestIssue5002EarlyCompactRatioNeverBelowMinReserve(t *testing.T) {
	// Tiny window: ratio*window would fall below minSummaryReserve; the floor
	// must still apply so a trigger remains meaningful.
	m := NewManager(200)
	m.SetEarlyCompactRatio(0.10) // 20 tokens < minSummaryReserve floor
	if got := m.AutoCompactThreshold(); got < minSummaryReserve {
		t.Fatalf("threshold must never fall below minSummaryReserve (%d), got %d", minSummaryReserve, got)
	}
}

// ---- from zz_issue578_test.go ----

func TestIssue578_BugA_compositionLocked(t *testing.T) {
	m := NewManager(4000)
	m.Add(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: "system"}},
	})
	m.Add(provider.Message{
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: "Привет мир! Hello мир!"}},
	})

	messages := m.Messages()
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}

	ascii, cjk, latinExt := m.compositionLocked()

	if ascii != 16 {
		t.Errorf("expected 16 ASCII chars, got %d", ascii)
	}
	if cjk != 0 {
		t.Errorf("expected 0 CJK-bucket chars (Cyrillic excluded per #598), got %d", cjk)
	}
	if latinExt != 0 {
		t.Errorf("expected 0 Latin-Extended chars, got %d", latinExt)
	}

	t.Logf("composition: ascii=%d cjk=%d (Cyrillic excluded per #598)", ascii, cjk)
}

func TestIssue578_BugD_summaryProtection(t *testing.T) {
	m := NewManager(4000)
	system := "system prompt"
	m.Add(provider.Message{
		Role:    "system",
		Content: []provider.ContentBlock{{Type: "text", Text: system}},
	})
	m.Add(provider.Message{
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: "hello"}},
	})
	m.Add(provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{{Type: "text", Text: "hi"}},
	})

	snapshot := m.CompactSnapshot()
	summaryMsg := provider.Message{
		Role: "system",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "[Previous conversation summary] Summary text here"},
		},
	}
	result := CompactResult{
		Messages:   []provider.Message{summaryMsg},
		TokenCount: 100,
		Changed:    true,
	}

	applied, _ := m.ApplyCompactResult(snapshot, result)
	if !applied {
		t.Fatal("ApplyCompactResult must apply the summary snapshot")
	}

	msgs := m.Messages()
	if len(msgs) < 1 {
		t.Fatal("expected at least 1 message after compaction")
	}

	firstMsg := msgs[0]
	if !strings.Contains(firstMsg.Content[0].Text, "[Previous conversation summary]") {
		t.Errorf("summary was overwritten: got %q", firstMsg.Content[0].Text)
	}
}

// ---- from zz_issue625_test.go ----

type issue625Provider struct {
	chatCalls  int
	lastPrompt string
}

func (p *issue625Provider) Name() string { return "issue625" }
func (p *issue625Provider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	p.chatCalls++
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" {
				p.lastPrompt = b.Text
			}
		}
	}
	return &provider.ChatResponse{
		Message: provider.Message{
			Role:    "assistant",
			Content: []provider.ContentBlock{{Type: "text", Text: "## Task\nFixed the parser bug per CRITICAL_DIRECTIVE_7f3a."}},
		},
		Usage: provider.TokenUsage{InputTokens: 100, OutputTokens: 50},
	}, nil
}
func (p *issue625Provider) ChatStream(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return chatToStream(ctx, p.Chat, msgs, tools)
}
func (p *issue625Provider) CountTokens(ctx context.Context, msgs []provider.Message) (int, error) {
	return 200, nil
}

func TestIssue625_SingleGroupEmbedsTriggerVerbatim(t *testing.T) {
	cm := NewManager(100000)
	prov := &issue625Provider{}

	task := "Fix the parser bug in module X. " +
		"CRITICAL_DIRECTIVE_7f3a: the fix MUST keep backward compatibility with the legacy config format and add regression tests for the boundary case where the delimiter is empty."
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "System prompt."}}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: task}}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: strings.Repeat("working on it ", 40)}}})

	if err := cm.Summarize(context.Background(), prov); err != nil {
		t.Fatalf("Summarize failed: %v", err)
	}
	if prov.chatCalls == 0 {
		t.Fatal("expected a summarization call")
	}
	if !strings.Contains(prov.lastPrompt, "TRIGGER MESSAGE VERBATIM") {
		t.Fatal("single-group compaction must embed the trigger message verbatim in the payload (#625)")
	}
	if !strings.Contains(prov.lastPrompt, "CRITICAL_DIRECTIVE_7f3a") {
		t.Fatal("verbatim trigger embed must contain the raw task directive")
	}
	if !strings.Contains(prov.lastPrompt, "backward compatibility with the legacy config format") {
		t.Fatal("verbatim trigger embed must carry the full task statement, not a one-line digest")
	}
}

func TestIssue625_MultiGroupNoTriggerEmbed(t *testing.T) {
	cm := NewManager(100000)
	prov := &issue625Provider{}

	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "System prompt."}}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "old question about topic A"}}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: strings.Repeat("old answer ", 40)}}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "recent question about topic B"}}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: strings.Repeat("recent answer ", 40)}}})

	if err := cm.Summarize(context.Background(), prov); err != nil {
		t.Fatalf("Summarize failed: %v", err)
	}
	if strings.Contains(prov.lastPrompt, "TRIGGER MESSAGE VERBATIM") {
		t.Fatal("multi-group compaction keeps the recent group verbatim — trigger embed must be absent")
	}
	msgs := cm.Messages()
	found := false
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "recent question about topic B") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("recent group must still be kept verbatim after multi-group compaction")
	}
}

func TestIssue625_TriggerEmbedTruncatesSafely(t *testing.T) {
	long := strings.Repeat("деталь задачи ", 900)
	if len([]rune(long)) <= triggerVerbatimMaxLen {
		t.Fatalf("precondition: probe must exceed %d runes", triggerVerbatimMaxLen)
	}
	got := headRunes(long, triggerVerbatimMaxLen)
	if !strings.Contains(got, "(truncated, original") {
		t.Fatal("expected truncation marker in headRunes output")
	}
	if !strings.HasPrefix(got, "деталь") {
		t.Fatal("headRunes must preserve the head of the original text")
	}
	for _, r := range got {
		if r == 0xFFFD {
			t.Fatal("headRunes must cut on rune boundaries")
		}
	}
}

// ---- from zz_issue649_test.go ----

func TestIssue649_LatinExtDominantSamplesDoNotDragAsciiRatio(t *testing.T) {
	cal := NewTokenCalibrator()
	text := strings.Repeat("ậẹộộịụự ếềễểẫ", 60) +
		"func main() { println() }"
	a, c, le, cy, g, o := scriptTokenClasses(text)
	if cy != 0 || g != 0 || o != 0 || c != 0 {
		t.Fatalf("precondition: latinExt+ASCII probe only, got cy=%d g=%d o=%d cjk=%d", cy, g, o, c)
	}
	if float64(le)/float64(a+le) <= latinExtDominantShare {
		t.Fatalf("precondition: latinExt share must exceed %.0f%%, got %.1f%%",
			latinExtDominantShare*100, float64(le)/float64(a+le)*100)
	}

	cal = NewTokenCalibrator()
	for i := 0; i < 40; i++ {
		cal.RecordSample(1000, 1400, a, c, le)
	}
	if got := cal.ASCIICharsPerToken(); got != defaultASCIIRatio {
		t.Fatalf("latinExt-dominant residual must not touch asciiRatio (#649): got %.3f want %.3f (clamp was %.1f)",
			got, defaultASCIIRatio, asciiRatioMin)
	}
	if got := cal.CJKCharsPerToken(); got != defaultCJKRatio {
		t.Fatalf("latinExt-dominant residual must not touch cjkRatio (#649): got %v want %v", got, defaultCJKRatio)
	}
}

func TestIssue649_ManagerVietnameseResidualNotAttributedToAscii(t *testing.T) {
	text := strings.Repeat("ậẹộộịụự ếềễểẫ", 60) +
		"func main() { println() }"
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 40; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 40 {
		t.Fatalf("Vietnamese samples must stay unfrozen (#634), got %d/40", got)
	}
	if got := cm.calibrator.ASCIICharsPerToken(); got != defaultASCIIRatio {
		t.Fatalf("asciiRatio must stay at default despite latinExt residual (#649): got %.3f want %.3f", got, defaultASCIIRatio)
	}
}

func TestIssue649_MinorityLatinExtStillCalibratesAscii(t *testing.T) {
	cal := NewTokenCalibrator()
	for i := 0; i < 8; i++ {
		cal.RecordSample(2000, 1000, 4000, 0, 100)
	}
	if got := cal.ASCIICharsPerToken(); got <= defaultASCIIRatio {
		t.Fatalf("minority-latinExt sample must still adjust asciiRatio upward: got %v want > %v", got, defaultASCIIRatio)
	}
}

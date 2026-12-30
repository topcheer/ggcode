// cyrillic regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package context

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue623_test.go ----

func TestIssue623_SpaceCountedASCIIBypassesFreeze(t *testing.T) {
	cyrillic := strings.Repeat("Привет мир эксперимент ", 52) + "identifier"

	a, c, le, cy, g, o := scriptTokenClasses(cyrillic)
	if a == 0 {
		t.Fatal("precondition: probe must contain space-derived ASCII chars")
	}
	if a+c == 0 {
		t.Fatal("precondition: old freeze boundary (ascii+cjk==0) not exercised — probe would have been frozen even pre-fix")
	}
	if le != 0 || g != 0 || o != 0 {
		t.Fatalf("precondition: probe should be Cyrillic+ASCII only, got latinExt=%d greek=%d other=%d", le, g, o)
	}
	if cy < a {
		t.Fatalf("precondition: Cyrillic must dominate the probe, cyrillic=%d ascii=%d", cy, a)
	}

	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: cyrillic}}})

	for i := 0; i < 16; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}

	if got := cm.calibrator.SampleCount(); got != 0 {
		t.Fatalf("calibration samples must be frozen for space-containing Cyrillic text, got %d samples", got)
	}
	if got := cm.calibrator.ASCIICharsPerToken(); got != defaultASCIIRatio {
		t.Fatalf("asciiRatio polluted by uncovered-script sample: got %v, want default %v", got, defaultASCIIRatio)
	}
	if got := cm.calibrator.CJKCharsPerToken(); got != defaultCJKRatio {
		t.Fatalf("cjkRatio polluted: got %v, want default %v", got, defaultCJKRatio)
	}
}

func TestIssue623_SpaceFreeCyrillicStillFrozen(t *testing.T) {
	text := strings.Repeat("Приветмир", 100)
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 8; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 0 {
		t.Fatalf("pure uncovered-script text must stay frozen (#605 G3 regression), got %d samples", got)
	}
}

func TestIssue623_DominantCoveredScriptsStillCalibrate(t *testing.T) {
	cm := NewManager(100000)
	text := strings.Repeat("hello world the quick brown fox jumps over the lazy dog ", 20) +
		strings.Repeat("Привет ", 5)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 3; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 3 {
		t.Fatalf("covered-script-dominant text must still record samples, got %d", got)
	}
}

func TestIssue623_CJKDominantStillCalibrates(t *testing.T) {
	cm := NewManager(100000)
	text := strings.Repeat("你好世界测试 ", 100)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 3; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 3 {
		t.Fatalf("CJK-dominant text must still record samples, got %d", got)
	}
}

// ---- from zz_issue634_test.go ----

func TestIssue634_VietnameseSamplesNotFrozen(t *testing.T) {
	text := strings.Repeat("Xin chào, tôi là trợ lý thử nghiệm ngôn ngữ ", 60) +
		"func main() { println() }"

	a, c, le, cy, g, o := scriptTokenClasses(text)
	if le == 0 {
		t.Fatal("precondition: probe must contain Latin-Extended chars")
	}
	if cy != 0 || g != 0 || o != 0 {
		t.Fatalf("precondition: probe must be latinExt+ASCII only, got cy=%d g=%d other=%d", cy, g, o)
	}
	total := a + c + le + cy + g + o
	if float64(le)/float64(total) <= uncoveredScriptFreezeShare {
		t.Fatalf("precondition: latinExt share must exceed %.0f%% to exercise the old freeze, got %.1f%%",
			uncoveredScriptFreezeShare*100, float64(le)/float64(total)*100)
	}

	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 3; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 3 {
		t.Fatalf("Vietnamese-dominant samples must not be frozen (#634), got %d/3 samples", got)
	}
	if got := cm.calibrator.CJKCharsPerToken(); got != defaultCJKRatio {
		t.Fatalf("cjkRatio must stay at default (latinExt not in CJK bucket per #598), got %v", got)
	}
}

func TestIssue634_PureLatinExtNotUncoveredOnly(t *testing.T) {
	text := strings.Repeat("ạậẹệịộợụựđ", 100)
	a, c, le, _, _, _ := scriptTokenClasses(text)
	if a != 0 || c != 0 || le == 0 {
		t.Fatalf("precondition: pure latinExt expected, got ascii=%d cjk=%d latinExt=%d", a, c, le)
	}
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 3; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 3 {
		t.Fatalf("pure latinExt samples must not hit the uncovered-only freeze (#634), got %d/3", got)
	}
}

func TestIssue634_CyrillicStillFrozen(t *testing.T) {
	text := strings.Repeat("Привет мир эксперимент ", 52) + "identifier"
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}})
	for i := 0; i < 8; i++ {
		cm.RecordUsage(provider.TokenUsage{InputTokens: 200, OutputTokens: 1})
	}
	if got := cm.calibrator.SampleCount(); got != 0 {
		t.Fatalf("Cyrillic-dominant samples must stay frozen (#623), got %d", got)
	}
}

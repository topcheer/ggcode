// head regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package context

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from issue718_test.go ----

func seedWindowMessages(cm *Manager) {
	cm.Add(provider.Message{
		Role: "system",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "System prompt."},
		},
	})
	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: strings.Repeat("old question ", 80)},
		},
	})
	cm.Add(provider.Message{
		Role: "assistant",
		Content: []provider.ContentBlock{
			{Type: "text", Text: strings.Repeat("old answer ", 80)},
		},
	})
	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "snapshot tail"},
		},
	})
	cm.Add(provider.Message{
		Role: "assistant",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "snapshot tail answer"},
		},
	})
}

func summaryResult() CompactResult {
	summary := provider.Message{
		Role: "system",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "[Previous conversation summary] Summary of old conversation."},
		},
	}
	return CompactResult{
		Messages:   []provider.Message{summary},
		TokenCount: 100,
		Changed:    true,
	}
}

func truncateForTest(cm *Manager, n int) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if n > len(cm.messages) {
		n = len(cm.messages)
	}
	cm.messages = cm.messages[:len(cm.messages)-n]
	cm.version++
	cm.nonTailMutSeq++
	cm.userReset = true
	cm.recalcTokens()
}

func TestApplyCompactResult_RejectsEqualLengthDeleteAppend(t *testing.T) {
	cm := NewManager(1000)
	seedWindowMessages(cm)

	snapshot := cm.CompactSnapshot()
	result := summaryResult()

	truncateForTest(cm, 2)
	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "NEW message during window 1"},
		},
	})
	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "NEW message during window 2"},
		},
	})

	live := cm.Messages()
	if len(live) != len(snapshot.Messages) {
		t.Fatalf("fixture setup: expected equal length (live=%d snapshot=%d) — this is exactly the unguarded case",
			len(live), len(snapshot.Messages))
	}

	applied, _ := cm.ApplyCompactResult(snapshot, result)
	if applied {
		t.Fatal("expected apply to be REJECTED when LastMsgID is missing, even at equal length")
	}
	if rr := cm.LastCompactRejectReason(); rr != CompactRejectUserReset {
		t.Fatalf("expected CompactRejectUserReset (agent #663 refund branch engages), got %v", rr)
	}
	msgs := cm.Messages()
	found := 0
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "NEW message during window") {
				found++
			}
		}
	}
	if found != 2 {
		t.Fatalf("expected both window messages preserved after reject, found %d", found)
	}
	if messageContainsTextInList(msgs, "[Previous conversation summary]") {
		t.Fatal("summary must NOT be applied on reject")
	}
}

func TestApplyCompactResult_RejectsMoreAppendThanRemoval(t *testing.T) {
	cm := NewManager(1000)
	seedWindowMessages(cm)

	snapshot := cm.CompactSnapshot()
	result := summaryResult()

	truncateForTest(cm, 1)
	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "new 1"},
		},
	})
	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "new 2"},
		},
	})

	applied, _ := cm.ApplyCompactResult(snapshot, result)
	if applied {
		t.Fatal("expected reject when LastMsgID missing and appends exceed removals")
	}
	if rr := cm.LastCompactRejectReason(); rr != CompactRejectUserReset {
		t.Fatalf("expected CompactRejectUserReset, got %v", rr)
	}
}

func TestApplyCompactResult_AnchorPresentStillApplies(t *testing.T) {
	cm := NewManager(1000)
	seedWindowMessages(cm)

	snapshot := cm.CompactSnapshot()
	result := summaryResult()

	cm.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{
			{Type: "text", Text: "arrived during window"},
		},
	})

	applied, _ := cm.ApplyCompactResult(snapshot, result)
	if !applied {
		t.Fatal("expected apply when anchor present")
	}
	msgs := cm.Messages()
	if !messageContainsTextInList(msgs, "arrived during window") {
		t.Fatal("window arrival must be preserved")
	}
	if !messageContainsTextInList(msgs, "[Previous conversation summary]") {
		t.Fatal("summary must be applied")
	}
}

func TestHeadRunesPlain_RuneSafe(t *testing.T) {
	cjk := strings.Repeat("界", 100)
	got := headRunesPlain(cjk, 100)
	if !utf8.ValidString(got) {
		t.Fatal("headRunesPlain must cut on rune boundary")
	}
	if len(got) > 100 {
		t.Fatalf("byte cap exceeded: %d", len(got))
	}
	if headRunesPlain("abc", 100) != "abc" {
		t.Fatal("short string must pass through")
	}
	if headRunesPlain("abcdef", 3) != "abc" {
		t.Fatalf("ascii cut mismatch: %q", headRunesPlain("abcdef", 3))
	}
}

func truncStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return headRunesPlain(s, maxLen-3) + "..."
}

func TestTruncStr_RuneSafe(t *testing.T) {
	s := strings.Repeat("界", 10)
	got := truncStr(s, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("truncStr cut mid-rune: %q", got)
	}
	if got != "界界..." {
		t.Fatalf("unexpected result: %q", got)
	}
}

// ---- from zz_intra_group_truncate_test.go ----

func zz4Msg(role, text string) provider.Message {
	return provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func zz4ToolResult(text string) provider.Message {
	return provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "tool_result", Text: text}}}
}

func TestTruncateIntraGroup_SingleGroupEvictsTail(t *testing.T) {
	msgs := []provider.Message{
		zz4Msg("system", "sys"),
		zz4Msg("user", "prompt-A"),
		zz4Msg("assistant", "a1"),
		zz4ToolResult("r1"),
		zz4Msg("assistant", "a2"),
	}
	got, ok := truncateGroupsForPTLRetry(msgs)
	if !ok {
		t.Fatalf("single group with evictable tail: expected ok=true, got false")
	}
	if len(got) != len(msgs)-1 {
		t.Fatalf("expected exactly one message evicted, got len %d -> %d", len(msgs), len(got))
	}
	if got[1].Role != "user" || got[1].Content[0].Text != "prompt-A" {
		t.Fatalf("prompt head must survive, got role=%s", got[1].Role)
	}
}

func TestTruncateIntraGroup_TwoGroupsKeepsOldestPromptHead(t *testing.T) {
	msgs := []provider.Message{
		zz4Msg("user", "prompt-A"),
		zz4Msg("assistant", "a1-old"),
		zz4Msg("user", "prompt-B"),
		zz4Msg("assistant", "a2-new"),
	}
	got, ok := truncateGroupsForPTLRetry(msgs)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	if got[0].Content[0].Text != "prompt-A" {
		t.Fatalf("oldest prompt head evicted: first msg = %+v", got[0])
	}
	if len(got) != len(msgs)-1 {
		t.Fatalf("expected one-message granularity, got len %d -> %d", len(msgs), len(got))
	}
}

func TestTruncateIntraGroup_CarrierGroupFullyEvictable(t *testing.T) {
	msgs := []provider.Message{
		zz4Msg("user", "prompt-A"),
		zz4ToolResult("r1"),
		zz4ToolResult("r2"),
		zz4Msg("user", "prompt-B"),
		zz4Msg("assistant", "a2"),
	}
	got, ok := truncateGroupsForPTLRetry(msgs)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	if got[0].Content[0].Type != "text" || got[0].Content[0].Text != "prompt-A" {
		t.Fatalf("prompt head must stay first, got %+v", got[0])
	}
	if len(got) != len(msgs)-1 {
		t.Fatalf("expected one-message granularity, got len %d -> %d", len(msgs), len(got))
	}
	sawR1 := false
	for _, m := range got {
		for _, b := range m.Content {
			if b.Text == "r1" {
				sawR1 = true
			}
		}
	}
	if sawR1 {
		t.Fatal("the oldest carrier tail message (r1) must be the eviction target")
	}
}

func TestTruncateIntraGroup_AllPinnedReturnsFalse(t *testing.T) {
	if _, ok := truncateGroupsForPTLRetry([]provider.Message{zz4Msg("user", "prompt")}); ok {
		t.Fatalf("nothing evictable: expected false")
	}
	if _, ok := truncateGroupsForPTLRetry([]provider.Message{zz4Msg("system", "s"), zz4Msg("user", "prompt")}); ok {
		t.Fatalf("system+prompt only: expected false")
	}
	if _, ok := truncateGroupsForPTLRetry(nil); ok {
		t.Fatalf("nil: expected false")
	}
}

// ---- from zz_issue5812_test.go ----

func sysMsgFor5812(text string) provider.Message {
	return provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

// #5812: ctxstats sampler pins.
//  1. append-only traffic keeps head_sha256 constant (drift_event stays false)
//  2. a deliberate system-head rewrite flips drift_event with reason recorded
//  3. unexplained drift (no reason) is classified "unknown"
func TestCtxStatsStableHeadAcrossAppends(t *testing.T) {
	dir := t.TempDir()
	origHome, hadHome := os.LookupEnv("HOME")
	t.Setenv("HOME", dir)
	defer func() {
		if hadHome {
			os.Setenv("HOME", origHome)
		} else {
			os.Unsetenv("HOME")
		}
	}()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "ctx-sample"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(100000)
	m.Add(sysMsgFor5812("stable head"))
	m.RecordProviderUsage(100, 10, 200)
	m.RecordTurn("expected-append")
	for i := 0; i < 3; i++ {
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "turn"}}})
		m.RecordProviderUsage(100, 0, 200)
		m.RecordTurn("expected-append")
	}

	path := filepath.Join(dir, ".ggcode", "ctxstats-*.jsonl")
	matches, _ := filepath.Glob(path)
	if len(matches) != 1 {
		t.Fatalf("expected one ctxstats file, got %d", len(matches))
	}
	body, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 records, got %d", len(lines))
	}
	var first, last ctxStatsRecord
	if err := decodeJSONL(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	if err := decodeJSONL(lines[len(lines)-1], &last); err != nil {
		t.Fatal(err)
	}
	if first.DriftEvent {
		t.Fatalf("first record must not drift: %+v", first)
	}
	if last.DriftEvent {
		t.Fatalf("append-only traffic must keep head stable (drift=%v head=%s)", last.DriftEvent, last.HeadSHA256)
	}
	if last.HitRatio != 1.0 {
		t.Fatalf("all-hit usage should yield hit_ratio 1.0, got %.2f", last.HitRatio)
	}
}

func TestCtxStatsDriftOnSystemRewrite(t *testing.T) {
	dir := t.TempDir()
	origHome, hadHome := os.LookupEnv("HOME")
	t.Setenv("HOME", dir)
	defer func() {
		if hadHome {
			os.Setenv("HOME", origHome)
		} else {
			os.Unsetenv("HOME")
		}
	}()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "ctx-sample"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(100000)
	m.Add(sysMsgFor5812("stable head v1"))
	m.RecordProviderUsage(10, 100, 200)
	m.RecordTurn("")

	m.UpdateFirstSystemMessage(sysMsgFor5812("stable head v2"))
	m.RecordProviderUsage(10, 100, 200)
	m.RecordTurn("") // no reason: must classify unknown + drift

	matches, _ := filepath.Glob(filepath.Join(dir, ".ggcode", "ctxstats-*.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("expected one ctxstats file, got %d", len(matches))
	}
	body, _ := os.ReadFile(matches[0])
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 records, got %d", len(lines))
	}
	var rec ctxStatsRecord
	if err := decodeJSONL(lines[1], &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.DriftEvent {
		t.Fatalf("system rewrite must set drift_event, got %+v", rec)
	}
	if rec.DriftReason != "unknown" {
		t.Fatalf("reason-less drift must classify unknown, got %q", rec.DriftReason)
	}
	if rec.HitRatio > 0.1 {
		t.Fatalf("all-write usage should yield near-zero hit ratio, got %.2f", rec.HitRatio)
	}
}

func decodeJSONL(line string, out *ctxStatsRecord) error {
	return json.Unmarshal([]byte(line), out)
}

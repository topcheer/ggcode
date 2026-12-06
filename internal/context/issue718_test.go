package context

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/provider"
)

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

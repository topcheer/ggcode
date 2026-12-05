package context

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// #5993 blind spot: ctxstats hashed only messages[0], so a system message
// appended mid-conversation left head_sha256 perfectly constant while the
// provider's MergeSystemMessages folded it into the head and invalidated the
// whole prefix (the session that motivated this sat at 17% cache hit).
// The sampler must hash what the provider sees and count system turns.
func TestCtxStatsSeesMidConversationSystemMessage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "ctx-sample"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(100000)
	m.Add(sysMsgFor5812("stable head"))
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}})
	m.RecordProviderUsage(100, 0, 200)
	m.RecordTurn("expected-append")

	// Bypass: a system message lands mid-conversation. messages[0] is
	// untouched, so the old sampler would have reported a stable head.
	m.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "INJECTED MID-CONVERSATION"}}})
	m.RecordProviderUsage(5, 95, 200)
	m.RecordTurn("")

	matches, _ := filepath.Glob(filepath.Join(dir, ".ggcode", "ctxstats-*.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("expected one ctxstats file, got %d", len(matches))
	}
	body, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 records, got %d", len(lines))
	}
	var first, second ctxStatsRecord
	if err := decodeJSONL(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	if err := decodeJSONL(lines[1], &second); err != nil {
		t.Fatal(err)
	}

	if first.SystemMsgCount != 1 {
		t.Fatalf("clean turn should report system_msgs=1, got %d", first.SystemMsgCount)
	}
	if second.SystemMsgCount != 2 {
		t.Fatalf("injected turn should report system_msgs=2, got %d", second.SystemMsgCount)
	}
	if second.HeadSHA256 != first.HeadSHA256 {
		t.Fatalf("precondition: messages[0] is untouched, head sha must be equal (%s vs %s)",
			first.HeadSHA256, second.HeadSHA256)
	}
	if second.MergedHeadSHA256 == first.MergedHeadSHA256 {
		t.Fatal("provider-visible head must change when a second system message is folded in")
	}
	if !second.DriftEvent {
		t.Fatal("mid-conversation system message must set drift_event")
	}
	if second.DriftReason != "extra-system-message" {
		t.Fatalf("drift reason = %q, want extra-system-message", second.DriftReason)
	}
}

// The legitimate steady state is TWO system messages: the base prompt written by
// the agent plus the root project memory written once at startup by the TUI. Both
// are folded into messages[0] up front and never move again, so a stable count
// must not be reported as drift - otherwise the WARN fires on every turn and the
// signal is worthless.
func TestCtxStatsQuietOnStableSystemPair(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "ctx-sample"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(100000)
	m.Add(sysMsgFor5812("base prompt"))
	m.Add(sysMsgFor5812("root project memory")) // startup, once
	for i := 0; i < 3; i++ {
		m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "turn"}}})
		m.RecordProviderUsage(100, 0, 200)
		m.RecordTurn("expected-append")
	}

	matches, _ := filepath.Glob(filepath.Join(dir, ".ggcode", "ctxstats-*.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("expected one ctxstats file, got %d", len(matches))
	}
	body, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	for i, ln := range lines {
		var rec ctxStatsRecord
		if err := decodeJSONL(ln, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.SystemMsgCount != 2 {
			t.Fatalf("record %d: system_msgs = %d, want 2", i, rec.SystemMsgCount)
		}
		if rec.DriftEvent {
			t.Fatalf("record %d: stable system pair must not drift (reason=%q)", i, rec.DriftReason)
		}
		if !rec.PrefixPreserved {
			t.Fatalf("record %d: append-only traffic must keep the previous payload as a prefix", i)
		}
		if rec.PayloadBytes <= 0 {
			t.Fatalf("record %d: payload_bytes must be recorded", i)
		}
	}
}

// The invariant, measured directly: on append-only traffic the previous payload
// stays a byte-prefix of the next one, so PrefixPreserved holds and the sampler
// stays quiet. Rewriting a message mid-history breaks it and must be reported -
// that is exactly the shape the provider bills as a full re-read.
func TestCtxStatsPrefixBrokenOnMidHistoryRewrite(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "ctx-sample"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(100000)
	m.Add(sysMsgFor5812("stable head"))
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "first"}}})
	m.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "reply"}}})
	m.RecordProviderUsage(100, 0, 200)
	m.RecordTurn("")

	// Append-only: still a prefix.
	m.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "second"}}})
	m.RecordProviderUsage(100, 0, 200)
	m.RecordTurn("")

	// Rewrite mid-history. The head and the system count are untouched, so only
	// the whole-payload check can see this.
	m.mu.Lock()
	m.messages[1].Content[0].Text = "REWRITTEN IN THE MIDDLE"
	m.mu.Unlock()
	m.RecordProviderUsage(50, 50, 200)
	m.RecordTurn("")

	matches, _ := filepath.Glob(filepath.Join(dir, ".ggcode", "ctxstats-*.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("expected one ctxstats file, got %d", len(matches))
	}
	body, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 records, got %d", len(lines))
	}
	var second, third ctxStatsRecord
	if err := decodeJSONL(lines[1], &second); err != nil {
		t.Fatal(err)
	}
	if err := decodeJSONL(lines[2], &third); err != nil {
		t.Fatal(err)
	}
	if !second.PrefixPreserved {
		t.Fatal("append must keep prefix_preserved=true")
	}
	if third.PrefixPreserved {
		t.Fatal("mid-history rewrite must set prefix_preserved=false")
	}
	if !third.DriftEvent || third.DriftReason != "prefix-broken" {
		t.Fatalf("rewrite must be reported as prefix-broken, got drift=%v reason=%q", third.DriftEvent, third.DriftReason)
	}
	if third.SystemMsgCount != 1 || third.MergedHeadSHA256 != second.MergedHeadSHA256 {
		t.Fatal("precondition: the head must be untouched, so only the payload check can catch this")
	}
}

package agent

import (
	"os"
	"strings"
	"testing"
	"time"
)

func leaderInboxTexts(ag *Agent) []string {
	var out []string
	for _, m := range ag.contextManager.Messages() {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "leader inbox") {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

// A feed whose queue is drained by the caller mimics the consume-once
// contract of tool.LeaderInboxStore.Drain.
type drainingLeaderFeed struct {
	pending []LeaderInboxEntry
	calls   int
}

func (f *drainingLeaderFeed) feed() []LeaderInboxEntry {
	f.calls++
	if len(f.pending) == 0 {
		return nil
	}
	out := f.pending
	f.pending = nil
	return out
}

func TestLeaderInboxFeedNoFeedNoop(t *testing.T) {
	ag := newNotifyTestAgent(t)
	if ag.injectLeaderInboxReports() {
		t.Fatal("no feed installed: must be a no-op")
	}
}

// FR-005: pending reports are injected as ONE user message at turn start
// with sender/kind/summary/content, and they are consumed exactly once.
func TestLeaderInboxFeedInjectsOneMergedMessage(t *testing.T) {
	ag := newNotifyTestAgent(t)
	feed := &drainingLeaderFeed{pending: []LeaderInboxEntry{
		{Seq: 7, From: "agent-1", Kind: "subagent", Summary: "parser found", Content: "moved the parser to internal/codegen", At: time.Now()},
		{Seq: 8, From: "tm-2", Kind: "teammate", Summary: "review done", Content: "LGTM", At: time.Now()},
	}}
	ag.SetLeaderInboxFeed(feed.feed)

	if !ag.injectLeaderInboxReports() {
		t.Fatal("pending reports must inject")
	}
	texts := leaderInboxTexts(ag)
	if len(texts) != 1 {
		t.Fatalf("want exactly ONE merged leader-inbox message, got %d", len(texts))
	}
	txt := texts[0]
	for _, want := range []string{
		"2 worker reports arrived in your leader inbox",
		"[#7] agent-1 (subagent): parser found",
		"internal/codegen",
		"[#8] tm-2 (teammate): review done",
		"LGTM",
		"leader_inbox will not return them again",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("injected message missing %q:\n%s", want, txt)
		}
	}

	// Drain semantics: the same feed returns nothing on the next iteration.
	if ag.injectLeaderInboxReports() {
		t.Fatal("consumed reports must not inject twice")
	}
	if got := len(leaderInboxTexts(ag)); got != 1 {
		t.Fatalf("duplicate injection: %d messages", got)
	}
	if feed.calls != 2 {
		t.Fatalf("feed calls = %d, want 2 (once per iteration)", feed.calls)
	}
}

// A feed that (incorrectly) returns the same seq twice must not cause a
// duplicate injection across iterations.
func TestLeaderInboxFeedDedupesRepeatedSeq(t *testing.T) {
	ag := newNotifyTestAgent(t)
	stale := []LeaderInboxEntry{{Seq: 3, From: "agent-9", Kind: "subagent", Summary: "once", At: time.Now()}}
	ag.SetLeaderInboxFeed(func() []LeaderInboxEntry { return stale })

	if !ag.injectLeaderInboxReports() {
		t.Fatal("first batch must inject")
	}
	if ag.injectLeaderInboxReports() {
		t.Fatal("same seq must not inject again")
	}
	if got := len(leaderInboxTexts(ag)); got != 1 {
		t.Fatalf("duplicate injection: %d messages", got)
	}
}

func TestLeaderInboxFeedEmptyFeedNoop(t *testing.T) {
	ag := newNotifyTestAgent(t)
	ag.SetLeaderInboxFeed(func() []LeaderInboxEntry { return nil })
	if ag.injectLeaderInboxReports() {
		t.Fatal("empty feed must not inject")
	}
}

// FR-005: the injection must run in the iteration preamble, before the
// model request, not after the tool batch.
func TestLeaderInboxInjectionRunsBeforeChatTurn(t *testing.T) {
	src, err := os.ReadFile("conversation_loop.go")
	if err != nil {
		t.Skip("conversation_loop.go not readable in this environment")
	}
	s := string(src)
	idx := strings.Index(s, "a.injectLeaderInboxReports()")
	if idx < 0 {
		t.Fatal("injectLeaderInboxReports call site not found in the conversation loop")
	}
	if chat := strings.Index(s, "a.chatTurn("); chat >= 0 && idx > chat {
		t.Fatal("leader-inbox injection runs after the model request")
	}
}

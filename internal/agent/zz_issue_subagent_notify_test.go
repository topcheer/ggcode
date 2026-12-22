package agent

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func newNotifyTestAgent(t *testing.T) *Agent {
	t.Helper()
	return NewAgent(&mockProvider{}, nil, "", 8)
}

func notifyTexts(ag *Agent) []string {
	var out []string
	for _, m := range ag.contextManager.Messages() {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "sub-agent run") {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

func TestSubagentNotifyNoFeedNoop(t *testing.T) {
	ag := newNotifyTestAgent(t)
	if ag.injectSubagentCompletions() {
		t.Fatal("no feed installed: must be a no-op")
	}
}

func TestSubagentNotifyBaselineThenPush(t *testing.T) {
	ag := newNotifyTestAgent(t)
	var feed func() []SubagentCompletion
	feed = func() []SubagentCompletion {
		return []SubagentCompletion{{ID: "sa-old", Name: "prior", Summary: "old result"}}
	}
	ag.SetSubagentCompletionFeed(feed)

	if ag.injectSubagentCompletions() {
		t.Fatal("baseline observation must not inject (pre-loop agents are not news)")
	}
	if n := len(notifyTexts(ag)); n != 0 {
		t.Fatalf("baseline injected %d notices, want 0", n)
	}

	feed = func() []SubagentCompletion {
		return []SubagentCompletion{
			{ID: "sa-old", Name: "prior", Summary: "old result"},
			{ID: "sa-1", Name: "research", Summary: "found 3 refs"},
			{ID: "sa-2", Name: "audit", Failed: true, Summary: "boom"},
		}
	}
	ag.SetSubagentCompletionFeed(feed)
	if !ag.injectSubagentCompletions() {
		t.Fatal("new completions must inject")
	}
	texts := notifyTexts(ag)
	if len(texts) != 1 {
		t.Fatalf("want exactly ONE merged notice, got %d", len(texts))
	}
	txt := texts[0]
	for _, want := range []string{"sa-1", "sa-2", "research", "audit", "completed", "FAILED", "wait_agent"} {
		if !strings.Contains(txt, want) {
			t.Errorf("merged notice missing %q", want)
		}
	}
	if strings.Contains(txt, "sa-old") {
		t.Errorf("baseline agent leaked into notice")
	}

	if ag.injectSubagentCompletions() {
		t.Fatal("same terminal states must not re-notify")
	}
	if len(notifyTexts(ag)) != 1 {
		t.Fatal("duplicate notice injected")
	}
}

func TestSubagentNotifyCarriesFullResult(t *testing.T) {
	ag := newNotifyTestAgent(t)
	long := strings.Repeat("x", 50) + "。" + strings.Repeat("y", 400)
	tail := strings.Repeat("z", 300)
	full := long + tail
	ag.SetSubagentCompletionFeed(func() []SubagentCompletion {
		return []SubagentCompletion{{ID: "sa-big", Name: "big", Summary: long}}
	})
	ag.injectSubagentCompletions()
	ag.SetSubagentCompletionFeed(func() []SubagentCompletion {
		return []SubagentCompletion{
			{ID: "sa-big2", Name: "big", Summary: long, Result: full},
			{ID: "sa-big", Name: "big", Summary: long, Result: full},
		}
	})
	if !ag.injectSubagentCompletions() {
		t.Fatal("expected injection")
	}
	texts := notifyTexts(ag)
	if len(texts) != 1 {
		t.Fatalf("want 1 notice, got %d", len(texts))
	}
	// The tail of a 750-rune result used to be cut at 200 runes, which sent
	// the parent to wait_agent for the rest. The whole result must be inline.
	if !strings.Contains(texts[0], tail) {
		t.Errorf("notice does not carry the full result (tail missing): %d runes", len([]rune(texts[0])))
	}
	if strings.Contains(texts[0], "harvest the full output") {
		t.Errorf("notice still tells the parent to harvest via wait_agent")
	}
}

var _ = provider.ContentBlock{Type: "text"}

package tui2

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// runThinkCase streams the given text deltas through a real shell turn and
// returns the reasoning text, visible assistant text, and a concatenation of
// every entry's text so callers can assert no markup leaked.
func runThinkCase(t *testing.T, events []string, minEntries int) (reasoning, assistant, all string) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		for _, text := range events {
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: text})
		}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "think", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "turn entries", func() bool { return len(sh.entries) >= minEntries })
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	for _, e := range sh.entries {
		all += e.Text
		switch e.Kind {
		case EntryReasoning:
			reasoning += e.Text
		case EntryAssistant:
			assistant += e.Text
		}
	}
	return reasoning, assistant, all
}

func TestThinkMarkupIsRoutedToReasoningEntry(t *testing.T) {
	reasoning, assistant, all := runThinkCase(t, []string{"<think>plan", "ning</think>DONE"}, 3)
	if assistant != "DONE" {
		t.Fatalf("assistant text = %q, want DONE", assistant)
	}
	if reasoning != "planning" {
		t.Fatalf("reasoning text = %q, want planning", reasoning)
	}
	if strings.Contains(all, "<think>") || strings.Contains(all, "</think>") {
		t.Fatalf("think markup leaked into transcript: %q", all)
	}
}

func TestLeakedThinkCloseMarkerIsStripped(t *testing.T) {
	reasoning, assistant, all := runThinkCase(t, []string{"</think>DONE"}, 2)
	if assistant != "DONE" {
		t.Fatalf("assistant text = %q, want DONE", assistant)
	}
	if reasoning != "" {
		t.Fatalf("unexpected reasoning text = %q", reasoning)
	}
	if strings.Contains(all, "</think>") {
		t.Fatalf("think close marker leaked into transcript: %q", all)
	}
}

func TestSplitThinkMarkerAcrossDeltasIsBuffered(t *testing.T) {
	reasoning, assistant, all := runThinkCase(t, []string{"<thi", "nk>planning</thi", "nk>DONE"}, 3)
	if assistant != "DONE" {
		t.Fatalf("assistant text = %q, want DONE", assistant)
	}
	if reasoning != "planning" {
		t.Fatalf("reasoning text = %q, want planning", reasoning)
	}
	if strings.Contains(all, "<think>") || strings.Contains(all, "</think>") {
		t.Fatalf("split think markup leaked into transcript: %q", all)
	}
}

func TestLeakedClosePromotesAccumulatedAssistantText(t *testing.T) {
	reasoning, assistant, all := runThinkCase(t, []string{"planning", "</think>DONE"}, 3)
	if reasoning != "planning" {
		t.Fatalf("reasoning text = %q, want planning", reasoning)
	}
	if assistant != "DONE" {
		t.Fatalf("assistant text = %q, want DONE", assistant)
	}
	if strings.Contains(all, "</think>") {
		t.Fatalf("think close marker leaked into transcript: %q", all)
	}
}

func TestVisiblePrefixBeforeThinkMarkerIsPreserved(t *testing.T) {
	reasoning, assistant, all := runThinkCase(t, []string{"before<think>plan</think>DONE"}, 4)
	if reasoning != "plan" {
		t.Fatalf("reasoning text = %q, want plan", reasoning)
	}
	if assistant != "beforeDONE" {
		t.Fatalf("assistant text = %q, want beforeDONE", assistant)
	}
	if strings.Contains(all, "<think>") || strings.Contains(all, "</think>") {
		t.Fatalf("think markup leaked into transcript: %q", all)
	}
}

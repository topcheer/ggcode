// eviction regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue4358_4359_test.go ----

func TestIssue4358WaitGraceObservesLateBackfill(t *testing.T) {
	sa := &SubAgent{ID: "sa-4358", Status: StatusCancelled}
	done := make(chan struct{})
	close(done)
	sa.done = done

	mgr := NewManager(config.SubAgentConfig{})
	mgr.mu.Lock()
	if mgr.agents == nil {
		mgr.agents = make(map[string]*SubAgent)
	}
	mgr.agents[sa.ID] = sa
	mgr.mu.Unlock()

	got := make(chan string, 1)
	go func() {
		res, _ := Wait(context.Background(), mgr, sa.ID)
		got <- res
	}()

	time.Sleep(60 * time.Millisecond)
	sa.mu.Lock()
	sa.Result = "backfilled-result"
	sa.mu.Unlock()

	select {
	case res := <-got:
		if res != "backfilled-result" {
			t.Fatalf("Wait = %q, want backfilled-result (grace window dropped the backfill)", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Wait never returned")
	}
}

func TestIssue4359EvictionRescuesTextBeforeReasoningAnchor(t *testing.T) {
	sa := &SubAgent{ID: "sa-4359", Status: StatusRunning}

	for i := 0; i < maxAgentEvents+2; i++ {
		if i%2 == 0 {
			sa.appendEvent(AgentEvent{Type: AgentEventText, Text: "T"})
		} else {
			sa.appendEvent(AgentEvent{Type: AgentEventReasoning, Text: "R"})
		}
	}

	events := sa.Events()
	if len(events) > maxAgentEvents {
		t.Fatalf("events = %d, buffer should be capped at %d", len(events), maxAgentEvents)
	}
	if sa.eventsDropped == 0 {
		t.Fatal("expected eviction to fire")
	}

	var textChars int
	for _, ev := range events {
		if ev.Type == AgentEventText {
			textChars += len(ev.Text)
		}
	}
	if textChars == 0 {
		t.Fatal("#4359 regression: all text dropped at eviction boundary with a reasoning anchor - rescue lost the content")
	}

	if events[0].Type != AgentEventText && textChars < maxAgentEvents/2 {
		t.Fatalf("head is %v with only %d text chars - rescue insertion missing", events[0].Type, textChars)
	}
}

// ---- from zz_issue4359_test.go ----

func TestAppendEventEvictionPreservesSalvagedTextInterleaved(t *testing.T) {
	s := &SubAgent{ID: "sa-4359", Status: StatusRunning}

	for i := 0; i < maxAgentEvents; i++ {
		if i%2 == 0 {
			s.appendEvent(AgentEvent{Type: AgentEventReasoning, Text: fmt.Sprintf("R%03d", i)})
		} else {
			s.appendEvent(AgentEvent{Type: AgentEventText, Text: fmt.Sprintf("T%03d", i)})
		}
	}
	if got := len(s.events); got != maxAgentEvents {
		t.Fatalf("setup: expected %d buffered events, got %d", maxAgentEvents, got)
	}

	s.appendEvent(AgentEvent{Type: AgentEventReasoning, Text: "TRIGGER-R"})

	s.appendEvent(AgentEvent{Type: AgentEventText, Text: "TRIGGER-T"})

	var want strings.Builder
	for i := 1; i < maxAgentEvents/10; i += 2 {
		want.WriteString(fmt.Sprintf("T%03d", i))
	}

	events := s.Events()
	if len(events) == 0 {
		t.Fatal("no events after eviction")
	}
	if events[0].Type != AgentEventText {
		t.Fatalf("first event should be a Text event carrying the salvaged text, got type %d", events[0].Type)
	}
	if events[0].Text != want.String() {
		t.Fatalf("salvaged text lost: got %q, want %q", events[0].Text, want.String())
	}

	if len(events) < 2 || events[1].Type != AgentEventReasoning || events[1].Text != "R040" {
		if len(events) < 2 {
			t.Fatal("expected a second event after the salvaged text")
		}
		t.Fatalf("second event should be Reasoning R040, got type %d text %q", events[1].Type, events[1].Text)
	}

	if last := events[len(events)-1]; last.Type != AgentEventText || last.Text != "TRIGGER-T" {
		t.Fatalf("tail event lost: got type %d text %q", last.Type, last.Text)
	}

	replayed, total := s.EventsSince(0)
	if len(replayed) == 0 || replayed[0].Text != want.String() {
		if len(replayed) == 0 {
			t.Fatal("EventsSince returned no survivors")
		}
		t.Fatalf("EventsSince lost salvaged text: first text %q, want %q", replayed[0].Text, want.String())
	}
	if total < maxAgentEvents {
		t.Fatalf("absolute total must not fall back below %d, got %d", maxAgentEvents, total)
	}
}

func TestAppendEventEvictionStillMergesIntoTextHead(t *testing.T) {
	s := &SubAgent{ID: "sa-4359b", Status: StatusRunning}

	for i := 0; i < maxAgentEvents; i++ {
		if i%2 == 0 {
			s.appendEvent(AgentEvent{Type: AgentEventText, Text: fmt.Sprintf("T%03d", i)})
		} else {
			s.appendEvent(AgentEvent{Type: AgentEventReasoning, Text: fmt.Sprintf("R%03d", i)})
		}
	}
	s.appendEvent(AgentEvent{Type: AgentEventText, Text: "TRIGGER"})

	var want strings.Builder
	for i := 0; i < maxAgentEvents/10; i += 2 {
		want.WriteString(fmt.Sprintf("T%03d", i))
	}
	want.WriteString("T040")

	events := s.Events()
	if events[0].Type != AgentEventText || events[0].Text != want.String() {
		t.Fatalf("merge path regressed: got type %d text %q, want merged %q", events[0].Type, events[0].Text, want.String())
	}
}

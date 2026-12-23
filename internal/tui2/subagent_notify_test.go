package tui2

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/subagent"
)

// fakeIdleSource is a deterministic idleReportSource: reports are pushed by
// the test and drained with the same cutoff semantics as subagent.Manager.
type fakeIdleSource struct {
	wake chan struct{}

	mu       sync.Mutex
	queue    []subagent.IdleReport
	drains   int
	cutoffs  []time.Time
	silenced bool
	armed    int
}

func newFakeIdleSource() *fakeIdleSource {
	return &fakeIdleSource{wake: make(chan struct{}, 1)}
}

func (f *fakeIdleSource) IdleWakeCh() <-chan struct{} { return f.wake }

func (f *fakeIdleSource) DrainIdleReportsSince(cutoff time.Time) []subagent.IdleReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drains++
	f.cutoffs = append(f.cutoffs, cutoff)
	var fresh []subagent.IdleReport
	kept := f.queue[:0]
	for _, r := range f.queue {
		if r.At.After(cutoff) {
			fresh = append(fresh, r)
		} else {
			kept = append(kept, r)
		}
	}
	f.queue = kept
	return fresh
}

func (f *fakeIdleSource) ConsumeIdleWake() {}

func (f *fakeIdleSource) SilenceIdleReports() {
	f.mu.Lock()
	f.silenced = true
	f.queue = nil
	f.mu.Unlock()
}

func (f *fakeIdleSource) ArmIdleReports() {
	f.mu.Lock()
	f.silenced = false
	f.armed++
	f.mu.Unlock()
}

func (f *fakeIdleSource) push(reports ...subagent.IdleReport) {
	f.mu.Lock()
	f.queue = append(f.queue, reports...)
	f.mu.Unlock()
}

func (f *fakeIdleSource) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *fakeIdleSource) stats() (drains int, armed int, silenced bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drains, f.armed, f.silenced
}

type idleWakeBackend struct {
	*fakeBackend
	mu      sync.Mutex
	prompts []string
}

func (b *idleWakeBackend) RunTurn(_ context.Context, prompt string, _ TurnRequest) error {
	b.mu.Lock()
	b.prompts = append(b.prompts, prompt)
	b.mu.Unlock()
	return nil
}

func (b *idleWakeBackend) PromptCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.prompts)
}

func (b *idleWakeBackend) Prompt(i int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prompts[i]
}

func newIdleWakeShell(t *testing.T) (*Shell, *idleWakeBackend) {
	t.Helper()
	sim := newSim(t, 120, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &idleWakeBackend{fakeBackend: &fakeBackend{}}
	sh := New(Options{App: app, SessionName: "idle-wake", Backend: backend})
	startRun(t, app)
	return sh, backend
}

func waitPrompts(t *testing.T, backend *idleWakeBackend, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if backend.PromptCount() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	backend.mu.Lock()
	got := append([]string(nil), backend.prompts...)
	backend.mu.Unlock()
	t.Fatalf("timed out waiting for %d prompt(s), got %d: %q", want, len(got), got)
}

// US1-1/US1-2: several finishes while idle coalesce into ONE digest turn
// carrying id, name, status and summary for every report.
func TestSubagentIdleWakeBatchesReportsIntoOneDigestTurn(t *testing.T) {
	sh, backend := newIdleWakeShell(t)
	src := newFakeIdleSource()
	sh.startSubagentIdleWake(src)

	now := time.Now()
	src.push(
		subagent.IdleReport{ID: "agent-1", Name: "scout", Status: subagent.StatusCompleted, Summary: "found the parser", Result: "found the parser\nFULL-BODY-1", At: now},
		subagent.IdleReport{ID: "agent-2", Name: "tester", Status: subagent.StatusFailed, Summary: "suite red", Result: "suite red\nFULL-BODY-2", At: now},
		subagent.IdleReport{ID: "agent-3", Name: "writer", Status: subagent.StatusCompleted, At: now},
	)
	src.signal()

	waitPrompts(t, backend, 1)
	// Give a hypothetical second wake a chance to misfire before asserting.
	time.Sleep(100 * time.Millisecond)
	if got := backend.PromptCount(); got != 1 {
		t.Fatalf("prompt count = %d, want exactly 1 batched digest turn", got)
	}
	digest := backend.Prompt(0)
	for _, want := range []string{
		"3 sub-agent runs finished while you were idle",
		"=== agent-1 (scout): completed ===",
		"found the parser",
		"FULL-BODY-1",
		"=== agent-2 (tester): FAILED ===",
		"FULL-BODY-2",
		"=== agent-3 (writer): completed ===",
		// No preview-only teaser: the parent must not need wait_agent.
		"do not call wait_agent",
	} {
		if !strings.Contains(digest, want) {
			t.Errorf("digest missing %q:\n%s", want, digest)
		}
	}
	if drains, _, _ := src.stats(); drains != 1 {
		t.Fatalf("drain count = %d, want 1 (consume-once)", drains)
	}
	// U2: each drained report is also a subagent_done inbox item (summary as
	// the detail, the digest row as the open target), filed exactly once.
	items := sh.inbox.List()
	if len(items) != 3 || items[0].ID != "subagent:agent-1" || items[0].Title != "scout finished (completed)" ||
		items[0].Detail != "found the parser" || items[1].ID != "subagent:agent-2" || items[1].Detail != "suite red" || items[2].ID != "subagent:agent-3" {
		t.Fatalf("subagent_done items = %+v", items)
	}
	for _, it := range items {
		if it.Kind != InboxSubagentDone || it.Open == nil {
			t.Fatalf("item %+v must be a subagent_done row that opens the digest", it)
		}
	}
}

// US1-3: no idle wake while the parent is running; the in-run completion
// feed owns those reports.
func TestSubagentIdleWakeDoesNotFireWhileRunning(t *testing.T) {
	sh, backend := newIdleWakeShell(t)
	src := newFakeIdleSource()
	sh.startSubagentIdleWake(src)

	uiEval(t, sh.app, func() bool { sh.running = true; return true })
	defer uiEval(t, sh.app, func() bool { sh.running = false; return true })

	src.push(subagent.IdleReport{ID: "agent-1", Name: "scout", Status: subagent.StatusCompleted, Summary: "done", At: time.Now()})
	src.signal()

	time.Sleep(150 * time.Millisecond)
	if got := backend.PromptCount(); got != 0 {
		t.Fatalf("prompt count = %d, want 0 while running", got)
	}
	if drains, _, _ := src.stats(); drains != 0 {
		t.Fatalf("drain count = %d, want 0 while running (reports must stay for the in-run feed)", drains)
	}
}

// US1-4: a second wake edge never re-injects an already consumed report.
func TestSubagentIdleWakeIsConsumeOnce(t *testing.T) {
	sh, backend := newIdleWakeShell(t)
	src := newFakeIdleSource()
	sh.startSubagentIdleWake(src)

	src.push(subagent.IdleReport{ID: "agent-1", Name: "scout", Status: subagent.StatusCompleted, Summary: "done", At: time.Now()})
	src.signal()
	waitPrompts(t, backend, 1)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !uiEval(t, sh.app, func() bool { return sh.running }) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	src.signal()
	time.Sleep(150 * time.Millisecond)
	if got := backend.PromptCount(); got != 1 {
		t.Fatalf("prompt count = %d, want 1: the drained report must not wake twice", got)
	}
	if drains, _, _ := src.stats(); drains < 2 {
		t.Fatalf("drain count = %d, want >= 2", drains)
	}
}

// US1-4: cancelling silences the wake (no late self-wake); the next user
// submission re-arms it.
func TestSubagentIdleWakeCancelSilencesUntilNextSubmit(t *testing.T) {
	sh, backend := newIdleWakeShell(t)
	src := newFakeIdleSource()
	sh.startSubagentIdleWake(src)

	uiEval(t, sh.app, func() bool {
		sh.running = true
		sh.cancel = func() {}
		sh.CancelRun()
		return true
	})
	if _, _, silenced := src.stats(); !silenced {
		t.Fatal("CancelRun did not silence idle reports")
	}

	src.push(subagent.IdleReport{ID: "agent-1", Name: "late", Status: subagent.StatusCancelled, At: time.Now()})
	src.signal()
	time.Sleep(150 * time.Millisecond)
	if got := backend.PromptCount(); got != 0 {
		t.Fatalf("prompt count = %d after cancel, want 0", got)
	}

	uiEval(t, sh.app, func() bool { sh.running = false; return true })
	uiEval(t, sh.app, func() bool { sh.Submit("next question"); return true })
	waitPrompts(t, backend, 1)
	if armed := func() int { _, n, _ := src.stats(); return n }(); armed == 0 {
		t.Fatal("Submit did not re-arm idle reports")
	}
	if got := backend.Prompt(0); got != "next question" {
		t.Fatalf("first prompt = %q, want the user submission", got)
	}
}

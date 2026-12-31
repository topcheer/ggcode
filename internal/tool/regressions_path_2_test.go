// path regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/checkpoint"
)

// ---- from zz_r1d_job_path_lines_test.go ----

// The TUI's registries always wire RunCommand with a JobManager (builtin.go
// via interactive_core.go), so the production run_command never takes the
// cmd.Run()+streamingProgressWriter branch: it goes through
// executeWithAutoBackground -> streamJobOutput, which emits a 5-line window
// per 300 ms poll plus a final window on <-job.done, each carrying
// job.TotalLines. These tests pin that emission; the streaming-writer test
// above covers the other branch.

type jobEmit struct {
	text  string
	lines int
}

type jobEmitSink struct {
	mu    sync.Mutex
	emits []jobEmit
}

func (s *jobEmitSink) prog() commandProgress {
	return commandProgress{
		text: func(_, _, out string) {
			s.mu.Lock()
			s.emits = append(s.emits, jobEmit{text: out})
			s.mu.Unlock()
		},
		lines: func(_ string, n int) {
			s.mu.Lock()
			if len(s.emits) > 0 && s.emits[len(s.emits)-1].lines == 0 {
				s.emits[len(s.emits)-1].lines = n
			} else {
				s.emits = append(s.emits, jobEmit{lines: n})
			}
			s.mu.Unlock()
		},
	}
}

func (s *jobEmitSink) snapshot() []jobEmit {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]jobEmit(nil), s.emits...)
}

func (s *jobEmitSink) ctx() context.Context {
	p := s.prog()
	ctx := context.WithValue(context.Background(), ToolProgressKey{}, ToolProgressFunc(p.text))
	return context.WithValue(ctx, ToolProgressLinesKey{}, ToolProgressLinesFunc(p.lines))
}

// waitJobEmits blocks until the sink holds at least n window emits (text and
// count) or the deadline passes, then returns them.
func waitJobEmits(t *testing.T, s *jobEmitSink, n int) []jobEmit {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		all := s.snapshot()
		full := 0
		for _, e := range all {
			if e.text != "" && e.lines > 0 {
				full++
			}
		}
		if full >= n {
			return all
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d window emits; have %+v", n, all)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// checkJobWindows enforces the producer contract on every emitted window: a
// 5-line window at most, and a strictly positive, non-decreasing count that
// never exceeds the stream's final length.
func checkJobWindows(t *testing.T, emits []jobEmit, final int) {
	t.Helper()
	prev := 0
	for i, e := range emits {
		if e.text == "" || e.lines <= 0 {
			t.Fatalf("window %d must carry text and count: %+v", i, e)
		}
		if n := strings.Count(strings.TrimRight(e.text, "\n"), "\n"); n > 4 {
			t.Fatalf("window %d carries %d newlines, want a 5-line window at most: %q", i, n, e.text)
		}
		if e.lines < prev {
			t.Fatalf("window %d count %d is below the previous %d", i, e.lines, prev)
		}
		if e.lines > final {
			t.Fatalf("window %d count %d exceeds the stream's length %d", i, e.lines, final)
		}
		prev = e.lines
	}
	if len(emits) == 0 || emits[len(emits)-1].lines != final {
		t.Fatalf("final cumulative count = %+v, want %d", emits[len(emits)-1:], final)
	}
}

// streamJobOutput reads the count it reports from job.TotalLines under the
// job lock: every window carries the job's cumulative length at that moment,
// the finished window carries the final length, and nothing is emitted after
// the job is done.
func TestStreamJobOutputEmitsJobTotalLines(t *testing.T) {
	job := &CommandJob{
		ID:         "job-lines",
		Command:    "seq",
		Status:     CommandJobRunning,
		TotalLines: 42,
		Lines:      []string{"l3", "l4", "l5", "l6", "l7"},
		done:       make(chan struct{}),
	}
	sink := &jobEmitSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		streamJobOutput(ctx, job, time.Minute, sink.prog())
	}()

	// The first poll emits at once with the job's current total.
	first := waitJobEmits(t, sink, 1)
	if first[0].text != "[...] l3\nl4\nl5\nl6\nl7" || first[0].lines != 42 {
		t.Fatalf("first window = %+v, want the 5-line tail with count 42", first[0])
	}

	// The stream grows: the next poll reports the new total with the new tail.
	job.mu.Lock()
	job.TotalLines = 43
	job.Lines = append(job.Lines[1:], "l8")
	job.mu.Unlock()
	grown := waitJobEmits(t, sink, 2)
	if last := grown[len(grown)-1]; last.text != "[...] l4\nl5\nl6\nl7\nl8" || last.lines != 43 {
		t.Fatalf("grown window = %+v, want the shifted tail with count 43", last)
	}

	// The job completes: the final window is prefixed with the status and
	// carries the final length; then the streamer returns and stays quiet.
	job.mu.Lock()
	job.Status = CommandJobCompleted
	job.TotalLines = 44
	job.Lines = append(job.Lines[1:], "l9")
	job.mu.Unlock()
	close(job.done)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("streamJobOutput did not return after the job finished")
	}
	final := waitJobEmits(t, sink, 3)
	if last := final[len(final)-1]; last.text != "[completed] l5\nl6\nl7\nl8\nl9" || last.lines != 44 {
		t.Fatalf("final window = %+v, want the completed-prefixed tail with count 44", last)
	}
	time.Sleep(400 * time.Millisecond)
	if n := len(sink.snapshot()); n != len(final) {
		t.Fatalf("%d emits after the job finished, want %d", n, len(final))
	}
}

// Every production registry wires RunCommand{JobManager: ...}, so run_command
// in the TUI streams through the job path: a 5-line window per 300 ms poll
// (never per line) plus the final window, each reporting job.TotalLines.
func TestRunCommandJobPathReportsTotalLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based loop test is unix-only")
	}
	dir := t.TempDir()
	mgr := NewCommandJobManager(dir)
	rc := RunCommand{WorkingDir: dir, JobManager: mgr}
	sink := &jobEmitSink{}
	input := json.RawMessage(`{"command": "for i in $(seq 1 300); do echo line-$i; sleep 0.01; done", "timeout": 60}`)
	started := time.Now()
	res, err := rc.Execute(sink.ctx(), input)
	if err != nil {
		t.Fatalf("run_command: %v", err)
	}
	if res.IsError {
		t.Fatalf("run_command failed: %s", res.Content)
	}
	emits := sink.snapshot()
	elapsed := time.Since(started)
	// One window per 300 ms poll (plus the final one): far fewer than the
	// 300 lines. The expected count follows the measured duration, since a
	// loaded machine stretches the 10 ms sleeps.
	want := int(elapsed/(300*time.Millisecond)) + 2
	if n := len(emits); n < want-2 || n > want+3 {
		t.Fatalf("a 300-line command at 10 ms per line (%s) must emit ~%d windows, got %d", elapsed, want, n)
	}
	checkJobWindows(t, emits, 300)
	if last := emits[len(emits)-1]; !strings.HasPrefix(last.text, "[completed] ") || !strings.Contains(last.text, "line-300") {
		t.Fatalf("final window = %q, want the completed tail showing line-300", last.text)
	}
	if jobs := mgr.List(); len(jobs) != 0 {
		t.Fatalf("run_command must forget the finished job; %d jobs remain: %+v", len(jobs), jobs)
	}
}

// wait_command reports the snapshot's TotalLines next to its bounded tail
// window on every poll, so a paused row can count what the job streamed.
func TestWaitCommandEmitsSnapshotTotalLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based loop test is unix-only")
	}
	dir := t.TempDir()
	mgr := NewCommandJobManager(dir)
	snap, err := mgr.Start(context.Background(), "for i in $(seq 1 25); do echo line-$i; sleep 0.02; done", false, time.Minute)
	if err != nil {
		t.Fatalf("start job: %v", err)
	}
	sink := &jobEmitSink{}
	input := json.RawMessage(fmt.Sprintf(`{"job_id": %q, "wait_seconds": 5, "description": "test"}`, snap.ID))
	res, err := WaitCommandTool{Manager: mgr}.Execute(sink.ctx(), input)
	if err != nil {
		t.Fatalf("wait_command: %v", err)
	}
	if res.IsError {
		t.Fatalf("wait_command failed: %s", res.Content)
	}
	final, err := mgr.Read(snap.ID, 5, 0)
	if err != nil {
		t.Fatalf("read job: %v", err)
	}
	if final.Status != CommandJobCompleted || final.TotalLines != 25 {
		t.Fatalf("job ended %s with %d lines, want completed with 25", final.Status, final.TotalLines)
	}
	emits := sink.snapshot()
	if len(emits) == 0 {
		t.Fatal("wait_command emitted nothing")
	}
	for i, e := range emits {
		// The first poll can precede the job's first output: an empty tail
		// window with count 0 is the honest report then (nothing streamed).
		if e.lines == 0 && e.text == "[...] " && i == 0 {
			continue
		}
		if e.text == "" || e.lines <= 0 || e.lines > final.TotalLines {
			t.Fatalf("poll %d = %+v, want a tail window with 1..%d lines", i, e, final.TotalLines)
		}
		if n := strings.Count(strings.TrimRight(e.text, "\n"), "\n"); n > 4 {
			t.Fatalf("poll %d carries %d newlines, want a 5-line tail at most: %q", i, n, e.text)
		}
	}
	// The last poll saw the finished job: its count is the job's final length.
	if last := emits[len(emits)-1]; last.lines != final.TotalLines {
		t.Fatalf("final count = %d, want the job's TotalLines %d", last.lines, final.TotalLines)
	}
}

// ---- from zz_why_test.go ----

func newWhyFixture(t *testing.T) (*checkpoint.Manager, Why) {
	t.Helper()
	mgr := checkpoint.NewManager(50)
	mgr.StartRun("run-1")
	mgr.SetActiveIntent(checkpoint.EditIntent{
		TaskID:    "task-42",
		TaskDesc:  "Add rate limiting to the auth store",
		Rationale: "prevent credential-stuffing lockouts on the login endpoint",
	})
	mgr.SaveWithExistence("internal/auth/store.go", "old", "new", "edit_file", true)
	w := Why{Checkpoints: mgr, Workspace: "/w"}
	return mgr, w
}

func TestWhyCheckpointProvenanceHit(t *testing.T) {
	_, w := newWhyFixture(t)
	res, err := w.Execute(context.Background(), json.RawMessage(`{"target":"internal/auth/store.go:57"}`))
	if err != nil || res.IsError {
		t.Fatalf("execute failed: %v / %+v", err, res)
	}
	for _, want := range []string{"task-42", "Add rate limiting", "credential-stuffing"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("provenance output missing %q:\n%s", want, res.Content)
		}
	}
}

func TestWhySuffixPathMatch(t *testing.T) {
	_, w := newWhyFixture(t)
	res, err := w.Execute(context.Background(), json.RawMessage(`{"target":"auth/store.go"}`))
	if err != nil || res.IsError {
		t.Fatalf("execute failed: %v / %+v", err, res)
	}
	if !strings.Contains(res.Content, "task-42") {
		t.Fatalf("suffix path must still match checkpoint provenance:\n%s", res.Content)
	}
}

func TestWhyGracefulDegradationNoWiring(t *testing.T) {
	// No checkpoints and no registry: degrade to a clear, non-error answer.
	w := Why{}
	res, err := w.Execute(context.Background(), json.RawMessage(`{"target":"gone/file.go"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("degradation must not be an error: %+v", res)
	}
	if !strings.Contains(res.Content, "No checkpoint provenance") {
		t.Fatalf("degradation text missing:\n%s", res.Content)
	}
}

func TestWhyLazyCheckpointViaRegistry(t *testing.T) {
	// Production wiring shape: checkpoints attached to the registry (as
	// Agent.SetCheckpointManager now does); the Why tool resolves them
	// lazily at call time.
	mgr := checkpoint.NewManager(50)
	mgr.StartRun("run-r")
	mgr.SetActiveIntent(checkpoint.EditIntent{
		TaskID:   "task-lazy",
		TaskDesc: "Wire why via registry",
	})
	mgr.SaveWithExistence("pkg/service.go", "old", "new", "edit_file", true)

	reg := NewRegistry()
	reg.SetCheckpoints(mgr)
	w := Why{Registry: reg}
	res, err := w.Execute(context.Background(), json.RawMessage(`{"target":"pkg/service.go"}`))
	if err != nil || res.IsError {
		t.Fatalf("execute failed: %v / %+v", err, res)
	}
	if !strings.Contains(res.Content, "task-lazy") {
		t.Fatalf("lazy registry lookup must resolve provenance:\n%s", res.Content)
	}
}

func TestWhyUnwiredCheckpointsFallsThrough(t *testing.T) {
	// Checkpoints wired but no provenance for the path -> falls through to
	// transcript search; with no session index in-process it must still be
	// a clean informational answer.
	mgr := checkpoint.NewManager(10)
	mgr.StartRun("run-2")
	mgr.SetActiveIntent(checkpoint.EditIntent{TaskID: "t", TaskDesc: "unrelated"})
	mgr.SaveWithExistence("other/file.go", "a", "b", "edit_file", true)
	w := Why{Checkpoints: mgr}
	res, err := w.Execute(context.Background(), json.RawMessage(`{"target":"auth/store.go"}`))
	if err != nil || res.IsError {
		t.Fatalf("execute failed: %v / %+v", err, res)
	}
	if strings.Contains(res.Content, "task-42") || strings.Contains(res.Content, "unrelated") {
		t.Fatalf("must not surface unrelated tasks:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "auth/store.go") {
		t.Fatalf("fallback must name the unresolved path:\n%s", res.Content)
	}
}

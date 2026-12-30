// reread regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package subagent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue5013_reread_test.go ----

func readArgs(t *testing.T, path string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// issue5013LoopRunner re-reads the same file forever until the context dies;
// it models the sa-2/sa-3 runaway shape.
type issue5013LoopRunner struct{}

func (r *issue5013LoopRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	args := `{"path":"big.go"}`
	for i := 0; i < 50; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		onEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t", Name: "read_file", Arguments: json.RawMessage(args)}})
		time.Sleep(2 * time.Millisecond)
	}
	return nil
}

func TestIssue5013RereadBreaker_TerminatesLoopingRunner(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 10 * time.Second})
	id := mgr.Spawn("looper", "task", "task", nil, context.Background())

	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return &issue5013LoopRunner{}
		},
	})

	sa, ok := mgr.Get(id)
	if !ok {
		t.Fatal("sub-agent record missing after Run")
	}
	if sa.Error == nil || !strings.Contains(sa.Error.Error(), "reread breaker") {
		t.Fatalf("run error = %v, want reread-breaker termination", sa.Error)
	}
	if !strings.Contains(sa.Error.Error(), "big.go") {
		t.Fatalf("termination error must name the looped path: %v", sa.Error)
	}
}

// ---- from zz_issue5790_test.go ----

func TestIssue5790ApplyPatchResetsRereadWindow(t *testing.T) {
	b := newRereadBreakerWithPolicy(RereadPolicyDefault)
	read := mustArgs5790(t, map[string]any{"path": "main.go"})
	patch := mustArgs5790(t, map[string]any{
		"type": "update_file",
		"path": "main.go",
		"diff": "*** Begin Patch\n*** Update File: main.go\n@@\n-old\n+new\n*** End Patch",
	})

	// The #5790 shape: read, edit (apply_patch), verify-read, edit,
	// verify-read. Each apply_patch mutation must reset the same-path read
	// window like edit_file does, so legitimate verification reads never
	// trip the strict breaker.
	for round := 0; round < 3; round++ {
		for i := 1; i <= 3; i++ {
			if _, _, action := b.recordAction("read_file", read); action != rereadNone {
				t.Fatalf("round %d read #%d: action=%v, want none", round, i, action)
			}
		}
		if _, _, action := b.recordAction("apply_patch", patch); action != rereadNone {
			t.Fatalf("round %d apply_patch: action=%v, want none", round, action)
		}
	}
	if b.tripped != "" {
		t.Fatalf("breaker tripped on %q: apply_patch edits must reset the reread window (#5790)", b.tripped)
	}
}

func TestIssue5790ApplyPatchMakesToolsetEditable(t *testing.T) {
	// runIsReadOnly drives RereadPolicyAuto: a toolset whose only mutation
	// is apply_patch is NOT read-only - Auto must resolve it to the strict
	// breaker, not the research calibration.
	if runIsReadOnly([]string{"apply_patch"}, nil) {
		t.Fatal("allowedTools=[apply_patch] must count as an editable run: apply_patch mutates source (#5790)")
	}
}

func mustArgs5790(t *testing.T, m map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return string(raw)
}

// ---- from zz_reread_paging_test.go ----

func windowArgs(t *testing.T, path string, offset, limit int) string {
	t.Helper()
	args := map[string]any{"path": path}
	if offset > 0 {
		args["offset"] = offset
	}
	if limit > 0 {
		args["limit"] = limit
	}
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The incident shape: a review run paging manager.go with disjoint windows
// (offset/limit 380/180, 560/120, 680/130, 810/300) was terminated on the
// fourth read by the path-only breaker.
func TestRereadBreakerPagingThroughAFileNeverTrips(t *testing.T) {
	for _, policy := range []RereadPolicy{RereadPolicyDefault, RereadPolicyResearch} {
		b := newRereadBreakerWithPolicy(policy)
		for _, pg := range [][2]int{{380, 180}, {560, 120}, {680, 130}, {810, 300}, {1110, 300}, {1410, 300}, {1710, 300}, {2010, 300}} {
			if path, n, action := b.recordAction("read_file", windowArgs(t, "manager.go", pg[0], pg[1])); action != rereadNone {
				t.Fatalf("policy %v: page %v counted as reread %d of %q", policy, pg, n, path)
			}
		}
		// A page that merely straddles the previous page's end (the tail of
		// the last page plus new lines) is still forward progress.
		if _, _, action := b.recordAction("read_file", windowArgs(t, "manager.go", 2200, 300)); action != rereadNone {
			t.Fatalf("policy %v: straddling page counted as a reread", policy)
		}
	}
}

// The loop shape still trips: the same window four times (strict) / past the
// research limits, and so does a window that drifted a few lines over the
// same lines.
func TestRereadBreakerSameLinesStillTrip(t *testing.T) {
	b := newRereadBreakerWithPolicy(RereadPolicyDefault)
	for i := 1; i <= 3; i++ {
		if _, n, action := b.recordAction("read_file", windowArgs(t, "big.go", 380, 180)); action != rereadNone {
			t.Fatalf("strict trip at read %d, want 3 re-reads allowed", n)
		}
	}
	path, n, action := b.recordAction("read_file", windowArgs(t, "big.go", 380, 180))
	if action != rereadTrip || path != "big.go" || n != 4 {
		t.Fatalf("same window: action=%v path=%q n=%d, want trip at 4 for big.go", action, path, n)
	}
	// Drifting windows over the same lines: 380/180 then 390/180 (170 of 180
	// lines already read) counts, so the loop trips on its 4th re-read.
	b = newRereadBreakerWithPolicy(RereadPolicyDefault)
	tripAt := 0
	for i := 0; i < 6 && tripAt == 0; i++ {
		for _, off := range []int{380, 390} {
			if _, n, action := b.recordAction("read_file", windowArgs(t, "a.go", off, 180)); action == rereadTrip {
				tripAt = n
				break
			}
		}
	}
	if tripAt != 4 {
		t.Fatalf("drifting windows: trip at %d, want 4", tripAt)
	}
	b = newRereadBreakerWithPolicy(RereadPolicyDefault)
	for i := 1; i <= 5; i++ {
		if _, _, action := b.recordAction("read_file", windowArgs(t, "b.go", 100*i, 100)); action != rereadNone {
			t.Fatalf("adjacent pages %d-100 counted as rereads", i)
		}
	}
	// A page overlapping the previous one by less than half is progress.
	if _, _, action := b.recordAction("read_file", windowArgs(t, "b.go", 540, 200)); action != rereadNone {
		t.Fatal("40% overlap counted as a reread")
	}
}

// A whole-file read after windowed reads, or twice in a row, is a re-read
// (it covers lines already in context); the first whole-file read is not.
// The count opens on the first read, so the limits keep their documented
// meaning ("read more than 3 times").
func TestRereadBreakerWholeFileRereadsCount(t *testing.T) {
	b := newRereadBreakerWithPolicy(RereadPolicyDefault)
	if _, _, action := b.recordAction("read_file", windowArgs(t, "c.go", 0, 0)); action != rereadNone || b.counts["c.go"] != 1 {
		t.Fatalf("first whole-file read: action=%v count=%d, want counted once", action, b.counts["c.go"])
	}
	if _, _, action := b.recordAction("read_file", windowArgs(t, "c.go", 0, 0)); action != rereadNone || b.counts["c.go"] != 2 {
		t.Fatalf("second whole-file read: action=%v count=%d, want counted twice", action, b.counts["c.go"])
	}
	// Windowed reads first, then the whole file: covered lines count.
	b = newRereadBreakerWithPolicy(RereadPolicyDefault)
	b.recordAction("read_file", windowArgs(t, "d.go", 1, 100))
	if _, _, action := b.recordAction("read_file", windowArgs(t, "d.go", 0, 0)); action != rereadNone || b.counts["d.go"] != 2 {
		t.Fatalf("whole file after a window: action=%v count=%d, want counted", action, b.counts["d.go"])
	}
	// Offset past everything read so far is new ground even without a limit.
	b = newRereadBreakerWithPolicy(RereadPolicyDefault)
	b.recordAction("read_file", windowArgs(t, "e.go", 1, 100))
	if _, _, action := b.recordAction("read_file", windowArgs(t, "e.go", 101, 0)); action != rereadNone || b.counts["e.go"] != 1 {
		t.Fatalf("tail read after a window: action=%v count=%d, want no re-read", action, b.counts["e.go"])
	}
}

// multi_file_read: each file's window is tracked on its own path; an edit
// resets every path's coverage and count.
func TestRereadBreakerMultiFileReadAndEditReset(t *testing.T) {
	b := newRereadBreakerWithPolicy(RereadPolicyDefault)
	multi := `{"files":[{"path":"x.go","offset":1,"limit":50},{"path":"y.go","offset":1,"limit":50},{"path":"x.go","offset":51,"limit":50}]}`
	if _, _, action := b.recordAction("multi_file_read", multi); action != rereadNone {
		t.Fatal("first multi-file read counted")
	}
	// Same call again: x.go's two windows and y.go's window are all re-reads
	// (counted per path, no verdict yet under the strict policy).
	if _, _, action := b.recordAction("multi_file_read", multi); action != rereadNone {
		t.Fatal("second multi-file read must only count")
	}
	if _, n, action := b.recordAction("multi_file_read", multi); action != rereadTrip || n != 4 {
		t.Fatalf("third multi-file read: action=%v n=%d, want trip at x.go 4", action, n)
	}
	// An edit resets coverage: the same windows are fresh again.
	b.recordAction("edit_file", `{"file_path":"x.go"}`)
	if _, _, action := b.recordAction("multi_file_read", multi); action != rereadNone {
		t.Fatal("read after edit counted as a reread")
	}
}

// Numeric arguments arrive as float64 from json.Unmarshal and as Go ints from
// internal callers; both must resolve to the same window.
func TestRereadWindowOfArgTypes(t *testing.T) {
	a := rereadWindowOf(float64(380), float64(180))
	b := rereadWindowOf(380, 180)
	if a != b || a != (rereadWindow{start: 380, end: 559}) {
		t.Fatalf("window mismatch: %+v vs %+v", a, b)
	}
	if w := rereadWindowOf(nil, nil); w != (rereadWindow{start: 1, end: rereadEOF}) {
		t.Fatalf("no offset/limit must be the whole file: %+v", w)
	}
	if w := rereadWindowOf(0.0, 10.0); w != (rereadWindow{start: 1, end: 10}) {
		t.Fatalf("offset 0 must mean the first line: %+v", w)
	}
}

package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// Concurrent tool batches announce each call the moment it returns, in
// completion order (#6336): the row stops spinning and freezes its duration
// at once, the body says the result is pending, and the processed result -
// which travels later, in call order - attaches to the same row. Nothing is
// rendered twice, a finish notice for a call without a start event creates no
// row, and the row is not "done" until the result landed.
func TestToolFinishedParksRowUntilResultArrives(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "tool-finished", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	read := provider.ToolCallDelta{ID: "c1", Name: "read_file", Arguments: []byte(`{"path":"a.go"}`)}
	make := provider.ToolCallDelta{ID: "c2", Name: "run_command", Arguments: []byte(`{"command":"make"}`)}

	type row struct {
		running, finished, done, isErr bool
		result, body, suffix           string
		dur                            time.Duration
	}
	snapshot := func(id string) row {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == id {
				return row{
					running: e.Tool.Running, finished: e.Tool.Finished, done: e.Done, isErr: e.Tool.IsError,
					result: e.Tool.Result, body: sh.toolBodyEmptyItem(&e.Tool).text, suffix: sh.toolHeaderSuffix(e),
					dur: e.Tool.Duration,
				}
			}
		}
		return row{body: "<missing>"}
	}

	// c2 (started after c1) returns first, c1 is still running.
	got := uiEval(t, app, func() []row {
		sh.applyToolCallDone(read)
		sh.applyToolCallDone(make)
		// A finish notice for a call nobody started creates no row.
		sh.applyToolFinished(provider.ToolCallDelta{ID: "ghost", Name: "read_file"}, false)
		sh.applyToolFinished(make, false)
		return []row{snapshot("c1"), snapshot("c2"), snapshot("ghost")}
	})
	c1, c2, ghost := got[0], got[1], got[2]
	if !c1.running || c1.finished || c1.done || !strings.Contains(c1.suffix, "running") {
		t.Fatalf("c1 while c2 finished: %+v, want still running", c1)
	}
	if c2.running || !c2.finished || c2.done || c2.isErr || c2.result != "" || c2.dur <= 0 {
		t.Fatalf("c2 after its finish notice: %+v, want parked (not running, not done, duration frozen, no result)", c2)
	}
	if c2.body != "waiting for result…" {
		t.Fatalf("parked body = %q, want the pending-result placeholder (not %q)", c2.body, "no output")
	}
	if strings.Contains(c2.suffix, "running") || c2.suffix == "" {
		t.Fatalf("parked suffix = %q, want the frozen duration and no running marker", c2.suffix)
	}
	if ghost.body != "<missing>" {
		t.Fatalf("a finish notice without a start event rendered a row: %+v", ghost)
	}

	// The results arrive in call order and attach to the parked row in place.
	frozen := c2.dur
	type after struct {
		rows  []row
		count int
	}
	got2 := uiEval(t, app, func() after {
		sh.applyToolResult(read, "package a", false)
		sh.applyToolResult(make, "ok", false)
		count := 0
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				count++
			}
		}
		return after{rows: []row{snapshot("c1"), snapshot("c2")}, count: count}
	})
	if got2.count != 2 {
		t.Fatalf("tool rows = %d, want 2 (results must attach, not append)", got2.count)
	}
	c1, c2 = got2.rows[0], got2.rows[1]
	if c1.running || c1.finished || !c1.done || c1.result != "package a" || c1.dur <= 0 {
		t.Fatalf("c1 after its result: %+v, want done with the result and a duration", c1)
	}
	if c2.running || c2.finished || !c2.done || c2.result != "ok" || c2.dur != frozen {
		t.Fatalf("c2 after its result: %+v, want done, result attached, duration kept at %v", c2, frozen)
	}
	if c2.body == "waiting for result…" || c2.body == "" {
		t.Fatalf("c2 body after the result = %q", c2.body)
	}
}

// A finish notice carries the raw error flag so a failed call reads "failed"
// right away instead of spinning until the batch's results arrive.
func TestToolFinishedMarksFailedCall(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "tool-finished-err", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	got := uiEval(t, app, func() []interface{} {
		sh.applyToolCallDone(provider.ToolCallDelta{ID: "e1", Name: "run_command", Arguments: []byte(`{"command":"false"}`)})
		sh.applyToolFinished(provider.ToolCallDelta{ID: "e1", Name: "run_command"}, true)
		var e *Entry
		for _, cand := range sh.entries {
			if cand.Kind == EntryTool && cand.Tool.ID == "e1" {
				e = cand
			}
		}
		if e == nil {
			return []interface{}{"missing"}
		}
		return []interface{}{e.Tool.IsError, e.Tool.Running, e.Tool.Finished, sh.toolHeaderSuffix(e), sh.entryRoleColor(e)}
	})
	if got[0] != true || got[1] != false || got[2] != true {
		t.Fatalf("failed finish notice: isErr=%v running=%v finished=%v", got[0], got[1], got[2])
	}
	if suffix, ok := got[3].(string); !ok || !strings.Contains(suffix, "failed") {
		t.Fatalf("suffix = %v, want the failed marker", got[3])
	}
}

package agent

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// The research-synthesis gate reads overseer.searchCalls+fetchCalls, but the
// counter had no writer (c6cd35d84 removed recordToolCall), so it never fired.
func TestResearchGateCountsSuccessfulRetrievalCalls(t *testing.T) {
	a := NewAgent(&mockProvider{}, nil, "", 1)
	a.resetOverseer("research the parser designs and compare them")
	if !a.overseer.researchMode {
		t.Fatal("research task must enable research mode")
	}

	okResult := tool.Result{Content: "results"}
	errResult := tool.Result{IsError: true, Content: "boom"}
	for i := 0; i < researchReportGateMinCalls-1; i++ {
		a.runGuardZoneWatchers(provider.ToolCallDelta{Name: "web_search"}, okResult, 0, nil)
	}
	if got := a.overseer.retrievalCalls(); got != researchReportGateMinCalls-1 {
		t.Fatalf("retrieval calls after %d searches = %d", researchReportGateMinCalls-1, got)
	}
	// errors and non-retrieval tools do not count
	a.runGuardZoneWatchers(provider.ToolCallDelta{Name: "web_fetch"}, errResult, 0, nil)
	a.runGuardZoneWatchers(provider.ToolCallDelta{Name: "read_file"}, okResult, 0, nil)
	a.runGuardZoneWatchers(provider.ToolCallDelta{Name: "code_execution"}, okResult, 0, nil)
	if got := a.overseer.retrievalCalls(); got != researchReportGateMinCalls-1 {
		t.Fatalf("errors / non-retrieval tools must not count, got %d", got)
	}

	// the Nth successful retrieval call trips the gate
	a.runGuardZoneWatchers(provider.ToolCallDelta{Name: "web_fetch"}, okResult, 0, nil)
	msg := researchReportGate(a.overseer.researchMode, a.overseer.retrievalCalls(), researchReportGateMinCalls, a.overseer.reportGateFired)
	if msg == "" {
		t.Fatalf("gate must fire after %d successful retrieval calls (got %d)", researchReportGateMinCalls, a.overseer.retrievalCalls())
	}
	if !strings.Contains(msg, "[Research Synthesis Gate]") {
		t.Fatalf("unexpected gate message: %q", msg)
	}
	a.overseer.reportGateFired = true
	if msg := researchReportGate(a.overseer.researchMode, a.overseer.retrievalCalls(), researchReportGateMinCalls, a.overseer.reportGateFired); msg != "" {
		t.Fatal("gate must fire only once per run")
	}

	// a new run resets the counter, so the gate can fire again
	a.resetOverseer("research something else")
	if got := a.overseer.retrievalCalls(); got != 0 {
		t.Fatalf("resetOverseer must zero the retrieval counter, got %d", got)
	}
}

func TestResearchGateDirectCounter(t *testing.T) {
	o := newOverseerState()
	o.noteRetrievalCall("web_search", false)
	o.noteRetrievalCall("web_fetch", false)
	o.noteRetrievalCall("web_search", true)
	o.noteRetrievalCall("grep", false)
	o.mu.Lock()
	sc, fc := o.searchCalls, o.fetchCalls
	o.mu.Unlock()
	if sc != 1 || fc != 1 {
		t.Fatalf("counters: search=%d fetch=%d, want 1/1 (errors excluded)", sc, fc)
	}
}

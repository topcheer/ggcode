package tui2

import (
	"fmt"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// A hosted WebUI reads the agent snapshot from its WebSocket connection
// goroutine (handleChatWS -> SetAgentSnapshotFn) while the UI thread inserts
// and prunes agents. s.agents / s.agentOrder have no lock of their own, so
// the snapshot has to be produced on the UI thread (AgentSnapshotSync); a
// direct AgentSnapshot() from the reader goroutine is a data race that the
// runtime turns into "concurrent map read and map write" under load.
func TestAgentSnapshotSyncMatchesUIThreadState(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agents-snapshot-sync", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	// More terminals than the tracker keeps, so the next update prunes
	// (deletes from the map) while the off-thread reader is running.
	const n = maxTrackedTerminalAgents + 10
	for i := 0; i < n; i++ {
		sh.HandleAgentUpdate(AgentUpdate{ID: fmt.Sprintf("sa-%d", i), Name: "worker", Kind: "subagent", Status: "working"})
	}
	waitForUI(t, app, "agents tracked", func() bool { return len(sh.agentOrder) == n })
	for i := 0; i < n; i++ {
		sh.HandleAgentUpdate(AgentUpdate{ID: fmt.Sprintf("sa-%d", i), Kind: "subagent", Status: "done", Done: true})
	}
	waitForUI(t, app, "terminal agents pruned", func() bool { return len(sh.agentOrder) == maxTrackedTerminalAgents })

	// The reader stands in for the WebSocket connection goroutine.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = sh.AgentSnapshotSync()
		}
	}()

	// Insert + complete + prune rounds on the UI thread while it reads.
	for round := 0; round < 3; round++ {
		for i := 0; i < 20; i++ {
			sh.HandleAgentUpdate(AgentUpdate{ID: fmt.Sprintf("sa-r%d-%d", round, i), Kind: "subagent", Status: "working"})
		}
		for i := 0; i < 20; i++ {
			sh.HandleAgentUpdate(AgentUpdate{ID: fmt.Sprintf("sa-r%d-%d", round, i), Kind: "subagent", Status: "done", Done: true})
		}
		uiEval(t, app, func() bool { sh.pruneTerminalAgents(); return true })
	}
	close(stop)
	wg.Wait()

	// The synchronous snapshot describes exactly the UI-thread state and is
	// never nil while the loop runs (an empty slice, like AgentSnapshot).
	want := uiEval(t, app, func() int { return len(sh.agentOrder) })
	got := sh.AgentSnapshotSync()
	if got == nil {
		t.Fatal("AgentSnapshotSync returned nil for a running loop, want a (possibly empty) slice")
	}
	if len(got) != want {
		t.Fatalf("AgentSnapshotSync returned %d agents, UI thread tracks %d", len(got), want)
	}
	for _, st := range got {
		if sh.agents[st.ID] == nil {
			t.Fatalf("snapshot carries agent %q the UI thread no longer tracks", st.ID)
		}
	}
}

// AgentSnapshotSync answers from the calling goroutine when the loop is not
// running yet (s.ui runs inline before Ready), so a host wiring the WebUI
// before Run still gets the current state instead of a 5 s stall.
func TestAgentSnapshotSyncBeforeLoopRuns(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agents-snapshot-pre", Backend: &fakeBackend{}})
	sh.agents = map[string]*AgentState{"sa-pre": {ID: "sa-pre", Name: "early", Kind: "subagent"}}
	sh.agentOrder = []string{"sa-pre"}
	got := sh.AgentSnapshotSync()
	if len(got) != 1 || got[0].ID != "sa-pre" {
		t.Fatalf("AgentSnapshotSync before Run = %+v, want the one tracked agent", got)
	}
}

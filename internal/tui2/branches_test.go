package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestBranchRewindAndBranchesPanel(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var ops []string
	opened := ""
	sh := New(Options{
		App: app, SessionName: "Original", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "orig", Title: "Original", Detail: "demo · now"},
		},
		ActiveSessionID: "orig",
		OnSessionBranch: func(dropRounds int, rewind bool) (BranchResult, error) {
			mu.Lock()
			ops = append(ops, fmt.Sprintf("rewind=%v drop=%d", rewind, dropRounds))
			mu.Unlock()
			if rewind {
				return BranchResult{
					Summary: SessionSummary{ID: "rw1", Title: "Rewind (-1 turns): Original", Detail: "demo · current"},
					Messages: []Message{
						{Role: "user", Text: "earlier prompt"},
						{Role: "assistant", Text: "earlier answer"},
					},
				}, nil
			}
			return BranchResult{
				Summary: SessionSummary{ID: "br1", Title: "Branch (-2 turns): Original", Detail: "demo · current"},
				Messages: []Message{
					{Role: "user", Text: "branched prompt"},
					{Role: "assistant", Text: "branched answer"},
				},
			}, nil
		},
		OnSessionBranches: func() []BranchInfo {
			return []BranchInfo{
				{ID: "parent", Title: "Parent session", Detail: "forked at msg 0", Relation: "parent"},
				{ID: "orig", Title: "Original", Detail: "forked at msg 0", Relation: "sibling", Current: true},
				{ID: "child", Title: "Child branch", Detail: "forked at msg 4", Relation: "child"},
			}
		},
		OnSessionSelect: func(id string) {
			mu.Lock()
			opened = id
			mu.Unlock()
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/branch 2")
	waitText(t, app, sim, "branched answer")
	waitForUI(t, app, "branch applied", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(ops) != 1 || ops[0] != "rewind=false drop=2" || sh.activeSess != "br1" {
			return false
		}
		return len(sh.entries) == 2 && sh.entries[0].Text == "branched prompt" && sh.entries[1].Text == "branched answer"
	})

	typeAndEnter(sim, "/rewind")
	waitText(t, app, sim, "earlier answer")
	waitForUI(t, app, "rewind applied", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(ops) != 2 || ops[1] != "rewind=true drop=1" || sh.activeSess != "rw1" {
			return false
		}
		return len(sh.entries) == 2 && sh.entries[0].Text == "earlier prompt" && sh.entries[1].Text == "earlier answer"
	})

	typeAndEnter(sim, "/branches")
	waitText(t, app, sim, "Branches")
	waitText(t, app, sim, "● Original · sibling")
	waitText(t, app, sim, "Child branch · child")
	sim.InjectKeyBytes([]byte("child"))
	waitText(t, app, sim, "relation: child")
	clickText(t, sim, app, "Switch")
	waitForUI(t, app, "branch panel switched", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return opened == "child" && sh.branchesPanel == nil
	})

	typeAndEnter(sim, "/branch-switch parent")
	waitForUI(t, app, "branch-switch by id", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return opened == "parent"
	})
	_ = strings.Contains
}

package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestDiagnosticSlashCommands(t *testing.T) {
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var calls []string
	sh := New(Options{
		App: app, SessionName: "diag", Backend: &fakeBackend{},
		OnDiagnostic: func(kind, arg string) (string, error) {
			mu.Lock()
			calls = append(calls, kind+"|"+arg)
			mu.Unlock()
			switch kind {
			case "evidence":
				return "1 citation(s) — claim ← bash: file.go:10", nil
			case "why":
				return "Decision 1: chose bash because args matched", nil
			case "refusals":
				return "Persisted user refusals: none", nil
			case "traj":
				return "Trajectory learnings (1):\n  1. [pattern] prefer small diffs", nil
			case "export-training":
				return "Exported 2 training sample(s).", nil
			case "runreport":
				return "Run report: score 0.91", nil
			case "cost":
				return "Session Cost Breakdown:\nTotal tokens: 1.2k", nil
			case "knight":
				return "Knight status: idle", nil
			case "lanchat":
				return "LAN chat node: node-1", nil
			case "fail":
				return "", fmt.Errorf("boom")
			}
			return "", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	for _, tc := range []struct {
		cmd, want string
	}{
		{"/evidence", "1 citation(s)"},
		{"/why 3", "Decision 1"},
		{"/refusals clear", "Persisted user refusals: none"},
		{"/traj list", "prefer small diffs"},
		{"/runreport all", "score 0.91"},
		{"/export-training", "Exported 2 training sample(s)."},
		{"/cost", "Total tokens: 1.2k"},
		{"/knight status", "Knight status: idle"},
		{"/lanchat peers", "LAN chat node: node-1"},
	} {
		typeAndEnter(sim, tc.cmd)
		waitForUI(t, app, tc.cmd, func() bool {
			if len(sh.entries) == 0 {
				return false
			}
			last := sh.entries[len(sh.entries)-1]
			return last.Kind == EntrySystem && strings.Contains(last.Text, tc.want)
		})
	}
	mu.Lock()
	got := strings.Join(calls, ",")
	mu.Unlock()
	want := "evidence|,why|3,refusals|clear,traj|list,runreport|all,export-training|,cost|,knight|status,lanchat|peers"
	if got != want {
		t.Fatalf("diagnostic calls = %q want %q", got, want)
	}
}

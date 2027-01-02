package peers

import (
	"strings"
	"testing"
)

// A seat is working while its children run (owner request 2027-01-02,
// child_activity.go): the displayed status follows the sub-agents /
// teammates, the routing does not.

// TestFleetSeatIsWorkingWhileItsChildrenRun: an idle seat goes working the
// moment its host reports a child, keeps its clock from the first one, and
// goes idle when the last one ends - silently: no main turn happened, so no
// "finished its turn without posting" row.
func TestFleetSeatIsWorkingWhileItsChildrenRun(t *testing.T) {
	f, _ := loopFleet(t, 6)
	timers := useFinishedTimers(f)
	a, _ := f.Agent("dev")
	if a.Status != StatusIdle {
		t.Fatalf("fixture: dev starts idle, got %q", a.Status)
	}
	f.SetChildActivity("dev", ChildActivity{Subagents: 1, SubagentName: "code-reviewer"})
	if a.Status != StatusWorking || a.Busy() {
		t.Fatalf("a seat whose sub-agent runs shows working while its main turn is idle: status %q busy %v", a.Status, a.Busy())
	}
	if a.WorkingSince.IsZero() {
		t.Fatal("the clock starts with the first child")
	}
	since := a.WorkingSince
	if got := a.Child.Label(); got != "subagent code-reviewer" {
		t.Fatalf("label = %q, want the child named", got)
	}
	// A second run joins: the count follows, the clock keeps the first start,
	// and a teammate beside the sub-agents is named too.
	f.SetChildActivity("dev", ChildActivity{Subagents: 2, Teammates: 1, TeammateName: "reviewer"})
	if a.Status != StatusWorking || !a.WorkingSince.Equal(since) {
		t.Fatalf("a second child keeps the first start: status %q since %v want %v", a.Status, a.WorkingSince, since)
	}
	if got := a.Child.Label(); got != "subagent ×2 · teammate reviewer" {
		t.Fatalf("label = %q", got)
	}
	// The last child ends: idle, the clock stops, and the Room hears nothing
	// (no turn of the seat's own ended).
	f.SetChildActivity("dev", ChildActivity{})
	if a.Status != StatusIdle || !a.WorkingSince.IsZero() {
		t.Fatalf("the last child ending leaves the seat idle: status %q since %v", a.Status, a.WorkingSince)
	}
	if n := timers.settle(); n != 0 {
		t.Fatalf("child-only activity ending opens no finished-rows window, got %d", n)
	}
	if n := countNotices(f, "finished its turn"); n != 0 {
		t.Fatalf("no turn of the seat's own ended, so no row - got %d", n)
	}
	// A report that changes nothing is a no-op (the stream callbacks repeat
	// at every chunk): idle stays idle, and an idle report on an idle seat
	// neither wakes nor announces.
	f.SetChildActivity("dev", ChildActivity{})
	if a.Status != StatusIdle {
		t.Fatalf("an unchanged idle report must keep the seat idle, got %q", a.Status)
	}
}

// TestFleetSeatTurnEndsWhileItsChildrenRun: the main turn ending is still
// the main turn ending - its wake bookkeeping closes and a Room-started turn
// that posted nothing gets its row once - but the seat stays working while its
// children run, and the row is not repeated when they end.
func TestFleetSeatTurnEndsWhileItsChildrenRun(t *testing.T) {
	f, runners := loopFleet(t, 6)
	timers := useFinishedTimers(f)
	a, _ := f.Agent("dev")
	dev := runners["dev"]
	if _, err := f.Say(NameRoom, "@dev fix the flaky test"); err != nil {
		t.Fatal(err)
	}
	waitSubmitted(t, dev, 1)
	f.SetStatus("dev", true)
	since := a.WorkingSince
	// A sub-agent outlives the turn: the seat ends its turn with it running.
	// The shell clears its running flag before OnTurnFinished (tui2
	// shell.go), so the runner is idle when the fleet hears the turn ended.
	f.SetChildActivity("dev", ChildActivity{Subagents: 1, SubagentName: "worker"})
	dev.setBusy(false)
	f.SetStatus("dev", false)
	if a.Status != StatusWorking || !a.WorkingSince.Equal(since) {
		t.Fatalf("the seat stays working while its child runs: status %q since %v want %v", a.Status, a.WorkingSince, since)
	}
	if n := timers.settle(); n != 1 {
		t.Fatalf("the Room-started main turn that ended without a post still opens the window, got %d", n)
	}
	if n := countNotices(f, "dev finished its turn"); n != 1 {
		t.Fatalf("the main turn's row = %d, want 1", n)
	}
	// The child ends: idle, and no second row.
	f.SetChildActivity("dev", ChildActivity{})
	if a.Status != StatusIdle || !a.WorkingSince.IsZero() {
		t.Fatalf("the last child ending leaves the seat idle: status %q since %v", a.Status, a.WorkingSince)
	}
	if n := timers.settle(); n != 0 {
		t.Fatalf("the children ending repeats no row, got %d windows", n)
	}
	if n := countNotices(f, "dev finished its turn"); n != 1 {
		t.Fatalf("rows = %d, want the main turn's one", n)
	}
	// A canceled turn is silent but not idle while the children run.
	f.SetStatus("dev", true)
	f.SetChildActivity("dev", ChildActivity{Teammates: 1, TeammateName: "reviewer"})
	f.TurnDone("dev", false, true)
	if a.Status != StatusWorking {
		t.Fatalf("a canceled turn with children running keeps the seat working, got %q", a.Status)
	}
	f.SetChildActivity("dev", ChildActivity{})
	if a.Status != StatusIdle {
		t.Fatalf("status after the children ended = %q, want idle", a.Status)
	}
	// A failed turn is the news: it stays failed while the children run and
	// until the next turn, and a child report never clears it.
	f.SetStatus("dev", true)
	f.Fail("dev", "turn failed")
	f.SetChildActivity("dev", ChildActivity{Subagents: 1})
	if a.Status != StatusFailed {
		t.Fatalf("failed stays failed while children run, got %q", a.Status)
	}
	f.SetChildActivity("dev", ChildActivity{})
	if a.Status != StatusFailed {
		t.Fatalf("failed stays until the next turn, got %q", a.Status)
	}
}

// TestFleetMentionToASeatWhoseChildrenRunStartsATurn: the routing split. A
// seat whose only activity is a sub-agent shows working, but a mention is
// delivered to the idle runner as a NEW turn - never held as steering for an
// LLM round that only a sub-agent waits for (that would strand the message).
func TestFleetMentionToASeatWhoseChildrenRunStartsATurn(t *testing.T) {
	f, runners := loopFleet(t, 6)
	a, _ := f.Agent("dev")
	dev := runners["dev"]
	f.SetChildActivity("dev", ChildActivity{Teammates: 1, TeammateName: "reviewer"})
	if a.Status != StatusWorking || a.Busy() {
		t.Fatalf("fixture: working on children alone, status %q busy %v", a.Status, a.Busy())
	}
	if _, err := f.Say(NameRoom, "@dev status of the review?"); err != nil {
		t.Fatal(err)
	}
	got := waitSubmitted(t, dev, 1)
	if len(got) != 1 || !strings.Contains(got[0], "status of the review?") {
		t.Fatalf("the mention must reach the idle runner as a new turn, got %q", got)
	}
	// The display keeps counting the children (the turn's own status follows
	// from the host's OnTurnStart).
	if a.Status != StatusWorking {
		t.Fatalf("status = %q, want working (children still run)", a.Status)
	}
}

// TestFleetChildActivityIgnoresUnknownAndUnavailable: nothing to fold into.
func TestFleetChildActivityIgnoresUnknownAndUnavailable(t *testing.T) {
	f, runners, missing := newTestFleet(t, 6)
	missing["/gone"] = true
	f.Build = fakeBuild(runners, missing)
	if _, err := f.Spawn(AgentSpec{Name: "gone", Role: "developer", Workspace: "/gone"}, nil, ""); err != nil {
		t.Fatal(err)
	}
	f.SetChildActivity("gone", ChildActivity{Subagents: 1})
	if a, _ := f.Agent("gone"); a.Status != StatusUnavailable {
		t.Fatalf("an unavailable seat stays unavailable, got %q", a.Status)
	}
	f.SetChildActivity("nobody", ChildActivity{Subagents: 1})
}

// TestFleetSummaryNamesTheRunningChildren: fleet_summary's roster line says
// what a seat runs when its own turn shows no tool.
func TestFleetSummaryNamesTheRunningChildren(t *testing.T) {
	f, _ := loopFleet(t, 6)
	f.SetChildActivity("dev", ChildActivity{Subagents: 2})
	line := summaryLine(t, f, "dev")
	if !strings.Contains(line, " · working · ") || !strings.Contains(line, " · subagent ×2") {
		t.Fatalf("the roster line must name the children: %q", line)
	}
	f.SetChildActivity("dev", ChildActivity{Teammates: 1, TeammateName: "reviewer"})
	if line := summaryLine(t, f, "dev"); !strings.Contains(line, " · teammate reviewer") {
		t.Fatalf("the roster line must name the teammate: %q", line)
	}
	f.SetChildActivity("dev", ChildActivity{})
	if line := summaryLine(t, f, "dev"); strings.Contains(line, "subagent") || strings.Contains(line, "teammate") {
		t.Fatalf("an idle seat names no children: %q", line)
	}
}

// summaryLine returns Summary's roster line of agent (the row that starts
// with its seat id).
func summaryLine(t *testing.T, f *Fleet, agent string) string {
	t.Helper()
	prefix := "- " + f.SeatID(agent) + " · "
	for _, line := range strings.Split(f.Summary(""), "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	t.Fatalf("no roster line for %q in:\n%s", agent, f.Summary(""))
	return ""
}

// TestChildActivityLabel: the words the surfaces show.
func TestChildActivityLabel(t *testing.T) {
	for _, tc := range []struct {
		act  ChildActivity
		want string
	}{
		{ChildActivity{}, ""},
		{ChildActivity{Subagents: 1}, "subagent ×1"},
		{ChildActivity{Subagents: 1, SubagentName: "code-reviewer"}, "subagent code-reviewer"},
		{ChildActivity{Subagents: 2, SubagentName: "ignored when several"}, "subagent ×2"},
		{ChildActivity{Teammates: 1, TeammateName: "reviewer"}, "teammate reviewer"},
		{ChildActivity{Teammates: 3}, "teammate ×3"},
		{ChildActivity{Subagents: 1, SubagentName: "x", Teammates: 1, TeammateName: "y"}, "subagent x · teammate y"},
	} {
		if got := tc.act.Label(); got != tc.want {
			t.Errorf("Label(%+v) = %q, want %q", tc.act, got, tc.want)
		}
		if got := tc.act.Active(); got != (tc.want != "") {
			t.Errorf("Active(%+v) = %v, want %v", tc.act, got, tc.want != "")
		}
	}
}

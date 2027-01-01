package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
)

// The Room coordination loop at the host (Room audit 2027-01-01): the two
// human-side paths that used to end in silence - a Board reopen whose note
// never reached the owner (P3), and /continue that lifted the guard but left
// the refused agents stalled (P6).

// addLoopSeat registers a recording seat beside home: the fixture's Build
// hands out the runners by name, so runners[name] is the seat's.
func addLoopSeat(t *testing.T, fleet *peers.Fleet, name string) *fakeRunner {
	t.Helper()
	r, err := fleet.Build(peers.AgentSpec{Name: name, Role: "developer", Workspace: fleet.HostWorkspace()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.Spawn(peers.AgentSpec{Name: name, Role: "developer", Workspace: fleet.HostWorkspace(), SpawnedBy: "human"}, r, ""); err != nil {
		t.Fatal(err)
	}
	seat, ok := r.(*fakeRunner)
	if !ok {
		t.Fatalf("fixture: the Build must hand out *fakeRunner, got %T", r)
	}
	return seat
}

// waitRunnerTexts waits until the runner received at least n submissions.
func waitRunnerTexts(t *testing.T, r *fakeRunner, n int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := runnerTexts(r); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("runner did not receive %d submissions (got %v)", n, runnerTexts(r))
	return nil
}

// TestFleetUIBoardReopenWakesTheOwner pins P3's human side: the Board's
// "r reopen <note>" used to change the Board only - the owner never learned
// its delivered task was reopened, so the note ("also add the error path")
// went nowhere and the task sat active with nobody working on it. The reopen
// is posted as the human and names the owner: it is woken with the note, and
// the row is in the Room log, so IM relays it.
func TestFleetUIBoardReopenWakesTheOwner(t *testing.T) {
	fleet, ui, _, _ := roomUI(t)
	fleet.Translate = ui.tr // startFleet's wiring: fleet rows follow the home shell's language
	dev := addLoopSeat(t, fleet, "dev")
	b := fleet.Board()
	p, err := b.CreatePlan("login", "", homeAgentName, []peers.TaskSpec{{Title: "write the form", Owner: "dev"}})
	if err != nil {
		t.Fatal(err)
	}
	taskID := p.Tasks[0].ID
	if p, err = b.StartTask(p.ID, p.Rev, taskID, "dev"); err != nil {
		t.Fatal(err)
	}
	if p, err = b.DoneTask(p.ID, p.Rev, taskID, "dev", "done", "login.go"); err != nil {
		t.Fatal(err)
	}
	before := len(fleet.Room().Messages())
	// The Board view is built the first time it is shown (Alt+B).
	ui.callOnUI(func() { ui.ShowBoard() })
	ui.callOnUI(func() { ui.boardReopen(p.ID, taskID, "also add the error path") })
	want := fmt.Sprintf(ui.tr("@%s task %s was reopened by the human (plan %s): %s"), "dev", taskID, "login", "also add the error path")
	if strings.HasPrefix(want, "@%s") {
		t.Fatalf("fixture: the reopen row must be catalogued in the Room's language, got %q", want)
	}
	got := waitRunnerTexts(t, dev, 1)
	if !strings.Contains(got[0], want) {
		t.Fatalf("the owner must be woken with the reopen row %q: %q", want, got[0])
	}
	msgs := fleet.Room().Messages()
	if len(msgs) != before+1 || msgs[len(msgs)-1].From != peers.Human || msgs[len(msgs)-1].Text != want {
		t.Fatalf("the reopen must be one human row in the Room log, got %d new rows", len(msgs)-before)
	}
	gotPlan, _ := fleet.Board().Plan(p.ID)
	if gotPlan.Tasks[0].State != peers.TaskActive || gotPlan.Tasks[0].Note != "also add the error path" {
		t.Fatalf("the task must be active with the note, got %+v", gotPlan.Tasks[0])
	}
	// A failed reopen (a task that is not delivered) is the Board's message
	// only: no row, no wake.
	nDev := len(runnerTexts(dev))
	before = len(fleet.Room().Messages())
	ui.callOnUI(func() { ui.boardReopen(p.ID, taskID, "again") })
	if len(runnerTexts(dev)) != nDev || len(fleet.Room().Messages()) != before {
		t.Fatal("a refused reopen must neither wake nor post")
	}
}

// TestFleetUIContinueResumesRefusedAgents pins P6 at the command the human
// runs: six agent posts trip the guard, the seventh is refused. The trip is
// a row in the Room (the strip said so before, but IM, WebUI and the phone
// never saw it), and /continue lifts the guard AND wakes the refused agents
// with the reason, so the stalled conversation resumes.
func TestFleetUIContinueResumesRefusedAgents(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	fleet.Translate = ui.tr // startFleet's wiring: the trip row follows the home shell's language
	dev := addLoopSeat(t, fleet, "dev")
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	for i := 0; i < 6; i++ {
		if _, err := fleet.Say("dev", "@room ping"); err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
	}
	if _, err := fleet.Say("dev", "@room and seven"); err == nil {
		t.Fatal("precondition: the guard must refuse the seventh post")
	}
	if n := countRoomText(fleet, "对话上限"); n != 1 {
		t.Fatalf("the trip must be one Room row in the Room's language, got %d", n)
	}
	nDev := len(runnerTexts(dev))
	uiCommand(ui, "/continue")
	waitScreen(t, ui.app, sim, "已解除对话限制")
	if fleet.Guard().Tripped() {
		t.Fatal("/continue must lift the guard")
	}
	got := waitRunnerTexts(t, dev, nDev+1)
	if !strings.Contains(got[len(got)-1], "/continue") {
		t.Fatalf("the refused agent must be woken with the reason, got %q", got[len(got)-1])
	}
	if _, err := fleet.Say("dev", "@room eight"); err != nil {
		t.Fatalf("after /continue the agent may speak again: %v", err)
	}
}

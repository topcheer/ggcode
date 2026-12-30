package peers

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestBoardLifecycleAndAcceptance(t *testing.T) {
	b, err := OpenBoard(filepath.Join(t.TempDir(), "board"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.CreatePlan("land #6339", "merge + review fixes", "dev", []TaskSpec{
		{Title: "fix review", Owner: "dev"},
		{Title: "peers list", DependsOn: []string{"t-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "p0" || p.Rev != 1 || p.State != PlanActive || p.Acceptance != AcceptByHuman {
		t.Fatalf("plan = %+v", p)
	}
	if p.Tasks[0].State != TaskAssigned || p.Tasks[1].State != TaskUnassigned {
		t.Fatalf("tasks = %+v", p.Tasks)
	}
	// Assigning a blocked task is refused until its dependency is accepted.
	_, _, err = b.AssignTask("p0", 0, "t-2", "", "frontend", nil)
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("assigning a blocked task: err = %v, want ErrBlocked", err)
	}
	// dev starts, delivers; an agent cannot accept unless delegated.
	p, err = b.StartTask("p0", 0, "t-1", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartTask("p0", 0, "t-1", "frontend"); err == nil {
		t.Fatal("a non-owner must not start the task")
	}
	p, err = b.DoneTask("p0", 0, "t-1", "dev", "fixed", "go test ok")
	if err != nil {
		t.Fatal(err)
	}
	if p.Tasks[0].State != TaskDelivered {
		t.Fatalf("state = %s, want delivered", p.Tasks[0].State)
	}
	if _, err := b.AcceptTask("p0", 0, "t-1", "dev", ""); err == nil {
		t.Fatal("an agent must not accept without delegation")
	}
	// Reopen then accept by the human.
	p, err = b.ReopenTask("p0", 0, "t-1", Human, "one more")
	if err != nil || p.Tasks[0].State != TaskActive || p.Tasks[0].Note != "one more" {
		t.Fatalf("reopen: err=%v state=%s", err, p.Tasks[0].State)
	}
	if _, err := b.DoneTask("p0", 0, "t-1", "dev", "fixed again", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AcceptTask("p0", 0, "t-1", Human, ""); err != nil {
		t.Fatal(err)
	}
	// Now the dependency is accepted: assign, decline with reason, take.
	p, _, err = b.AssignTask("p0", 0, "t-2", "", "frontend", nil)
	if err != nil || p.Tasks[1].State != TaskAssigned {
		t.Fatalf("assign after dep accepted: err=%v", err)
	}
	p, err = b.DeclineTask("p0", 0, "t-2", "frontend", "busy with release")
	if err != nil || p.Tasks[1].State != TaskUnassigned || p.Tasks[1].DeclineReason != "busy with release" {
		t.Fatalf("decline: err=%v task=%+v", err, p.Tasks[1])
	}
	if _, err := b.TakeTask("p0", 0, "t-2", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.UpdateTask("p0", 0, "t-2", "frontend", "50%", ""); err == nil {
		t.Fatal("a non-owner must not update progress")
	}
	p, err = b.UpdateTask("p0", 0, "t-2", "reviewer", "50%", "")
	if err != nil || p.Tasks[1].Progress != "50%" {
		t.Fatalf("update: err=%v", err)
	}
	// Delegate acceptance to the coordinator: the coordinator accepts.
	if _, err := b.SetAcceptance("p0", 0, AcceptByCoordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DoneTask("p0", 0, "t-2", "reviewer", "done", "no PR (local)"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AcceptTask("p0", 0, "t-2", "reviewer", ""); err == nil {
		t.Fatal("only the coordinator may accept when delegated")
	}
	p, err = b.AcceptTask("p0", 0, "t-2", "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.State != PlanDone {
		t.Fatalf("plan state = %s, want done", p.State)
	}
	// Reload: everything persisted.
	b2, err := OpenBoard(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := b2.Plan("p0")
	if got.State != PlanDone || got.Tasks[1].Evidence != "no PR (local)" || got.Rev != p.Rev {
		t.Fatalf("reloaded = %+v", got)
	}
}

func TestBoardCASConflictKeepsBothSidesHonest(t *testing.T) {
	b, _ := OpenBoard(filepath.Join(t.TempDir(), "board"))
	p, _ := b.CreatePlan("x", "", "dev", []TaskSpec{{Title: "a", Owner: "dev"}})
	rev := p.Rev
	p1, err := b.StartTask("p0", rev, "t-1", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if p1.Rev != rev+1 {
		t.Fatalf("rev = %d, want %d", p1.Rev, rev+1)
	}
	// A writer holding the old revision is refused and changes nothing.
	if _, err := b.DoneTask("p0", rev, "t-1", "dev", "x", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale write: err = %v, want ErrConflict", err)
	}
	got, _ := b.Plan("p0")
	if got.Tasks[0].State != TaskActive || got.Rev != rev+1 {
		t.Fatalf("stale write changed the plan: %+v", got)
	}
	// A failing mutation restores the in-memory plan (no partial update).
	if _, _, err := b.AssignTask("p0", 0, "t-1", "", "frontend", nil); err == nil {
		t.Fatal("assigning an active task must fail")
	}
	got, _ = b.Plan("p0")
	if got.Tasks[0].Owner != "dev" {
		t.Fatalf("failed mutation leaked: %+v", got.Tasks[0])
	}
}

func TestBoardReassignOnLeave(t *testing.T) {
	b, _ := OpenBoard(filepath.Join(t.TempDir(), "board"))
	b.CreatePlan("p", "", "dev", []TaskSpec{{Title: "a", Owner: "frontend"}, {Title: "b", Owner: "dev"}})
	b.StartTask("p0", 0, "t-1", "frontend")
	planIDs, taskIDs, err := b.ReassignOnLeave("frontend")
	if err != nil || len(planIDs) != 1 || planIDs[0] != "p0" || taskIDs[0] != "t-1" {
		t.Fatalf("reassign = %v %v %v", planIDs, taskIDs, err)
	}
	got, _ := b.Plan("p0")
	if got.Tasks[0].State != TaskUnassigned || got.Tasks[0].ReassignedFrom != "frontend" || got.Tasks[0].Owner != "" {
		t.Fatalf("task after leave = %+v", got.Tasks[0])
	}
	if got.Tasks[1].Owner != "dev" {
		t.Fatal("other agents' tasks must be untouched")
	}
}

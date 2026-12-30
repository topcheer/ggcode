package peers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Plan states.
const (
	PlanActive  = "active"
	PlanDone    = "done"
	PlanDropped = "dropped"
)

// Task states (the lifecycle is unassigned -> assigned -> active -> delivered
// -> accepted; assigned -> declined -> unassigned; delivered -> active on
// reopen). "blocked" is derived from dependencies, never stored.
const (
	TaskUnassigned = "unassigned"
	TaskAssigned   = "assigned"
	TaskActive     = "active"
	TaskDelivered  = "delivered"
	TaskAccepted   = "accepted"
	TaskDeclined   = "declined"
)

// Acceptance modes for a plan.
const (
	AcceptByHuman       = "human"
	AcceptByCoordinator = "coordinator"
)

// Board errors.
var (
	ErrPlanNotFound  = errors.New("peers: plan not found")
	ErrTaskNotFound  = errors.New("peers: task not found")
	ErrConflict      = errors.New("peers: plan revision conflict")
	ErrBadTransition = errors.New("peers: invalid task transition")
	ErrBlocked       = errors.New("peers: task blocked by dependencies")
)

// Task is one item of a plan.
type Task struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Owner          string    `json:"owner,omitempty"`
	Workspace      string    `json:"workspace,omitempty"`
	State          string    `json:"state"`
	Progress       string    `json:"progress,omitempty"`
	DependsOn      []string  `json:"depends_on,omitempty"`
	Summary        string    `json:"summary,omitempty"`
	Evidence       string    `json:"evidence,omitempty"`
	Note           string    `json:"note,omitempty"`
	DeclineReason  string    `json:"decline_reason,omitempty"`
	ReassignedFrom string    `json:"reassigned_from,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Plan is a unit of coordinated work with its coordinator and tasks.
type Plan struct {
	ID          string    `json:"id"`
	Rev         int       `json:"rev"`
	Subject     string    `json:"subject"`
	Goal        string    `json:"goal,omitempty"`
	Coordinator string    `json:"coordinator"`
	Acceptance  string    `json:"acceptance"` // human | coordinator
	State       string    `json:"state"`
	Tasks       []Task    `json:"tasks"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// TaskSpec is a task to create inside a plan.
type TaskSpec struct {
	Title     string
	Owner     string
	DependsOn []string
}

// Board is the shared set of plans, file-backed with compare-and-swap on the
// plan revision so two agents can never silently overwrite each other.
type Board struct {
	mu    sync.Mutex
	dir   string
	plans map[string]*Plan
	next  int
}

var planFileRE = regexp.MustCompile(`^plan-(.+)\.json$`)

// OpenBoard loads every plan under dir (created if missing).
func OpenBoard(dir string) (*Board, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("peers: creating board dir %s: %w", dir, err)
	}
	b := &Board{dir: dir, plans: map[string]*Plan{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("peers: reading board dir %s: %w", dir, err)
	}
	for _, e := range entries {
		m := planFileRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var p Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("peers: plan %s: %w", e.Name(), err)
		}
		b.plans[p.ID] = &p
		if n := planNumber(p.ID); n >= b.next {
			b.next = n + 1
		}
	}
	return b, nil
}

func planNumber(id string) int {
	var n int
	fmt.Sscanf(id, "p%d", &n)
	return n
}

// Reset empties the board (/room close): every plan and its file go, the
// numbering starts over. Nothing is reassigned - the agents are leaving.
func (b *Board) Reset() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if planFileRE.MatchString(e.Name()) {
			if err := os.Remove(filepath.Join(b.dir, e.Name())); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	b.plans = map[string]*Plan{}
	b.next = 0
	return nil
}

func (b *Board) path(id string) string {
	return filepath.Join(b.dir, "plan-"+id+".json")
}

func (b *Board) persistLocked(p *Plan) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := b.path(p.ID) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, b.path(p.ID))
}

// CreatePlan creates a plan owned (coordinated) by coordinator. Tasks with an
// owner become assigned; the others unassigned.
func (b *Board) CreatePlan(subject, goal, coordinator string, tasks []TaskSpec) (*Plan, error) {
	if strings.TrimSpace(subject) == "" || coordinator == "" {
		return nil, errors.New("peers: plan needs a subject and a coordinator")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	id := fmt.Sprintf("p%d", b.next)
	b.next++
	now := time.Now()
	p := &Plan{ID: id, Rev: 1, Subject: subject, Goal: goal, Coordinator: coordinator,
		Acceptance: AcceptByHuman, State: PlanActive, CreatedAt: now, UpdatedAt: now}
	for i, ts := range tasks {
		t := Task{ID: fmt.Sprintf("t-%d", i+1), Title: ts.Title, DependsOn: ts.DependsOn, UpdatedAt: now}
		switch {
		case ts.Owner != "":
			t.Owner, t.State = ts.Owner, TaskAssigned
		default:
			t.State = TaskUnassigned
		}
		p.Tasks = append(p.Tasks, t)
	}
	if err := b.persistLocked(p); err != nil {
		return nil, err
	}
	b.plans[id] = p
	return clonePlan(p), nil
}

// Plan returns a copy of the plan.
func (b *Board) Plan(id string) (Plan, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.plans[id]
	if !ok {
		return Plan{}, ErrPlanNotFound
	}
	return *clonePlan(p), nil
}

// Plans returns every plan, oldest first.
func (b *Board) Plans() []Plan {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Plan, 0, len(b.plans))
	for _, p := range b.plans {
		out = append(out, *clonePlan(p))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Update applies fn to the plan with the given revision (compare-and-swap):
// a stale rev returns ErrConflict with the current plan untouched. The plan's
// State is recomputed (done when every task is accepted) and Rev incremented.
func (b *Board) Update(id string, rev int, fn func(*Plan) error) (*Plan, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.plans[id]
	if !ok {
		return nil, ErrPlanNotFound
	}
	if rev > 0 && p.Rev != rev {
		return nil, fmt.Errorf("%w: have rev %d, want %d", ErrConflict, p.Rev, rev)
	}
	before := clonePlan(p)
	if err := fn(p); err != nil {
		*b.plans[id] = *before
		return nil, err
	}
	if p.State == PlanActive && allAccepted(p) {
		p.State = PlanDone
	}
	p.Rev++
	p.UpdatedAt = time.Now()
	if err := b.persistLocked(p); err != nil {
		*b.plans[id] = *before
		return nil, err
	}
	return clonePlan(p), nil
}

// DropPlan marks a plan dropped (tasks keep their state for the record).
func (b *Board) DropPlan(id string, rev int) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		if p.State == PlanDone {
			return fmt.Errorf("%w: plan already done", ErrBadTransition)
		}
		p.State = PlanDropped
		return nil
	})
}

// SetAcceptance delegates (or returns) a plan's acceptance.
func (b *Board) SetAcceptance(id string, rev int, mode string) (*Plan, error) {
	if mode != AcceptByHuman && mode != AcceptByCoordinator {
		return nil, fmt.Errorf("peers: unknown acceptance mode %q", mode)
	}
	return b.Update(id, rev, func(p *Plan) error { p.Acceptance = mode; return nil })
}

func allAccepted(p *Plan) bool {
	for _, t := range p.Tasks {
		if t.State != TaskAccepted {
			return false
		}
	}
	return len(p.Tasks) > 0
}

func (p *Plan) task(id string) (*Task, error) {
	for i := range p.Tasks {
		if p.Tasks[i].ID == id {
			return &p.Tasks[i], nil
		}
	}
	return nil, ErrTaskNotFound
}

// BlockedBy returns the ids of the task's dependencies that are not accepted.
func BlockedBy(p Plan, taskID string) []string {
	var out []string
	for _, t := range p.Tasks {
		if t.ID != taskID {
			continue
		}
		for _, d := range t.DependsOn {
			for _, dt := range p.Tasks {
				if dt.ID == d && dt.State != TaskAccepted {
					out = append(out, d)
				}
			}
		}
	}
	return out
}

// AddTask appends a task (owner optional) to a plan.
func (b *Board) AddTask(id string, rev int, spec TaskSpec) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		t := Task{ID: fmt.Sprintf("t-%d", len(p.Tasks)+1), Title: spec.Title, DependsOn: spec.DependsOn, UpdatedAt: time.Now()}
		t.State = TaskUnassigned
		if spec.Owner != "" {
			t.Owner, t.State = spec.Owner, TaskAssigned
		}
		p.Tasks = append(p.Tasks, t)
		return nil
	})
}

// AssignTask creates (if taskID is empty) or assigns a task to owner; the
// task must be unassigned or declined, and its dependencies accepted.
func (b *Board) AssignTask(id string, rev int, taskID, title, owner string, dependsOn []string) (*Plan, Task, error) {
	var done Task
	p, err := b.Update(id, rev, func(p *Plan) error {
		var tptr *Task
		if taskID == "" {
			t := Task{ID: fmt.Sprintf("t-%d", len(p.Tasks)+1), Title: title, DependsOn: dependsOn, UpdatedAt: time.Now()}
			p.Tasks = append(p.Tasks, t)
			tptr = &p.Tasks[len(p.Tasks)-1]
		} else {
			var err error
			if tptr, err = p.task(taskID); err != nil {
				return err
			}
			if tptr.State != TaskUnassigned && tptr.State != TaskDeclined {
				return fmt.Errorf("%w: %s -> assigned", ErrBadTransition, tptr.State)
			}
			if title != "" {
				tptr.Title = title
			}
		}
		if err := depsAccepted(p, tptr.DependsOn); err != nil {
			return err
		}
		tptr.Owner, tptr.State, tptr.UpdatedAt = owner, TaskAssigned, time.Now()
		tptr.DeclineReason = ""
		done = *tptr
		return nil
	})
	return p, done, err
}

func depsAccepted(p *Plan, deps []string) error {
	for _, d := range deps {
		if dt, err := p.task(d); err == nil && dt.State != TaskAccepted {
			return fmt.Errorf("%w: %s needs %s (%s)", ErrBlocked, "task", d, dt.State)
		}
	}
	return nil
}

// TakeTask lets agent take an unassigned task.
func (b *Board) TakeTask(id string, rev int, taskID, agent string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.State != TaskUnassigned && t.State != TaskDeclined {
			return fmt.Errorf("%w: %s -> taken by %s", ErrBadTransition, t.State, agent)
		}
		t.Owner, t.State, t.UpdatedAt = agent, TaskAssigned, time.Now()
		return nil
	})
}

// StartTask accepts an assignment: assigned -> active (the owner only).
func (b *Board) StartTask(id string, rev int, taskID, agent string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.Owner != agent {
			return fmt.Errorf("peers: task %s is owned by %s", taskID, t.Owner)
		}
		if t.State != TaskAssigned {
			return fmt.Errorf("%w: %s -> active", ErrBadTransition, t.State)
		}
		t.State, t.UpdatedAt = TaskActive, time.Now()
		return nil
	})
}

// DeclineTask refuses an assignment: assigned -> declined -> unassigned, the
// reason is kept on the task.
func (b *Board) DeclineTask(id string, rev int, taskID, agent, reason string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.Owner != agent {
			return fmt.Errorf("peers: task %s is owned by %s", taskID, t.Owner)
		}
		if t.State != TaskAssigned {
			return fmt.Errorf("%w: %s -> declined", ErrBadTransition, t.State)
		}
		t.DeclineReason, t.ReassignedFrom = reason, agent
		t.Owner, t.State, t.UpdatedAt = "", TaskUnassigned, time.Now()
		return nil
	})
}

// UpdateTask records progress / a note on an owned task.
func (b *Board) UpdateTask(id string, rev int, taskID, agent, progress, note string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.Owner != agent {
			return fmt.Errorf("peers: task %s is owned by %s", taskID, t.Owner)
		}
		if progress != "" {
			t.Progress = progress
		}
		if note != "" {
			t.Note = note
		}
		t.UpdatedAt = time.Now()
		return nil
	})
}

// DoneTask delivers an owned task with its evidence.
func (b *Board) DoneTask(id string, rev int, taskID, agent, summary, evidence string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.Owner != agent {
			return fmt.Errorf("peers: task %s is owned by %s", taskID, t.Owner)
		}
		if t.State != TaskActive && t.State != TaskAssigned {
			return fmt.Errorf("%w: %s -> delivered", ErrBadTransition, t.State)
		}
		t.Summary, t.Evidence = summary, evidence
		t.State, t.UpdatedAt = TaskDelivered, time.Now()
		return nil
	})
}

// AcceptTask accepts a delivered task. by is "human" or an agent; an agent may
// accept only when the plan's acceptance is delegated to its coordinator and
// it is that coordinator.
func (b *Board) AcceptTask(id string, rev int, taskID, by, note string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		if err := mayAccept(p, by); err != nil {
			return err
		}
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.State != TaskDelivered {
			return fmt.Errorf("%w: %s -> accepted", ErrBadTransition, t.State)
		}
		if note != "" {
			t.Note = note
		}
		t.State, t.UpdatedAt = TaskAccepted, time.Now()
		return nil
	})
}

// ReopenTask sends a delivered task back to active with a note (the owner
// keeps it).
func (b *Board) ReopenTask(id string, rev int, taskID, by, note string) (*Plan, error) {
	return b.Update(id, rev, func(p *Plan) error {
		if err := mayAccept(p, by); err != nil {
			return err
		}
		t, err := p.task(taskID)
		if err != nil {
			return err
		}
		if t.State != TaskDelivered {
			return fmt.Errorf("%w: %s -> reopened", ErrBadTransition, t.State)
		}
		t.Note, t.State, t.UpdatedAt = note, TaskActive, time.Now()
		return nil
	})
}

func mayAccept(p *Plan, by string) error {
	if by == Human {
		return nil
	}
	if p.Acceptance == AcceptByCoordinator && by == p.Coordinator {
		return nil
	}
	return fmt.Errorf("peers: acceptance of plan %s belongs to the human%s", p.ID, coordinatorSuffix(p))
}

func coordinatorSuffix(p *Plan) string {
	if p.Acceptance == AcceptByCoordinator {
		return " (delegated to " + p.Coordinator + ")"
	}
	return ""
}

// ReassignOnLeave returns every non-finished task owned by agent (across all
// plans) to unassigned with reassigned_from set; it returns the affected
// (plan id, task id) pairs for the Room notices.
func (b *Board) ReassignOnLeave(agent string) ([]string, []string, error) {
	var planIDs, taskIDs []string
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.plans {
		changed := false
		for i := range p.Tasks {
			t := &p.Tasks[i]
			if t.Owner == agent && t.State != TaskAccepted {
				t.ReassignedFrom, t.Owner, t.State, t.UpdatedAt = agent, "", TaskUnassigned, time.Now()
				planIDs, taskIDs = append(planIDs, p.ID), append(taskIDs, t.ID)
				changed = true
			}
		}
		if changed {
			p.Rev++
			p.UpdatedAt = time.Now()
			if err := b.persistLocked(p); err != nil {
				return planIDs, taskIDs, err
			}
		}
	}
	return planIDs, taskIDs, nil
}

func clonePlan(p *Plan) *Plan {
	c := Plan(*p)
	c.Tasks = append([]Task(nil), p.Tasks...)
	return &c
}

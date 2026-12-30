package main

// fleet_board.go - the Board tab of the desktop (peer-agents US4 / US7):
// the plans grouped by task with owner / state / progress / blocked-by and
// the evidence of delivered rows, and the human actions on them (accept,
// reopen with a note, reassign, drop plan, delegate acceptance) applied on
// the human's behalf through the board_action fleet action.

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
)

// FleetTask is one task of a plan on the Board tab.
type FleetTask struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Owner          string    `json:"owner,omitempty"`
	Workspace      string    `json:"workspace,omitempty"`
	State          string    `json:"state"`
	Progress       string    `json:"progress,omitempty"`
	DependsOn      []string  `json:"depends_on,omitempty"`
	BlockedBy      []string  `json:"blockedBy"`
	Summary        string    `json:"summary,omitempty"`
	Evidence       string    `json:"evidence,omitempty"`
	Note           string    `json:"note,omitempty"`
	DeclineReason  string    `json:"decline_reason,omitempty"`
	ReassignedFrom string    `json:"reassigned_from,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// FleetPlan is one plan of the Board: coordinator, acceptance mode, state
// and its tasks with the blocked-by derivation the UI would otherwise repeat.
type FleetPlan struct {
	ID          string      `json:"id"`
	Rev         int         `json:"rev"`
	Subject     string      `json:"subject"`
	Goal        string      `json:"goal,omitempty"`
	Coordinator string      `json:"coordinator"`
	Acceptance  string      `json:"acceptance"`
	State       string      `json:"state"`
	Tasks       []FleetTask `json:"tasks"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// Board action names (FleetBoardAction.Action).
const (
	boardAccept   = "accept"
	boardReopen   = "reopen"
	boardReassign = "reassign"
	boardDropPlan = "drop_plan"
	boardDelegate = "delegate"
)

// FleetBoardAction is a human action on the Board (board_action).
type FleetBoardAction struct {
	Action string `json:"action"` // accept | reopen | reassign | drop_plan | delegate
	Plan   string `json:"plan"`
	Task   string `json:"task,omitempty"`
	Note   string `json:"note,omitempty"`  // the reopen note
	Owner  string `json:"owner,omitempty"` // the reassign target
	Mode   string `json:"mode,omitempty"`  // delegate: coordinator | human
	Rev    int    `json:"rev,omitempty"`   // the rev the UI saw (0 = the current one)
}

// FleetBoard returns the Board for the Board tab (plans with their tasks;
// empty without a fleet).
func (a *App) FleetBoard() []FleetPlan { return a.fleet.Board() }

// Board snapshots the plans.
func (b *AgentBridge) Board() []FleetPlan {
	src := b.Source()
	if src == nil || src.Board() == nil {
		return []FleetPlan{}
	}
	plans := src.Board().Plans()
	out := make([]FleetPlan, 0, len(plans))
	for _, p := range plans {
		fp := FleetPlan{ID: p.ID, Rev: p.Rev, Subject: p.Subject, Goal: p.Goal, Coordinator: p.Coordinator,
			Acceptance: p.Acceptance, State: p.State, Tasks: []FleetTask{}, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
		for _, t := range p.Tasks {
			blocked := peers.BlockedBy(p, t.ID)
			if blocked == nil {
				blocked = []string{}
			}
			deps := t.DependsOn
			if deps == nil {
				deps = []string{}
			}
			fp.Tasks = append(fp.Tasks, FleetTask{ID: t.ID, Title: t.Title, Owner: t.Owner, Workspace: t.Workspace,
				State: t.State, Progress: t.Progress, DependsOn: deps, BlockedBy: blocked, Summary: t.Summary,
				Evidence: t.Evidence, Note: t.Note, DeclineReason: t.DeclineReason, ReassignedFrom: t.ReassignedFrom,
				UpdatedAt: t.UpdatedAt})
		}
		out = append(out, fp)
	}
	return out
}

// FleetBoardAction applies a human action to the Board and returns the
// refreshed plans; the clients also receive the board_update frame.
func (a *App) FleetBoardAction(act FleetBoardAction) ([]FleetPlan, error) {
	return a.fleet.BoardAction(act)
}

// BoardAction applies act on the human's behalf. The Board is shared with
// the TUI session of the workspace (compare-and-swap on the plan rev), so a
// stale rev is an error the UI shows before it refreshes.
func (b *AgentBridge) BoardAction(act FleetBoardAction) ([]FleetPlan, error) {
	src := b.Source()
	if src == nil || src.Board() == nil {
		return nil, errNoFleet
	}
	board := src.Board()
	act.Plan = strings.TrimSpace(act.Plan)
	p, err := board.Plan(act.Plan)
	if err != nil {
		return nil, err
	}
	rev := p.Rev
	if act.Rev > 0 {
		rev = act.Rev
	}
	act.Task = strings.TrimSpace(act.Task)
	switch act.Action {
	case boardAccept:
		_, err = board.AcceptTask(act.Plan, rev, act.Task, peers.Human, "")
	case boardReopen:
		_, err = board.ReopenTask(act.Plan, rev, act.Task, peers.Human, act.Note)
	case boardReassign:
		err = b.reassignTask(src, p, act, rev)
	case boardDropPlan:
		_, err = board.DropPlan(act.Plan, rev)
	case boardDelegate:
		mode := strings.TrimSpace(act.Mode)
		if mode == "" {
			mode = peers.AcceptByCoordinator
		}
		_, err = board.SetAcceptance(act.Plan, rev, mode)
	default:
		return nil, fmt.Errorf("fleet: unknown board action %q", act.Action)
	}
	if err != nil {
		return nil, err
	}
	src.BoardChanged()
	return b.Board(), nil
}

// reassignTask hands a task to another agent (it must be unassigned or
// declined) and wakes it with a mention in the Room, like the TUI Board.
func (b *AgentBridge) reassignTask(src FleetSource, p peers.Plan, act FleetBoardAction, rev int) error {
	var title string
	var deps []string
	for _, t := range p.Tasks {
		if t.ID == act.Task {
			title, deps = t.Title, t.DependsOn
		}
	}
	owner := strings.TrimSpace(act.Owner)
	if owner == "" {
		return fmt.Errorf("fleet: reassign needs an owner")
	}
	if _, ok := src.Agent(owner); !ok {
		return fmt.Errorf("fleet: agent %q not found", owner)
	}
	if _, _, err := src.Board().AssignTask(act.Plan, rev, act.Task, title, owner, deps); err != nil {
		return err
	}
	_, _ = src.HumanSay(fmt.Sprintf("@%s 任务 %s 改派给你（plan %s）", owner, title, p.Subject))
	return nil
}

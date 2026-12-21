package main

// Minimal A2A introspection for the TUI2 and daemon frontends (workstream
// 5b2c). Legacy root.go installs the full eight v3 faces after the REPL
// exists; TUI2 returns through runOpenTUI before that wiring and the daemon
// never had an introspector at all, so same-workspace peers saw empty
// children/plan faces even while this seat ran sub-agents or teams.
//
// Only the faces both frontends can serve truthfully are installed here:
// children + inflight from the sub-agent manager, and (TUI2 only) plan from
// the swarm teams/board plus the session task board/todos, with the goal
// graph read best-effort. Remaining faces stay nil, which Sources omits from
// the snapshot. Every manager is optional: a nil one yields an empty face
// instead of a panic, because both frontends wire progressively.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"

	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/a2aintrospect"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

const (
	// openTUIA2AEventTail is the per-child event tail size; matches the
	// legacy children face so peers get the same live context (#5637).
	openTUIA2AEventTail = 10
	// openTUIA2AGoalGraphFile is the project-scoped goal layer persisted by
	// internal/tool/goal_graph.go. It is optional runtime state: missing or
	// corrupt files must not fail the snapshot.
	openTUIA2AGoalGraphFile = "goal-graph.json"
)

// a2aChildrenFrom maps sub-agents to the children face and appends each
// child's live event tail when an event source is provided. src may be nil
// (no manager wired / adapter-only test), in which case events stay empty.
func a2aChildrenFrom(subs []*subagent.SubAgent, src a2aintrospect.EventSourcer) *a2a.RuntimeChildren {
	ch := &a2a.RuntimeChildren{Subagents: a2aintrospect.FromSubagents(subs)}
	if src != nil {
		a2aintrospect.AttachSubagentEvents(ch.Subagents, src, openTUIA2AEventTail)
	}
	return ch
}

// a2aChildrenFace binds the children face to the live sub-agent manager. A
// nil manager is safe and yields an empty (but present) face.
func a2aChildrenFace(subMgr *subagent.Manager) func() *a2a.RuntimeChildren {
	return func() *a2a.RuntimeChildren {
		if subMgr == nil {
			return a2aChildrenFrom(nil, nil)
		}
		return a2aChildrenFrom(subMgr.List(), subMgr)
	}
}

// a2aInflightFrom is the pure inflight adapter (nil-safe; no running
// sub-agent yields nil, which Sources omits).
func a2aInflightFrom(subs []*subagent.SubAgent) *a2a.RuntimeInflight {
	return a2aintrospect.InflightFromSubagents(subs)
}

// a2aInflightFace binds the inflight face to the live sub-agent manager. No
// running sub-agent yields nil, which Sources omits.
func a2aInflightFace(subMgr *subagent.Manager) func() *a2a.RuntimeInflight {
	return func() *a2a.RuntimeInflight {
		if subMgr == nil {
			return a2aInflightFrom(nil)
		}
		return a2aInflightFrom(subMgr.List())
	}
}

// openTUIA2APlanFace collects the declared working set from live managers:
// swarm teams + board tasks, the session task board, the session todos, and
// the best-effort goal graph. It mirrors the legacy plan face shape without
// touching the legacy wiring itself.
func openTUIA2APlanFace(swarmMgr *swarm.Manager, taskMgr *task.Manager, sessionID func() string, workingDir string) *a2a.RuntimePlan {
	var statuses []swarm.TeamStatusInfo
	var boards []swarm.TeamBoardSnapshot
	if swarmMgr != nil {
		statuses = swarmMgr.ListTeamStatuses()
		boards = swarmMgr.ListTeamBoards()
	}
	var tasks []task.Task
	if taskMgr != nil {
		tasks = taskMgr.List()
	}
	sid := ""
	if sessionID != nil {
		sid = sessionID()
	}
	var todos []toolpkg.Todo
	if sid != "" {
		// No active session id means no authoritative todo file; do not fall
		// back to the shared "_default" file (that would leak another
		// session's list into this seat's plan face).
		todos = a2aTodosFromFile(toolpkg.TodoFilePath(sid))
	}
	var goalNodes []a2a.RuntimeGoalNode
	if workingDir != "" {
		goalNodes = a2aGoalNodesFromFile(filepath.Join(workingDir, ".ggcode", openTUIA2AGoalGraphFile))
	}
	return a2aPlanFromParts(statuses, boards, tasks, todos, goalNodes)
}

// a2aPlanFromParts is the pure plan-face assembly. Nil/empty inputs simply
// leave the corresponding field nil.
func a2aPlanFromParts(statuses []swarm.TeamStatusInfo, boards []swarm.TeamBoardSnapshot, tasks []task.Task, todos []toolpkg.Todo, goalNodes []a2a.RuntimeGoalNode) *a2a.RuntimePlan {
	pl := &a2a.RuntimePlan{}
	if len(statuses) > 0 {
		boardByTeam := make(map[string]swarm.TeamBoardSnapshot, len(boards))
		for _, b := range boards {
			boardByTeam[b.ID] = b
		}
		for _, ts := range statuses {
			tv := a2a.RuntimeTeamView{TeamID: ts.ID, Name: ts.Name, LeaderID: ts.LeaderID, TaskCount: ts.TaskCount}
			for _, m := range ts.Teammates {
				tv.Members = append(tv.Members, a2a.RuntimeTeamMate{Nick: m.Name, State: string(m.Status), CurrentTask: m.CurrentTask})
			}
			if b, ok := boardByTeam[ts.ID]; ok {
				for _, tk := range b.Tasks {
					tv.Tasks = append(tv.Tasks, a2a.RuntimeBoardTask{ID: tk.ID, Subject: tk.Subject, Status: tk.Status, Assignee: tk.Assignee})
				}
			}
			pl.Teams = append(pl.Teams, tv)
		}
	}
	pl.GoalNodes = goalNodes
	for _, t := range todos {
		pl.Todos = append(pl.Todos, a2a.RuntimePlanTodo{ID: t.ID, Content: t.Content, Status: t.Status})
	}
	for _, t := range tasks {
		pl.Tasks = append(pl.Tasks, a2a.RuntimePlanTask{
			ID: t.ID, Subject: t.Subject, Status: string(t.Status), Owner: t.Owner,
			ActiveForm: t.ActiveForm, Blocks: t.Blocks, BlockedBy: t.BlockedBy,
		})
	}
	return pl
}

// a2aTodosFromFile reads the session todo file written by todo_write. Any
// read/decode error means "no todos", never a snapshot failure.
func a2aTodosFromFile(path string) []toolpkg.Todo {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var todos []toolpkg.Todo
	if json.Unmarshal(b, &todos) != nil {
		return nil
	}
	return todos
}

// a2aGoalGraphNode mirrors the on-disk goal-graph node fields the plan face
// reports (internal/tool/goal_graph.go); only the peer-visible subset.
type a2aGoalGraphNode struct {
	ID       string `json:"id"`
	Level    string `json:"level"`
	Title    string `json:"title"`
	Parent   string `json:"parent"`
	Status   string `json:"status"`
	NextStep string `json:"next_step"`
}

type a2aGoalGraphDoc struct {
	Nodes map[string]a2aGoalGraphNode `json:"nodes"`
}

// a2aGoalNodesFromFile reads the project goal graph and returns nodes sorted
// by id (stable snapshots). Missing or corrupt files yield nil: the goal
// layer is optional for TUI2/daemon.
func a2aGoalNodesFromFile(path string) []a2a.RuntimeGoalNode {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var gg a2aGoalGraphDoc
	if json.Unmarshal(b, &gg) != nil {
		return nil
	}
	ids := make([]string, 0, len(gg.Nodes))
	for id := range gg.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]a2a.RuntimeGoalNode, 0, len(ids))
	for _, id := range ids {
		n := gg.Nodes[id]
		out = append(out, a2a.RuntimeGoalNode{ID: n.ID, Level: n.Level, Title: n.Title, Parent: n.Parent, Status: n.Status, NextStep: n.NextStep})
	}
	return out
}

// openTUIA2ASources is the TUI2 introspection surface: children, inflight,
// and plan. Other v3 faces stay nil and are omitted from the snapshot.
func openTUIA2ASources(subMgr *subagent.Manager, swarmMgr *swarm.Manager, taskMgr *task.Manager, sessionID func() string, workingDir string) *a2aintrospect.Sources {
	return &a2aintrospect.Sources{
		Children: a2aChildrenFace(subMgr),
		Inflight: a2aInflightFace(subMgr),
		Plan: func() *a2a.RuntimePlan {
			return openTUIA2APlanFace(swarmMgr, taskMgr, sessionID, workingDir)
		},
	}
}

// daemonA2ASources is the daemon slice: children/inflight only. The daemon
// has no swarm manager, so no plan face is offered.
func daemonA2ASources(subMgr *subagent.Manager) *a2aintrospect.Sources {
	return &a2aintrospect.Sources{
		Children: a2aChildrenFace(subMgr),
		Inflight: a2aInflightFace(subMgr),
	}
}

// wireOpenTUIA2AIntrospector installs the TUI2 sources once the swarm manager
// is ready (wireOpenTUIRuntime's onSwarmReady callback). A2A disabled at
// startup leaves the server nil: skip instead of panicking.
func wireOpenTUIA2AIntrospector(srv *a2a.Server, subMgr *subagent.Manager, swarmMgr *swarm.Manager, taskMgr *task.Manager, sessionID func() string, workingDir string) {
	if srv == nil {
		return
	}
	srv.SetIntrospectorV3(openTUIA2ASources(subMgr, swarmMgr, taskMgr, sessionID, workingDir))
}

// wireDaemonA2AIntrospector installs the daemon sources. A2A disabled (or a
// failed start) leaves the server nil: skip instead of panicking.
func wireDaemonA2AIntrospector(srv *a2a.Server, subMgr *subagent.Manager) {
	if srv == nil {
		return
	}
	srv.SetIntrospectorV3(daemonA2ASources(subMgr))
}

package main

// TUI2's eight A2A introspector faces (tui2-retirement S6#23). The legacy
// Bubble Tea root wired all eight from its live managers; the opentui shell
// used to expose only children/inflight/plan, so same-workspace peers saw a
// seat with no status, schedule, activity, conversation or environment. The
// faces below mirror the legacy definitions (root.go at 850ae9aea, lines
// 1290-1583) against the handles runOpenTUI already holds. Every manager may
// be nil (A2A on a plain seat, tests): a face then omits its part cleanly
// instead of panicking. Content is verbatim (same workspace = trust domain).

import (
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/a2aintrospect"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/shareurl"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// openTUIA2ADeps is everything the eight faces read for the TUI2 seat. Every
// field is optional; the faces omit cleanly when one is nil.
type openTUIA2ADeps struct {
	subMgr   *subagent.Manager
	swarmMgr *swarm.Manager
	taskMgr  *task.Manager
	registry *toolpkg.Registry
	// hub: the LAN chat hub (busy / spinner of the status face).
	hub *lanchat.Hub
	// ag: the main agent (status counters, the inflight CurrentTool override).
	ag *agent.Agent
	// cfg: model (status) and vendor (env).
	cfg *config.Config
	// The schedule and env sources.
	cronScheduler *cron.Scheduler
	autoMem       *memory.AutoMemory
	commandMgr    *commands.Manager
	mcpMgr        *plugin.MCPManager
	imMgr         *im.Manager
	// sessionID resolves the live session (conversation face).
	sessionID func() string
	// sessionDir overrides session.DefaultDir (tests).
	sessionDir func() (string, error)
	// workingDir is the workspace the env face reports and git runs in.
	workingDir string
	// gitOut overrides the real git invocation (tests); nil runs git -C.
	gitOut func(args ...string) string
}

// openTUIA2AActivityWindow is how much of the debug ring the activity face
// pages over (the ring's own return cap).
const openTUIA2AActivityWindow = 200

// openTUIA2AConvTail is how many recent messages the conversation face reads
// from the session store (legacy parity).
const openTUIA2AConvTail = 200

// openTUIA2ADefaultActLimit is the activity page size when the request does
// not bound it.
const openTUIA2ADefaultActLimit = 50

// openTUIA2ASources is the TUI2 introspection surface: all eight v3 faces
// bound to the live runtime, each nil-safe.
func openTUIA2ASources(d openTUIA2ADeps) *a2aintrospect.Sources {
	return &a2aintrospect.Sources{
		Status:       a2aStatusFace(d.hub, d.ag, d.cfg),
		Inflight:     a2aInflightFaceWithMain(d.subMgr, d.ag),
		Conversation: a2aConversationFace(d.sessionID, d.sessionDir),
		Activity:     a2aActivityFace(),
		Children:     a2aChildrenFace(d.subMgr),
		Schedule:     a2aScheduleFace(d.cronScheduler, d.taskMgr),
		Env:          a2aEnvFace(d),
		Plan: func() *a2a.RuntimePlan {
			return openTUIA2APlanFace(d.swarmMgr, d.taskMgr, d.sessionID, d.workingDir)
		},
	}
}

// --- status ---------------------------------------------------------------

// a2aStatusFrom maps the seat's LAN presence, the agent's run counters and
// the configured model to the status face (legacy statusFace fields).
func a2aStatusFrom(p lanchat.Participant, rs agent.RuntimeStatsSnapshot, model string) *a2a.RuntimeStatus {
	st := &a2a.RuntimeStatus{Busy: p.AgentBusy, Model: model}
	if p.AgentStatusSince > 0 {
		st.BusySince = time.Unix(p.AgentStatusSince, 0).UTC().Format(time.RFC3339)
		st.Spinner = p.AgentStatus
	}
	st.Goal = rs.Goal
	st.Iteration = rs.Iterations
	st.TokensIn = rs.TokensIn
	st.TokensOut = rs.TokensOut
	st.ContextPct = rs.ContextPct
	// Autopilot health: lets a peer tell "winding down" from "stuck".
	st.GoalProgress = &a2a.RuntimeGoalProgress{
		HasGoal:       rs.Goal != "",
		StrategistRun: rs.StrategistCalls,
		NoProgressRun: rs.NoProgressStreak,
	}
	if rs.BudgetTotal > 0 {
		st.BudgetPct = float64(rs.BudgetUsed) / float64(rs.BudgetTotal) * 100
	}
	return st
}

func a2aStatusFace(hub *lanchat.Hub, ag *agent.Agent, cfg *config.Config) func() *a2a.RuntimeStatus {
	return func() *a2a.RuntimeStatus {
		var p lanchat.Participant
		if hub != nil {
			p = hub.SelfParticipant()
		}
		var rs agent.RuntimeStatsSnapshot
		if ag != nil {
			rs = ag.RuntimeStats()
		}
		model := ""
		if cfg != nil {
			model = cfg.Model
		}
		return a2aStatusFrom(p, rs, model)
	}
}

// --- inflight (main agent first) ------------------------------------------

// a2aInflightWithMain overlays the main agent's in-flight tool call on the
// sub-agent view: the main agent's own call is what the user is waiting on,
// so it leads; between calls the sub-agent view stands. The result is a
// copy so callers may keep their own pointer (the daemon slice reuses it).
func a2aInflightWithMain(inflight *a2a.RuntimeInflight, ct agent.CurrentToolCallSnapshot) *a2a.RuntimeInflight {
	if ct.Tool == "" {
		return inflight
	}
	out := a2a.RuntimeInflight{}
	if inflight != nil {
		out = *inflight
	}
	out.Tool = ct.Tool
	out.ParamsHead = ct.ParamsHead
	out.StartedAt = ct.StartedAt.UTC().Format(time.RFC3339)
	return &out
}

func a2aInflightFaceWithMain(subMgr *subagent.Manager, ag *agent.Agent) func() *a2a.RuntimeInflight {
	base := a2aInflightFace(subMgr)
	return func() *a2a.RuntimeInflight {
		inflight := base()
		if ag == nil {
			return inflight
		}
		return a2aInflightWithMain(inflight, ag.CurrentTool())
	}
}

// --- conversation ---------------------------------------------------------

// a2aConversationTurns reads the live session's recent turns from the JSONL
// store (role + text, verbatim). An empty or "__new__" session id, a missing
// store or an unreadable file yields no turns - never an error. A nil
// sessionDir means the default store (session.DefaultDir(), where the TUI
// writes its sessions), like the legacy face; NewJSONLStore("") would fail
// on MkdirAll and silently kill the face.
func a2aConversationTurns(sessionID func() string, sessionDir func() (string, error)) []a2a.RuntimeConversationTurn {
	sid := ""
	if sessionID != nil {
		sid = sessionID()
	}
	if sid == "" || sid == "__new__" {
		return nil
	}
	var dir string
	var err error
	if sessionDir != nil {
		dir, err = sessionDir()
	} else {
		dir, err = session.DefaultDir()
	}
	if err != nil || dir == "" {
		return nil
	}
	st, err := session.NewJSONLStore(dir)
	if err != nil {
		return nil
	}
	msgs := st.RecentMessages(sid, openTUIA2AConvTail)
	turns := make([]a2a.RuntimeConversationTurn, 0, len(msgs))
	for _, m := range msgs {
		turns = append(turns, a2a.RuntimeConversationTurn{Role: m.Role, Text: m.Content})
	}
	return turns
}

func a2aConversationFace(sessionID func() string, sessionDir func() (string, error)) func(cursor string, limit int) ([]a2a.RuntimeConversationTurn, string, bool) {
	return func(cursor string, limit int) ([]a2a.RuntimeConversationTurn, string, bool) {
		return a2aintrospect.ConversationFromTurns(a2aConversationTurns(sessionID, sessionDir))(cursor, limit)
	}
}

// --- activity -------------------------------------------------------------

// a2aActivityFromEntries adapts the in-memory debug ring to the activity
// cursor contract: pages are oldest-first tail windows of the mapped events;
// the first call serves the newest page, the cursor is the exclusive end index
// of the next (older) page, and a cursor outside [0, len] (the window moved
// under it, or garbage) yields an empty, untruncated page like
// ConversationFromTurns. The ring carries no touched-file information, so
// files stay nil.
func a2aActivityFromEntries(all []debug.RingEntry) func(cursor string, limit int) ([]a2a.RuntimeActivityEvent, []a2a.RuntimeFileTouch, string, bool) {
	events := a2aintrospect.ActivityFromRingEntries(all)
	return func(cursor string, limit int) ([]a2a.RuntimeActivityEvent, []a2a.RuntimeFileTouch, string, bool) {
		end := len(events)
		if cursor != "" {
			n, err := strconv.Atoi(cursor)
			if err != nil || n < 0 || n > len(events) {
				return nil, nil, "", false
			}
			end = n
		}
		limit = a2aPageLimit(limit, openTUIA2ADefaultActLimit)
		start := end - limit
		trunc := start > 0
		if start < 0 {
			start = 0
		}
		next := ""
		if trunc {
			next = strconv.Itoa(start)
		}
		return append([]a2a.RuntimeActivityEvent(nil), events[start:end]...), nil, next, trunc
	}
}

// a2aPageLimit bounds a page size: non-positive values fall back to def,
// anything above the snapshot cap is clamped.
func a2aPageLimit(n, def int) int {
	switch {
	case n <= 0:
		return def
	case n > a2aintrospect.MaxSnapshotLimit:
		return a2aintrospect.MaxSnapshotLimit
	}
	return n
}

func a2aActivityFace() func(cursor string, limit int) ([]a2a.RuntimeActivityEvent, []a2a.RuntimeFileTouch, string, bool) {
	return func(cursor string, limit int) ([]a2a.RuntimeActivityEvent, []a2a.RuntimeFileTouch, string, bool) {
		return a2aActivityFromEntries(debug.RingHistoryMax(openTUIA2AActivityWindow, ""))(cursor, limit)
	}
}

// --- schedule -------------------------------------------------------------

// a2aScheduleFrom maps cron jobs (recurring and pending one-shots alike) and
// the session task board to the schedule face, with the fire-health block.
func a2aScheduleFrom(jobs []cron.Job, tasks []task.Task) *a2a.RuntimeSchedule {
	sch := &a2a.RuntimeSchedule{}
	for _, j := range jobs {
		rc := a2a.RuntimeCron{ID: j.ID, Cron: j.CronExpr, Prompt: j.Prompt}
		if !j.NextFire.IsZero() {
			rc.NextFire = j.NextFire.UTC().Format(time.RFC3339)
		}
		if !j.LastFire.IsZero() {
			rc.LastFire = j.LastFire.UTC().Format(time.RFC3339)
		}
		rc.FireCount = j.FireCount
		rc.MissedCount = j.MissedCount
		sch.Crons = append(sch.Crons, rc)
	}
	for _, tk := range tasks {
		sch.Todos = append(sch.Todos, a2a.RuntimeTodo{ID: tk.ID, Subject: tk.Subject, Status: string(tk.Status), ActiveForm: tk.ActiveForm})
	}
	return sch
}

func a2aScheduleFace(scheduler *cron.Scheduler, taskMgr *task.Manager) func() *a2a.RuntimeSchedule {
	return func() *a2a.RuntimeSchedule {
		var jobs []cron.Job
		if scheduler != nil {
			jobs = scheduler.List()
		}
		var tasks []task.Task
		if taskMgr != nil {
			tasks = taskMgr.List()
		}
		return a2aScheduleFrom(jobs, tasks)
	}
}

// --- env ------------------------------------------------------------------

// a2aEnvInputs is what the env face gathers before mapping; the pure mapper
// keeps the state rules testable without live managers.
type a2aEnvInputs struct {
	workspace, provider, branch, head string
	dirty                             int
	memoryKeys                        []string
	skills                            []*commands.Command
	mcp                               []plugin.MCPServerInfo
	adapters                          []im.AdapterState
	mobile                            *toolpkg.RuntimeMobileInfo
}

// a2aEnvFrom maps the gathered inputs to the env face. States are the runtime
// truth, verbatim: a skill is global/project/bundled by source, or disabled;
// an MCP server is its status (or disabled) with its error and tool count; an
// IM adapter is "connected" only when healthy, else its status, with its last
// error.
func a2aEnvFrom(in a2aEnvInputs) *a2a.RuntimeEnv {
	ev := &a2a.RuntimeEnv{Workspace: in.workspace, Provider: in.provider, Branch: in.branch, Head: in.head, DirtyFiles: in.dirty, MemoryKeys: in.memoryKeys}
	for _, c := range in.skills {
		if c == nil || c.LoadedFrom != commands.LoadedFromSkills {
			continue
		}
		state := string(c.Source)
		if c.Source == commands.SourceUser {
			state = "global"
		}
		if !c.Enabled {
			state = "disabled"
		}
		ev.Skills = append(ev.Skills, a2a.RuntimeEnvService{Name: c.Name, State: state})
	}
	for _, info := range in.mcp {
		svc := a2a.RuntimeEnvService{Name: info.Name, State: string(info.Status), Error: info.Error, Tools: len(info.ToolNames)}
		if info.Disabled {
			svc.State = "disabled"
		}
		ev.MCPServers = append(ev.MCPServers, svc)
	}
	for _, a := range in.adapters {
		state := a.Status
		if a.Healthy {
			state = "connected"
		}
		ev.IMAdapters = append(ev.IMAdapters, a2a.RuntimeEnvService{Name: a.Name, State: state, Error: a.LastError})
	}
	if in.mobile != nil {
		// The env face travels to A2A peers (same workspace by default, other
		// workspaces when allowed): the share URL's auth ticket must not ride
		// along (projection.go's rule - a relay credential does not travel).
		ev.Mobile = &a2a.RuntimeMobileState{Connected: in.mobile.Connected, RelayURL: shareurl.Redact(in.mobile.RelayURL), SessionID: in.mobile.SessionID}
	}
	return ev
}

// a2aGitState reads branch, short HEAD and the dirty-file count for the
// workspace ("" when git is unavailable or the dir is not a repository). Like
// the legacy face it runs on every call; the snapshot path is on demand.
func a2aGitState(workingDir string, gitOut func(args ...string) string) (branch, head string, dirty int) {
	if workingDir == "" {
		return "", "", 0
	}
	if gitOut == nil {
		gitOut = func(args ...string) string {
			b, err := exec.Command("git", append([]string{"-C", workingDir}, args...)...).Output()
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(b))
		}
	}
	branch = gitOut("rev-parse", "--abbrev-ref", "HEAD")
	head = gitOut("rev-parse", "--short", "HEAD")
	// Porcelain v1 is one line per changed path (also for renames), so count
	// lines - splitting on whitespace would count the XY code as a file.
	for _, line := range strings.Split(gitOut("status", "--porcelain"), "\n") {
		if strings.TrimSpace(line) != "" {
			dirty++
		}
	}
	return branch, head, dirty
}

// a2aMobileState reads the mobile-share tunnel state from the runtime tool's
// provider, the same truth the local `runtime` tool reports.
func a2aMobileState(registry *toolpkg.Registry) *toolpkg.RuntimeMobileInfo {
	if registry == nil {
		return nil
	}
	t, ok := registry.Get("runtime")
	if !ok {
		return nil
	}
	rt, ok := t.(toolpkg.RuntimeTool)
	if !ok || rt.Provider == nil {
		return nil
	}
	mi := rt.Provider.RuntimeMobile()
	return &mi
}

func a2aEnvFace(d openTUIA2ADeps) func() *a2a.RuntimeEnv {
	return func() *a2a.RuntimeEnv {
		in := a2aEnvInputs{workspace: d.workingDir}
		if d.cfg != nil {
			in.provider = d.cfg.Vendor
		}
		in.branch, in.head, in.dirty = a2aGitState(d.workingDir, d.gitOut)
		if d.autoMem != nil {
			if keys, err := d.autoMem.List(); err == nil {
				in.memoryKeys = keys
			}
		}
		if d.commandMgr != nil {
			in.skills = d.commandMgr.List()
		}
		if d.mcpMgr != nil {
			in.mcp = d.mcpMgr.Snapshot()
		}
		if d.imMgr != nil {
			in.adapters = d.imMgr.Snapshot().Adapters
		}
		in.mobile = a2aMobileState(d.registry)
		return a2aEnvFrom(in)
	}
}

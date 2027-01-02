package peers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// FleetAPI is what the Room/fleet tools need from the Fleet. It is a facade so
// the tools (internal/tool) depend on the behaviour, not on *Fleet, and can be
// tested against a recording fake. *Fleet implements it.
type FleetAPI interface {
	// Say posts to the Room as the agent; it refuses when the conversation
	// guard is tripped (the error carries "human input needed").
	Say(agent, text string) (Message, error)
	// Tr localizes a fixed sentence the human reads in the Room (a task
	// assignment post); the key verbatim without a translator.
	Tr(text string) string
	// Trf is Tr for a format string, filled in.
	Trf(format string, args ...any) string
	// History returns the messages after id since (newest last, at most
	// limit) and the newest id among them, and marks them read for the
	// agent. since <= 0 means "everything the agent has not read".
	History(agent string, since int64, limit int) ([]Message, int64, error)
	// Subscribe changes the agent's wake rule.
	Subscribe(agent string, mode Subscription) error
	// Agents returns the roster (home first, then spawn order).
	Agents() []*Agent
	// SpawnBuilt builds the agent through Fleet.Build and registers it.
	// There is no count limit.
	SpawnBuilt(spec AgentSpec, model string) (*Agent, error)
	// Close removes an agent. A working agent that the caller neither
	// spawned nor forces is asked in the Room instead: pending=true, no
	// error.
	Close(name, by string, force bool) (pending bool, err error)
	// Summary renders the fleet read model for an agent: the roster (name,
	// role, status, model, workspace, current tool when known, charter),
	// the conversation guard and the board (plans with task counts).
	Summary(forAgent string) string
	// Board returns the shared plan / task board; the plan_* and task_* tools
	// are thin wrappers over it and call BoardChanged after every mutation.
	Board() *Board
	// BoardChanged announces a plan / task mutation to the clients (the
	// board_update event, reason "change").
	BoardChanged()
	// AgentInfo returns a copy of the agent's announced fields (safe to read
	// without the fleet lock); false for an unknown agent.
	AgentInfo(name string) (AgentInfo, bool)
	// Transcript returns the agent's last limit transcript items (text,
	// reasoning, tool calls and results, already truncated), oldest first.
	Transcript(agent string, limit int) ([]TranscriptItem, error)
	// Ask posts a question from agent to peer (a mention carrying the
	// question's id as the reply token) and waits up to timeout for peer's
	// reply (reply.go). The guard refusal is returned verbatim.
	Ask(ctx context.Context, agent, peer, text string, timeout time.Duration) (AskOutcome, error)
	// Reply posts the agent's reply to the message inReplyTo (room_say with
	// reply_to): a waiting Ask receives it.
	Reply(agent, text string, inReplyTo int64) (Message, error)
	// SeatID is the id every surface shows for a roster agent: a seat's LAN
	// identity (its nick_role agent nick), "room" for the Room host, the
	// process agent nick for the home agent; the name as it is for anything
	// else (seat_id.go).
	SeatID(name string) string
	// ResolveSeat maps an id a surface was given (a tool argument, a mention)
	// to the roster name it addresses: the roster name, the seat's nick_role
	// composite or its LAN agent nick, case-insensitively.
	ResolveSeat(id string) (name string, ok bool)
	// Addressed reports whether msg addresses the roster agent member the way
	// the Room routes it (@all, its roster name, its seat id).
	Addressed(msg Message, member string) bool
	// SayCard posts text with a card for the human (room_say with `card`,
	// card.go), threaded under inReplyTo when it is not 0; the guard
	// refusal is Say's. The card is validated by the tool, not here.
	SayCard(agent, text string, card *RoomCard, inReplyTo int64) (Message, error)
	// ResolveCard closes the agent's own card (room_say with `close_card`):
	// nothing is posted; the Room's refusal - not the author, an unknown id -
	// is returned verbatim.
	ResolveCard(agent string, id int64) error
}

// *Fleet is the FleetAPI. Say, Subscribe, Agents, Close, Board and BoardChanged
// are its own methods; History, SpawnBuilt, Summary, AgentInfo and Transcript
// live here, Ask and Reply in reply.go.
var _ FleetAPI = (*Fleet)(nil)

// Bounds of a room_history page (the tool applies the same defaults).
const (
	DefaultHistoryLimit = 40
	MaxHistoryLimit     = 200
)

// History implements FleetAPI. The page starts after since, or after the
// agent's read cursor when since <= 0; it holds at most limit messages,
// oldest first, so the caller pages forward with the returned newest id. The
// page is marked read for the agent - the cursor only moves forward, so
// re-reading an old slice never makes newer messages unread again.
func (f *Fleet) History(agent string, since int64, limit int) ([]Message, int64, error) {
	agent = f.resolveName(agent)
	f.mu.Lock()
	_, ok := f.byName[agent]
	f.mu.Unlock()
	if !ok {
		return nil, 0, fmt.Errorf("peers: agent %q not found", agent)
	}
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	if limit > MaxHistoryLimit {
		limit = MaxHistoryLimit
	}
	msgs, newest := f.room.history(agent, since, limit)
	return msgs, newest, nil
}

// history is Since + MarkRead in one critical section: a message appended
// concurrently is either returned or left unread, never marked read unseen.
func (r *Room) history(member string, since int64, limit int) ([]Message, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cursor := since
	if cursor <= 0 {
		cursor = r.lastRead[member]
	}
	var out []Message
	for _, m := range r.msgs {
		if m.ID > cursor {
			out = append(out, m)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	if len(out) > 0 {
		newest := out[len(out)-1].ID
		if newest > r.lastRead[member] {
			r.lastRead[member] = newest
		}
		return out, newest
	}
	return out, cursor
}

// SpawnBuilt builds the agent through f.Build (the injected builder) and
// registers it through Spawn; there is no count limit. The spec is settled
// first through f.ResolveSpec when the host provides one (default worktree,
// session-bound workspace) so the builder sees the final workspace - the
// builder may resolve again, it is idempotent. An invalid spec, a missing
// builder, a resolution failure and a build failure are returned verbatim.
func (f *Fleet) SpawnBuilt(spec AgentSpec, model string) (*Agent, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if f.Build == nil {
		return nil, errors.New("peers: no agent builder configured")
	}
	if f.ResolveSpec != nil {
		resolved, err := f.ResolveSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("peers: resolving agent %q: %w", spec.Name, err)
		}
		spec = resolved
	}
	r, err := f.Build(spec)
	if err != nil {
		return nil, fmt.Errorf("peers: building agent %q: %w", spec.Name, err)
	}
	return f.Spawn(spec, r, model)
}

// Summary implements FleetAPI: the fleet read model an agent (or the Room
// agent) answers "who is doing what" and "what did I miss" from. Every seat
// is named by the id the human and the models read for it - its LAN identity
// (SeatID) - never by its roster name (owner ruling 2027-01-01: no init-4 next
// to DapperPanda_developer_agent in what a model reads). A seat whose own turn
// shows no tool names what runs instead - its sub-agents, teammates
// (child_activity.go).
//
//	Fleet: 3 agent(s) · you are alice_dev_agent
//	- alice_dev_agent · dev · working · model glm-5 · /host/ws · tool read_file · unread 2
//	  charter: ...
//	- bob_dev_agent · dev · working · /wt/bob · subagent ×2
//	Guard: streak 2 of 6
//	Board: 2 plan(s) active 1 · done 1 · tasks unassigned 1 · active 2 · accepted 3
//	- 1 "Add login" active (coordinator alice_dev_agent, acceptance human): active 2 · accepted 1
func (f *Fleet) Summary(forAgent string) string {
	type rosterRow struct {
		a                 *Agent
		status            string
		child             ChildActivity
		unread, approvals int
	}
	f.mu.Lock()
	rows := make([]rosterRow, 0, len(f.agents))
	for _, a := range f.agents {
		rows = append(rows, rosterRow{a: a, status: a.Status, child: a.Child, unread: a.Unread, approvals: a.Approvals})
	}
	f.mu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "Fleet: %d agent(s)", len(rows))
	if name := f.RoomName(); name != "" {
		fmt.Fprintf(&b, " · Room %q", name)
	}
	if f.RoomOn() {
		b.WriteString(" · Room mode on (/room close turns it off)")
	}
	if forAgent != "" {
		fmt.Fprintf(&b, " · you are %s", f.SeatID(f.resolveName(forAgent)))
	}
	b.WriteByte('\n')
	for _, row := range rows {
		a := row.a
		fmt.Fprintf(&b, "- %s · %s · %s", f.SeatID(a.Name), a.Role, row.status)
		if a.Model != "" {
			fmt.Fprintf(&b, " · model %s", a.Model)
		}
		if a.Workspace != "" {
			fmt.Fprintf(&b, " · %s", a.Workspace)
		}
		if tool := currentTool(a, row.status); tool != "" {
			fmt.Fprintf(&b, " · tool %s", tool)
		} else if row.status == StatusWorking {
			// No tool of its own: a seat whose children run says so instead
			// ("subagent ×2", "teammate reviewer").
			if label := row.child.Label(); label != "" {
				fmt.Fprintf(&b, " · %s", label)
			}
		}
		if row.unread > 0 {
			fmt.Fprintf(&b, " · unread %d", row.unread)
		}
		if row.approvals > 0 {
			fmt.Fprintf(&b, " · approvals %d", row.approvals)
		}
		if a.SpawnedBy != "" {
			fmt.Fprintf(&b, " · spawned by %s", f.SeatID(a.SpawnedBy))
		}
		b.WriteByte('\n')
		if c := oneLine(a.Charter); c != "" {
			fmt.Fprintf(&b, "  charter: %s\n", c)
		}
	}

	if remote := f.RemoteMembers(); len(remote) > 0 {
		fmt.Fprintf(&b, "Remote members (LAN): %s\n", strings.Join(remote, ", "))
	}

	switch limit := f.guard.Limit(); {
	case limit <= 0:
		b.WriteString("Guard: off\n")
	case f.guard.Tripped():
		fmt.Fprintf(&b, "Guard: tripped - human input needed (streak %d)\n", f.guard.Streak())
	default:
		fmt.Fprintf(&b, "Guard: streak %d of %d\n", f.guard.Streak(), limit)
	}

	if f.board == nil {
		b.WriteString("Board: none\n")
		return b.String()
	}
	plans := f.board.Plans()
	fmt.Fprintf(&b, "Board: %d plan(s)", len(plans))
	planStates := countBy(plans, func(p Plan) string { return p.State })
	for _, s := range []string{PlanActive, PlanDone, PlanDropped} {
		if n := planStates[s]; n > 0 {
			fmt.Fprintf(&b, " %s %d ·", s, n)
		}
	}
	totals := map[string]int{}
	for _, p := range plans {
		for _, t := range p.Tasks {
			totals[t.State]++
		}
	}
	if len(totals) > 0 {
		b.WriteString(" tasks")
		b.WriteString(taskCounts(totals))
	}
	b.WriteByte('\n')
	for _, p := range plans {
		fmt.Fprintf(&b, "- %s %q %s (coordinator %s, acceptance %s)", p.ID, p.Subject, p.State, f.SeatID(p.Coordinator), p.Acceptance)
		if n := len(p.Tasks); n > 0 {
			states := map[string]int{}
			for _, t := range p.Tasks {
				states[t.State]++
			}
			b.WriteString(":")
			b.WriteString(taskCounts(states))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// taskCounts renders task counts by state in lifecycle order, skipping the
// empty ones: " unassigned 1 · active 2".
func taskCounts(counts map[string]int) string {
	var b strings.Builder
	for _, s := range []string{TaskUnassigned, TaskAssigned, TaskActive, TaskDelivered, TaskAccepted, TaskDeclined} {
		if n := counts[s]; n > 0 {
			if b.Len() > 0 {
				b.WriteString(" ·")
			}
			fmt.Fprintf(&b, " %s %d", s, n)
		}
	}
	return b.String()
}

func countBy(plans []Plan, of func(Plan) string) map[string]int {
	out := map[string]int{}
	for _, p := range plans {
		out[of(p)]++
	}
	return out
}

// currentTool names the tool a working agent is running when its ring shows a
// tool call as the latest event; an idle agent, or a ring whose last call
// already returned, shows none.
func currentTool(a *Agent, status string) string {
	if status != StatusWorking || a.Ring == nil {
		return ""
	}
	entries, _ := a.Ring.Since(0)
	for i := len(entries) - 1; i >= 0; i-- {
		ev := entries[i].Ev
		switch ev.Type {
		case provider.StreamEventToolCallChunk, provider.StreamEventToolCallDone:
			if name := strings.TrimSpace(ev.Tool.Name); name != "" {
				return name
			}
		case provider.StreamEventToolResult, provider.StreamEventToolFinished, provider.StreamEventDone, provider.StreamEventError:
			return ""
		}
	}
	return ""
}

// oneLine collapses whitespace runs (charters are often multi-line).
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// AgentInfo is a copy of an agent's announced fields - the roster row
// peer_context shows - taken under the fleet lock (the live Agent is written
// under it; a reader outside must not race with that). Name is the roster
// name (the key clients address an agent by and the hub keys its seat
// identity on); SeatID is the id humans and models read for it (SeatID), set
// by AgentInfo and "" from Roster (the LAN presence keys on the names).
type AgentInfo struct {
	Name      string `json:"name"`
	SeatID    string `json:"seat_id,omitempty"`
	Role      string `json:"role"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	Model     string `json:"model,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Charter   string `json:"charter,omitempty"`
	SpawnedBy string `json:"spawned_by,omitempty"`
	Home      bool   `json:"home,omitempty"`
	Unread    int    `json:"unread"`
	Approvals int    `json:"approvals"`
}

// agentInfoOf fills an AgentInfo from a snapshot row; ids, when given, adds
// the seat id the agent is shown by.
func agentInfoOf(s agentSnap, ids func(string) string) AgentInfo {
	info := AgentInfo{Name: s.name, Role: s.role, Status: s.status, Reason: s.reason, Model: s.model,
		Workspace: s.workspace, Charter: s.charter, SpawnedBy: s.spawnedBy, Home: s.home,
		Unread: s.unread, Approvals: s.approvals}
	if ids != nil {
		// Only an id that differs from the name is news (omitempty): a seat
		// without an identity shows as its name.
		if id := ids(s.name); id != s.name {
			info.SeatID = id
		}
	}
	return info
}

// AgentInfo implements FleetAPI. The agent may be named by its roster name
// or its seat id.
func (f *Fleet) AgentInfo(name string) (AgentInfo, bool) {
	name = f.resolveName(name)
	for _, s := range f.snapshot() {
		if s.name != name {
			continue
		}
		return agentInfoOf(s, f.SeatID), true
	}
	return AgentInfo{}, false
}

// Roster lists every agent's announced fields in the roster's order: what
// the host publishes in the process's LAN presence (which agents run here,
// so a peer knows which one to address) - not a live Agent, so a reader
// outside the fleet lock is safe. Names are the roster names: the hub keys
// its seat identities on them.
func (f *Fleet) Roster() []AgentInfo {
	snap := f.snapshot()
	out := make([]AgentInfo, 0, len(snap))
	for _, s := range snap {
		out = append(out, agentInfoOf(s, nil))
	}
	return out
}

// TranscriptItem is one transcript item of an agent's ring: the client form
// of the event (AgentTextData) with its sequence and time.
type TranscriptItem struct {
	Seq uint64    `json:"seq"`
	At  time.Time `json:"at"`
	AgentTextData
}

// Bounds of a Transcript page (peer_context applies the same defaults).
const (
	DefaultTranscriptLimit = 40
	MaxTranscriptLimit     = 100
)

// Transcript implements FleetAPI: the newest limit transcript items of the
// agent's ring (the events a transcript shows, mapped by agentTextData),
// oldest first. An agent without a ring has an empty transcript.
func (f *Fleet) Transcript(agent string, limit int) ([]TranscriptItem, error) {
	agent = f.resolveName(agent)
	var ring *Ring
	found := false
	for _, s := range f.snapshot() {
		if s.name == agent {
			ring, found = s.ring, true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("peers: agent %q not found", agent)
	}
	if limit <= 0 {
		limit = DefaultTranscriptLimit
	}
	if limit > MaxTranscriptLimit {
		limit = MaxTranscriptLimit
	}
	out := []TranscriptItem{}
	if ring == nil {
		return out, nil
	}
	entries, _ := ring.Since(0)
	for _, e := range entries {
		if data, ok := agentTextData(e.Ev); ok {
			out = append(out, TranscriptItem{Seq: e.Seq, At: e.At, AgentTextData: data})
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

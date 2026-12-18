package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/tool"
)

// IntrospectPeerV3 requests a runtime/snapshot from a peer over the plain
// A2A JSON-RPC transport (#5597 v3: no HMAC/nonce headers - identical trust
// to message/send, the server's existing first gate applies). #5667:
// domainKey (when known) mints the X-Ggcode-Workspace-Proof credential the
// peer's declared-workspace gate arm verifies; nil = no proof sent (the
// peer falls back to its roster reverse-lookup arm).
func IntrospectPeerV3(ctx context.Context, endpoint, apiKey, selfWorkspace string, domainKey []byte, req SnapshotRequest) (*RuntimeSnapshotV3, error) {
	if req.Depth == "" {
		req.Depth = DepthFull
	}
	params, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	reqID, _ := json.Marshal(fmt.Sprintf("introspect-%d", time.Now().UnixNano()))
	body, err := json.Marshal(JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  MethodRuntimeSnapshot,
		Params:  params,
	})
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	// #5655: self-declare the caller's workspace so the peer's gate can
	// apply the same-workspace trust arm across hosts.
	if selfWorkspace != "" {
		hreq.Header.Set(WorkspaceHeader, selfWorkspace)
	}
	// #5667: bind the declaration to a credential - a stateless proof of
	// possession of the PEER's workspace domain key (resolved from the
	// discovery roster; same-host/shared-FS callers share the key file).
	if len(domainKey) == 32 {
		if proof, perr := BuildWorkspaceProof(domainKey, MethodRuntimeSnapshot, time.Now()); perr == nil {
			hreq.Header.Set(WorkspaceProofHeader, proof)
		}
	}
	if apiKey != "" {
		hreq.Header.Set("X-API-Key", apiKey)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("a2a introspect: transport: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// #125/G4: actionable 401 diagnosis instead of a JSON decode error.
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, fmt.Errorf("a2a introspect: HTTP 401 unauthorized from %s (reason=%s); remediation: present the peer's configured credential (X-API-Key from config a2a.auth.api_key, or Authorization: Bearer); server accepts: %s", endpoint, resp.Header.Get("X-Auth-Reason"), resp.Header.Get("WWW-Authenticate"))
		}
		return nil, fmt.Errorf("a2a introspect: HTTP %d from %s", resp.StatusCode, endpoint)
	}
	var rpcResp JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return nil, fmt.Errorf("a2a introspect: decode: %w", err)
	}
	if rpcResp.Error != nil {
		// A -32003 peer restricts introspection to its own workspace; name
		// the two possible causes so an agent does not retry blindly.
		detail := rpcResp.Error.Message
		if rpcResp.Error.Code == ErrCodeCrossWorkspaceIntrospect {
			detail += " (the peer limits introspection to its own workspace: a2a.introspect_same_workspace_only is on there, or it runs an older build that denied cross-workspace callers by default)"
		}
		return nil, fmt.Errorf("a2a introspect: peer error (code %d): %s", rpcResp.Error.Code, detail)
	}
	raw, err := json.Marshal(rpcResp.Result)
	if err != nil {
		return nil, err
	}
	var snap RuntimeSnapshotV3
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, fmt.Errorf("a2a introspect: snapshot decode: %w", err)
	}
	return &snap, nil
}

// WorkspaceForEndpoint returns the workspace of the discovered seat at
// endpoint, or "" when no roster entry matches.
func WorkspaceForEndpoint(instances []InstanceInfo, endpoint string) string {
	ep := normEndpoint(endpoint)
	for _, inst := range instances {
		if normEndpoint(inst.Endpoint) == ep {
			return inst.Workspace
		}
	}
	return ""
}

// FindPinnedInstance returns the roster entry a target names exactly: the
// "name:port" the list prints for a seat (its project and port), the seat's
// id, or its endpoint. nil when the roster has no such seat - a host:port
// that is no roster name is a direct address, not something to guess at, and
// a bare name is FindInstance's tier (nick first).
//
// One seat can sit in the roster under several rows (one per interface); the
// row seen most recently wins.
func FindPinnedInstance(instances []InstanceInfo, target string) *InstanceInfo {
	want := normEndpoint(strings.ToLower(strings.TrimSpace(target)))
	if want == "" {
		return nil
	}
	var best *InstanceInfo
	for i := range instances {
		inst := &instances[i]
		if !strings.EqualFold(inst.DisplayName(), want) && !strings.EqualFold(inst.ID, want) &&
			!strings.EqualFold(normEndpoint(inst.Endpoint), want) {
			continue
		}
		if best == nil || inst.LastSeen > best.LastSeen {
			best = inst
		}
	}
	return best
}

// WorkspaceTrustDeclaration returns the workspace path a caller in
// selfWorkspace self-declares (X-Ggcode-Workspace, backed by the domain-key
// proof) when introspecting a target that sits in targetWorkspace. The peer
// only ever verifies the declaration against its OWN workspace, so a target
// known to live in another workspace gets "" - send no declaration and mint
// no proof; a valid proof for ours would only hand a foreign workspace a
// replayable credential it has no use for. An unknown target workspace keeps
// the legacy behavior (declare self, the peer decides).
func WorkspaceTrustDeclaration(selfWorkspace, targetWorkspace string) string {
	if selfWorkspace == "" || (targetWorkspace != "" && targetWorkspace != selfWorkspace) {
		return ""
	}
	return selfWorkspace
}

// IntrospectTool is the agent-facing peer context client (#5597 v3):
// one hop, eight faces, verbatim. target="list" enumerates peers.
type IntrospectTool struct {
	registry  *Registry
	apiKey    string
	workspace string
	localTool *RemoteTool

	// #5667: own workspace domain key (SetDomainKey from the server
	// wiring, or lazily loaded from the workspace on first use). Guarded by
	// domainKeyMu: SetDomainKey and the lazy load race when introspect calls
	// run concurrently.
	domainKeyMu  sync.Mutex
	domainKey    []byte
	domainKeySet bool
}

func NewIntrospectTool(reg *Registry, apiKey, selfWorkspace string) *IntrospectTool {
	rt := NewRemoteTool(reg, apiKey)
	// #5617: the workingDir was previously accepted but dropped, which
	// left the inner RemoteTool without a roster fallback when the
	// registry has no registered self (one-shot / hub-less callers).
	rt.SetRosterDir(selfWorkspace)
	return &IntrospectTool{registry: reg, apiKey: apiKey, localTool: rt, workspace: selfWorkspace}
}

// SetDomainKey installs the caller-side workspace domain key (#5667).
// Without it the tool lazily loads/creates the key from its workspace on
// first introspect; failures degrade to sending no proof.
func (t *IntrospectTool) SetDomainKey(key []byte) {
	t.domainKeyMu.Lock()
	defer t.domainKeyMu.Unlock()
	t.domainKey = key
	t.domainKeySet = true
}

// ownDomainKey lazily resolves the local workspace key (same host or
// shared-FS peers hold the same key file, so this is the correct proof
// key for direct-endpoint targets without a roster entry). The load runs
// at most once; concurrent callers wait on the mutex and see the result.
func (t *IntrospectTool) ownDomainKey() []byte {
	t.domainKeyMu.Lock()
	defer t.domainKeyMu.Unlock()
	if t.domainKeySet {
		return t.domainKey
	}
	t.domainKeySet = true
	if ws := t.selfWorkspace(); ws != "" {
		if key, err := LoadOrCreateWorkspaceDomainKey(ws); err == nil {
			t.domainKey = key
		}
	}
	return t.domainKey
}

// peerDomainKey resolves the proof key for a target endpoint: the peer's
// advertised key from the discovery roster first (the #5667 negotiation
// channel), then the own-workspace key (correct for same-host and
// network-shared workspaces).
func (t *IntrospectTool) peerDomainKey(endpoint string) []byte {
	if instances, err := t.localTool.discover(); err == nil {
		if key := DomainKeyForEndpoint(instances, endpoint); key != nil {
			return key
		}
	}
	return t.ownDomainKey()
}

// selfWorkspace prefers the injected workspace (pipe/headless sessions
// have no populated registry) and falls back to the registry's own.
func (t *IntrospectTool) selfWorkspace() string {
	if t.workspace != "" {
		return t.workspace
	}
	return t.registry.SelfWorkspace()
}

// SetIdentityLookup wires the seat-identity bridge through to the internal
// resolver (#5616) so nick targets work for introspect too.
func (t *IntrospectTool) SetIdentityLookup(fn IdentityLookup) {
	t.localTool.SetIdentityLookup(fn)
}

func (t *IntrospectTool) Name() string { return "a2a_introspect" }

func (t *IntrospectTool) Description() string {
	return "Read a peer ggcode instance's full current context (eight faces: status / inflight / conversation verbatim with cursor / activity / children / schedule / env / plan) in ONE hop over the A2A runtime/snapshot method. " +
		"Cross-workspace: seats in OTHER workspaces on the LAN are readable too (same reach as a2a_remote); content is raw verbatim, no redaction. " +
		"Use target='list' to enumerate peers; depth='brief' for headers only; cursors paginate conversation/activity; faces=['plan'] filters to the declared working set (todos / goal graph / task board). " +
		"Use 'a2a_remote' to delegate work, 'lanchat' to talk."
}

func (t *IntrospectTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"target": {
				"type": "string",
				"description": "Target seat in ANY workspace on the LAN: project name, seat nick in a shared-workspace fleet (e.g. 'dev_ggcode'), or 'name:port' exactly as a list line prints it to pin an exact instance; or 'list' to enumerate peers (default: this workspace only; set all=true to include other workspaces)."
			},
			"all": {
				"type": "boolean",
				"description": "With target='list': include instances from OTHER workspaces too (default lists only this workspace's fleet; foreign seats collapse to one summary line)."
			},
			"depth": {
				"type": "string",
				"enum": ["brief", "full"],
				"description": "brief = face headers/counters; full (default) = verbatim conversation (20 turns) + activity (50 events)."
			},
			"faces": {
				"type": "array",
				"items": {"type": "string", "enum": ["status","inflight","conversation","activity","children","schedule","env","plan"]},
				"description": "Optional subset filter."
			},
			"category": {
				"type": "string",
				"enum": ["","mounts","state","content"],
				"description": "Optional category pull: mounts = env (MCP/IM/skills/mobile mounts); state = status+inflight+children+schedule+plan; content = conversation+activity (heavy faces, cursor-paginated). Empty = all faces (default)."
			},
			"cursor_conversation": {"type": "string", "description": "Opaque cursor from a previous conversation face."},
			"cursor_activity": {"type": "string", "description": "Opaque cursor from a previous activity face."}
		},
		"required": ["target"]
	}`)
}

func (t *IntrospectTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var params struct {
		Target     string   `json:"target"`
		All        bool     `json:"all"`
		Depth      string   `json:"depth"`
		Faces      []string `json:"faces"`
		Category   string   `json:"category"`
		CursorConv string   `json:"cursor_conversation"`
		CursorAct  string   `json:"cursor_activity"`
	}
	if err := json.Unmarshal(input, &params); err != nil {
		return tool.Result{Content: fmt.Sprintf("Invalid input: %v", err), IsError: true}, nil
	}
	if params.Target == "" || params.Target == "list" {
		return t.localTool.listInstances(ctx, params.All)
	}
	var endpoint, peerWorkspace string
	// The "name:port" the list prints for a seat is that seat. A host:port
	// the roster does not know is read as a direct address instead (#5655:
	// it must keep working with no roster at all, pipe and headless sessions
	// browse no mDNS).
	if instances, err := t.localTool.discover(); err == nil {
		if inst := FindPinnedInstance(instances, params.Target); inst != nil {
			endpoint, peerWorkspace = inst.Endpoint, inst.Workspace
		}
	}
	if endpoint == "" {
		target := params.Target
		if _, _, herr := net.SplitHostPort(target); herr != nil && strings.Contains(target, ":") {
			target = "http://" + target
		}
		if _, _, herr := net.SplitHostPort(strings.TrimPrefix(target, "http://")); herr == nil {
			endpoint = target
			if !strings.Contains(endpoint, "://") {
				endpoint = "http://" + endpoint
			}
		} else {
			inst, err := t.localTool.FindInstance(params.Target)
			if err != nil {
				return tool.Result{Content: err.Error(), IsError: true}, nil
			}
			endpoint = inst.Endpoint
			peerWorkspace = inst.Workspace
		}
	}
	if params.Category != "" {
		if _, ok := ExpandCategoryFaces(params.Category); !ok {
			return tool.Result{Content: fmt.Sprintf("Invalid input: unknown category %q (want mounts|state|content)", params.Category), IsError: true}, nil
		}
	}
	// A target in another workspace never sees this workspace's declaration
	// or proof (WorkspaceTrustDeclaration); cross-workspace reads ride the
	// peer's first auth gate alone, like message/send.
	declared := WorkspaceTrustDeclaration(t.selfWorkspace(), peerWorkspace)
	var proofKey []byte
	if declared != "" {
		proofKey = t.peerDomainKey(endpoint)
	}
	snap, err := IntrospectPeerV3(ctx, endpoint, t.apiKey, declared, proofKey, SnapshotRequest{
		Depth:      params.Depth,
		Faces:      params.Faces,
		Category:   params.Category,
		CursorConv: params.CursorConv,
		CursorAct:  params.CursorAct,
	})
	if err != nil {
		return tool.Result{Content: err.Error(), IsError: true}, nil
	}
	// Label the snapshot with the PEER's workspace: with cross-workspace
	// targets our own path next to the peer's name would mislead.
	label := peerWorkspace
	if label == "" {
		label = t.selfWorkspace()
	}
	return tool.Result{Content: FormatSnapshotV3(params.Target, label, snap)}, nil
}

// FormatSnapshotV3 renders the eight faces for an agent consumer.
func FormatSnapshotV3(target, workspace string, s *RuntimeSnapshotV3) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Peer context: %s (%s) taken %s depth=%s\n", target, workspace, s.TakenAt, s.Depth))
	if s.Status != nil {
		st := s.Status
		busy := "idle"
		if st.Busy {
			busy = "BUSY since " + st.BusySince
			if st.Spinner != "" {
				busy += " (" + st.Spinner + ")"
			}
		}
		b.WriteString(fmt.Sprintf("status: %s | model=%s goal=%q iter=%d tokens=%d/%d ctx=%.0f%%\n",
			busy, st.Model, st.Goal, st.Iteration, st.TokensIn, st.TokensOut, st.ContextPct))
		// G1 (#5672 followup): render the autopilot health + budget signals
		// the server already assembles (peer judges winding-down vs stuck).
		if st.GoalProgress != nil {
			b.WriteString(fmt.Sprintf("  goal_progress: has_goal=%v strategist_calls=%d no_progress_streak=%d\n",
				st.GoalProgress.HasGoal, st.GoalProgress.StrategistRun, st.GoalProgress.NoProgressRun))
		}
		if st.BudgetPct > 0 {
			b.WriteString(fmt.Sprintf("  budget_pct: %.1f%% (session budget incl. delegated)\n", st.BudgetPct))
		}
	}
	if s.Inflight != nil {
		b.WriteString(fmt.Sprintf("inflight: tool=%s params=%s started=%s pendingApprovals=%d\n",
			s.Inflight.Tool, s.Inflight.ParamsHead, s.Inflight.StartedAt, s.Inflight.PendingApprovals))
	}
	if s.Conversation != nil {
		b.WriteString(fmt.Sprintf("conversation: %d turns (next_cursor=%s truncated=%v)\n",
			len(s.Conversation.Turns), s.Conversation.NextCursor, s.Conversation.Truncated))
		for i, tr := range s.Conversation.Turns {
			txt := tr.Text
			if s.Depth == DepthBrief && len(txt) > 120 {
				txt = txt[:120] + "..."
			} else if len(txt) > 2000 {
				txt = txt[:2000] + "..."
			}
			b.WriteString(fmt.Sprintf("  [%s] %s\n", tr.Role, txt))
			if i >= 40 {
				b.WriteString("  ... (render cap; use cursors)\n")
				break
			}
		}
	}
	if s.Activity != nil {
		b.WriteString(fmt.Sprintf("activity: %d events, %d files (next_cursor=%s)\n",
			len(s.Activity.Events), len(s.Activity.Files), s.Activity.NextCursor))
		for i, ev := range s.Activity.Events {
			if i >= 20 {
				b.WriteString("  ... (render cap; use cursors)\n")
				break
			}
			status := "ok"
			if !ev.OK {
				status = "FAIL"
			}
			b.WriteString(fmt.Sprintf("  - %s %s %s\n", ev.TS, ev.Tool, status))
		}
		for i, f := range s.Activity.Files {
			if i >= 15 {
				break
			}
			b.WriteString(fmt.Sprintf("  file[%s]: %s\n", f.Op, f.Path))
		}
	}
	if s.Children != nil {
		b.WriteString(fmt.Sprintf("children: %d subagents, %d jobs\n", len(s.Children.Subagents), len(s.Children.Jobs)))
		for _, sa := range s.Children.Subagents {
			b.WriteString(fmt.Sprintf("  - subagent %s: %s (%s)\n", sa.ID, sa.TaskHead, sa.State))
		}
		for _, j := range s.Children.Jobs {
			b.WriteString(fmt.Sprintf("  - job %s: %s (%s)\n", j.ID, j.CmdHead, j.State))
		}
	}
	if s.Schedule != nil {
		b.WriteString(fmt.Sprintf("schedule: %d crons, %d todos\n", len(s.Schedule.Crons), len(s.Schedule.Todos)))
		for i, c := range s.Schedule.Crons {
			if i >= 5 {
				break
			}
			b.WriteString(fmt.Sprintf("  cron %s %s next=%s\n", c.ID, c.Cron, c.NextFire))
		}
		for i, tk := range s.Schedule.Todos {
			if i >= 5 {
				break
			}
			b.WriteString(fmt.Sprintf("  todo [%s] %s\n", tk.Status, tk.Subject))
		}
	}
	if s.Env != nil {
		b.WriteString(fmt.Sprintf("env: workspace=%s branch=%s head=%s dirty=%d provider=%s\n",
			s.Env.Workspace, s.Env.Branch, s.Env.Head, s.Env.DirtyFiles, s.Env.Provider))
		// G1: memory key index (names only, bodies stay local).
		if len(s.Env.MemoryKeys) > 0 {
			b.WriteString(fmt.Sprintf("  memory_keys: %s\n", strings.Join(s.Env.MemoryKeys, ", ")))
		}
	}
	if s.Plan != nil {
		b.WriteString(fmt.Sprintf("plan: %d todos, %d goal nodes, %d board tasks, %d teams\n",
			len(s.Plan.Todos), len(s.Plan.GoalNodes), len(s.Plan.Tasks), len(s.Plan.Teams)))
		for i, t := range s.Plan.Todos {
			if i >= 10 {
				b.WriteString("  ... (todo render cap)\n")
				break
			}
			b.WriteString(fmt.Sprintf("  todo [%s] %s\n", t.Status, t.Content))
		}
		for i, g := range s.Plan.GoalNodes {
			if i >= 10 {
				b.WriteString("  ... (goal render cap)\n")
				break
			}
			b.WriteString(fmt.Sprintf("  goal[%s] %s %s", g.Status, g.Level, g.Title))
			if g.NextStep != "" {
				b.WriteString(fmt.Sprintf(" -> %s", g.NextStep))
			}
			b.WriteString("\n")
		}
		for i, tk := range s.Plan.Tasks {
			if i >= 10 {
				b.WriteString("  ... (task render cap)\n")
				break
			}
			b.WriteString(fmt.Sprintf("  task [%s] %s", tk.Status, tk.Subject))
			if tk.Owner != "" {
				b.WriteString(fmt.Sprintf(" (owner=%s)", tk.Owner))
			}
			b.WriteString("\n")
		}
		for i, tm := range s.Plan.Teams {
			if i >= 10 {
				b.WriteString("  ... (team render cap)\n")
				break
			}
			b.WriteString(fmt.Sprintf("  team %s (leader=%s tasks=%d members=%d)", tm.Name, tm.LeaderID, tm.TaskCount, len(tm.Members)))
			if s.Depth == DepthBrief {
				for j, m := range tm.Members {
					if j >= 5 {
						b.WriteString(" ...")
						break
					}
					b.WriteString(fmt.Sprintf(" %s:%s", m.Nick, m.State))
				}
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

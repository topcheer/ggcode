// snapshot regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- from zz_5635_category_param_test.go ----

// #5635 take-ownership residual 1: the agent-facing schema must expose the
// EIGHTH face (#5645 plan face). The enum said "seven" long after plan
// landed - an agent could not discover or filter to it.
func TestIntrospectToolSchemaListsPlanFace(t *testing.T) {
	tt := NewIntrospectTool(nil, "", "")
	schema := string(tt.Parameters())
	if !strings.Contains(schema, `"plan"`) {
		t.Errorf("a2a_introspect schema faces enum must include \"plan\":\n%s", schema)
	}
	if strings.Contains(tt.Description(), "seven faces") {
		t.Errorf("tool description still says \"seven faces\":\n%s", tt.Description())
	}
	if !strings.Contains(tt.Description(), "plan") {
		t.Errorf("tool description must mention the plan face:\n%s", tt.Description())
	}
}

// #5635 user ruling (2): the formalized category pull parameter
// (mounts/state/content). ExpandCategoryFaces is the shared mapping.
func TestExpandCategoryFaces(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		ok   bool
	}{
		{"", nil, true},
		{"mounts", []string{"env"}, true},
		{"state", []string{"status", "inflight", "children", "schedule", "plan"}, true},
		{"content", []string{"conversation", "activity"}, true},
		{"State", []string{"status", "inflight", "children", "schedule", "plan"}, true},
		{"bogus", nil, false},
	}
	for _, c := range cases {
		got, ok := ExpandCategoryFaces(c.in)
		if ok != c.ok {
			t.Errorf("ExpandCategoryFaces(%q) ok=%v, want %v", c.in, ok, c.ok)
		}
		if c.ok && strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("ExpandCategoryFaces(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// The JSON-RPC wire shape must carry category so the CLI/agent tool and
// server compose without drift.
func TestSnapshotRequestCategorySerialization(t *testing.T) {
	b, err := json.Marshal(SnapshotRequest{Category: "state"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"category":"state"`) {
		t.Errorf("request JSON missing category: %s", b)
	}
	s2 := `{"depth":"brief","category":"content"}`
	var req SnapshotRequest
	if err := json.Unmarshal([]byte(s2), &req); err != nil {
		t.Fatal(err)
	}
	if req.Category != "content" || req.Depth != DepthBrief {
		t.Errorf("decode: %+v", req)
	}
}

// ---- from zz_g1_render_fields_test.go ----

// G1 (#5672 followup): FormatSnapshotV3 must render the health/budget/
// memory/team fields the server already assembles - raw JSON without a
// render branch silently drops them on the CLI/agent display path.
func TestFormatSnapshotV3RendersNewFields(t *testing.T) {
	s := &RuntimeSnapshotV3{Depth: DepthFull}
	s.Status = &RuntimeStatus{
		Model: "m", Iteration: 2,
		GoalProgress: &RuntimeGoalProgress{HasGoal: true, StrategistRun: 3, NoProgressRun: 1},
		BudgetPct:    41.5,
	}
	s.Env = &RuntimeEnv{Workspace: "/w", MemoryKeys: []string{"build-process", "api-gotcha"}}
	s.Plan = &RuntimePlan{
		Teams: []RuntimeTeamView{{
			TeamID: "t1", Name: "squad", LeaderID: "lead", TaskCount: 2,
			Members: []RuntimeTeamMate{{Nick: "alice_dev", State: "idle"}},
		}},
	}
	out := FormatSnapshotV3("peer", "/ws", s)
	for _, want := range []string{
		"goal_progress: has_goal=true strategist_calls=3 no_progress_streak=1",
		"budget_pct: 41.5%",
		"memory_keys: build-process, api-gotcha",
		"1 teams",
		"team squad (leader=lead tasks=2 members=1)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q in:\n%s", want, out)
		}
	}
}

// Zero-value faces render nothing new (nil GoalProgress, zero BudgetPct,
// empty MemoryKeys stay silent - omitempty parity on the display side).
func TestFormatSnapshotV3NewFieldsOmittedWhenEmpty(t *testing.T) {
	s := &RuntimeSnapshotV3{Depth: DepthFull}
	s.Status = &RuntimeStatus{Model: "m"}
	s.Env = &RuntimeEnv{Workspace: "/w"}
	out := FormatSnapshotV3("peer", "/ws", s)
	for _, ban := range []string{"goal_progress:", "budget_pct:", "memory_keys:"} {
		if strings.Contains(out, ban) {
			t.Errorf("empty face must omit %q, got:\n%s", ban, out)
		}
	}
}

// ---- from zz_introspect_cross_workspace_test.go ----

// Cross-workspace introspection is OPEN by default: a server without a
// workspace gate answers a non-loopback caller from another workspace over
// the real mux/middleware path, verbatim content included. (Before this
// change every production server installed the gate and answered -32003.)
func TestCrossWorkspaceSnapshotOpenWithoutGate(t *testing.T) {
	srv := &Server{introspectorV3: v3Fake{}}
	code, _, out := issue5667Call(t, srv, "192.168.31.99:5555", "", "", "")
	if code != http.StatusOK || out.Error != nil {
		t.Fatalf("foreign-workspace caller must be served without a gate: code=%d resp=%+v", code, out.Error)
	}
	raw, err := json.Marshal(out.Result)
	if err != nil {
		t.Fatal(err)
	}
	var snap RuntimeSnapshotV3
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Conversation == nil || len(snap.Conversation.Turns) != 20 {
		t.Fatalf("foreign caller must receive the verbatim conversation face: %+v", snap)
	}
}

// The opt-in (a2a.introspect_same_workspace_only) installs the production
// gate constructor: a foreign-workspace caller is denied with -32003 unless
// it proves membership of the server's workspace; loopback still passes.
func TestCrossWorkspaceSnapshotSameWorkspaceOnlyOptIn(t *testing.T) {
	key := issue5667Key(21)
	srv := &Server{introspectorV3: v3Fake{}, domainKey: key}
	srv.SetWorkspaceGate(NewWorkspaceGate(func() []InstanceInfo { return nil }, "/w", key))
	const foreign = "192.168.31.99:5555"

	code, _, out := issue5667Call(t, srv, foreign, "", "", "")
	if code != http.StatusOK || out.Error == nil || out.Error.Code != ErrCodeCrossWorkspaceIntrospect {
		t.Fatalf("opt-in must deny a foreign caller with -32003, got code=%d resp=%+v", code, out.Error)
	}

	proof, err := BuildWorkspaceProof(key, MethodRuntimeSnapshot, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code, _, out = issue5667Call(t, srv, foreign, "", "/w", proof); code != http.StatusOK || out.Error != nil {
		t.Fatalf("opt-in must pass a declared same-workspace caller with a valid proof: code=%d resp=%+v", code, out.Error)
	}
	if code, _, out = issue5667Call(t, srv, "127.0.0.1:5555", "", "", ""); code != http.StatusOK || out.Error != nil {
		t.Fatalf("opt-in must keep the loopback arm: code=%d resp=%+v", code, out.Error)
	}
}

func TestWorkspaceTrustDeclaration(t *testing.T) {
	cases := []struct{ name, self, target, want string }{
		{"same workspace declares self", "/w", "/w", "/w"},
		{"foreign target gets nothing", "/w", "/other", ""},
		{"unknown target keeps the legacy declaration", "/w", "", "/w"},
		{"no self workspace", "", "/w", ""},
	}
	for _, tc := range cases {
		if got := WorkspaceTrustDeclaration(tc.self, tc.target); got != tc.want {
			t.Errorf("%s: WorkspaceTrustDeclaration(%q, %q) = %q, want %q", tc.name, tc.self, tc.target, got, tc.want)
		}
	}
}

// crossWorkspaceTool builds the agent tool over a pinned discovery roster so
// the tests never browse mDNS.
func crossWorkspaceTool(t *testing.T, selfWorkspace string, roster []InstanceInfo) *IntrospectTool {
	t.Helper()
	reg := &Registry{}
	reg.selfInfo = &InstanceInfo{ID: "self", Workspace: selfWorkspace}
	tl := NewIntrospectTool(reg, "", selfWorkspace)
	tl.SetDomainKey(issue5667Key(31)) // a key IS available: withholding must be a decision, not a failure
	tl.localTool.cache = roster
	tl.localTool.cacheAt = time.Now()
	return tl
}

// snapshotPeer fakes a peer's runtime/snapshot endpoint and records the
// trust headers it received.
func snapshotPeer(t *testing.T, captured *map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*captured = map[string]string{
			"ws":    r.Header.Get(WorkspaceHeader),
			"proof": r.Header.Get(WorkspaceProofHeader),
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"schema":"v3","taken_at":"t","depth":"brief","status":{"mode":"idle"}}}`)
	}))
}

// A seat in ANOTHER workspace is readable, and it never receives this
// workspace's declaration or domain-key proof - by pinned endpoint and by
// project name alike. The snapshot is labelled with the PEER's workspace.
func TestIntrospectToolForeignTargetNoTrustHeaders(t *testing.T) {
	self := filepath.Join(t.TempDir(), "ws", "self")
	var captured map[string]string
	ts := snapshotPeer(t, &captured)
	defer ts.Close()
	peerKey := issue5667Key(41)
	foreign := []InstanceInfo{{
		ID: "f-1", Workspace: "/lan/other", Endpoint: ts.URL, Status: "ready", LastSeen: time.Now().Unix(),
		DomainKeyID: WorkspaceDomainKeyID(peerKey), DomainKey: EncodeDomainKey(peerKey),
	}}

	for _, target := range []string{strings.TrimPrefix(ts.URL, "http://"), "other"} {
		captured = nil
		tl := crossWorkspaceTool(t, self, foreign)
		out, err := tl.Execute(context.Background(), mustJSON(t, map[string]any{"target": target, "depth": "brief"}))
		if err != nil {
			t.Fatalf("target %q: %v", target, err)
		}
		if out.IsError {
			t.Fatalf("target %q: cross-workspace read failed: %s", target, out.Content)
		}
		if captured == nil || captured["ws"] != "" || captured["proof"] != "" {
			t.Fatalf("target %q: a foreign-workspace peer must get no trust headers, got %v", target, captured)
		}
		if want := fmt.Sprintf("Peer context: %s (/lan/other)", target); !strings.Contains(out.Content, want) {
			t.Fatalf("target %q: snapshot not labelled with the peer workspace, want %q in:\n%s", target, want, out.Content)
		}
	}
}

// A same-workspace seat keeps the full declared-workspace trust headers.
func TestIntrospectToolSameWorkspaceTargetKeepsTrustHeaders(t *testing.T) {
	self := "/lan/self"
	var captured map[string]string
	ts := snapshotPeer(t, &captured)
	defer ts.Close()
	peerKey := issue5667Key(51)
	roster := []InstanceInfo{{
		ID: "s-1", Workspace: self, Endpoint: ts.URL, Status: "ready",
		DomainKeyID: WorkspaceDomainKeyID(peerKey), DomainKey: EncodeDomainKey(peerKey),
	}}

	tl := crossWorkspaceTool(t, self, roster)
	out, err := tl.Execute(context.Background(), mustJSON(t, map[string]any{"target": "self", "depth": "brief"}))
	if err != nil {
		t.Fatal(err)
	}
	if out.IsError {
		t.Fatalf("same-workspace read failed: %s", out.Content)
	}
	if captured["ws"] != self {
		t.Fatalf("same-workspace peer must get the declaration, got %v", captured)
	}
	if !VerifyWorkspaceProof(peerKey, MethodRuntimeSnapshot, captured["proof"], time.Now()) {
		t.Fatalf("same-workspace peer must get a proof verifying under the workspace key, got %q", captured["proof"])
	}
}

// An endpoint that is not in the discovery roster keeps the legacy behavior:
// the caller cannot tell which workspace the peer is in, so it declares
// itself and lets the peer's gate decide.
func TestIntrospectToolUnknownEndpointKeepsDeclaration(t *testing.T) {
	self := filepath.Join(t.TempDir(), "ws", "self")
	var captured map[string]string
	known := snapshotPeer(t, &captured)
	defer known.Close()
	var unknown map[string]string
	ts := snapshotPeer(t, &unknown)
	defer ts.Close()

	tl := crossWorkspaceTool(t, self, []InstanceInfo{{ID: "f-1", Workspace: "/lan/other", Endpoint: known.URL, Status: "ready"}})
	out, err := tl.Execute(context.Background(), mustJSON(t, map[string]any{"target": strings.TrimPrefix(ts.URL, "http://"), "depth": "brief"}))
	if err != nil {
		t.Fatal(err)
	}
	if out.IsError {
		t.Fatalf("unknown-endpoint read failed: %s", out.Content)
	}
	if unknown["ws"] != self {
		t.Fatalf("an endpoint outside the roster must still get the self-declaration, got %v", unknown)
	}
}

// A -32003 from an opted-in (or older) peer names the cause so the agent
// does not retry blindly.
func TestIntrospectPeerV3DenialNamesTheCause(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":%d,"message":"Cross-workspace introspection denied"}}`, ErrCodeCrossWorkspaceIntrospect)
	}))
	defer ts.Close()
	_, err := IntrospectPeerV3(context.Background(), ts.URL, "", "/w", nil, SnapshotRequest{Depth: DepthBrief})
	if err == nil {
		t.Fatal("-32003 must surface as an error")
	}
	for _, want := range []string{"introspect_same_workspace_only", "older build"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("denial must mention %q, got: %v", want, err)
		}
	}
}

// The list view: all=true no longer claims "in this workspace", and the
// collapsed foreign line tells the agent those seats are addressable by name.
func TestListInstancesCrossWorkspaceHint(t *testing.T) {
	reg := &Registry{}
	reg.selfInfo = &InstanceInfo{ID: "self", Workspace: "/ws/home"}
	rt := &RemoteTool{
		registry: reg,
		cache: []InstanceInfo{
			{ID: "s-1", Workspace: "/ws/home", Endpoint: "http://h:1", Status: "ready"},
			{ID: "s-2", Workspace: "/ws/away", Endpoint: "http://h:2", Status: "ready"},
		},
		cacheAt: time.Now(),
	}
	scoped, err := rt.listInstances(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scoped.Content, "in this workspace") {
		t.Fatalf("default view must still name its scope:\n%s", scoped.Content)
	}
	if !strings.Contains(scoped.Content, "External workspaces (addressable by project name") {
		t.Fatalf("foreign line must say the seats are addressable by name:\n%s", scoped.Content)
	}
	all, err := rt.listInstances(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all.Content, "across all workspaces") || strings.Contains(all.Content, "in this workspace") {
		t.Fatalf("all=true header must state the LAN-wide scope:\n%s", all.Content)
	}
}

// ---- from zz_issue5599_test.go ----

// #5599 (rebased onto v3 #5600): FormatSnapshotV3 must not panic when any
// face is nil (unwired source / stub introspector / nil-snap branches).
// The v2 guard semantics migrated: nil faces are skipped, never deref'd.
func TestFormatSnapshotV3NilFacesNoPanic(t *testing.T) {
	out := FormatSnapshotV3("peer", "ws", &RuntimeSnapshotV3{Schema: "v3", Depth: "full"})
	if strings.Contains(out, "panic") {
		t.Fatalf("panic leaked into output: %q", out)
	}
	if !strings.Contains(out, "depth=full") {
		t.Fatalf("header row lost: %q", out)
	}
	// every face individually nil while others render
	out = FormatSnapshotV3("peer", "ws", &RuntimeSnapshotV3{
		Schema: "v3", Depth: "brief",
		Status:   &RuntimeStatus{Busy: true, Model: "m"},
		Schedule: &RuntimeSchedule{Todos: []RuntimeTodo{{ID: "1", Subject: "s", Status: "in_progress"}}},
	})
	if !strings.Contains(out, "BUSY") || !strings.Contains(out, "todo") {
		t.Fatalf("rendered faces lost while nil faces skipped: %q", out)
	}
}

func TestFormatSnapshotV3BusyFaceRendered(t *testing.T) {
	out := FormatSnapshotV3("peer", "ws", &RuntimeSnapshotV3{
		Schema: "v3", Depth: "full",
		Status:   &RuntimeStatus{Busy: true, BusySince: "2026-11-14T00:00:00Z", Spinner: "working"},
		Env:      &RuntimeEnv{Workspace: "/w", Branch: "main", Head: "abc1234", DirtyFiles: 2, Provider: "glm"},
		Children: &RuntimeChildren{Subagents: []RuntimeSubagent{{ID: "agent-1", TaskHead: "research", State: "running"}}},
	})
	for _, want := range []string{"BUSY", "working", "branch=main", "head=abc1234", "dirty=2", "subagent agent-1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in: %q", want, out)
		}
	}
}

// ---- from zz_issue642_test.go ----

func TestIssue642_MessageSnapshotPreservesMetadata(t *testing.T) {
	orig := Message{
		Role:      "agent",
		MessageID: "msg-1",
		Parts:     []Part{{Kind: "text", Text: "hello"}},
		Metadata:  json.RawMessage(`{"partitionKey":"shard-7","routing":{"queue":"critical"}}`),
	}

	cp := orig.snapshot()

	if cp.Metadata == nil {
		t.Fatal("Message.snapshot() dropped Metadata entirely")
	}
	if !bytes.Equal(cp.Metadata, orig.Metadata) {
		t.Fatalf("Message.metadata not copied: got %s want %s", cp.Metadata, orig.Metadata)
	}

	orig.Metadata[0] = ' '
	orig.Metadata[len(orig.Metadata)-1] = ' '
	var snapMap, wantMap map[string]any
	if err := json.Unmarshal(cp.Metadata, &snapMap); err != nil {
		t.Fatalf("snapshot metadata no longer valid JSON after mutating original: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"partitionKey":"shard-7","routing":{"queue":"critical"}}`), &wantMap); err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(t, snapMap, wantMap) {
		t.Fatalf("snapshot metadata mutated with original: %s", cp.Metadata)
	}
}

func TestIssue642_ArtifactSnapshotPreservesMetadata(t *testing.T) {
	orig := Artifact{
		ArtifactID: "art-1",
		Append:     true,
		LastChunk:  false,
		Parts:      []Part{{Kind: "text", Text: "chunk"}},
		Metadata:   json.RawMessage(`{"attribution":"remote-agent","ttl":3600}`),
	}

	cp := orig.snapshot()

	if cp.Metadata == nil {
		t.Fatal("Artifact.snapshot() dropped Metadata entirely")
	}
	if !bytes.Equal(cp.Metadata, orig.Metadata) {
		t.Fatalf("Artifact.metadata not copied: got %s want %s", cp.Metadata, orig.Metadata)
	}

	orig.Metadata[0] = ' '
	var snapMap, wantMap map[string]any
	if err := json.Unmarshal(cp.Metadata, &snapMap); err != nil {
		t.Fatalf("snapshot metadata no longer valid JSON after mutating original: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"attribution":"remote-agent","ttl":3600}`), &wantMap); err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(t, snapMap, wantMap) {
		t.Fatalf("snapshot metadata mutated with original: %s", cp.Metadata)
	}
}

func TestIssue642_TaskSnapshotPropagatesNestedMetadata(t *testing.T) {
	task := &Task{
		ID:       "task-42",
		Status:   TaskStatus{State: TaskStateCompleted},
		Metadata: json.RawMessage(`{"top":true}`),
		History: []Message{{
			Role:      "agent",
			MessageID: "m1",
			Metadata:  json.RawMessage(`{"nested":"message"}`),
		}},
		Artifacts: []Artifact{{
			ArtifactID: "a1",
			Metadata:   json.RawMessage(`{"nested":"artifact"}`),
		}},
	}

	snap := task.Snapshot()

	if string(snap.History[0].Metadata) != `{"nested":"message"}` {
		t.Errorf("task history message metadata lost in Snapshot: %s", snap.History[0].Metadata)
	}
	if string(snap.Artifacts[0].Metadata) != `{"nested":"artifact"}` {
		t.Errorf("task artifact metadata lost in Snapshot: %s", snap.Artifacts[0].Metadata)
	}
	if string(snap.Metadata) != `{"top":true}` {
		t.Errorf("task top-level metadata lost in Snapshot: %s", snap.Metadata)
	}
}

func TestIssue642_SnapshotNilMetadataStaysNil(t *testing.T) {
	m := Message{Role: "user"}.snapshot()
	if m.Metadata != nil {
		t.Errorf("nil Metadata should stay nil, got %s", m.Metadata)
	}
	a := Artifact{ArtifactID: "x"}.snapshot()
	if a.Metadata != nil {
		t.Errorf("nil Metadata should stay nil, got %s", a.Metadata)
	}
}

func jsonEqual(t *testing.T, a, b map[string]any) bool {
	t.Helper()
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}

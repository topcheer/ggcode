package a2a

import (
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

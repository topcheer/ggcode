// roster regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---- from zz_introspect_pinned_name_test.go ----

// `list` prints every seat as "name:port" (burrow:61400). That name has to
// work as a target: it used to be read as the HOST "burrow" and die on a DNS
// lookup, although the roster knew exactly which instance it named.
func TestIntrospectToolPinnedNameResolvesThroughRoster(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"schema":"v3","taken_at":"t","depth":"brief","status":{"mode":"idle"}}}`)
	}))
	defer ts.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	roster := []InstanceInfo{{
		ID: "b-1", Workspace: filepath.Join(t.TempDir(), "burrow"), Endpoint: ts.URL, Status: "ready", LastSeen: time.Now().Unix(),
	}}

	for _, target := range []string{"burrow:" + port, "Burrow:" + port, "http://burrow:" + port} {
		out, err := crossWorkspaceTool(t, "/lan/self", roster).Execute(context.Background(), mustJSON(t, map[string]any{
			"target": target, "depth": "brief",
		}))
		if err != nil {
			t.Fatalf("target %q: %v", target, err)
		}
		if out.IsError {
			t.Fatalf("target %q should resolve through the roster: %s", target, out.Content)
		}
		if !strings.HasPrefix(out.Content, "Peer context: "+target+" (") || !strings.Contains(out.Content, "/burrow)") {
			t.Fatalf("target %q: snapshot should carry the pinned name and the peer's workspace, got: %.160s", target, out.Content)
		}
	}
}

func TestFindPinnedInstance(t *testing.T) {
	now := time.Now().Unix()
	live := InstanceInfo{ID: "b-live", Workspace: "/lan/burrow", Endpoint: "http://10.0.0.2:61400", LastSeen: now}
	stale := InstanceInfo{ID: "b-stale", Workspace: "/lan/burrow", Endpoint: "http://10.0.0.9:61400", LastSeen: now - 300}
	mirror := InstanceInfo{ID: "b-mirror", Workspace: "/lan/burrow", Endpoint: "http://10.0.0.2:61400", LastSeen: now - 60}
	roster := []InstanceInfo{stale, mirror, live}

	cases := []struct {
		target string
		want   string // instance ID, "" for none
	}{
		{"burrow:61400", "b-live"},
		{"BURROW:61400", "b-live"},
		{"http://burrow:61400", "b-live"},
		{"10.0.0.2:61400", "b-live"},
		{"http://10.0.0.2:61400", "b-live"},
		{"b-stale", "b-stale"},
		{"burrow:9999", ""},
		{"nosuch:61400", ""},
		{"burrow", ""},
		{"", ""},
	}
	for _, tc := range cases {
		got := FindPinnedInstance(roster, tc.target)
		if tc.want == "" {
			if got != nil {
				t.Errorf("FindPinnedInstance(%q) = %s, want nil", tc.target, got.ID)
			}
			continue
		}
		if got == nil || got.ID != tc.want {
			t.Errorf("FindPinnedInstance(%q) = %+v, want %s", tc.target, got, tc.want)
		}
	}
	if FindPinnedInstance(nil, "burrow:61400") != nil {
		t.Error("an empty roster must resolve nothing")
	}
}

// ---- from zz_issue5597_test.go ----

// seven-face source with cursor pagination over 40 synthetic turns
type v3Fake struct{}

func (v3Fake) RuntimeSnapshotV3(req SnapshotRequest) (*RuntimeSnapshotV3, error) {
	snap := &RuntimeSnapshotV3{Schema: "v3", TakenAt: "t", Depth: req.Depth}
	snap.Status = &RuntimeStatus{Busy: true, Model: "m", Goal: "g"}
	snap.Inflight = &RuntimeInflight{Tool: "edit_file"}
	// conversation cursor = plain index
	all := make([]RuntimeConversationTurn, 40)
	for i := range all {
		all[i] = RuntimeConversationTurn{Role: "user", Text: strings.Repeat("x", 300)}
	}
	lim := req.LimitConv
	if lim == 0 {
		lim = 20
	}
	start := 0
	if req.CursorConv != "" {
		json.Unmarshal([]byte(req.CursorConv), &start)
	}
	end := start + lim
	trunc := end < len(all)
	if end > len(all) {
		end = len(all)
	}
	if req.Depth == DepthBrief {
		for i := start; i < end; i++ {
			all[i].Text = all[i].Text[:120] + "..."
		}
	}
	next := ""
	if trunc {
		next = `"` + itoa(end) + `"`
	}
	snap.Conversation = &RuntimeConversation{Turns: all[start:end], NextCursor: next, Truncated: trunc}
	snap.Activity = &RuntimeActivity{Events: []RuntimeActivityEvent{{Tool: "read_file", OK: true}}}
	snap.Children = &RuntimeChildren{}
	snap.Schedule = &RuntimeSchedule{Todos: []RuntimeTodo{{ID: "1", Subject: "s", Status: "in_progress"}}}
	snap.Env = &RuntimeEnv{Workspace: "/w", Branch: "main"}
	return snap, nil
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func newV3Server(gate func(*http.Request) bool) *httptest.Server {
	srv := &Server{introspectorV3: v3Fake{}, workspaceGate: gate}
	mux := http.NewServeMux()
	mux.HandleFunc("/", srv.a2aMiddleware(srv.handleRPC))
	return httptest.NewServer(mux)
}

func postSnapshot(t *testing.T, url string, params string) (*JSONRPCResponse, error) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"runtime/snapshot"` + params + `}`
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Pin 1: seven-face shape over the real mux/middleware path, no auth config
// (zero-config default ON), no HMAC headers anywhere.
func TestIssue5597_SevenFaceShapeZeroConfig(t *testing.T) {
	ts := newV3Server(nil)
	defer ts.Close()
	out, err := postSnapshot(t, ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if out.Error != nil {
		t.Fatalf("zero-config plain call denied: %+v", out.Error)
	}
	raw, _ := json.Marshal(out.Result)
	var snap RuntimeSnapshotV3
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Schema != "v3" || snap.Status == nil || snap.Inflight == nil ||
		snap.Conversation == nil || snap.Activity == nil || snap.Children == nil ||
		snap.Schedule == nil || snap.Env == nil {
		t.Fatalf("seven-face shape broken: %+v", snap)
	}
	if len(snap.Conversation.Turns) != 20 || !snap.Conversation.Truncated || snap.Conversation.NextCursor == "" {
		t.Fatalf("default full depth contract broken: turns=%d trunc=%v cursor=%q",
			len(snap.Conversation.Turns), snap.Conversation.Truncated, snap.Conversation.NextCursor)
	}
}

// Pin 2: depth tiers - brief caps and clips; cursor paginates in full.
func TestIssue5597_DepthAndCursor(t *testing.T) {
	ts := newV3Server(nil)
	defer ts.Close()

	out, _ := postSnapshot(t, ts.URL, `,"params":{"depth":"brief","limit_conversation":5}`)
	raw, _ := json.Marshal(out.Result)
	var brief RuntimeSnapshotV3
	json.Unmarshal(raw, &brief)
	if len(brief.Conversation.Turns) != 5 {
		t.Fatalf("brief limit override ignored: %d", len(brief.Conversation.Turns))
	}

	out, _ = postSnapshot(t, ts.URL, `,"params":{"cursor_conversation":"30"}`)
	raw, _ = json.Marshal(out.Result)
	var page RuntimeSnapshotV3
	json.Unmarshal(raw, &page)
	if len(page.Conversation.Turns) != 10 || page.Conversation.Truncated {
		t.Fatalf("cursor pagination broken: turns=%d trunc=%v", len(page.Conversation.Turns), page.Conversation.Truncated)
	}
}

// Pin 3: roster workspace gate - same-workspace caller passes, foreign
// endpoint gets 403-equivalent denied; message/send is unaffected by
// design (not gated here).
func TestIssue5597_WorkspaceGate(t *testing.T) {
	ts := newV3Server(func(*http.Request) bool { return true }) // same-workspace caller
	defer ts.Close()
	out, err := postSnapshot(t, ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if out.Error != nil {
		t.Fatalf("same-workspace caller denied: %+v", out.Error)
	}

	ts2 := newV3Server(func(r *http.Request) bool { return false })
	defer ts2.Close()
	out2, _ := postSnapshot(t, ts2.URL, "")
	if out2.Error == nil || out2.Error.Code != -32003 {
		t.Fatalf("cross-workspace caller must be denied -32003, got %+v", out2.Error)
	}
}

// Pin 4: client round-trip via IntrospectPeerV3 (plain transport).
func TestIssue5597_ClientRoundTrip(t *testing.T) {
	ts := newV3Server(nil)
	defer ts.Close()
	snap, err := IntrospectPeerV3(context.Background(), ts.URL, "", "", nil, SnapshotRequest{Depth: DepthFull})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Status == nil || !snap.Status.Busy || snap.Env.Workspace != "/w" {
		t.Fatalf("client round-trip broke: %+v", snap)
	}
	_ = time.Now
}

// #5605 reviewer follow-up: the A-arm (loopback) is a NEW trust branch
// and needs its own pins - plus the B-face service-name shape.
func TestIssue5605_LoopbackPasses(t *testing.T) {
	if !WorkspaceGateDecision("127.0.0.1:54321", nil, "/w") {
		t.Fatal("loopback source must pass (one-shot CLI arm)")
	}
	if !WorkspaceGateDecision("[::1]:54321", nil, "/w") {
		t.Fatal("IPv6 loopback must pass")
	}
}

func TestIssue5605_CrossMachineRosterReject(t *testing.T) {
	roster := []InstanceInfo{{Workspace: "/w", Endpoint: "http://192.168.1.50:9700"}}
	if WorkspaceGateDecision("192.168.1.99:5555", roster, "/w") {
		t.Fatal("non-loopback host absent from roster must fail closed")
	}
	if WorkspaceGateDecision("192.168.1.50:5555", []InstanceInfo{{Workspace: "/OTHER", Endpoint: "http://192.168.1.50:9700"}}, "/w") {
		t.Fatal("roster hit with foreign workspace must fail closed")
	}
	if !WorkspaceGateDecision("192.168.1.50:5555", roster, "/w") {
		t.Fatal("roster hit with same workspace must pass")
	}
}

func TestIssue5605_ServiceNameShape(t *testing.T) {
	// B face: no double-dot malformation ("_ggcode._tcp.local.." was the
	// zero-response root cause).
	full := mDNSServiceType + "." + mDNSDomain + "."
	if strings.Contains(full, "..") {
		t.Fatalf("malformed service name %q (double dot)", full)
	}
	if mDNSServiceType != "_ggcode._tcp" {
		t.Fatalf("service type drifted: %q", mDNSServiceType)
	}
}

// #5605(C): file-backed warm roster round-trip - upsert/read/remove and
// the stale-entry TTL filter.
func TestIssue5605_RosterFileWarmFallback(t *testing.T) {
	dir := t.TempDir()
	RosterUpsert(dir, InstanceInfo{ID: "a1", Workspace: dir, Endpoint: "http://127.0.0.1:1111"})
	RosterUpsert(dir, InstanceInfo{ID: "a2", Workspace: dir, Endpoint: "http://127.0.0.1:2222"})
	got := ReadRoster(dir, "me")
	if len(got) != 2 {
		t.Fatalf("warm roster read: %d entries", len(got))
	}
	RosterRemove(dir, "a1")
	if got = ReadRoster(dir, "me"); len(got) != 1 || got[0].ID != "a2" {
		t.Fatalf("remove broke roster: %+v", got)
	}
}

// #5655: the declared-workspace arm - a cross-host caller that self-declares
// the same workspace path passes even when the roster reverse-lookup cannot
// see it (multi-host LAN: the tool path was 0% usable without this).
// #5667: extended to the credential arm - the matching declaration now
// ALSO requires a valid workspace-domain-key proof; a bare declaration
// (the public path string alone) must fail closed on a non-loopback,
// non-roster path.
func TestWorkspaceGateDeclaredWorkspaceArm(t *testing.T) {
	roster := []InstanceInfo{{Workspace: "/other", Endpoint: "http://192.168.1.50:9700"}}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	now := time.Now()
	proof, err := BuildWorkspaceProof(key, MethodRuntimeSnapshot, now)
	if err != nil {
		t.Fatal(err)
	}
	if !WorkspaceGateDecisionWithDecl("192.168.1.99:5555", "/w", proof, roster, "/w", key, now) {
		t.Error("same-workspace declaration + valid domain-key proof must pass regardless of roster/host")
	}
	if WorkspaceGateDecisionWithDecl("192.168.1.99:5555", "/w", "", roster, "/w", key, now) {
		t.Error("bare same-workspace declaration without a proof must fail closed (#5667)")
	}
	if WorkspaceGateDecisionWithDecl("192.168.1.99:5555", "/w", proof, roster, "/w", nil, now) {
		t.Error("declaration with proof but no server key installed must fail closed (#5667)")
	}
	if WorkspaceGateDecisionWithDecl("192.168.1.99:5555", "/other", proof, roster, "/w", key, now) {
		t.Error("mismatched declaration must not pass")
	}
	if WorkspaceGateDecisionWithDecl("192.168.1.99:5555", "", "", roster, "/w", key, now) {
		t.Error("empty declaration falls back to roster lookup and must fail here")
	}
}

// ---- from zz_issue5616_seat_addressing_test.go ----

// seatAddrTestEnv stands up a registry-backed RemoteTool with a fixed
// instance set; identity is derived from the instances themselves.
type seatAddrTestEnv struct {
	t         *testing.T
	rt        *RemoteTool
	instances []InstanceInfo
}

func (e *seatAddrTestEnv) addLiveInstance(nick, ws, started string) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatalf("listen: %v", err)
	}
	e.t.Cleanup(func() { _ = l.Close() })
	return e.addInstance(nick, ws, started, l.Addr().String(), true)
}

func (e *seatAddrTestEnv) addDeadInstance(nick, ws, started string) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatalf("listen: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close() // free the port: nothing listens → dead
	return e.addInstance(nick, ws, started, "127.0.0.1:"+strconv.Itoa(port), false)
}

func (e *seatAddrTestEnv) addInstance(nick, ws, started, endpoint string, online bool) string {
	id := "inst-" + nick + "-" + endpoint
	inst := InstanceInfo{
		ID:        id,
		PID:       os.Getpid(),
		Workspace: ws,
		StartedAt: started,
		Endpoint:  "http://" + endpoint,
		Status:    "ready",
		Nick:      nick,
		Role:      "dev",
		Team:      "ggcode",
	}
	if online {
		inst.LastSeen = time.Now().Unix()
	}
	e.instances = append(e.instances, inst)
	return id
}

// rebuild constructs the RemoteTool over the current instance set.
func (e *seatAddrTestEnv) rebuild() {
	e.t.Helper()
	reg := &Registry{}
	reg.SetCachedInstances(e.instances)
	e.rt = NewRemoteTool(reg, "key")
	idmap := make(map[string]Identity, len(e.instances))
	for _, inst := range e.instances {
		idmap[normEndpoint(inst.Endpoint)] = Identity{
			Nick: inst.Nick, Role: inst.Role, Team: inst.Team,
			LastSeen: inst.LastSeen, Online: inst.LastSeen > 0,
		}
	}
	e.rt.SetIdentityLookup(func(endpoint string) (Identity, bool) {
		id, ok := idmap[normEndpoint(endpoint)]
		return id, ok
	})
}

func find(t *testing.T, rt *RemoteTool, target string) (*InstanceInfo, error) {
	t.Helper()
	return rt.FindInstance(target)
}

// Ruler 1: nick target hits exactly the named seat.
func TestSeatNickUniqueHit(t *testing.T) {
	e := &seatAddrTestEnv{t: t}
	ws := filepath.Join(os.TempDir(), "ggcode")
	e.addLiveInstance("dev_ggcode", ws, "2026-11-14T10:00:00Z")
	e.addLiveInstance("ggcxf_reviewer", ws, "2026-11-14T10:01:00Z")
	e.rebuild()

	inst, err := find(t, e.rt, "dev_ggcode")
	if err != nil {
		t.Fatalf("nick resolve: %v", err)
	}
	if inst.Nick != "dev_ggcode" {
		t.Fatalf("got %q want dev_ggcode", inst.Nick)
	}
	// composite nick_role form
	if inst, err = find(t, e.rt, "ggcxf_reviewer_dev"); err != nil || inst.Nick != "ggcxf_reviewer" {
		t.Fatalf("composite nick: inst=%v err=%v", inst, err)
	}
}

// Ruler 2: same-name collision (12 seats named ggcode) resolves healthy-first.
func TestSeatSameNameHealthyFirst(t *testing.T) {
	e := &seatAddrTestEnv{t: t}
	ws := filepath.Join(os.TempDir(), "ggcode")
	dead := e.addDeadInstance("old_seat", ws, "2026-11-14T08:00:00Z")
	live := e.addLiveInstance("new_seat", ws, "2026-11-14T10:00:00Z")
	e.rebuild()

	inst, err := find(t, e.rt, "ggcode")
	if err != nil {
		t.Fatalf("same-name resolve: %v", err)
	}
	if inst.ID != live {
		t.Fatalf("resolved %s want live %s (dead %s must never answer)", inst.ID, live, dead)
	}
}

// Ruler 3: all candidates dead → explicit offline verdict, never a seat.
func TestSeatOfflineExplicit(t *testing.T) {
	e := &seatAddrTestEnv{t: t}
	ws := filepath.Join(os.TempDir(), "ggcode")
	e.addDeadInstance("seat_a", ws, "2026-11-14T08:00:00Z")
	e.addDeadInstance("seat_b", ws, "2026-11-14T07:30:00Z")
	e.rebuild()

	_, err := find(t, e.rt, "ggcode")
	if err == nil {
		t.Fatal("want explicit offline error, got nil")
	}
	if !strings.Contains(err.Error(), "unreachable") || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("offline verdict not explicit: %v", err)
	}
}

// Ruler 3b: offline nick → explicit verdict naming the seat.
func TestSeatNickOfflineExplicit(t *testing.T) {
	e := &seatAddrTestEnv{t: t}
	ws := filepath.Join(os.TempDir(), "ggcode")
	e.addDeadInstance("dev_ggcode", ws, "2026-11-14T08:00:00Z")
	e.rebuild()

	_, err := find(t, e.rt, "dev_ggcode")
	if err == nil {
		t.Fatal("want offline error for dead nick target")
	}
	if !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("verdict: %v", err)
	}
}

// Ruler 4: name:port pins the exact instance, skipping nick tier.
func TestSeatNamePortExact(t *testing.T) {
	e := &seatAddrTestEnv{t: t}
	ws := filepath.Join(os.TempDir(), "ggcode")
	e.addLiveInstance("dev_ggcode", ws, "2026-11-14T10:00:00Z")
	e.addLiveInstance("other_seat", ws, "2026-11-14T10:01:00Z")
	e.rebuild()

	inst, err := find(t, e.rt, "ggcode:"+strings.Split(normEndpoint(e.instances[1].Endpoint), ":")[1])
	if err != nil {
		t.Fatalf("name:port resolve: %v", err)
	}
	if inst.Nick != "other_seat" {
		t.Fatalf("pinned wrong seat: %q", inst.Nick)
	}
}

// Ruler 1 (#5617 full-chain form): production bridges stamp the AgentNick
// (HumanNick + "_agent"), so target=dev_ggcode must still hit that seat —
// the exact seam that broke end-to-end nick addressing while unit tests
// (which stamp bare nicks) stayed green.
func TestSeatNickAgentSuffixFullChain(t *testing.T) {
	e := &seatAddrTestEnv{t: t}
	e.addLiveInstance("dev_ggcode_agent", "/w/ggcode", "2026-11-14T10:00:00Z")
	e.addLiveInstance("reviewer_seat_agent", "/w/ggcode", "2026-11-14T10:01:00Z")
	e.rebuild()

	for _, target := range []string{
		"dev_ggcode",       // documented bare human nick
		"dev_ggcode_agent", // exact agent nick as stamped
		"dev_ggcode_dev",   // composite nick_role (env stamps role=dev)
	} {
		inst, err := find(t, e.rt, target)
		if err != nil {
			t.Fatalf("target %q: %v", target, err)
		}
		if inst.Nick != "dev_ggcode_agent" {
			t.Fatalf("target %q resolved to %q, want dev_ggcode_agent", target, inst.Nick)
		}
	}

	// The other seat is equally addressable by its bare nick.
	if inst, err := find(t, e.rt, "reviewer_seat"); err != nil || inst.Nick != "reviewer_seat_agent" {
		t.Fatalf("reviewer_seat: inst=%v err=%v", inst, err)
	}
}

// Roster/mDNS entries carry nick through discovery.
func TestSeatNickTXTAndRoster(t *testing.T) {
	fields := []string{"id=x", "workspace=/w", "nick=dev_ggcode", "role=dev", "team=ggcode"}
	got := parseTXTFields(fields)
	if got["nick"] != "dev_ggcode" || got["role"] != "dev" {
		t.Fatalf("txt parse: %v", got)
	}
	// roster file round-trip of identity fields
	dir := t.TempDir()
	info := InstanceInfo{ID: "i1", Workspace: "/w", Endpoint: "127.0.0.1:1", Nick: "dev_ggcode", Role: "dev", Team: "ggcode", LastSeen: 1700000000}
	writeRosterEntry(dir, info)
	got2 := ReadRoster(dir, "self")
	if len(got2) != 1 || got2[0].Nick != "dev_ggcode" || got2[0].LastSeen != 1700000000 {
		t.Fatalf("roster identity round-trip: %+v", got2)
	}
}

// #5617 one-shot CLI seam: a hub-less process has no registered self
// (SelfWorkspace() == ""), which used to leave discover()'s roster-identity
// overlay dead exactly where it was needed. SetRosterDir must restore the
// overlay so nick targets resolve cross-process from the warm roster file.
func TestSeatNickRosterOverlayWithoutSelf(t *testing.T) {
	// A live instance discovered via (simulated) mDNS with NO nick — as a
	// hub-less one-shot CLI sees them.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	reg := &Registry{} // never Register()ed: SelfWorkspace() == ""
	reg.SetCachedInstances([]InstanceInfo{{
		ID: "peer-1", Workspace: "/w/ggcode", Endpoint: "http://" + l.Addr().String(),
		Status: "ready", StartedAt: "2026-11-14T10:00:00Z",
	}})

	// The warm roster file carries the seat identity (heartbeat-stamped by
	// the peer's own daemon via SetSelfIdentity → RosterUpsert).
	rosterDir := t.TempDir()
	writeRosterEntry(rosterDir, InstanceInfo{
		ID: "peer-1", Workspace: "/w/ggcode", Endpoint: "http://" + l.Addr().String(),
		Nick: "dev_ggcode_agent", Role: "dev", Team: "ggcode",
	})

	rt := NewRemoteTool(reg, "key")
	rt.SetRosterDir(rosterDir)

	// Bare human nick must now resolve via roster overlay + suffix-aware
	// matchNick — the exact one-shot CLI chain that failed live.
	inst, err := rt.FindInstance("dev_ggcode")
	if err != nil {
		t.Fatalf("one-shot nick resolve: %v", err)
	}
	if inst.Nick != "dev_ggcode_agent" {
		t.Fatalf("resolved nick = %q, want dev_ggcode_agent", inst.Nick)
	}
}

// TestIssue5617DisplayNameSchemeFullEndpoints pins the DisplayName half of
// the #5617 bonus root cause in the CI suite (server_test.go's table is
// integration_local-tagged and never runs in CI): scheme-full endpoints —
// the form Server.Endpoint() and mDNS discovery both produce — must derive
// name:port, not degrade to the bare project name that collapsed every
// seat in a same-name fleet into one undifferentiated label.
func TestIssue5617DisplayNameSchemeFullEndpoints(t *testing.T) {
	cases := []struct {
		endpoint  string
		workspace string
		want      string
	}{
		{"http://10.0.0.1:8080", "/home/user/ggcode", "ggcode:8080"},
		{"https://10.0.0.1:8443/", "/home/user/ggcode", "ggcode:8443"},
		{"127.0.0.1:54321", "/home/user/ggcode", "ggcode:54321"},
		{"http://127.0.0.1:54321", "/home/user/ggcode", "ggcode:54321"},
	}
	for _, c := range cases {
		if got := (InstanceInfo{Workspace: c.workspace, Endpoint: c.endpoint}).DisplayName(); got != c.want {
			t.Errorf("DisplayName(%q) = %q, want %q", c.endpoint, got, c.want)
		}
	}
}

// ---- from zz_issue5667_test.go ----

// #5667: bind declared-workspace trust to a credential (deferred defect C
// of #5655). The workspace path string is public data; a matching
// declaration alone must not pass the introspection gate for non-loopback,
// non-roster callers. The credential is the workspace domain key (see
// workspace_key.go): advertised over the LAN discovery channel (mDNS TXT +
// roster file), proven via a stateless HMAC header.

func issue5667Key(seed byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = seed + byte(i)
	}
	return k
}

// Acceptance 1 (decision function): matching workspace string but no valid
// workspace credential is DENIED on a non-loopback, non-roster path; a
// valid proof passes; the roster arm keeps working without any proof.
func TestIssue5667MatchingDeclarationRequiresCredential(t *testing.T) {
	key := issue5667Key(1)
	foreignKey := issue5667Key(9)
	now := time.Now()
	proof, err := BuildWorkspaceProof(key, MethodRuntimeSnapshot, now)
	if err != nil {
		t.Fatal(err)
	}
	rosterNone := []InstanceInfo{{Workspace: "/other", Endpoint: "http://192.168.31.50:9700"}}

	if WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "/w", "", rosterNone, "/w", key, now) {
		t.Fatal("matching declaration WITHOUT proof must be denied on non-loopback non-roster path")
	}
	if WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "/w", "v1 garbage", rosterNone, "/w", key, now) {
		t.Fatal("malformed proof must be denied")
	}
	if WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "/w", proof, rosterNone, "/w", foreignKey, now) {
		t.Fatal("proof minted under a different key must be denied")
	}
	expired, _ := BuildWorkspaceProof(key, MethodRuntimeSnapshot, now.Add(-workspaceProofWindow-time.Minute))
	if WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "/w", expired, rosterNone, "/w", key, now) {
		t.Fatal("expired proof must be denied")
	}
	future, _ := BuildWorkspaceProof(key, MethodRuntimeSnapshot, now.Add(workspaceProofWindow+time.Minute))
	if WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "/w", future, rosterNone, "/w", key, now) {
		t.Fatal("future-dated proof must be denied")
	}
	if !WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "/w", proof, rosterNone, "/w", key, now) {
		t.Fatal("matching declaration + valid proof must pass (cross-host same-workspace, #5655 field shape)")
	}

	// Old-peer compatibility: the roster reverse-lookup arm passes with no
	// declaration and no proof at all.
	rosterHit := []InstanceInfo{{Workspace: "/w", Endpoint: "http://192.168.31.99:9700"}}
	if !WorkspaceGateDecisionWithDecl("192.168.31.99:5555", "", "", rosterHit, "/w", nil, now) {
		t.Fatal("roster-matched host must keep passing without any credential (old-peer arm unchanged)")
	}
	// Loopback arm unchanged (no proof needed).
	if !WorkspaceGateDecisionWithDecl("127.0.0.1:5555", "/w", "", nil, "/w", nil, now) {
		t.Fatal("loopback arm must stay proof-free")
	}
}

// Proof primitive: build/verify round-trip, tamper resistance, window.
func TestIssue5667ProofBuildVerify(t *testing.T) {
	key := issue5667Key(2)
	now := time.Now()
	proof, err := BuildWorkspaceProof(key, MethodRuntimeSnapshot, now)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyWorkspaceProof(key, MethodRuntimeSnapshot, proof, now) {
		t.Fatal("freshly built proof must verify")
	}
	if VerifyWorkspaceProof(issue5667Key(3), MethodRuntimeSnapshot, proof, now) {
		t.Fatal("verification under a foreign key must fail")
	}
	if VerifyWorkspaceProof(key, "message/send", proof, now) {
		t.Fatal("proof is method-bound and must not verify for another method")
	}
	// Tamper each field (replacement char guaranteed different from the
	// original so the tamper is real).
	for i := 4; i <= 28; i += 8 {
		sub := byte('a')
		if proof[i] == 'a' {
			sub = 'b'
		}
		tampered := proof[:i] + string(sub) + proof[i+1:]
		if tampered == proof {
			t.Fatalf("tamper at offset %d was a no-op", i)
		}
		if VerifyWorkspaceProof(key, MethodRuntimeSnapshot, tampered, now) {
			t.Fatalf("tampered proof (offset %d) must fail", i)
		}
	}
	if VerifyWorkspaceProof(key, MethodRuntimeSnapshot, "", now) {
		t.Fatal("empty proof must fail")
	}
	if _, err := BuildWorkspaceProof(nil, MethodRuntimeSnapshot, now); err == nil {
		t.Fatal("building a proof without a key must error")
	}
}

// Domain key file placement: git family dir first (worktree pointer
// resolves to the shared main gitdir), .ggcode fallback for non-git.
func TestIssue5667DomainKeyFiles(t *testing.T) {
	base := t.TempDir()

	// Plain git workspace: key lives at .git/a2a.key.
	gitWS := filepath.Join(base, "gitws")
	if err := os.MkdirAll(filepath.Join(gitWS, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	k1, err := LoadOrCreateWorkspaceDomainKey(gitWS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(gitWS, ".git", DomainKeyFile)); err != nil {
		t.Fatalf("key file must live in the git dir: %v", err)
	}
	k2, err := LoadOrCreateWorkspaceDomainKey(gitWS)
	if err != nil || string(k1) != string(k2) {
		t.Fatal("key must be stable across loads")
	}
	fi, err := os.Stat(filepath.Join(gitWS, ".git", DomainKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file must be 0600, got %v err=%v", fi.Mode().Perm(), err)
	}

	// Linked worktree: .git pointer file resolves up to the main gitdir so
	// the whole family shares one key.
	mainGit := filepath.Join(base, "main", ".git")
	if err := os.MkdirAll(mainGit, 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(base, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	ptr := "gitdir: " + mainGit + "/worktrees/wt"
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte(ptr), 0o644); err != nil {
		t.Fatal(err)
	}
	km, err := LoadOrCreateWorkspaceDomainKey(filepath.Join(base, "main"))
	if err != nil {
		t.Fatal(err)
	}
	kw, err := LoadOrCreateWorkspaceDomainKey(wt)
	if err != nil {
		t.Fatal(err)
	}
	if string(km) != string(kw) {
		t.Fatal("worktree family must share one domain key")
	}

	// Non-git workspace: .ggcode/a2a-domain.key fallback.
	plain := filepath.Join(base, "plainws")
	kp1, err := LoadOrCreateWorkspaceDomainKey(plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(plain, ".ggcode", WorkspaceDomainKeyFile)); err != nil {
		t.Fatalf("non-git fallback key file missing: %v", err)
	}
	kp2, err := LoadOrCreateWorkspaceDomainKey(plain)
	if err != nil || string(kp1) != string(kp2) {
		t.Fatal("fallback key must be stable")
	}
}

// Negotiation channel: the key advertisement survives the mDNS TXT and
// roster-file wire forms unchanged (same-workspace peers resolve the peer
// key with zero manual config).
func TestIssue5667KeyAdvertisementRoundTrip(t *testing.T) {
	key := issue5667Key(5)
	info := InstanceInfo{
		ID: "i1", Workspace: "/w", Endpoint: "http://192.168.31.105:64932",
		Status: "ready", PID: 42, StartedAt: "t",
		DomainKeyID: WorkspaceDomainKeyID(key),
		DomainKey:   EncodeDomainKey(key),
	}
	txt := parseTXTFields(instanceTXT(info))
	if txt["wkid"] != info.DomainKeyID || txt["wkkey"] != info.DomainKey {
		t.Fatalf("TXT advertisement lost key fields: %v", txt)
	}

	// roster file round-trip
	dir := t.TempDir()
	RosterUpsert(dir, info)
	got := ReadRoster(dir, "me")
	if len(got) != 1 || got[0].DomainKeyID != info.DomainKeyID || got[0].DomainKey != info.DomainKey {
		t.Fatalf("roster file lost key advertisement: %+v", got)
	}

	// endpoint resolution decodes usable key bytes
	if k := DomainKeyForEndpoint(got, info.Endpoint); k == nil || string(k) != string(key) {
		t.Fatal("DomainKeyForEndpoint must decode the advertised key")
	}
	if k := DomainKeyForEndpoint(got, "http://192.168.31.105:1"); k != nil {
		t.Fatal("foreign endpoint must not resolve a key")
	}
	bad := []InstanceInfo{{Endpoint: info.Endpoint, DomainKey: "zz-not-hex"}}
	if k := DomainKeyForEndpoint(bad, info.Endpoint); k != nil {
		t.Fatal("malformed advertisement must be ignored")
	}
}

// Client face: IntrospectPeerV3 attaches the proof header when it holds
// the peer key, and stays silent when it does not.
func TestIssue5667ClientSendsProofHeader(t *testing.T) {
	key := issue5667Key(7)
	var captured map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = map[string]string{
			"ws":    r.Header.Get("X-Ggcode-Workspace"),
			"proof": r.Header.Get(WorkspaceProofHeader),
		}
		w.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"result\":{\"schema\":\"v3\"}}"))
	}))
	defer ts.Close()

	if _, err := IntrospectPeerV3(context.Background(), ts.URL, "", "/w", key, SnapshotRequest{Depth: DepthFull}); err != nil {
		t.Fatal(err)
	}
	if captured["ws"] != "/w" {
		t.Fatalf("workspace declaration header missing: %v", captured)
	}
	if !VerifyWorkspaceProof(key, MethodRuntimeSnapshot, captured["proof"], time.Now()) {
		t.Fatalf("proof header must verify under the peer key, got %q", captured["proof"])
	}

	captured = nil
	if _, err := IntrospectPeerV3(context.Background(), ts.URL, "", "/w", nil, SnapshotRequest{Depth: DepthFull}); err != nil {
		t.Fatal(err)
	}
	if captured["proof"] != "" {
		t.Fatal("no key -> no proof header must be sent")
	}
}

func issue5667Server(t *testing.T, apiKey string, key []byte) *Server {
	t.Helper()
	srv := &Server{introspectorV3: v3Fake{}, domainKey: key}
	if apiKey != "" {
		srv.apiKeys = []string{apiKey}
	}
	// The a2a.introspect_same_workspace_only opt-in: root.go installs this
	// same production constructor (the default installs no gate at all).
	srv.SetWorkspaceGate(NewWorkspaceGate(func() []InstanceInfo { return nil }, "/w", key))
	return srv
}

func issue5667Call(t *testing.T, srv *Server, remoteAddr, apiKey, declared, proof string) (int, string, *JSONRPCResponse) {
	t.Helper()
	body := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"runtime/snapshot\",\"params\":{}}"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.RemoteAddr = remoteAddr
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	if declared != "" {
		req.Header.Set("X-Ggcode-Workspace", declared)
	}
	if proof != "" {
		req.Header.Set(WorkspaceProofHeader, proof)
	}
	rec := httptest.NewRecorder()
	srv.a2aMiddleware(srv.handleRPC)(rec, req)
	resp := rec.Result()
	out := JSONRPCResponse{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, rec.Header().Get("X-Auth-Reason"), &out
}

// Acceptance 1 (end-to-end, default-config LAN shape: no API key
// configured = legacy open auth arm): the two public constants no longer
// suffice - the workspace string alone gets -32003 from a non-loopback,
// non-roster caller; adding the key proof passes.
func TestIssue5667ForeignCallerDeniedWithoutProof(t *testing.T) {
	key := issue5667Key(11)
	srv := issue5667Server(t, "", key)
	const foreign = "192.168.31.99:5555"

	code, _, out := issue5667Call(t, srv, foreign, "", "/w", "")
	if code != http.StatusOK || out.Error == nil || out.Error.Code != -32003 {
		t.Fatalf("bare matching declaration must yield -32003, got code=%d resp=%+v", code, out.Error)
	}

	proof, err := BuildWorkspaceProof(key, MethodRuntimeSnapshot, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	code, _, out = issue5667Call(t, srv, foreign, "", "/w", proof)
	if code != http.StatusOK || out.Error != nil {
		t.Fatalf("declaration + valid proof must pass, got code=%d err=%+v", code, out.Error)
	}

	// A proof under a different workspace key does not help.
	foreignProof, _ := BuildWorkspaceProof(issue5667Key(12), MethodRuntimeSnapshot, time.Now())
	code, _, out = issue5667Call(t, srv, foreign, "", "/w", foreignProof)
	if code != http.StatusOK || out.Error == nil || out.Error.Code != -32003 {
		t.Fatalf("foreign-key proof must yield -32003, got code=%d resp=%+v", code, out.Error)
	}
}

// Acceptance 3 (auth-order pin): the declared-workspace headers can never
// bypass the FIRST auth gate - with an API key configured, a request with
// an invalid key gets 401 before the workspace gate runs, even when it
// carries a perfectly valid declaration + proof.
func TestIssue5667DeclaredHeaderCannotBypassAPIKeyAuth(t *testing.T) {
	key := issue5667Key(13)
	srv := issue5667Server(t, "secret-k", key)
	proof, err := BuildWorkspaceProof(key, MethodRuntimeSnapshot, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, apiKey, declared, proof string
		wantStatus                    int
		wantReason                    string
		wantRPCCode                   int
	}{
		{"invalid api key + valid proof", "WRONG", "/w", proof, http.StatusUnauthorized, "api_key_invalid", 0},
		{"missing api key + valid proof", "", "/w", proof, http.StatusUnauthorized, "api_key_missing", 0},
		{"valid api key, no proof, foreign caller", "secret-k", "/w", "", http.StatusOK, "", -32003},
		{"valid api key + valid proof", "secret-k", "/w", proof, http.StatusOK, "", 0},
	}
	for _, tc := range cases {
		code, reason, out := issue5667Call(t, srv, "192.168.31.99:5555", tc.apiKey, tc.declared, tc.proof)
		if code != tc.wantStatus {
			t.Errorf("%s: status = %d, want %d", tc.name, code, tc.wantStatus)
			continue
		}
		if tc.wantStatus == http.StatusUnauthorized && reason != tc.wantReason {
			t.Errorf("%s: X-Auth-Reason = %q, want %q", tc.name, reason, tc.wantReason)
		}
		if tc.wantStatus == http.StatusOK && tc.wantRPCCode != 0 {
			if out.Error == nil || out.Error.Code != tc.wantRPCCode {
				t.Errorf("%s: rpc error = %+v, want code %d", tc.name, out.Error, tc.wantRPCCode)
			}
		}
		if tc.wantStatus == http.StatusOK && tc.wantRPCCode == 0 && out.Error != nil {
			t.Errorf("%s: unexpected rpc error %+v", tc.name, out.Error)
		}
	}
}

// Acceptance 2 support: the caller-side resolver picks the peer
// advertised key from the discovery roster (this is the zero-manual-config
// cross-host path).
func TestIssue5667PeerKeyResolutionFromRoster(t *testing.T) {
	key := issue5667Key(15)
	peer := InstanceInfo{
		ID: "peer", Workspace: "/w", Endpoint: "http://192.168.31.105:64932",
		DomainKeyID: WorkspaceDomainKeyID(key), DomainKey: EncodeDomainKey(key),
	}
	// Endpoint variants normalize to the same peer (scheme-full vs bare).
	for _, ep := range []string{"http://192.168.31.105:64932", "192.168.31.105:64932"} {
		if k := DomainKeyForEndpoint([]InstanceInfo{peer}, ep); k == nil || string(k) != string(key) {
			t.Fatalf("endpoint %q must resolve the peer key", ep)
		}
	}
}

// ---- from zz_seat_face_merge_test.go ----

// TestMergeRosterIdentities proves the introspect-list Seat-face fix: mDNS
// advertisements whose TXT was frozen before the seat identity landed get
// their nick/role/team backfilled from the file-backed warm roster, including
// the self entry (empty selfID), while already-named instances and unknown
// pids stay untouched.
func TestMergeRosterIdentities(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "ggcode")

	reg := &Registry{selfInfo: &InstanceInfo{ID: "self-1", PID: 100, Workspace: ws}}

	roster := []InstanceInfo{
		{ID: "self-1", PID: 100, Workspace: ws, Endpoint: "http://127.0.0.1:1", Nick: "CalmKoala_developer_agent", Role: "developer"},
		{ID: "peer-2", PID: 200, Workspace: ws, Endpoint: "http://127.0.0.1:2", Nick: "ZenLion_developer_agent", Role: "developer"},
		{ID: "peer-3", PID: 300, Workspace: ws, Endpoint: "http://127.0.0.1:3"}, // no identity published
	}
	for _, e := range roster {
		RosterUpsert(ws, e)
	}
	t.Cleanup(func() { _ = os.Remove(RosterFilePath(ws)) })

	instances := []InstanceInfo{
		{ID: "mdns-100", PID: 100, Workspace: ws},                      // self, frozen TXT
		{ID: "mdns-200", PID: 200, Workspace: ws},                      // peer, frozen TXT
		{ID: "mdns-300", PID: 300, Workspace: ws},                      // peer, roster has no nick either
		{ID: "mdns-400", PID: 400, Workspace: ws},                      // not in roster at all
		{ID: "mdns-100x", PID: 100, Workspace: ws, Nick: "AlreadySet"}, // must not be overwritten
	}

	reg.mergeRosterIdentities(instances)

	want := map[string]string{
		"mdns-100":  "CalmKoala_developer_agent",
		"mdns-200":  "ZenLion_developer_agent",
		"mdns-300":  "",
		"mdns-400":  "",
		"mdns-100x": "AlreadySet",
	}
	for _, inst := range instances {
		if got := inst.Nick; got != want[inst.ID] {
			t.Errorf("%s: nick=%q, want %q", inst.ID, got, want[inst.ID])
		}
	}
	if instances[0].Role != "developer" {
		t.Errorf("role not merged: %q", instances[0].Role)
	}
}

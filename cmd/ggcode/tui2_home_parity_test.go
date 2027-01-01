package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/topcheer/ggcode/internal/util"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/swarm"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/webui"
	"github.com/topcheer/go-opentui/opentui"
)

// Tests for the daemon -> tui2 host-wiring parity port (one section per
// audit item). The wiring lines that live inside run() / runOpenTUI are
// pinned on the source (the tui2_connect_wiring_test.go style); everything
// that has a function is exercised through it.

// ---- item 1: probe key at startup ----

// overflowThenAnswerProvider scripts the first stream call as a context
// overflow that names the real window, like an OpenAI-compatible endpoint;
// summarization requests (compaction) answer from Chat.
type overflowThenAnswerProvider struct{ streams int }

func (p *overflowThenAnswerProvider) Name() string { return "overflow-stub" }

func (p *overflowThenAnswerProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{provider.TextBlock("summary")},
	}}, nil
}

func (p *overflowThenAnswerProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func (p *overflowThenAnswerProvider) ChatStream(_ context.Context, messages []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	var events []provider.StreamEvent
	if isSummaryRequest(messages) {
		events = []provider.StreamEvent{{Type: provider.StreamEventText, Text: "summary"}, {Type: provider.StreamEventDone}}
	} else {
		p.streams++
		if p.streams == 1 {
			events = []provider.StreamEvent{{Type: provider.StreamEventError, Error: errors.New("This model's maximum context length is 128000 tokens. However, you requested 150000 tokens")}}
		} else {
			events = []provider.StreamEvent{{Type: provider.StreamEventText, Text: "recovered"}, {Type: provider.StreamEventDone}}
		}
	}
	ch := make(chan provider.StreamEvent, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

func isSummaryRequest(messages []provider.Message) bool {
	for _, m := range messages {
		if m.Role != "system" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.HasPrefix(strings.TrimSpace(b.Text), "You are summarizing") {
				return true
			}
		}
	}
	return false
}

// The startup wiring must set the probe key: an overflow on the very first
// turn is attributed to the endpoint through it and the window is inferred
// (reactive compaction). Without the key InferContextWindowFromError returns
// 0 and the window never adjusts - the state the TUI was in until the first
// /model switch.
func TestRootStartupModelWiringSetsProbeKeyForOverflowInference(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GGCODE_MODEL_LIMITS_RELAY_URL", "http://127.0.0.1:1") // refresh fails fast, no network
	resolved := &config.ResolvedEndpoint{VendorID: "v1", EndpointID: "e1", BaseURL: "https://one.test", Model: "m1"}

	run := func(t *testing.T, wire bool) int {
		t.Helper()
		prov := &overflowThenAnswerProvider{}
		ag := agent.NewAgent(prov, toolpkg.NewRegistry(), "", 3)
		ag.ContextManager().SetContextWindow(200000)
		for i := 0; i < 3; i++ {
			ag.ContextManager().Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("older context")}})
			ag.ContextManager().Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("older reply")}})
		}
		if wire {
			applyRootStartupModelWiring(ag, &config.Config{}, resolved)
		}
		// The run fails on the scripted overflow; the inference happens before.
		_ = ag.RunStream(context.Background(), "latest request", func(provider.StreamEvent) {})
		return ag.ContextManager().ContextWindow()
	}

	if got := run(t, true); got != 128000 {
		t.Fatalf("context window after a startup overflow with the probe key = %d, want 128000 inferred", got)
	}
	if got := run(t, false); got != 200000 {
		t.Fatalf("control: without the wiring the window must stay at 200000, got %d", got)
	}
	if got := provider.LookupProbeCache(provider.MakeProbeKey("v1", "https://one.test", "m1")); got != 128000 {
		t.Fatalf("probe cache for the startup key = %d, want 128000", got)
	}
}

// runRootSource returns root.go's run() body for the wiring pins.
func runRootSource(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("root.go")
	if err != nil {
		t.Fatalf("read root.go: %v", err)
	}
	s := string(src)
	i := strings.Index(s, "func run(cfg *config.Config")
	if i < 0 {
		t.Fatal("run() not found in root.go")
	}
	body := s[i:]
	if end := strings.Index(body[1:], "\nfunc "); end > 0 {
		body = body[:end+1]
	}
	return body
}

// ---- item 4: project memory ----

// The TUI path never applied project memory to the agent (the daemon does);
// /memory's project file list and the memory reload stayed empty.
func TestRootAppliesProjectMemoryToTheAgent(t *testing.T) {
	body := runRootSource(t)
	if !strings.Contains(body, "agentruntime.ApplyProjectMemoryToAgent(ag, workingDir)") {
		t.Fatal("run() must apply project memory to the agent (daemon.go parity: ApplyProjectMemoryToAgent)")
	}
	// And the call is the real thing: a GGCODE.md in the working dir is picked up.
	t.Setenv("HOME", t.TempDir())
	wd := t.TempDir()
	if err := os.WriteFile(filepath.Join(wd, "GGCODE.md"), []byte("# proj\n\nuse tabs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	if _, err := agentruntime.ApplyProjectMemoryToAgent(ag, wd); err != nil {
		t.Fatalf("ApplyProjectMemoryToAgent: %v", err)
	}
	if files := ag.ProjectMemoryFiles(); len(files) != 1 || !strings.HasSuffix(files[0], "GGCODE.md") {
		t.Fatalf("project memory files = %q, want the workspace's GGCODE.md", files)
	}
}

// ---- item 5: shared-workspace probe for sub-agents ----

// Sub-agent prompts read the shared-workspace alert through the process-level
// probe; the TUI never installed it, so a sub-agent spawned beside a peer in
// the same workspace got no alert.
func TestRootSharedWorkspaceProbeMatchesTheDaemonAlert(t *testing.T) {
	ws := t.TempDir()
	hub := lanchat.NewHub("self-node", "tui", "http://127.0.0.1:1", "", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: ws})
	probe := rootSharedWorkspaceProbe(hub, ws, "en")
	if got := probe(); got != "" {
		t.Fatalf("probe without peers = %q, want silent", got)
	}
	hub.UpdatePeers([]lanchat.Participant{{NodeID: "peer-a", Workspace: ws, AgentNick: "peer-a_agent"}})
	got := probe()
	for _, want := range []string{"SHARED WORKSPACE", "peer-a_agent"} {
		if !strings.Contains(got, want) {
			t.Fatalf("probe alert missing %q, got:\n%s", want, got)
		}
	}
	if got := rootSharedWorkspaceProbe(nil, ws, "en")(); got != "" {
		t.Fatalf("probe with a nil hub = %q, want silent", got)
	}
	// Installed as the process-level probe, BuildSubAgentSystemPrompt carries it.
	t.Setenv("HOME", t.TempDir())
	agentruntime.SetSharedWorkspaceProbe(probe)
	t.Cleanup(func() { agentruntime.SetSharedWorkspaceProbe(nil) })
	prompt := agentruntime.BuildSubAgentSystemPrompt(agentruntime.SubAgentPromptContext{WorkingDir: ws}, "task", "")
	if !strings.Contains(prompt, "SHARED WORKSPACE") {
		t.Fatal("sub-agent prompt must carry the shared-workspace alert once the probe is installed")
	}
}

func TestRootInstallsTheSharedWorkspaceProbeNextToTheHub(t *testing.T) {
	body := runRootSource(t)
	if !strings.Contains(body, "agentruntime.SetSharedWorkspaceProbe(rootSharedWorkspaceProbe(lanchatHub, workingDir, cfg.Language))") {
		t.Fatal("run() must install the shared-workspace probe once the hub exists (daemon.go parity: SetSharedWorkspaceProbe)")
	}
}

// ---- item 10: --full ----

func TestRootCommandExposesTheDaemonFullFlag(t *testing.T) {
	flag := NewRootCmd().Flags().Lookup("full")
	if flag == nil {
		t.Fatal("ggcode --full is missing (daemon.go parity)")
	}
	if flag.Usage != "load all messages from the session file (default: only last 24h for rendering)" {
		t.Fatalf("--full usage = %q, want the daemon's help text", flag.Usage)
	}
	if flag.DefValue != "false" {
		t.Fatalf("--full default = %q, want false", flag.DefValue)
	}
}

func writeWindowedSessionFile(t *testing.T, dir, id string) {
	t.Helper()
	path := filepath.Join(dir, id+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	now := time.Now()
	// Struct field order puts "type" first, like the store's own records
	// (quickRecordType reads the first "type":" it meets).
	type line struct {
		Type      string           `json:"type"`
		SessionID string           `json:"session_id"`
		Timestamp time.Time        `json:"timestamp"`
		Message   provider.Message `json:"message"`
	}
	msg := func(id, role, text string, at time.Time) line {
		return line{Type: "message", SessionID: id, Timestamp: at, Message: provider.Message{
			ID: id, Role: role, Content: []provider.ContentBlock{provider.TextBlock(text)},
		}}
	}
	// 510 records two days back, then one recent record: past the
	// recentMessageThreshold the default load keeps only the 24h window
	// ending at the recent record.
	for i := 0; i < 510; i++ {
		if err := enc.Encode(msg(fmt.Sprintf("old-%d", i), "user", fmt.Sprintf("old %d", i), now.Add(-96*time.Hour).Add(time.Duration(i)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	if err := enc.Encode(msg("final", "assistant", "recent reply", now.Add(-1*time.Hour))); err != nil {
		t.Fatal(err)
	}
}

// --full must reach the store the TUI resumes from: a long session renders
// every message with it and only the last 24h window without.
func TestOpenRootSessionStoreFullLoadLoadsTheWholeSession(t *testing.T) {
	// scratchDir, not t.TempDir: the store's maintenance goroutine (index
	// flush, litter repair) outlives the test and would race the removal.
	home := scratchDir(t)
	t.Setenv("HOME", home)
	const id = "full-load-session"
	sessionsDir := filepath.Join(home, ".ggcode", "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeWindowedSessionFile(t, sessionsDir, id)

	windowed, err := openRootSessionStore(false)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := windowed.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 {
		t.Fatalf("default load kept %d messages, want only the recent one", len(loaded.Messages))
	}

	full, err := openRootSessionStore(true)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err = full.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 511 {
		t.Fatalf("--full load kept %d messages, want all 511", len(loaded.Messages))
	}
}

func TestRootOpensTheStoreWithTheFullFlag(t *testing.T) {
	body := runRootSource(t)
	if !strings.Contains(body, "openRootSessionStore(fullLoadFlag)") {
		t.Fatal("run() must open the session store through openRootSessionStore(fullLoadFlag) so --full is honoured")
	}
}

// runOpenTUISource (tui2_connect_wiring_test.go) returns runOpenTUI's body
// for the wiring pins below.

// ---- item 2: relay model-limit refresh after a provider switch ----

// syncProvider is the TUI's provider-switch hook (the /model picker and the
// IM /provider, /model commands); like the daemon's hook it must kick the
// relay catalog's background limit refresh for the new selection.
func TestSyncProviderStartsTheRelayModelLimitRefresh(t *testing.T) {
	body := runOpenTUISource(t)
	i := strings.Index(body, "syncProvider := func(reason string) error {")
	if i < 0 {
		t.Fatal("syncProvider not found in runOpenTUI")
	}
	rest := body[i:]
	if end := strings.Index(rest, "\n\t}\n"); end > 0 {
		rest = rest[:end+len("\n\t}\n")]
	}
	if !strings.Contains(rest, "agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, ag, nil)") {
		t.Fatalf("syncProvider must refresh the relay limits after ApplyProviderToAgent (daemon.go parity):\n%s", rest)
	}
}

// The refresh itself: a relay answer for the switched selection lands on the
// agent's context manager (the relay is a local test server here).
func TestRelayModelLimitRefreshAppliesTheResolvedLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/model-catalog/resolve") {
			http.NotFound(w, r)
			return
		}
		if got := r.URL.Query().Get("model_id"); got != "m2" {
			t.Errorf("resolve model_id = %q, want m2", got)
		}
		_, _ = w.Write([]byte(`{"found":true,"context_window":321000,"max_output_tokens":32000}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GGCODE_MODEL_LIMITS_RELAY_URL", srv.URL)

	// The config's active selection is the switched one, as after syncProvider.
	cfg := &config.Config{Vendor: "v1", Endpoint: "e1", Model: "m2", Vendors: map[string]config.VendorConfig{
		"v1": {Endpoints: map[string]config.EndpointConfig{"e1": {APIKey: "k1", Protocol: "openai", BaseURL: "https://one.test", SelectedModel: "m2"}}},
	}}
	resolved, prov, err := agentruntime.ResolveCurrentSelection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	agentruntime.ApplyProviderToAgent(ag, prov, resolved)
	agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, ag, nil)

	deadline := time.Now().Add(3 * time.Second)
	for ag.ContextManager().ContextWindow() != 321000 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ag.ContextManager().ContextWindow(); got != 321000 {
		t.Fatalf("context window after the relay refresh = %d, want 321000", got)
	}
}

// ---- item 3: swarm process-owner session ----

// The persistent-teams prompt surface filters by the process-level owner
// session; the TUI recorded "" at startup and never updated it, so the
// "## Persistent Teams" section was permanently empty. The binding is the
// home activation's (activateTUIHomeSession): a Room seat activates through
// activateTUISession and must not move it (peer_seat_lifecycle_test.go, seat
// lifecycle audit G12).
func TestActivateTUISessionBindsTheSwarmProcessOwnerSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const sid = "sess-owner-bind"
	// The manager's layout is <config>/swarm/teams/<session>/<team>/manifest.json
	// (board_persist.go sessionTeamsDir). The prompt-surface reader joins
	// swarm/teams once more onto the session dir (prompt_surface.go
	// describePersistedTeamsUnder), so the manifest is written in both places:
	// the owner-session binding under test must hold either way.
	manifest, _ := json.Marshal(map[string]any{
		"teamID": "team-1", "name": "Auditors", "leaderID": "leader-1",
		"createdAt": time.Now().UTC().Format(time.RFC3339), "updatedAt": time.Now().UTC().Format(time.RFC3339),
		"teammates": []map[string]any{{"id": "tm-1", "name": "alice", "role": "reviewer"}},
	})
	teamsRoot := filepath.Join(parityHomeDir(t), ".ggcode", "swarm", "teams", sid)
	for _, teamDir := range []string{filepath.Join(teamsRoot, "team-1"), filepath.Join(teamsRoot, "swarm", "teams", "team-1")} {
		if err := os.MkdirAll(teamDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(teamDir, "manifest.json"), manifest, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { swarm.SetProcessOwnerSession("") })

	if got := swarm.SummarizePersistedTeams(); len(got) != 0 {
		t.Fatalf("precondition: unfiltered surface must not list the session's team, got %+v", got)
	}
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	ses := session.NewSession("v1", "e1", "m1")
	ses.ID = sid
	activateTUIHomeSession(ag, nil, nil, ses, nil, nil, &config.Config{}, nil, nil)

	teams := swarm.SummarizePersistedTeams()
	if len(teams) != 1 || teams[0].TeamID != "team-1" || teams[0].Name != "Auditors" {
		t.Fatalf("persistent-teams surface after activation = %+v, want team-1 Auditors", teams)
	}
	if got := ag.SessionID(); got != sid {
		t.Fatalf("agent session = %q, want %q", got, sid)
	}
	// An activation without a session id must not clobber the owner session
	// (NewSession mints one, so it is cleared explicitly).
	empty := session.NewSession("v1", "e1", "m1")
	empty.ID = ""
	activateTUIHomeSession(ag, nil, nil, empty, nil, nil, &config.Config{}, nil, nil)
	if got := swarm.SummarizePersistedTeams(); len(got) != 1 {
		t.Fatalf("owner session must survive an activation without an id, got %+v", got)
	}
}

func parityHomeDir(t *testing.T) string {
	t.Helper()
	// util.HomeDir honours the HOME override the way production code does
	// (os.UserHomeDir bypasses it - TestNoDirectOsUserHomeDirOutsideUtil).
	return util.HomeDir()
}

// ---- item 7: A2A task lifecycle events ----

// Remote A2A task lifecycle events reach the home shell as system notes and
// the IM channels, with the daemon's wording (the handler's own message).
func TestWireOpenTUIA2ATaskEventsSurfacesTheLifecycle(t *testing.T) {
	app := opentui.New(opentui.Options{})
	sh := tui2.New(tui2.Options{App: app, SessionName: "a2a-events"})
	var mu sync.Mutex
	var notes, emitted []string
	sh.SetSystemRowSink(func(text string) { mu.Lock(); notes = append(notes, text); mu.Unlock() })

	handler := a2a.NewTaskHandler(t.TempDir(), nil, nil)
	wireOpenTUIA2ATaskEvents(handler, func() *tui2.Shell { return sh }, func(text string) error {
		mu.Lock()
		emitted = append(emitted, text)
		mu.Unlock()
		return nil
	})
	// An empty file-search task fails right away: start + fail events.
	if _, err := handler.Handle(context.Background(), a2a.SkillFileSearch, a2a.Message{Role: "user"}, ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(emitted)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	sorted := append([]string(nil), emitted...)
	sort.Strings(sorted)
	// One goroutine per event (handler.go): the order is not guaranteed.
	if len(sorted) != 2 || !strings.HasPrefix(sorted[0], "A2A task failed") || !strings.HasPrefix(sorted[1], "A2A task started") {
		t.Fatalf("IM emissions = %q, want the daemon's started/failed wording", emitted)
	}
	if len(notes) != 2 {
		t.Fatalf("shell notes = %q, want the same two messages as IM", notes)
	}
	sortedNotes := append([]string(nil), notes...)
	sort.Strings(sortedNotes)
	if sortedNotes[0] != sorted[0] || sortedNotes[1] != sorted[1] {
		t.Fatalf("shell notes = %q, want the same two messages as IM %q", notes, emitted)
	}
}

// A2A disabled (nil handler), no shell yet and no IM are all silent no-ops.
func TestWireOpenTUIA2ATaskEventsNilSafe(t *testing.T) {
	wireOpenTUIA2ATaskEvents(nil, func() *tui2.Shell { return nil }, nil)
	handler := a2a.NewTaskHandler(t.TempDir(), nil, nil)
	wireOpenTUIA2ATaskEvents(handler, func() *tui2.Shell { return nil }, nil)
	if _, err := handler.Handle(context.Background(), a2a.SkillFileSearch, a2a.Message{Role: "user"}, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
}

func TestRunOpenTUIWiresA2ATaskEventsFromTheCapturedHandler(t *testing.T) {
	if !strings.Contains(runRootSource(t), "a2aHandler = a2aTaskHandler") {
		t.Fatal("run() must capture the A2A task handler from startA2AServer instead of discarding it")
	}
	if !strings.Contains(runOpenTUISource(t), "wireOpenTUIA2ATaskEvents(deps.a2aHandler,") {
		t.Fatal("runOpenTUI must surface deps.a2aHandler's task events")
	}
}

// ---- item 8: WebUI A2A discover ----

func TestOpenTUIA2ADiscoverFnServesTheCachedInstances(t *testing.T) {
	reg, err := a2a.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	fn := openTUIA2ADiscoverFn(reg)
	if got := fn(); len(got) != 0 {
		t.Fatalf("discover without cached instances = %+v, want empty", got)
	}
	reg.SetCachedInstances([]a2a.InstanceInfo{
		{ID: "inst-1", Workspace: "/ws/one", Endpoint: "http://127.0.0.1:7001", Status: "online", StartedAt: "2026-12-31T00:00:00Z"},
		{ID: "inst-2", Workspace: "/ws/two", Endpoint: "http://127.0.0.1:7002", Status: "busy", StartedAt: "2026-12-31T00:00:01Z"},
	})
	got := fn()
	want := []webui.A2ADiscoveredInstance{
		{ID: "inst-1", Workspace: "/ws/one", Endpoint: "http://127.0.0.1:7001", Status: "online", StartedAt: "2026-12-31T00:00:00Z"},
		{ID: "inst-2", Workspace: "/ws/two", Endpoint: "http://127.0.0.1:7002", Status: "busy", StartedAt: "2026-12-31T00:00:01Z"},
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("discover = %+v, want %+v", got, want)
	}
	if got := openTUIA2ADiscoverFn(nil)(); got != nil {
		t.Fatalf("discover with a nil registry = %+v, want nil", got)
	}
}

// ---- item 9: WebUI tunnel status shape ----

// The browser reads {share: ..., et: ...}; the flat share map made both
// panels read as inactive.
func TestOpenTUITunnelStatusSnapshotNestsShareAndEt(t *testing.T) {
	got := openTUITunnelStatusSnapshot(nil, nil)
	share, ok := got["share"].(map[string]any)
	if !ok || share["active"] != false || share["starting"] != false || share["connected"] != false {
		t.Fatalf("share without a host = %#v, want the inactive defaults", got["share"])
	}
	et, ok := got["et"].(map[string]any)
	if !ok || et["active"] != false || et["url"] != "" {
		t.Fatalf("et without a tunnel = %#v, want inactive with an empty url", got["et"])
	}
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	got = openTUITunnelStatusSnapshot(host, &webui.TunnelCtl{})
	if _, ok := got["share"].(map[string]any); !ok {
		t.Fatalf("share with a host must be the host's snapshot map, got %#v", got["share"])
	}
	et, ok = got["et"].(map[string]any)
	if !ok || et["active"] != false {
		t.Fatalf("et with an idle TunnelCtl must be inactive, got %#v", got["et"])
	}
}

func TestWireOpenTUIWebUISetsDiscoverAndTheNestedTunnelStatus(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i := strings.Index(s, "func wireOpenTUIWebUI(")
	if i < 0 {
		t.Fatal("wireOpenTUIWebUI not found")
	}
	body := s[i:]
	if end := strings.Index(body[1:], "\nfunc "); end > 0 {
		body = body[:end+1]
	}
	if !strings.Contains(body, "srv.SetA2ADiscoverFn(openTUIA2ADiscoverFn(deps.a2aRegistry))") {
		t.Fatal("wireOpenTUIWebUI must serve /api/a2a/discover from the registry (daemon.go parity)")
	}
	if !strings.Contains(body, "openTUITunnelStatusSnapshot(shareHost, deps.etCtl)") {
		t.Fatal("wireOpenTUIWebUI must report the nested {share, et} tunnel status (daemon.go parity)")
	}
	if !strings.Contains(runOpenTUISource(t), "deps.etCtl = etCtl") {
		t.Fatal("runOpenTUI must hand the /et controller to the WebUI wiring through deps.etCtl")
	}
}

// ---- item 11: permission mode persisted at once ----

// A mode switch through the plan-mode switcher (enter/exit plan mode,
// switch_mode tools) used to touch the policy only; the daemon's switcher
// also records the mode on the session and writes it to disk.
func TestOpenTUIModeSwitcherPersistsTheModeToDisk(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("v1", "e1", "m1")
	ses.ID = "mode-switch"
	ses.PermissionMode = "supervised"
	ses.Messages = []provider.Message{{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hello")}}}
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	policy := permission.NewConfigPolicyWithMode(nil, []string{dir}, permission.SupervisedMode)
	backend := tui2.NewAgentBackend(agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0), policy)
	backend.AttachSession(store, ses)

	switcher := &openTUIModeSwitcher{policy: policy, backend: backend}
	switcher.SetMode(permission.BypassMode)
	if got := policy.Mode(); got != permission.BypassMode {
		t.Fatalf("policy mode = %v, want bypass", got)
	}

	// A fresh store over the same directory is what a restart reads.
	fresh, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := fresh.Load("mode-switch")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.PermissionMode != "bypass" {
		t.Fatalf("permission mode on disk after the switch = %q, want bypass (no message persist in between)", loaded.PermissionMode)
	}
	// Without a backend the switcher still flips the policy and nothing panics.
	bare := &openTUIModeSwitcher{policy: policy}
	bare.SetMode(permission.SupervisedMode)
	if got := policy.Mode(); got != permission.SupervisedMode {
		t.Fatalf("policy mode without backend = %v, want supervised", got)
	}
}

// ---- item 6: IM vision turn ----

func newVisionShell(t *testing.T) (*tui2.Shell, chan string) {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	submitted := make(chan string, 4)
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "im-vision",
		OnSubmit:     func(text string) { submitted <- text },
		OnUserPrompt: func(string, string) {},
	})
	startTUI2App(t, app)
	return sh, submitted
}

func pngImageMessage(t *testing.T) im.InboundMessage {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return im.InboundMessage{
		Envelope: im.Envelope{Adapter: "telegram", ReceivedAt: time.Now()},
		Attachments: []im.Attachment{{
			Kind:       im.AttachmentImage,
			MIME:       "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		}},
	}
}

// Vision model on the endpoint: the agent is switched for the turn, the
// image travels with the prompt, and the turn end restores the user's model.
func TestIMBridgeVisionTurnSwitchesForOneTurnAndRestores(t *testing.T) {
	sh, submitted := newVisionShell(t)
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	ag.SetSupportsVision(false)
	var switches []string
	var queued []func()
	sink := &recordingSink{}
	bridge := &tui2IMBridge{
		shell: func() *tui2.Shell { return sh }, emitter: sink, lang: "en",
		vision: im.VisionTurnHooks{
			Select: func() string { return "vision-model" },
			Switch: func(model string) error { switches = append(switches, model); return nil },
		},
		agent:     func() *agent.Agent { return ag },
		userModel: func() string { return "user-model" },
		turnEnd:   func(fn func()) { queued = append(queued, fn) },
	}
	if err := bridge.SubmitInboundMessage(context.Background(), pngImageMessage(t)); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-submitted:
		if p == "" {
			t.Fatal("image-only IM message produced an empty prompt")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image-only IM message was dropped although a vision model was available")
	}
	if len(switches) != 1 || switches[0] != "vision-model" {
		t.Fatalf("switches = %q, want the one turn switch to vision-model", switches)
	}
	if len(sink.texts) != 0 {
		t.Fatalf("no strip note expected, got %q", sink.texts)
	}
	if len(queued) != 1 {
		t.Fatalf("restore must be handed to the turn end, got %d queued", len(queued))
	}
	queued[0]()
	queued[0]() // once
	if len(switches) != 2 || switches[1] != "user-model" {
		t.Fatalf("switches after the turn = %q, want the restore to user-model exactly once", switches)
	}
}

// No vision model on the endpoint (or the agent is not vision-capable and
// nothing can switch): the image is dropped with a note and the text still
// goes through; an attachment-only photo starts no turn at all.
func TestIMBridgeVisionTurnDropsTheImageWithANote(t *testing.T) {
	sh, submitted := newVisionShell(t)
	ag := agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0)
	ag.SetSupportsVision(false)
	switches := 0
	sink := &recordingSink{}
	bridge := &tui2IMBridge{
		shell: func() *tui2.Shell { return sh }, emitter: sink, lang: "en",
		vision: im.VisionTurnHooks{
			Select: func() string { return "" },
			Switch: func(string) error { switches++; return nil },
		},
		agent: func() *agent.Agent { return ag },
	}
	// Attachment-only: nothing model-bound survives, so no turn starts.
	if err := bridge.SubmitInboundMessage(context.Background(), pngImageMessage(t)); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-submitted:
		t.Fatalf("a dropped attachment-only photo must not start a turn, got prompt %q", p)
	case <-time.After(300 * time.Millisecond):
	}
	if switches != 0 {
		t.Fatalf("no switch expected without a vision model, got %d", switches)
	}
	if len(sink.texts) != 1 || !strings.Contains(sink.texts[0], "image was dropped") {
		t.Fatalf("strip note = %q, want the image-dropped note", sink.texts)
	}
	// With a caption the text goes through, text-only.
	msg := pngImageMessage(t)
	msg.Text = "what is in this photo?"
	sink.texts = nil
	if err := bridge.SubmitInboundMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-submitted:
		if !strings.Contains(p, "what is in this photo?") {
			t.Fatalf("prompt = %q, want the caption", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("captioned message was dropped")
	}
	if len(sink.texts) != 1 || !strings.Contains(sink.texts[0], "image was dropped") {
		t.Fatalf("strip note = %q, want the image-dropped note", sink.texts)
	}
}

// Without the vision wiring (a seat that installs no agent) images pass
// through untouched, as before - the backend's image-block fallback handles
// an endpoint rejection.
func TestIMBridgeWithoutVisionWiringKeepsImages(t *testing.T) {
	sh, submitted := newVisionShell(t)
	bridge := &tui2IMBridge{shell: func() *tui2.Shell { return sh }, emitter: &recordingSink{}, lang: "en"}
	if err := bridge.SubmitInboundMessage(context.Background(), pngImageMessage(t)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-submitted:
	case <-time.After(2 * time.Second):
		t.Fatal("image-only IM message was dropped without the vision wiring")
	}
}

func TestOpenTUIVisionTurnHooksMirrorTheDaemonSwitch(t *testing.T) {
	cfg := &config.Config{Vendor: "v1", Endpoint: "e1", Model: "m1", Vendors: map[string]config.VendorConfig{
		"v1": {Endpoints: map[string]config.EndpointConfig{"e1": {APIKey: "k1", Protocol: "openai", BaseURL: "https://one.test", Models: []string{"m1", "glm-4.6v"}}}},
	}}
	if got := openTUIVisionUserModel(nil, cfg); got != "m1" {
		t.Fatalf("user model without backend = %q, want the config model", got)
	}
	backend := tui2.NewAgentBackend(nil, nil)
	backend.AttachSession(nil, &session.Session{ID: "s1", Model: "m2"})
	if got := openTUIVisionUserModel(backend, cfg); got != "m2" {
		t.Fatalf("user model = %q, want the session's model", got)
	}
	hooks := openTUIVisionTurnHooks(agent.NewAgent(nil, toolpkg.NewRegistry(), "", 0), cfg)
	// VisionTurnModel resolves the active endpoint: a non-vision model with
	// a vision sibling on the endpoint yields the sibling.
	if got := hooks.Select(); got == "" {
		t.Fatal("select must find a vision model on the endpoint for a non-vision active model")
	}
}

func TestRunOpenTUIWiresTheVisionTurnIntoTheIMBridge(t *testing.T) {
	body := runOpenTUISource(t)
	for _, line := range []string{
		"vision:    openTUIVisionTurnHooks(ag, cfg),",
		"turnEnd:   backend.AfterTurn,",
	} {
		if !strings.Contains(body, line) {
			t.Fatalf("runOpenTUI's IM bridge must wire %q (daemon.go SetVisionTurnHook parity)", strings.TrimSpace(line))
		}
	}
}

package main

// tui2-retirement S6#23: the eight TUI2 A2A introspector faces. One test per
// face against the real managers where they are cheap to build (cron
// scheduler, agent, auto-memory, registry runtime tool) and against the
// snapshot shapes for MCP / IM, plus the all-faces wiring pin.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/task"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

func TestOpenTUIA2ASourcesWireAllEightFaces(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "do something", "", nil, nil)
	// Pin the main agent's call: a freshly spawned child is still pending
	// for a moment, the pinned call makes inflight deterministic.
	ag := &agent.Agent{}
	ag.SetCurrentToolForTest("bash", "true", time.Now())
	src := openTUIA2ASources(openTUIA2ADeps{subMgr: mgr, ag: ag})
	if src.Status == nil || src.Inflight == nil || src.Conversation == nil || src.Activity == nil || src.Children == nil || src.Schedule == nil || src.Env == nil || src.Plan == nil {
		t.Fatalf("every face must be wired: %+v", src)
	}
	// The real server handler path (what runtime/snapshot serves), at both
	// depths: all eight face keys come back, inflight from the running child.
	handle := a2a.NewRuntimeSnapshotHandlerV3(src, time.Now)
	for _, depth := range []string{a2a.DepthBrief, a2a.DepthFull} {
		snap, rpcErr := handle(json.RawMessage(`{"depth":"` + depth + `"}`))
		if rpcErr != nil {
			t.Fatalf("%s: %v", depth, rpcErr)
		}
		if snap.Status == nil || snap.Inflight == nil || snap.Conversation == nil || snap.Activity == nil || snap.Children == nil || snap.Schedule == nil || snap.Env == nil || snap.Plan == nil {
			t.Fatalf("%s: all eight faces must be present: %+v", depth, snap)
		}
		if snap.Inflight == nil || snap.Inflight.Tool != "bash" || len(snap.Children.Subagents) != 1 || snap.Children.Subagents[0].ID != id {
			t.Fatalf("%s: running child and pinned call must drive inflight/children: %+v / %+v", depth, snap.Inflight, snap.Children)
		}
	}
	// And through the wiring itself, on a live server value.
	wireOpenTUIA2AIntrospector(&a2a.Server{}, openTUIA2ADeps{subMgr: mgr, ag: ag})
}

func TestA2AStatusFaceMapsPresenceCountersAndBudget(t *testing.T) {
	since := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	p := lanchat.Participant{AgentBusy: true, AgentStatusSince: since.Unix(), AgentStatus: "running tools"}
	rs := agent.RuntimeStatsSnapshot{Goal: "ship it", Iterations: 3, TokensIn: 100, TokensOut: 40, ContextPct: 12.5, StrategistCalls: 2, NoProgressStreak: 1, BudgetUsed: 250, BudgetTotal: 1000}
	st := a2aStatusFrom(p, rs, "glm-5")
	if !st.Busy || st.BusySince != "2026-12-23T01:00:00Z" || st.Spinner != "running tools" || st.Model != "glm-5" {
		t.Fatalf("status presence = %+v", st)
	}
	if st.Goal != "ship it" || st.Iteration != 3 || st.TokensIn != 100 || st.TokensOut != 40 || st.ContextPct != 12.5 {
		t.Fatalf("status counters = %+v", st)
	}
	if st.GoalProgress == nil || !st.GoalProgress.HasGoal || st.GoalProgress.StrategistRun != 2 || st.GoalProgress.NoProgressRun != 1 {
		t.Fatalf("goal progress = %+v", st.GoalProgress)
	}
	if st.BudgetPct != 25 {
		t.Fatalf("budget pct = %v, want 25", st.BudgetPct)
	}
	// Idle seat without a goal: no budget share, no goal, zero counters.
	idle := a2aStatusFrom(lanchat.Participant{}, agent.RuntimeStatsSnapshot{}, "")
	if idle.Busy || idle.BusySince != "" || idle.GoalProgress == nil || idle.GoalProgress.HasGoal || idle.BudgetPct != 0 {
		t.Fatalf("idle status = %+v", idle)
	}
	// The face with everything nil is still present and empty.
	if got := a2aStatusFace(nil, nil, nil)(); got == nil || got.Busy || got.Model != "" {
		t.Fatalf("nil-safe status = %+v", got)
	}
	// A real agent's live stats flow through the face.
	ag := &agent.Agent{}
	cfg := &config.Config{Model: "m-1"}
	if got := a2aStatusFace(nil, ag, cfg)(); got.Model != "m-1" || got.GoalProgress == nil || got.Goal != "" {
		t.Fatalf("face with agent = %+v", got)
	}
}

func TestA2AScheduleFaceMapsJobsAndTasks(t *testing.T) {
	dir := t.TempDir()
	sched := cron.NewScheduler(nil, filepath.Join(dir, "crons.json"))
	defer sched.Shutdown()
	if _, err := sched.Create("*/5 * * * *", "check ci", true, false); err != nil {
		t.Fatal(err)
	}
	fireAt := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if _, err := sched.CreateOneShotAt(fireAt, "remind me", true); err != nil {
		t.Fatal(err)
	}
	tk := task.Task{ID: "t-1", Subject: "write tests", Status: task.StatusInProgress, ActiveForm: "writing"}
	got := a2aScheduleFace(sched, task.NewManager())()
	if got == nil || len(got.Crons) != 2 {
		t.Fatalf("schedule = %+v", got)
	}
	// Scheduler.List() ranges a map: pick the jobs by expression, not index.
	var recur, oneShot *a2a.RuntimeCron
	for i := range got.Crons {
		switch got.Crons[i].Cron {
		case "*/5 * * * *":
			recur = &got.Crons[i]
		case "":
			if got.Crons[i].Prompt == "remind me" {
				oneShot = &got.Crons[i]
			}
		}
	}
	if recur == nil || oneShot == nil {
		t.Fatalf("both jobs must be listed: %+v", got.Crons)
	}
	if recur.ID == "" || recur.Prompt != "check ci" || recur.NextFire == "" || recur.LastFire != "" || recur.FireCount != 0 || recur.MissedCount != 0 {
		t.Fatalf("recurring cron = %+v", recur)
	}
	if oneShot.ID == "" || oneShot.NextFire != fireAt.Format(time.RFC3339) || oneShot.FireCount != 0 {
		t.Fatalf("pending one-shot = %+v", oneShot)
	}
	// The pure mapper carries the fire-health block and the task board.
	last := time.Date(2026, 12, 23, 0, 55, 0, 0, time.UTC)
	pm := a2aScheduleFrom([]cron.Job{{ID: "c9", CronExpr: "@hourly", Prompt: "p", NextFire: last.Add(time.Hour), LastFire: last, FireCount: 7, MissedCount: 2}}, []task.Task{tk})
	if len(pm.Crons) != 1 || pm.Crons[0].LastFire != "2026-12-23T00:55:00Z" || pm.Crons[0].NextFire != "2026-12-23T01:55:00Z" || pm.Crons[0].FireCount != 7 || pm.Crons[0].MissedCount != 2 {
		t.Fatalf("mapped cron = %+v", pm.Crons)
	}
	if len(pm.Todos) != 1 || pm.Todos[0].ID != "t-1" || pm.Todos[0].Status != "in_progress" || pm.Todos[0].ActiveForm != "writing" {
		t.Fatalf("mapped todos = %+v", pm.Todos)
	}
	// Nil managers: present and empty.
	if empty := a2aScheduleFace(nil, nil)(); empty == nil || len(empty.Crons) != 0 || len(empty.Todos) != 0 {
		t.Fatalf("nil-safe schedule = %+v", empty)
	}
}

func TestA2AActivityFacePagesTheRingNewestFirst(t *testing.T) {
	entries := make([]debug.RingEntry, 0, 5)
	for i := 1; i <= 5; i++ {
		msg := "plain line"
		if i == 4 {
			msg = "tool result ERROR: tool=edit_file"
		} else if i == 2 {
			msg = "tool result ok: tool=grep"
		}
		entries = append(entries, debug.RingEntry{Seq: int64(i), Category: "tool", Message: msg, Time: "t" + strings.Repeat("x", i)})
	}
	// Pages are chronological tail windows; the cursor is the ring index the
	// next (older) page ends at.
	page := a2aActivityFromEntries(entries)
	events, files, next, trunc := page("", 2)
	if len(events) != 2 || events[0].Tool != "edit_file" || events[0].OK || events[1].Tool != "tool" || !events[1].OK || events[1].TS != "txxxxx" || files != nil || next != "3" || !trunc {
		t.Fatalf("first page = %+v files=%v next=%q trunc=%v", events, files, next, trunc)
	}
	events, _, next, trunc = page("3", 2)
	if len(events) != 2 || events[0].Tool != "grep" || !events[0].OK || next != "1" || !trunc {
		t.Fatalf("second page = %+v next=%q trunc=%v", events, next, trunc)
	}
	events, _, next, trunc = page("1", 2)
	if len(events) != 1 || next != "" || trunc {
		t.Fatalf("last page = %+v next=%q trunc=%v", events, next, trunc)
	}
	// Stale or garbage cursor: empty, untruncated, no error path.
	if events, _, next, trunc = page("99", 2); len(events) != 0 || next != "" || trunc {
		t.Fatalf("stale cursor = %+v next=%q trunc=%v", events, next, trunc)
	}
	if events, _, _, _ = page("", 0); len(events) != 5 {
		t.Fatalf("unbounded limit serves the window: %d events", len(events))
	}
	// The live face reads the real ring (present, maybe empty).
	if ev, _, _, _ := a2aActivityFace()("", 10); ev == nil {
		t.Fatal("activity face must return a non-nil page")
	}
}

func TestA2AConversationFaceReadsTheLiveSession(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	ses := session.Session{ID: "s-live"}
	for i := 0; i < 3; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		ses.Messages = append(ses.Messages, provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: "turn-" + string(rune('a'+i))}}})
	}
	b, _ := json.Marshal(&ses)
	if err := os.WriteFile(filepath.Join(dir, "s-live.jsonl"), append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	dirOf := func() (string, error) { return dir, nil }
	face := a2aConversationFace(func() string { return "s-live" }, dirOf)
	turns, next, trunc := face("", 2)
	if len(turns) != 2 || turns[0].Role != "user" || turns[0].Text != "turn-a" || turns[1].Role != "assistant" || next != "2" || !trunc {
		t.Fatalf("first page = %+v next=%q trunc=%v", turns, next, trunc)
	}
	if turns, next, trunc = face("2", 2); len(turns) != 1 || turns[0].Text != "turn-c" || next != "" || trunc {
		t.Fatalf("second page = %+v next=%q trunc=%v", turns, next, trunc)
	}
	// No live session (fresh seat, "__new__", or no resolver): no turns and
	// no error - never a fallback to another session's ledger.
	for _, sid := range []string{"", "__new__", "missing-session"} {
		if turns, next, trunc = a2aConversationFace(func() string { return sid }, dirOf)("", 5); len(turns) != 0 || next != "" || trunc {
			t.Fatalf("session %q must yield no turns: %+v", sid, turns)
		}
	}
	if turns, _, _ = a2aConversationFace(nil, dirOf)("", 5); len(turns) != 0 {
		t.Fatalf("no resolver must yield no turns: %+v", turns)
	}
	// Production wiring has no sessionDir: the face must read the default
	// store (where the TUI writes), not fail on an empty dir. Redirect HOME so
	// the default store is this test's.
	t.Setenv("HOME", home)
	defaultDir, err := session.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(defaultDir, 0o700); err != nil {
		t.Fatal(err)
	}
	homeSes := session.Session{ID: "s-home"}
	for i := 0; i < 2; i++ {
		role := "user"
		if i == 1 {
			role = "assistant"
		}
		homeSes.Messages = append(homeSes.Messages, provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: "home-turn" + string(rune('a'+i))}}})
	}
	hb, _ := json.Marshal(&homeSes)
	if err := os.WriteFile(filepath.Join(defaultDir, "s-home.jsonl"), append(hb, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	// Through the sources as tui2_open wires them (no sessionDir at all) and
	// the real snapshot handler: the turns must come back.
	src := openTUIA2ASources(openTUIA2ADeps{sessionID: func() string { return "s-home" }})
	handle := a2a.NewRuntimeSnapshotHandlerV3(src, time.Now)
	snap, rpcErr := handle(json.RawMessage(`{"depth":"full","category":"content"}`))
	if rpcErr != nil {
		t.Fatalf("snapshot: %v", rpcErr)
	}
	if snap.Conversation == nil || len(snap.Conversation.Turns) != 2 || snap.Conversation.Turns[0].Text != "home-turna" || snap.Conversation.Turns[1].Role != "assistant" {
		t.Fatalf("the default store must serve the live session's turns: %+v", snap.Conversation)
	}
	// And directly: a nil resolver means the default store, an explicit one wins.
	if turns, _, _ := a2aConversationFace(func() string { return "s-home" }, nil)("", 5); len(turns) != 2 {
		t.Fatalf("nil dir resolver must read the default store: %+v", turns)
	}
	if turns, _, _ := a2aConversationFace(func() string { return "s-home" }, dirOf)("", 5); len(turns) != 0 {
		t.Fatalf("an explicit dir must win over the default store: %+v", turns)
	}
	if turns, _, _ := a2aConversationFace(func() string { return "s-live" }, nil)("", 5); len(turns) != 0 {
		t.Fatalf("a session that is not in the default store must yield no turns: %+v", turns)
	}
}

// The env face travels to A2A peers: the share URL's auth ticket is the
// phone's credential and must not ride along.
func TestA2AEnvFaceRedactsShareURLCredentials(t *testing.T) {
	registry := toolpkg.NewRegistry()
	url := "https://relay.example.com/s/abc?proto=2&room_id=r1&auth_ticket=T0k-SECRET&kx_pub=KP#token=FR"
	if err := registry.Register(toolpkg.RuntimeTool{Provider: fakeRuntimeProvider{mobile: toolpkg.RuntimeMobileInfo{Connected: true, RelayURL: url, SessionID: "share-1"}}}); err != nil {
		t.Fatal(err)
	}
	face := a2aEnvFace(openTUIA2ADeps{cfg: &config.Config{Vendor: "zhipu"}, registry: registry, workingDir: t.TempDir(), gitOut: func(...string) string { return "" }})
	ev := face()
	if ev.Mobile == nil || !ev.Mobile.Connected {
		t.Fatalf("mobile = %+v", ev.Mobile)
	}
	want := "https://relay.example.com/s/abc?proto=2&room_id=r1"
	if ev.Mobile.RelayURL != want {
		t.Fatalf("env face relay URL = %q, want %q", ev.Mobile.RelayURL, want)
	}
}

func TestA2AEnvFaceMapsManagersAndStates(t *testing.T) {
	home := t.TempDir()
	autoMem := memory.NewProjectAutoMemory(home) // rooted at <home>/.ggcode/memory
	if autoMem == nil {
		t.Fatal("project auto-memory must exist for a non-home directory")
	}
	if err := autoMem.SaveMemory("build-process", "how to build"); err != nil {
		t.Fatal(err)
	}
	if err := autoMem.SaveMemory("release-flow", "how to release"); err != nil {
		t.Fatal(err)
	}
	registry := toolpkg.NewRegistry()
	if err := registry.Register(toolpkg.RuntimeTool{Provider: fakeRuntimeProvider{mobile: toolpkg.RuntimeMobileInfo{Connected: true, RelayURL: "https://r.example", SessionID: "share-1"}}}); err != nil {
		t.Fatal(err)
	}
	gitCalls := 0
	face := a2aEnvFace(openTUIA2ADeps{
		cfg:        &config.Config{Vendor: "zhipu"},
		autoMem:    autoMem,
		registry:   registry,
		workingDir: home,
		gitOut: func(args ...string) string {
			gitCalls++
			switch args[0] {
			case "rev-parse":
				if args[1] == "--short" {
					return "abc1234"
				}
				return "main"
			case "status":
				return " M a.go\n?? b.go\n M c.go\n"
			}
			return ""
		},
	})
	ev := face()
	if gitCalls != 3 {
		t.Fatalf("git called %d times, want branch + head + status", gitCalls)
	}
	if ev.Workspace != home || ev.Provider != "zhipu" || ev.Branch != "main" || ev.Head != "abc1234" || ev.DirtyFiles != 3 {
		t.Fatalf("env git block = %+v", ev)
	}
	if len(ev.MemoryKeys) != 2 || !strings.Contains(strings.Join(ev.MemoryKeys, ","), "build-process") {
		t.Fatalf("memory keys = %v", ev.MemoryKeys)
	}
	if ev.Mobile == nil || !ev.Mobile.Connected || ev.Mobile.RelayURL != "https://r.example" || ev.Mobile.SessionID != "share-1" {
		t.Fatalf("mobile = %+v", ev.Mobile)
	}
	if len(ev.Skills) != 0 || len(ev.MCPServers) != 0 || len(ev.IMAdapters) != 0 {
		t.Fatalf("no managers must leave the services empty: %+v", ev)
	}
	// The state rules over the managers' snapshot shapes.
	mapped := a2aEnvFrom(a2aEnvInputs{
		skills: []*commands.Command{
			{Name: "global-skill", Source: commands.SourceUser, LoadedFrom: commands.LoadedFromSkills, Enabled: true},
			{Name: "project-skill", Source: commands.SourceProject, LoadedFrom: commands.LoadedFromSkills, Enabled: true},
			{Name: "off-skill", Source: commands.SourceUser, LoadedFrom: commands.LoadedFromSkills},
			{Name: "slash-cmd", Source: commands.SourceUser, LoadedFrom: commands.LoadedFromCommands, Enabled: true},
			nil,
		},
		mcp: []plugin.MCPServerInfo{
			{Name: "good", Status: plugin.MCPStatusConnected, ToolNames: []string{"a", "b", "c"}},
			{Name: "bad", Status: plugin.MCPStatusFailed, Error: "boom"},
			{Name: "off", Status: plugin.MCPStatusConnected, Disabled: true, ToolNames: []string{"x"}},
		},
		adapters: []im.AdapterState{
			{Name: "tg", Healthy: true, Status: "connecting"},
			{Name: "qq", Status: "muted", LastError: "token expired"},
		},
	})
	if len(mapped.Skills) != 3 || mapped.Skills[0].State != "global" || mapped.Skills[1].State != "project" || mapped.Skills[2].State != "disabled" {
		t.Fatalf("skills = %+v", mapped.Skills)
	}
	if len(mapped.MCPServers) != 3 || mapped.MCPServers[0].State != "connected" || mapped.MCPServers[0].Tools != 3 || mapped.MCPServers[1].State != "failed" || mapped.MCPServers[1].Error != "boom" || mapped.MCPServers[2].State != "disabled" || mapped.MCPServers[2].Tools != 1 {
		t.Fatalf("mcp = %+v", mapped.MCPServers)
	}
	if len(mapped.IMAdapters) != 2 || mapped.IMAdapters[0].State != "connected" || mapped.IMAdapters[0].Error != "" || mapped.IMAdapters[1].State != "muted" || mapped.IMAdapters[1].Error != "token expired" {
		t.Fatalf("im = %+v", mapped.IMAdapters)
	}
	// Everything nil: a present, empty env; git is not consulted without a dir.
	if got := a2aEnvFace(openTUIA2ADeps{})(); got == nil || got.Workspace != "" || got.Mobile != nil {
		t.Fatalf("nil-safe env = %+v", got)
	}
	// A runtime tool without a provider, or a registry without the tool, is no
	// mobile state rather than a panic.
	bare := toolpkg.NewRegistry()
	_ = bare.Register(toolpkg.RuntimeTool{})
	if a2aMobileState(bare) != nil || a2aMobileState(nil) != nil || a2aMobileState(toolpkg.NewRegistry()) != nil {
		t.Fatal("no provider must yield no mobile state")
	}
}

func TestA2AInflightPrefersTheMainAgentsTool(t *testing.T) {
	started := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	sub := &a2a.RuntimeInflight{Tool: "grep", ParamsHead: "explore", StartedAt: "2026-12-23T01:59:00Z"}
	got := a2aInflightWithMain(sub, agent.CurrentToolCallSnapshot{Tool: "edit_file", ParamsHead: "a.go", StartedAt: started})
	if got.Tool != "edit_file" || got.ParamsHead != "a.go" || got.StartedAt != "2026-12-23T02:00:00Z" {
		t.Fatalf("main tool must win: %+v", got)
	}
	if kept := a2aInflightWithMain(sub, agent.CurrentToolCallSnapshot{}); kept != sub || kept.Tool != "grep" {
		t.Fatalf("between calls the sub-agent view stays: %+v", kept)
	}
	if fresh := a2aInflightWithMain(nil, agent.CurrentToolCallSnapshot{Tool: "bash", StartedAt: started}); fresh == nil || fresh.Tool != "bash" {
		t.Fatalf("main tool without sub-agents = %+v", fresh)
	}
	// Through the face with a real (idle) manager: nothing in flight, then
	// the pinned main call, then back to nothing once the loop clears it.
	// The sub-agent side of the overlay is pinned by the pure assertions above
	// because a spawned child turns running on its own schedule.
	mgr := subagent.NewManager(config.SubAgentConfig{})
	defer mgr.Shutdown()
	ag := &agent.Agent{}
	face := a2aInflightFaceWithMain(mgr, ag)
	if before := face(); before != nil {
		t.Fatalf("idle seat must have no inflight: %+v", before)
	}
	ag.SetCurrentToolForTest("write_file", "x.go", started)
	if during := face(); during == nil || during.Tool != "write_file" || during.StartedAt != "2026-12-23T02:00:00Z" {
		t.Fatalf("pinned main call must be served: %+v", during)
	}
	ag.ClearCurrentToolForTest()
	if after := face(); after != nil {
		t.Fatalf("cleared call must clear inflight: %+v", after)
	}
	if nilFace := a2aInflightFaceWithMain(nil, nil)(); nilFace != nil {
		t.Fatalf("nil managers must yield no inflight: %+v", nilFace)
	}
}

// fakeRuntimeProvider is the runtime tool's provider with a pinned mobile state.
type fakeRuntimeProvider struct{ mobile toolpkg.RuntimeMobileInfo }

func (p fakeRuntimeProvider) RuntimeSessionID() string                          { return "" }
func (p fakeRuntimeProvider) RuntimePermissionMode() string                     { return "" }
func (p fakeRuntimeProvider) RuntimeVendor() string                             { return "" }
func (p fakeRuntimeProvider) RuntimeEndpoint() string                           { return "" }
func (p fakeRuntimeProvider) RuntimeModel() string                              { return "" }
func (p fakeRuntimeProvider) RuntimeLanguage() string                           { return "" }
func (p fakeRuntimeProvider) RuntimeContextWindow() int                         { return 0 }
func (p fakeRuntimeProvider) RuntimeMaxTokens() int                             { return 0 }
func (p fakeRuntimeProvider) RuntimeIMAdapters() []toolpkg.RuntimeIMAdapterInfo { return nil }
func (p fakeRuntimeProvider) RuntimeMobile() toolpkg.RuntimeMobileInfo          { return p.mobile }
func (p fakeRuntimeProvider) RuntimeEtunnel() toolpkg.RuntimeEtunnelInfo {
	return toolpkg.RuntimeEtunnelInfo{}
}

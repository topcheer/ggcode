package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// seedSession writes one session into a store under a workspace.
func seedSession(t *testing.T, store *session.JSONLStore, ws, title, id string) *session.Session {
	t.Helper()
	s := session.NewSession("zai", "https://example.invalid", "glm-5.3")
	if id != "" {
		s.ID = id
	}
	s.Workspace = ws
	s.Title = title
	if err := store.Save(s); err != nil {
		t.Fatalf("save session: %v", err)
	}
	// Save only creates the file; the index (what List/ListForWorkspace
	// read) is written with the first record.
	if err := store.AppendMessageToDisk(s, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: title}}}); err != nil {
		t.Fatalf("append session message: %v", err)
	}
	return s
}

func newAddAgentsUI(t *testing.T) (*fleetUI, *peers.Fleet, *tui2.Shell, string, *session.JSONLStore, func()) {
	t.Helper()
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The picker's first List() (openTUIWorkspaces / loadSessionSummaries)
	// starts the store's index maintenance, which writes index.json and its
	// .flock under dir. Let it finish before the TempDir cleanup registered
	// above removes the directory - cleanups run LIFO, so this one goes first.
	// PR #6372's CI run lost that race on attempt 1 and passed on attempt 2.
	t.Cleanup(func() { store.WaitMaintenance(10 * time.Second) })
	cfg := zhTestConfig()
	cfg.Language = "zh"
	host := &peerHost{fleet: fleet, app: app, store: store}
	ui := newFleetUI(app, fleet, host, cfg)
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-home", ActiveWorkspace: hostWs, Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "AI CODING CLI TOOL"}}})
	home.SetLanguage("zh")
	host.homeShell = func() *tui2.Shell { return home }
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, SessionID: "s-home", Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	ui.refresh()
	stop := runCmdApp(t, app, sim, 120, 30)
	return ui, fleet, home, hostWs, store, stop
}

// The picker's hosts: the directories come from the store with the home
// one marked, a directory's sessions are listed the sidebar's way and the
// held ones say by whom, and the tree lists the visible subdirectories
// plus the worktrees directory.
func TestAddAgentsHostsListDirectoriesSessionsAndHolders(t *testing.T) {
	ui, _, _, hostWs, store, stop := newAddAgentsUI(t)
	defer stop()
	other := t.TempDir()
	seedSession(t, store, hostWs, "fix login page", "")
	home := seedSession(t, store, other, "other dir work", "")
	if err := os.MkdirAll(filepath.Join(hostWs, ".ggcode", "worktrees", "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hostWs, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostWs, ".git"), []byte("gitdir: x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The home panel's open session is held by "home".
	seedSession(t, store, hostWs, "held by home", "s-home")

	ws := ui.addAgentWorkspaces()
	if len(ws) != 2 || !ws[0].Here || ws[0].Path != hostWs || ws[1].Path != other {
		t.Fatalf("workspaces = %+v, want home first then the other directory", ws)
	}
	sessions, err := ui.addAgentSessions(hostWs)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]tui2.AddAgentsSession{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	if len(byID) != 2 {
		t.Fatalf("the home directory lists its two sessions: %+v", sessions)
	}
	if got := byID["s-home"]; got.HeldBy != "home" {
		t.Fatalf("the home panel's session is held by home, got %+v", got)
	}
	for _, id := range []string{home.ID} {
		if got := byID[id]; got.HeldBy != "" {
			t.Fatalf("a free session must be loadable: %+v", got)
		}
	}
	subdirs, err := addAgentSubdirs(hostWs)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(subdirs, "\n")
	for _, want := range []string{filepath.Join(hostWs, "src"), filepath.Join(hostWs, ".ggcode", "worktrees")} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the tree must list %q: %v", want, subdirs)
		}
	}
	if strings.Contains(joined, ".git") {
		t.Fatalf("the tree must skip files and hidden directories other than the worktrees: %v", subdirs)
	}
	// The home shell's translator is the picker's language.
	if got := ui.tr("another instance"); got == "" {
		t.Fatal("the host translator must answer")
	}
}

// A batch joins every picked session as an agent named after its title in
// the session's directory, and the stream gets one card - no "joined" rows.
func TestAddAgentsBatchJoinsWithOneCard(t *testing.T) {
	ui, fleet, _, hostWs, store, stop := newAddAgentsUI(t)
	defer stop()
	other := t.TempDir()
	a := seedSession(t, store, hostWs, "Fix login page", "")
	b := seedSession(t, store, other, "PR 5257 review", "")
	dupe := seedSession(t, store, hostWs, "fix login page", "")
	if _, err := fleet.SpawnBuilt(peers.AgentSpec{Name: "fix-login-page", Role: "main", Workspace: hostWs, Charter: "exists"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	roomBefore := len(fleet.Room().Messages())

	ui.launchSpawnBatch([]tui2.AddAgentsPick{
		{Workspace: hostWs, SessionID: a.ID, Title: a.Title},
		{Workspace: other, SessionID: b.ID, Title: b.Title},
		{Workspace: hostWs, SessionID: dupe.ID, Title: dupe.Title},
		// The pinned "New session" row: no session, the directory names it.
		{Workspace: other},
	})
	// The names are language-neutral; the card's words are read through the
	// host translator once the language has settled on the UI thread.
	fresh := agentNameFromTitle(filepath.Base(other), "")
	if fresh == "" || fresh == "s-" {
		t.Fatalf("a new-session agent is named after its directory, got %q", fresh)
	}
	names := "fix-login-page-2 pr-5257-review fix-login-page-3 " + fresh
	var card strings.Builder
	dump := func() string {
		card.Reset()
		for _, m := range fleet.Room().Messages() {
			card.WriteString(m.Text + "\n")
		}
		return card.String()
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(dump(), names) {
		time.Sleep(20 * time.Millisecond)
	}
	wantCard := ui.trf("Added %d agents: %s", 4, names)
	if !strings.Contains(dump(), wantCard) {
		t.Fatalf("the batch must post one card %q; agents=%v; room:\n%s", wantCard, fleet.Agents(), dump())
	}
	for _, want := range []string{"fix-login-page-2", "pr-5257-review", "fix-login-page-3", fresh} {
		agent, ok := fleet.Agent(want)
		if !ok {
			t.Fatalf("agent %s must have joined:\n%s", want, card.String())
		}
		if want == "pr-5257-review" && agent.Workspace != other {
			t.Fatalf("an agent runs in its session's directory, got %q", agent.Workspace)
		}
	}
	if agent, _ := fleet.Agent("fix-login-page-2"); agent.SessionID != a.ID {
		t.Fatalf("the agent must load the picked session, got %q", agent.SessionID)
	}
	if agent, _ := fleet.Agent(fresh); agent.SessionID == a.ID || agent.SessionID == "" && agent.Status != peers.StatusIdle {
		t.Fatalf("the new-session agent starts fresh, got %q", agent.SessionID)
	}
	// One row per name: the card. A join row would be a second one.
	msgs := fleet.Room().Messages()
	rows := map[string]int{}
	for _, m := range msgs[roomBefore:] {
		for _, name := range []string{"fix-login-page-2", "pr-5257-review", "fix-login-page-3", fresh} {
			if strings.Contains(m.Text, name) {
				rows[name]++
			}
		}
	}
	for name, n := range rows {
		if n != 1 {
			t.Fatalf("%s appears in %d rows; the card must be the only one:\n%s", name, n, card.String())
		}
	}
	// The quiet mode is lifted once the batch settled.
	if fleet.JoinNoticesQuiet() {
		t.Fatal("join notices must flow again after the batch")
	}
}

func TestAgentNameFromTitle(t *testing.T) {
	cases := map[string]string{
		"Fix login page": "fix-login-page",
		"PR 5257 review": "pr-5257-review",
		"  --docs--  ":   "docs",
		"修复登录":           "s-abcdef12",
		"":               "s-abcdef12",
		"a b  c":         "a-b-c",
		"a_ b":           "a_-b",
	}
	for title, want := range cases {
		if got := agentNameFromTitle(title, "abcdef12"); got != want {
			t.Errorf("agentNameFromTitle(%q) = %q, want %q", title, got, want)
		}
	}
}

// A duplicate's "-N" suffix must not push the name past the fleet's limit
// (owner report 2027-01-01: "create-the-project-memory-file-a-2" - a
// 31-character base plus "-2" - was refused with "Name ... will not do:
// 1-32 characters" and the batch lost that agent).
func TestUniqueAgentNameKeepsTheSuffixWithinTheLimit(t *testing.T) {
	base := agentNameFromTitle("Create the project memory file a", "")
	if base != "create-the-project-memory-file-a" {
		t.Fatalf("base = %q", base)
	}
	taken := map[string]bool{"create-the-project-memory-file-a": true}
	name := uniqueAgentName(base, func(n string) bool { return taken[n] })
	if len(name) > agentNameMaxLen {
		t.Fatalf("%s is %d characters", name, len(name))
	}
	if err := (peers.AgentSpec{Name: name}).Validate(); err != nil {
		t.Fatalf("the suffixed name must be valid: %v", err)
	}
	if !strings.HasPrefix(name, "create-the-project-memory-fil") || !strings.HasSuffix(name, "-2") {
		t.Fatalf("name = %q, want the shortened base with the -2 suffix", name)
	}
	// Free base: unchanged. Every suffix step stays valid too.
	if got := uniqueAgentName("free", func(string) bool { return false }); got != "free" {
		t.Fatalf("free base = %q", got)
	}
	taken[name] = true
	for i := 3; i < 15; i++ {
		name = uniqueAgentName(base, func(n string) bool { return taken[n] })
		if err := (peers.AgentSpec{Name: name}).Validate(); err != nil {
			t.Fatalf("step %d: %q invalid: %v", i, name, err)
		}
		taken[name] = true
	}
}

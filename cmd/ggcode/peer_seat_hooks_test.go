package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Seat host parity, second closure (tui2 Room seat audit G4-G9 and G13,
// 2026-12-31; peer_seat_hooks.go). Before it a seat's panel answered "... is
// not available in this session" for /forecast, /lang, /style, /notify,
// /impersonate and /connect, its turns never rang the configured bell, and the
// Room host accepted /commit for an agent without an edit tool. These tests
// pin the wiring through the same entry point the production seat uses
// (wireSeatHostOptions) and, for /lang, through the seat's real shell.

// newHooksTestSeat is newWiringTestSeat with a config file the seat's hooks
// can persist to (the harness's DefaultConfig has no FilePath).
func newHooksTestSeat(t *testing.T) (*peerSeat, string) {
	t.Helper()
	s, _ := newWiringTestSeat(t)
	cfgFile := os.Getenv("GGCODE_CONFIG")
	s.cfg.FilePath = cfgFile
	s.host.cfgFile = cfgFile
	// The harness's ad-hoc vendor, as the test home's YAML declares it, so
	// cfg.Save() validates and the config-backed hooks can persist.
	s.cfg.Vendors["adhoc"] = config.VendorConfig{DisplayName: "Ad-hoc", APIKey: "test-key",
		Endpoints: map[string]config.EndpointConfig{"adhoc": {Protocol: "openai", BaseURL: "http://127.0.0.1:1/v1", Models: []string{"test-model"}, SelectedModel: "test-model"}}}
	return s, cfgFile
}

func reloadHooksConfig(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload %s: %v", path, err)
	}
	return cfg
}

// newSeatHooksShell mounts a shell built from a seat's wired options on its own
// opentui loop, the way buildPeerSeat does after wireSeatHostOptions.
func newSeatHooksShell(t *testing.T, s *peerSeat, opts *tui2.Options) *tui2.Shell {
	t.Helper()
	sim := newCmdSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	opts.App = app
	opts.Backend = s.backend
	opts.SessionName = "hooks"
	opts.OnSubmit = func(string) {}
	sh := tui2.New(*opts)
	startTUI2App(t, app)
	return sh
}

// seatTranscript reads the shell's transcript on its UI thread.
func seatTranscript(t *testing.T, sh *tui2.Shell) string {
	t.Helper()
	done := make(chan string, 1)
	sh.Post(func() { done <- sh.TranscriptMarkdown() })
	select {
	case md := <-done:
		return md
	case <-time.After(5 * time.Second):
		t.Fatal("the shell's UI thread did not answer")
		return ""
	}
}

// waitTranscript polls the transcript until want shows up.
func waitTranscript(t *testing.T, sh *tui2.Shell, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		md := seatTranscript(t, sh)
		if strings.Contains(md, want) {
			return md
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the transcript never showed %q:\n%s", want, seatTranscript(t, sh))
	return ""
}

// G7: the config-backed commands are wired on a seat and do what home's do -
// the same text over the seat's own backend, the same writes to the same
// config file.
func TestWireSeatExtraHooksMirrorsHomesConfigCommands(t *testing.T) {
	s, cfgFile := newHooksTestSeat(t)
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	for name, set := range map[string]bool{
		"OnForecast": opts.OnForecast != nil, "OnLanguageChange": opts.OnLanguageChange != nil,
		"OnStyleChange": opts.OnStyleChange != nil, "OnNotifyChange": opts.OnNotifyChange != nil,
		"OnImpersonateReport": opts.OnImpersonateReport != nil,
	} {
		if !set {
			t.Fatalf("%s must be wired on a seat", name)
		}
	}
	ses := s.backend.Session()
	// /forecast and /impersonate describe the seat's own backend and session.
	if out := opts.OnForecast(""); !strings.Contains(out, "Usage forecast") || !strings.Contains(out, "Session: "+ses.ID) {
		t.Errorf("/forecast must describe the seat's session, got %q", out)
	}
	if out := opts.OnImpersonateReport(); !strings.Contains(out, "## Current identity") || !strings.Contains(out, "Model: "+s.cfg.Model) || !strings.Contains(out, "Session: "+ses.ID) {
		t.Errorf("/impersonate must describe the seat's identity, got %q", out)
	}
	// /style normalizes, persists and refuses an unknown style like home.
	if err := opts.OnStyleChange("concise"); err != nil {
		t.Fatalf("/style concise: %v", err)
	}
	if got := reloadHooksConfig(t, cfgFile).OutputStyle; got != "concise" {
		t.Errorf("/style must persist through the seat's config file, got %q", got)
	}
	if err := opts.OnStyleChange("bogus"); err == nil {
		t.Error("an unknown output style must be refused")
	}
	// /notify reports bare and persists every field it applies.
	out, err := opts.OnNotifyChange("")
	if err != nil || !strings.Contains(out, "Notification settings:") {
		t.Fatalf("bare /notify: %q %v", out, err)
	}
	if _, err := opts.OnNotifyChange("mode long bell on min_duration 3"); err != nil {
		t.Fatalf("/notify: %v", err)
	}
	saved := reloadHooksConfig(t, cfgFile)
	if saved.Notifications.Mode != "long" || saved.Notifications.Bell == nil || !*saved.Notifications.Bell || saved.Notifications.MinDuration != 3 {
		t.Errorf("/notify must persist through the seat's config file, got %+v", saved.Notifications)
	}
	if _, err := opts.OnNotifyChange("mode sometimes"); err == nil {
		t.Error("an invalid notification mode must be refused")
	}
	// /lang persists the canonical code.
	if err := opts.OnLanguageChange("de"); err != nil {
		t.Fatalf("/lang de: %v", err)
	}
	if got := reloadHooksConfig(t, cfgFile).Language; got != "de" {
		t.Errorf("/lang must persist through the seat's config file, got %q", got)
	}
}

// G7, the real path: /lang typed in a seat's shell re-translates the panel (the
// German confirmation, not the English one) and persists the code - the panel
// used to answer "Language switching is not available in this session."
func TestSeatShellLangSwitchRetranslatesAndPersists(t *testing.T) {
	s, cfgFile := newHooksTestSeat(t)
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	sh := newSeatHooksShell(t, s, &opts)
	s.shell = sh
	sh.SubmitExternal("/lang de")
	md := waitTranscript(t, sh, "Deutsch")
	if strings.Contains(md, "Language set to") {
		t.Errorf("the confirmation must come from the German catalog, got:\n%s", md)
	}
	if strings.Contains(md, "not available in this session") {
		t.Errorf("/lang must not be refused on a seat:\n%s", md)
	}
	if got := reloadHooksConfig(t, cfgFile).Language; got != "de" {
		t.Errorf("/lang must persist through the seat's config file, got %q", got)
	}
}

// G4: /connect on a seat is a tuiConnect over the seat's own config and agent -
// the rows are the seat's endpoints, discovery results land in its config, a
// URL edit re-syncs the seat's agent - and never advertises the seat's model as
// the process's on the LAN hub (the /nick rule: a seat's identity is not the
// process's).
func TestWireSeatExtraHooksConnectRunsOverTheSeatsConfig(t *testing.T) {
	s, _ := newHooksTestSeat(t)
	s.cfg.Vendors["seatprov"] = config.VendorConfig{DisplayName: "Seat", APIKey: "sk-vendor",
		Endpoints: map[string]config.EndpointConfig{"ep1": {Protocol: "openai", BaseURL: "http://127.0.0.1:1/v1", Models: []string{"m1"}, SelectedModel: "m1"}}}
	hub := lanchat.NewHub("node-x", "tui", "http://node-x", "", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetModel("home-model")
	s.host.deps.lanchat = hub
	var opts tui2.Options
	s.wireSeatHostOptions(&opts, seatHostDeps{})
	for name, set := range map[string]bool{
		"ConnectProvider": opts.ConnectProvider != nil, "OnConnectSave": opts.OnConnectSave != nil,
		"OnConnectDelete": opts.OnConnectDelete != nil, "OnConnectDiscover": opts.OnConnectDiscover != nil,
		"OnConnectDiscovered": opts.OnConnectDiscovered != nil,
	} {
		if !set {
			t.Fatalf("%s must be wired on a seat", name)
		}
	}
	seatRow := func() tui2.ConnectInfo {
		for _, row := range opts.ConnectProvider() {
			if row.Vendor == "seatprov" && row.Endpoint == "ep1" {
				return row
			}
		}
		return tui2.ConnectInfo{}
	}
	row := seatRow()
	if row.Vendor == "" || row.Active || row.KeyStatus != connectVendorKey || !row.SupportsDiscovery || len(row.Models) != 1 || row.Models[0] != "m1" {
		t.Fatalf("the /connect page must list the seat's endpoint from its config, got %+v", row)
	}
	// A discovery result is merged into the seat's config and the page reads it.
	if err := opts.OnConnectDiscovered("seatprov", "ep1", []string{"m2"}); err != nil {
		t.Fatalf("OnConnectDiscovered: %v", err)
	}
	if row = seatRow(); len(row.Models) != 2 || row.Models[1] != "m2" {
		t.Fatalf("a discovered model must land in the seat's endpoint, got %+v", row.Models)
	}
	// The seat runs seatprov/ep1: a URL edit re-syncs the seat's own agent and
	// leaves the process's LAN identity alone.
	s.cfg.Vendor, s.cfg.Endpoint, s.cfg.Model = "seatprov", "ep1", "m1"
	if err := opts.OnConnectSave(tui2.ConnectConfigInfo{Mode: "url", Vendor: "seatprov", Endpoint: "ep1", Protocol: "openai", BaseURL: "http://127.0.0.1:2/v1"}); err != nil {
		t.Fatalf("OnConnectSave url: %v", err)
	}
	if got := s.cfg.Vendors["seatprov"].Endpoints["ep1"].BaseURL; got != "http://127.0.0.1:2/v1" {
		t.Errorf("the URL edit must reach the seat's config, got %q", got)
	}
	if got := hub.SelfParticipant().Model; got != "home-model" {
		t.Errorf("a seat's /connect must not advertise its model as the process's, hub model %q", got)
	}
	// Deleting the endpoint the seat runs on is refused with the /model hint; another one goes.
	s.cfg.Vendors["seatprov"].Endpoints["ep2"] = config.EndpointConfig{Protocol: "openai", BaseURL: "http://127.0.0.1:3/v1"}
	if err := opts.OnConnectDelete("endpoint", "seatprov", "ep2"); err != nil {
		t.Fatalf("OnConnectDelete ep2: %v", err)
	}
	if _, ok := s.cfg.Vendors["seatprov"].Endpoints["ep2"]; ok {
		t.Error("OnConnectDelete must remove the endpoint from the seat's config")
	}
	err := opts.OnConnectDelete("endpoint", "seatprov", "ep1")
	if ref, ok := err.(*tui2.ConnectRefusal); !ok || !strings.Contains(ref.Reason, "switch with /model first") {
		t.Errorf("deleting the live endpoint must be refused with the /model hint, got %v", err)
	}
}

// G5, G6, G8: /profiles, /workspaces (/ws), /stream and /pc are process
// commands - a seat forwards them to the home shell exactly as /restart, the
// line verbatim, argument included.
func TestProcessCommandsForwardTheProcessPagesWithTheirArgument(t *testing.T) {
	for _, cmd := range []string{"/profiles", "/workspaces", "/ws", "/stream", "/pc", "/privateclaw"} {
		if !isProcessCommand(cmd) {
			t.Errorf("%s must be a process command (forwarded to the home shell from a seat)", cmd)
		}
	}
	for _, cmd := range []string{"/model", "/connect", "/forecast", "/lang", "/notify", "/agent"} {
		if isProcessCommand(cmd) {
			t.Errorf("%s is the panel's own command, not a process command", cmd)
		}
	}
	// The forwarded form is the home shell's input verbatim: the same path
	// /restart takes, with whatever argument the human typed.
	_, ui, _, _ := roomUI(t)
	var mu sync.Mutex
	var got []string
	recorder := tui2.New(tui2.Options{App: ui.app, FrameHost: core.NewNode("tui2.frame.recorder"), NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "HOME PANEL"}},
		OnCommand: func(text string) bool { mu.Lock(); got = append(got, text); mu.Unlock(); return true },
	})
	ui.host.homeShell = func() *tui2.Shell { return recorder }
	lines := []string{"/restart debug", "/profiles work", "/workspaces /tmp/x", "/ws", "/stream", "/pc"}
	for _, line := range lines {
		ui.callOnUI(func() {
			if !ui.runOnHome("alice", line) {
				t.Errorf("runOnHome must take %q", line)
			}
		})
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n == len(lines) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the home shell received %d of %d forwarded lines", n, len(lines))
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, line := range lines {
		if got[i] != line {
			t.Errorf("forwarded line %d = %q, want %q verbatim", i, got[i], line)
		}
	}
}

// G13: the Room host routes and never edits, so /commit, /init, /review and
// /reflect have no hook there (the panel says so) while its reports stay; a
// main seat keeps all four.
func TestWireSeatExtraHooksRoomHostHasNoEditingPrompts(t *testing.T) {
	s, _ := newHooksTestSeat(t)
	s.spec = peers.AgentSpec{Name: "room", Role: peers.RoleRoom}
	var room tui2.Options
	s.wireSeatHostOptions(&room, seatHostDeps{})
	for name, hook := range map[string]bool{
		"OnInitProject": room.OnInitProject != nil, "OnCommitPrompt": room.OnCommitPrompt != nil,
		"OnReviewPrompt": room.OnReviewPrompt != nil, "OnReflect": room.OnReflect != nil,
	} {
		if hook {
			t.Errorf("the Room host must not take %s: its agent has no tool to act on the prompt", name)
		}
	}
	for name, set := range map[string]bool{
		"OnBugReport": room.OnBugReport != nil, "OnGuidance": room.OnGuidance != nil, "OnForecast": room.OnForecast != nil,
		"ConnectProvider": room.ConnectProvider != nil, "OnNotifyChange": room.OnNotifyChange != nil,
	} {
		if !set {
			t.Errorf("the Room host keeps %s (a report or a config command)", name)
		}
	}
	s.spec = peers.AgentSpec{Name: "worker", Role: "main"}
	var main tui2.Options
	s.wireSeatHostOptions(&main, seatHostDeps{})
	if main.OnInitProject == nil || main.OnCommitPrompt == nil || main.OnReviewPrompt == nil || main.OnReflect == nil {
		t.Error("a main seat keeps the editing prompts")
	}
}

// G9: a seat's turns drive a notifier of their own behind the fleet update, its
// inbox arms and answers the input bell, and Close stops it - home's notifier
// only ever sees home's shell (OnTurnStart / OnTurnFinished are options of the
// shell that runs the turn), so before this a seat's completion never rang.
func TestWireSeatExtraHooksNotifierFollowsTheSeatsTurns(t *testing.T) {
	s, _ := newHooksTestSeat(t)
	s.cfg.Notifications.InputBellDelay = -1 // no timer in this test: arming is read off the generation
	if err := s.host.fleet.Add(&peers.Agent{Name: "worker", Role: "main", Workspace: s.spec.Workspace, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	// The fleet hooks buildPeerSeat sets before the wiring; they must survive it.
	var opts tui2.Options
	opts.OnTurnStart = func() { s.host.fleet.SetStatus("worker", true) }
	opts.OnTurnFinished = func(failed, canceled bool) { s.host.fleet.TurnDone("worker", failed, canceled) }
	n := wireSeatExtraHooks(&opts, s.host, s)
	if n == nil {
		t.Fatal("the wiring must hand back the seat's notifier")
	}
	rec := &notifyRecorder{}
	n.sink = rec
	opts.OnTurnStart()
	if a, _ := s.host.fleet.Agent("worker"); a.Status != peers.StatusWorking {
		t.Errorf("the fleet update must stay in front of the notifier, status %q", a.Status)
	}
	opts.OnTurnFinished(false, false)
	if a, _ := s.host.fleet.Agent("worker"); a.Status != peers.StatusIdle {
		t.Errorf("TurnDone must still reach the fleet, status %q", a.Status)
	}
	if got := rec.ofKind("completion"); len(got) != 1 || got[0].failed {
		t.Errorf("one successful completion must ring for the seat, got %+v", got)
	}
	// The inbox hooks arm the input bell for an approval and answer it; a LAN
	// message never arms it.
	gen := n.gen
	opts.OnInboxAdded(tui2.InboxItem{ID: "approval:1", Kind: tui2.InboxApproval, Title: "rm -rf /"})
	if n.gen != gen+1 {
		t.Errorf("an approval must arm the input bell, generation %d want %d", n.gen, gen+1)
	}
	opts.OnInboxResolved(tui2.InboxItem{ID: "approval:1", Kind: tui2.InboxApproval})
	if n.gen != gen+2 {
		t.Errorf("resolving the approval must answer the bell, generation %d want %d", n.gen, gen+2)
	}
	opts.OnInboxAdded(tui2.InboxItem{ID: "lan_dm:x:1", Kind: tui2.InboxLANDM, Title: "hi"})
	if n.gen != gen+2 {
		t.Errorf("a LAN message must not arm the input bell, generation %d", n.gen)
	}
	if n.timer != nil {
		t.Error("input_bell_delay < 0 disables the bell: nothing may be armed")
	}
	// Close releases the seat: a turn that ends afterwards never rings, and
	// nothing arms any more (Stop itself bumps the generation once).
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n.gen != gen+3 || !n.stopped {
		t.Errorf("Close must stop the seat's notifier, generation %d want %d stopped %v", n.gen, gen+3, n.stopped)
	}
	opts.OnTurnFinished(false, false)
	opts.OnInboxAdded(tui2.InboxItem{ID: "approval:2", Kind: tui2.InboxApproval})
	if got := rec.ofKind("completion"); len(got) != 1 {
		t.Errorf("a closed seat's notifier must be stopped, got %d completions", len(got))
	}
	if n.gen != gen+3 {
		t.Errorf("a stopped notifier must not arm, generation %d want %d", n.gen, gen+3)
	}
}

// The real path: a seat built through buildPeerSeat runs the extra hooks from
// its own shell - /forecast typed in the panel describes the seat's session,
// /lang persists through the process config file - and forwards /profiles to
// the home shell with its argument, the way /restart does.
func TestBuiltSeatRunsTheExtraHooksThroughItsShell(t *testing.T) {
	home := writeTestHome(t)
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", filepath.Join(home, ".ggcode", "ggcode.yaml"))
	cfgFile := filepath.Join(home, ".ggcode", "ggcode.yaml")
	hostWs := t.TempDir()
	peerWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{cfgFile: cfgFile, app: app, fleet: fleet}
	t.Setenv("GGCODE_FLEET_LANCHAT", "")
	store, err := session.NewJSONLStore(filepath.Join(home, ".ggcode", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	host.registerPeersTools = func(reg *toolpkg.Registry, f *peers.Fleet, agentName string) error {
		return registerPeersToolsFor(reg, f, agentName, store)
	}
	host.store = store
	fleet.Build = host.build
	fleet.ResolveSpec = host.resolveSpec
	ui := newFleetUI(app, fleet, host, config.DefaultConfig())
	host.ui = ui
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()

	// The home shell records what reaches it: the process commands a seat
	// forwards land here verbatim.
	var mu sync.Mutex
	var forwarded []string
	recorder := tui2.New(tui2.Options{App: app, FrameHost: core.NewNode("tui2.frame.home"), NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "HOME PANEL"}},
		OnCommand: func(text string) bool { mu.Lock(); forwarded = append(forwarded, text); mu.Unlock(); return true },
	})
	host.homeShell = func() *tui2.Shell { return recorder }
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(peers.DefaultRingSize)}, homeSeat{}); err != nil {
		t.Fatal(err)
	}
	ui.launchSpawn(peers.AgentSpec{Name: "reviewer", Role: "main", Workspace: peerWs, Model: "test-model"})
	seat := waitSeat(t, host, "reviewer")
	defer seat.Close()

	// /forecast in the seat's panel describes the seat's own session.
	uiProbe(t, app, func() { seat.shell.SubmitExternal("/forecast") })
	md := waitTranscript(t, seat.shell, "Usage forecast")
	if !strings.Contains(md, "Session: "+seat.SessionID()) || strings.Contains(md, "not available in this session") {
		t.Errorf("/forecast must describe the seat's session through its shell:\n%s", md)
	}
	// /lang de re-translates the panel and persists through the config file.
	uiProbe(t, app, func() { seat.shell.SubmitExternal("/lang de") })
	waitTranscript(t, seat.shell, "Deutsch")
	if got := reloadHooksConfig(t, cfgFile).Language; got != "de" {
		t.Errorf("/lang must persist through the config file, got %q", got)
	}
	// /profiles typed in the seat is forwarded to the home shell verbatim.
	uiProbe(t, app, func() { seat.shell.SubmitExternal("/profiles work") })
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(forwarded)
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("/profiles never reached the home shell")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if forwarded[0] != "/profiles work" {
		t.Errorf("the home shell got %q, want the line verbatim", forwarded[0])
	}
}

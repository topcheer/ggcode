package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestPanelKeyboardContract(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*Shell)
		open  func(*Shell)
	}{
		{"help", nil, func(s *Shell) { s.OpenHelp() }},
		{"keybindings", nil, func(s *Shell) { s.OpenKeybindings() }},
		{"sessions", nil, func(s *Shell) { s.OpenSessions() }},
		{"session-search", nil, func(s *Shell) { s.OpenSessionSearch("") }},
		{"branches", nil, func(s *Shell) { s.OpenBranches() }},
		{"checkpoints", nil, func(s *Shell) { s.OpenCheckpoints() }},
		{"files", nil, func(s *Shell) { s.OpenFiles() }},
		{"find", nil, func(s *Shell) { s.OpenFind() }},
		{"history", nil, func(s *Shell) { s.OpenHistory() }},
		{"bookmarks", func(s *Shell) {
			s.appendEntry(&Entry{Kind: EntryAssistant, Text: "saved answer", Done: true, Bookmarked: true}, false)
		}, func(s *Shell) { s.OpenBookmarks() }},
		{"config", nil, func(s *Shell) { s.OpenConfig() }},
		{"model-picker", nil, func(s *Shell) { s.OpenModelPicker() }},
		{"profiles", nil, func(s *Shell) { s.OpenProfiles() }},
		{"workspaces", nil, func(s *Shell) { s.OpenWorkspaces() }},
		{"mcp", nil, func(s *Shell) { s.OpenMCP() }},
		{"im", nil, func(s *Shell) { s.OpenIM() }},
		{"skills", nil, func(s *Shell) { s.OpenSkills() }},
		{"tools", nil, func(s *Shell) { s.OpenTools() }},
		{"plugins", nil, func(s *Shell) { s.OpenPlugins() }},
		{"hooks", nil, func(s *Shell) { s.OpenHooks() }},
		{"cron", nil, func(s *Shell) { s.OpenCron() }},
		{"tasks", nil, func(s *Shell) { s.OpenTasks() }},
		{"agents", nil, func(s *Shell) { s.OpenAgents() }},
		{"swarm", nil, func(s *Shell) { s.OpenSwarm() }},
		{"subagents", nil, func(s *Shell) { s.OpenSubagents() }},
		{"goal", nil, func(s *Shell) { s.OpenGoal() }},
		{"stats", nil, func(s *Shell) { s.OpenStats() }},
		{"usage", nil, func(s *Shell) { s.OpenUsage() }},
		{"lanchat", nil, func(s *Shell) { s.OpenLanChat() }},
		{"impersonate", nil, func(s *Shell) { s.OpenImpersonate() }},
		{"stream", nil, func(s *Shell) { s.OpenStream() }},
		{"knight", nil, func(s *Shell) { s.OpenKnight() }},
		{"inspector", nil, func(s *Shell) { s.OpenInspector() }},
		{"toast-history", nil, func(s *Shell) { s.OpenToastHistory() }},
		{"palette", nil, func(s *Shell) { s.OpenPalette() }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 100, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			sh := New(Options{
				App:                 app,
				SessionName:         "panel-contract",
				Backend:             &fakeBackend{},
				ActiveSessionID:     "panel-contract",
				ModelOptions:        []ModelOption{{Vendor: "test", Model: "demo"}},
				ConfigProvider:      func() []SettingInfo { return nil },
				StatsProvider:       func() string { return "" },
				UsageProvider:       func() []UsageInfo { return nil },
				GoalProvider:        func() string { return "" },
				OnLanChatReport:     func() string { return "" },
				OnImpersonateReport: func() string { return "" },
				OnStreamReport:      func() string { return "" },
				OnKnightReport:      func(string) string { return "" },
				SessionSearch:       func(string, int) []SessionSearchHit { return nil },
				OnSessionBranches:   func() []BranchInfo { return nil },
				ProfileProvider:     func() []ProfileInfo { return []ProfileInfo{{Name: "default", Path: "/tmp/default"}} },
				WorkspaceProvider:   func() []WorkspaceInfo { return []WorkspaceInfo{{Name: "demo", Path: "/tmp/demo"}} },
				MCPProvider:         func() []MCPInfo { return nil },
				IMProvider:          func() []IMAdapterInfo { return nil },
				PluginProvider:      func() []PluginInfo { return nil },
				CronProvider:        func() []CronInfo { return nil },
			})
			stop := startRun(t, app)
			defer stop()

			uiEval(t, app, func() bool {
				if tc.setup != nil {
					tc.setup(sh)
				}
				tc.open(sh)
				return true
			})
			waitForUI(t, app, tc.name+" open", func() bool { return sh.liveTopLayer() != nil })
			sim.InjectKey(tcell.KeyUp, 0, 0)
			sim.InjectKey(tcell.KeyDown, 0, 0)
			waitForUI(t, app, tc.name+" still open after arrows", func() bool { return sh.liveTopLayer() != nil })
			sim.InjectKey(tcell.KeyEsc, 0, 0)
			waitForUI(t, app, tc.name+" closed", func() bool { return sh.liveTopLayer() == nil })
			waitForUI(t, app, tc.name+" focus", func() bool { return app.Focused() == sh.composer.Node })
		})
	}
}

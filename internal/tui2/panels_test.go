package tui2

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestMCPPanelListsFiltersAndActs(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	infos := []MCPInfo{
		{Name: "web-reader", Transport: "http", Connected: true, ToolNames: []string{"fetch", "search"}},
		{Name: "slack", Transport: "stdio", Disabled: true},
	}
	var actions []string
	sh := New(Options{
		App: app, SessionName: "mcp", Backend: &fakeBackend{},
		MCPProvider: func() []MCPInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]MCPInfo(nil), infos...)
		},
		OnMCPAction: func(action, name string) error {
			mu.Lock()
			defer mu.Unlock()
			actions = append(actions, action+":"+name)
			for i := range infos {
				if infos[i].Name != name {
					continue
				}
				switch action {
				case "disable":
					infos[i].Disabled = true
				case "enable":
					infos[i].Disabled = false
				case "reconnect":
					infos[i].Connected = true
				}
			}
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/mcp")
	waitText(t, app, sim, "MCP servers")
	waitText(t, app, sim, "web-reader")
	waitText(t, app, sim, "slack")
	waitText(t, app, sim, "fetch")

	// Filter.
	sim.InjectKeyBytes([]byte("web"))
	waitForUI(t, app, "mcp filter narrows list", func() bool {
		return sh.mcpPanel != nil && len(sh.mcpPanel.sel.Items) == 1 && sh.mcpPanel.sel.Items[0].ID == "web-reader"
	})
	// Reconnect via Enter.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "mcp reconnect action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 1 && actions[0] == "reconnect:web-reader"
	})
	// Disable via Ctrl+D.
	sim.InjectKey(tcell.KeyCtrlD, 0, 0)
	waitForUI(t, app, "mcp disable action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 2 && actions[1] == "disable:web-reader" && sh.mcpInfoByName("web-reader").Disabled
	})
	waitText(t, app, sim, "disabled")
	// Enable again.
	sim.InjectKey(tcell.KeyCtrlD, 0, 0)
	waitForUI(t, app, "mcp enable action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 3 && actions[2] == "enable:web-reader" && !sh.mcpInfoByName("web-reader").Disabled
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "MCP servers")
	waitForUI(t, app, "composer focus after mcp", func() bool { return app.Focused() == sh.composer.Node })
}

func TestIMPanelListsAndToggles(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	infos := []IMAdapterInfo{{Name: "telegram", Platform: "telegram", Enabled: true, Healthy: true, Bound: true, ChannelID: "chat-42"}}
	var actions []string
	sh := New(Options{
		App: app, SessionName: "im", Backend: &fakeBackend{},
		IMProvider: func() []IMAdapterInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]IMAdapterInfo(nil), infos...)
		},
		OnIMAction: func(action, name string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			actions = append(actions, action+":"+name)
			for i := range infos {
				if infos[i].Name != name {
					continue
				}
				switch action {
				case "mute":
					infos[i].Muted = !infos[i].Muted
				case "toggle":
					infos[i].Enabled = !infos[i].Enabled
				}
			}
			return 1, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/im")
	waitText(t, app, sim, "IM adapters")
	waitText(t, app, sim, "telegram")
	waitText(t, app, sim, "chat-42")
	// Printable characters belong to the focused filter, even when they
	// collide with single-key actions ("tele" contains e).
	sim.InjectKeyBytes([]byte("tele"))
	waitForUI(t, app, "im filter text", func() bool {
		return sh.imPanel != nil && sh.imPanel.filter.Value() == "tele"
	})
	// Enter -> mute.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "im mute action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 1 && actions[0] == "mute:telegram" && sh.imInfoByName("telegram").Muted
	})
	waitText(t, app, sim, "Muted telegram")
	if screen := uiText(t, app, sim); strings.Contains(screen, "Unmuted telegram") {
		t.Fatalf("mute toast used the pre-action state: %s", screen)
	}
	// Ctrl+D -> toggle enable.
	sim.InjectKey(tcell.KeyCtrlD, 0, 0)
	waitForUI(t, app, "im toggle action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 2 && actions[1] == "toggle:telegram" && !sh.imInfoByName("telegram").Enabled
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "IM adapters")
	waitForUI(t, app, "composer focus after im", func() bool { return app.Focused() == sh.composer.Node })
}

func TestSkillsPanelFiltersAndInsertsPrompt(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{skills: []SkillInfo{
		{Name: "build-flow", Description: "Build and verify the project", Source: "project", Path: ".ggcode/skills/build-flow"},
		{Name: "review-changes", Description: "Review working tree diffs", Source: "user"},
	}}
	sh := New(Options{App: app, SessionName: "skills", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/skills")
	waitText(t, app, sim, "Skills (2)")
	waitText(t, app, sim, "build-flow")
	waitText(t, app, sim, "review-changes")
	sim.InjectKeyBytes([]byte("build"))
	waitForUI(t, app, "skills filter", func() bool {
		return sh.skillsPanel != nil && len(sh.skillsPanel.sel.Items) == 1
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Skills (2)")
	waitForUI(t, app, "skill prompt inserted", func() bool {
		return sh.composer.Value() == `Use the "build-flow" skill: `
	})
	waitForUI(t, app, "composer focused after skills", func() bool { return app.Focused() == sh.composer.Node })
}

func TestToolsPanelFiltersAndCopies(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{tools: []ToolInfo{
		{Name: "read_file", Description: "Read file contents"},
		{Name: "bash", Description: "Run a shell command"},
	}}
	sh := New(Options{App: app, SessionName: "tools", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/tools")
	waitText(t, app, sim, "Tools (2)")
	waitText(t, app, sim, "read_file")
	sim.InjectKeyBytes([]byte("read"))
	waitForUI(t, app, "tools filter", func() bool {
		return sh.toolsPanel != nil && len(sh.toolsPanel.sel.Items) == 1
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Tools (2)")
	waitText(t, app, sim, "Tool: read_file")
	waitForUI(t, app, "composer focused after tools", func() bool { return app.Focused() == sh.composer.Node })
}

func TestFilesPanelNavigatesFiltersAndInsertsPath(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "alpha.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "nested.txt"), []byte("nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: root}}
	sh := New(Options{App: app, SessionName: "files", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/files")
	waitText(t, app, sim, "Files")
	waitText(t, app, sim, "alpha.go")
	waitText(t, app, sim, "sub/")
	waitText(t, app, sim, "10 B") // alpha.go size in description
	sim.InjectKeyBytes([]byte("sub"))
	waitForUI(t, app, "files filter narrows", func() bool {
		return sh.filesPanel != nil && len(sh.filesPanel.sel.Items) == 1 && sh.filesPanel.sel.Items[0].ID == "dir:sub"
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "nested.txt")
	waitForUI(t, app, "entered sub directory", func() bool { return sh.fileDir == "sub" })
	// Backspace with empty filter goes to parent.
	sim.InjectKey(tcell.KeyBackspace, 0, 0)
	waitText(t, app, sim, "alpha.go")
	waitForUI(t, app, "back at root", func() bool { return sh.fileDir == "" })
	// Filter then select a file to insert its path.
	sim.InjectKeyBytes([]byte("alpha"))
	waitForUI(t, app, "alpha filtered", func() bool {
		return sh.filesPanel != nil && len(sh.filesPanel.sel.Items) == 1 && sh.filesPanel.sel.Items[0].ID == "file:alpha.go"
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Files")
	waitForUI(t, app, "path inserted", func() bool { return sh.composer.Value() == "alpha.go" })
	waitForUI(t, app, "composer focused after files", func() bool { return app.Focused() == sh.composer.Node })
}

func TestMCPPanelActionErrorsShowToast(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-err", Backend: &fakeBackend{},
		MCPProvider: func() []MCPInfo { return []MCPInfo{{Name: "broken", Connected: false}} },
		OnMCPAction: func(action, name string) error { return errors.New("boom") },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/mcp")
	waitText(t, app, sim, "broken")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "MCP reconnect failed: boom")
	waitForUI(t, app, "composer focused after error panel close", func() bool { return app.Focused() == sh.composer.Node || sh.mcpPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "composer focused after esc", func() bool { return app.Focused() == sh.composer.Node })
}

func TestTasksPanelShowsAndUpdatesStatus(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	tasks := []TaskInfo{
		{ID: "task-1", Subject: "First task", Description: "Do the first thing", Status: "pending"},
		{ID: "task-2", Subject: "Second task", ActiveForm: "Working on second", Status: "in_progress", Owner: "tm-2"},
	}
	var ops []string
	sh := New(Options{
		App: app, SessionName: "tasks", Backend: &fakeBackend{},
		TaskProvider: func() []TaskInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]TaskInfo(nil), tasks...)
		},
		OnTaskStatus: func(id, status string) error {
			mu.Lock()
			defer mu.Unlock()
			ops = append(ops, id+"="+status)
			for i := range tasks {
				if tasks[i].ID == id {
					tasks[i].Status = status
				}
			}
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/tasks")
	waitText(t, app, sim, "Tasks & todo")
	waitText(t, app, sim, "First task")
	waitText(t, app, sim, "Second task")
	// Enter toggles pending -> completed.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "task completed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ops) == 1 && ops[0] == "task-1=completed"
	})
	waitText(t, app, sim, "completed")
	// Ctrl+I sets in_progress.
	sim.InjectKey(tcell.KeyCtrlI, 0, 0)
	waitForUI(t, app, "task in progress", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ops) == 2 && ops[1] == "task-1=in_progress"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Tasks & todo")
	// /todo is an alias for the same panel.
	typeAndEnter(sim, "/todo")
	waitText(t, app, sim, "Tasks & todo")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "composer focus after tasks", func() bool { return app.Focused() == sh.composer.Node })
}

func TestCronPanelListsTogglesAndDeletes(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	jobs := []CronInfo{
		{ID: "cron-1", CronExpr: "*/5 * * * *", Prompt: "check builds", Recurring: true, FireCount: 2},
		{ID: "cron-2", CronExpr: "0 9 * * *", Prompt: "daily summary", Recurring: true, Paused: true},
	}
	var ops []string
	sh := New(Options{
		App: app, SessionName: "cron", Backend: &fakeBackend{},
		CronProvider: func() []CronInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]CronInfo(nil), jobs...)
		},
		OnCronAction: func(action, id string) error {
			mu.Lock()
			defer mu.Unlock()
			ops = append(ops, action+":"+id)
			for i := range jobs {
				if jobs[i].ID != id {
					continue
				}
				switch action {
				case "pause":
					jobs[i].Paused = true
				case "resume":
					jobs[i].Paused = false
				case "delete":
					jobs = append(jobs[:i], jobs[i+1:]...)
					return nil
				}
			}
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/cron")
	waitText(t, app, sim, "Scheduled jobs")
	waitText(t, app, sim, "cron-1")
	waitText(t, app, sim, "check builds")
	waitText(t, app, sim, "cron-2")
	// Enter pauses the selected active job.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "cron paused", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ops) == 1 && ops[0] == "pause:cron-1" && jobs[0].Paused
	})
	// Enter resumes the now-paused job.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "cron resumed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ops) == 2 && ops[1] == "resume:cron-1" && !jobs[0].Paused
	})
	// Ctrl+X deletes the selected job.
	sim.InjectKey(tcell.KeyCtrlX, 0, 0)
	waitForUI(t, app, "cron deleted", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(ops) == 3 && ops[2] == "delete:cron-1" && len(jobs) == 1 && jobs[0].ID == "cron-2"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "composer focus after cron", func() bool { return app.Focused() == sh.composer.Node })
}

func TestPluginsAndHooksPanels(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{hooks: []HookInfo{
		{Event: "pre_tool_use", Match: "bash*", MatchMode: "glob", Type: "command", Command: "scripts/check.sh", Timeout: "5s"},
		{Event: "post_tool_use", Type: "http", URL: "https://hooks.example.test/done", Method: "POST", InjectOutput: true},
	}}
	sh := New(Options{
		App: app, SessionName: "plugins-hooks", Backend: backend,
		PluginProvider: func() []PluginInfo {
			return []PluginInfo{
				{Name: "gitea", Success: true, Tools: []string{"gitea_search", "gitea_create"}},
				{Name: "broken-plugin", Success: false, Error: "init failed: missing token"},
			}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/plugins")
	waitText(t, app, sim, "Plugins")
	waitText(t, app, sim, "gitea")
	waitText(t, app, sim, "broken-plugin")
	waitText(t, app, sim, "gitea_search")
	sim.InjectKeyBytes([]byte("broken"))
	waitForUI(t, app, "plugin filter", func() bool {
		return sh.pluginsPanel != nil && len(sh.pluginsPanel.sel.Items) == 1
	})
	waitText(t, app, sim, "init failed: missing token")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Plugins")
	waitForUI(t, app, "focus after plugins", func() bool { return app.Focused() == sh.composer.Node })

	typeAndEnter(sim, "/hooks")
	waitText(t, app, sim, "Hooks")
	waitText(t, app, sim, "pre_tool_use · command")
	waitText(t, app, sim, "scripts/check.sh")
	waitText(t, app, sim, "post_tool_use · http")
	sim.InjectKeyBytes([]byte("post_tool"))
	waitForUI(t, app, "hooks filter", func() bool {
		return sh.hooksPanel != nil && len(sh.hooksPanel.sel.Items) == 1
	})
	waitText(t, app, sim, "https://hooks.example.test/done")
	waitText(t, app, sim, "inject output: yes")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Hooks")
	waitForUI(t, app, "focus after hooks", func() bool { return app.Focused() == sh.composer.Node })
}

func clickText(t *testing.T, sim tcell.SimulationScreen, app *opentui.App, label string) {
	t.Helper()
	text := waitText(t, app, sim, label)
	lines := strings.Split(text, "\n")
	y := -1
	x := -1
	needle := []rune(label)
	for i, line := range lines {
		if !strings.Contains(line, label) {
			continue
		}
		runes := []rune(line)
		for j := 0; j+len(needle) <= len(runes); j++ {
			match := true
			for k := range needle {
				if runes[j+k] != needle[k] {
					match = false
					break
				}
			}
			if match {
				y = i
				x = j
				break
			}
		}
		if y >= 0 {
			break
		}
	}
	if y < 0 || x < 0 {
		t.Fatalf("text %q not found for click:\n%s", label, text)
	}
	clickCell(t, sim, x+1, y)
}

func TestPanelMouseFooterActions(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	infos := []MCPInfo{{Name: "web-reader", Transport: "http", Connected: true, ToolNames: []string{"fetch"}}}
	var actions []string
	NewOptions := Options{
		App: app, SessionName: "mouse-panel", Backend: &fakeBackend{},
		MCPProvider: func() []MCPInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]MCPInfo(nil), infos...)
		},
		OnMCPAction: func(action, name string) error {
			mu.Lock()
			defer mu.Unlock()
			actions = append(actions, action+":"+name)
			for i := range infos {
				if infos[i].Name != name {
					continue
				}
				switch action {
				case "disable":
					infos[i].Disabled = true
				case "enable":
					infos[i].Disabled = false
				case "refresh":
					infos[i].ToolNames = append(infos[i].ToolNames, "search")
				}
			}
			return nil
		},
	}
	sh := New(NewOptions)
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/mcp")
	waitText(t, app, sim, "MCP servers")
	waitText(t, app, sim, "web-reader")
	// Click the Disable footer button with the mouse.
	clickText(t, sim, app, "Disable")
	waitForUI(t, app, "mouse disable action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 1 && actions[0] == "disable:web-reader" && sh.mcpInfoByName("web-reader").Disabled
	})
	// Button label flips to Enable; click it.
	clickText(t, sim, app, "Enable")
	waitForUI(t, app, "mouse enable action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 2 && actions[1] == "enable:web-reader" && !sh.mcpInfoByName("web-reader").Disabled
	})
	// Click Refresh.
	clickText(t, sim, app, "Refresh")
	waitForUI(t, app, "mouse refresh action", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(actions) == 3 && actions[2] == "refresh:web-reader"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "focus after mouse panel", func() bool { return app.Focused() == sh.composer.Node })
}

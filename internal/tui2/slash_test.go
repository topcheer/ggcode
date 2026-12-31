package tui2

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSlashHelpUnknownAndDialogCommands(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error { return nil }
	sh := New(Options{
		App: app, SessionName: "slash", Backend: backend,
		Messages:     []Message{{Role: "user", Text: "hello"}},
		ModelOptions: []ModelOption{{Vendor: "v", Endpoint: "e", Model: "m"}},
	})
	startRun(t, app)
	waitText(t, app, sim, "hello")

	// /help opens the shortcut reference without calling the model.
	typeAndEnter(sim, "/help")
	waitForUI(t, app, "help dialog open", func() bool { return sh.helpOpen })
	text := waitText(t, app, sim, "Keyboard shortcuts")
	waitText(t, app, sim, "Filter help…")
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "" {
		t.Fatalf("composer not cleared after /help: %q", got)
	}
	waitForUI(t, app, "help body has scrollable overflow", func() bool {
		return sh.helpDLG != nil && sh.helpDLG.Scroll != nil && sh.helpDLG.Scroll.MaxOffset() > 0
	})
	sim.InjectKey(tcell.KeyPgDn, 0, 0)
	waitText(t, app, sim, "Slash commands")
	waitForUI(t, app, "pgdn scrolls help", func() bool {
		return sh.helpDLG != nil && sh.helpDLG.Scroll.Offset() > 0
	})
	if !strings.Contains(text, "Ctrl+P") {
		t.Fatalf("help dialog missing keyboard shortcuts:\n%s", text)
	}
	sim.InjectKey(tcell.KeyRune, 'G', 0)
	waitForUI(t, app, "G jumps to bottom of help", func() bool {
		return sh.helpDLG != nil && sh.helpDLG.Scroll.Offset() == sh.helpDLG.Scroll.MaxOffset()
	})
	sim.InjectKey(tcell.KeyHome, 0, 0)
	waitForUI(t, app, "Home returns to top of help", func() bool {
		return sh.helpDLG != nil && sh.helpDLG.Scroll.Offset() == 0
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "help dialog closed", func() bool { return !sh.helpOpen })
	waitForUI(t, app, "composer focus after help", func() bool { return app.Focused() == sh.composer.Node })

	// Dialog-opening slash commands route to their modals.
	typeAndEnter(sim, "/find")
	waitForUI(t, app, "/find opens find", func() bool { return sh.findOpen })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "find closed", func() bool { return !sh.findOpen })
	typeAndEnter(sim, "/history")
	waitForUI(t, app, "/history opens history", func() bool { return sh.historyOpen })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "history closed", func() bool { return !sh.historyOpen })
	waitForUI(t, app, "composer focus before /model", func() bool { return app.Focused() == sh.composer.Node })
	typeAndEnter(sim, "/model")
	waitForUI(t, app, "/model opens model picker", func() bool { return sh.modelOpen })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "model picker closed", func() bool { return !sh.modelOpen })

	// Unknown commands become a system row and never reach the model.
	typeAndEnter(sim, "/nope")
	waitText(t, app, sim, "Unknown command /nope")
	waitForUI(t, app, "unknown command system entry", func() bool {
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.Contains(last.Text, "Unknown command /nope")
	})
}

// An unknown command near an accepted one names it ("Did you mean /commit?"),
// a far one keeps the plain hint (audit follow-up 2). Both sentences are
// catalog keys, so they translate with the shell.
func TestSlashUnknownCommandSuggestsNearbyCommand(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	turns := 0
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		turns++
		return nil
	}
	sh := New(Options{App: app, SessionName: "did-you-mean", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	lastSystem := func() string {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem {
				return sh.entries[i].Text
			}
		}
		return ""
	}
	typeAndEnter(sim, "/comit")
	waitForUI(t, app, "/comit suggests /commit", func() bool {
		return strings.Contains(lastSystem(), "Unknown command /comit. Did you mean /commit? Type /help or press Ctrl+P for commands.")
	})
	typeAndEnter(sim, "/zzzz")
	waitForUI(t, app, "/zzzz has no suggestion", func() bool {
		last := lastSystem()
		return strings.Contains(last, "Unknown command /zzzz. Type /help or press Ctrl+P for commands.") && !strings.Contains(last, "Did you mean")
	})
	if turns != 0 {
		t.Fatalf("unknown commands must not reach the model: %d turns", turns)
	}
}

func TestSuggestSlashCommandEditDistance(t *testing.T) {
	for typed, want := range map[string]string{
		"/comit": "/commit", "/COMIT": "/commit", "/modle": "/mode", "/modle extra": "/mode",
		"/providr": "/provider",                      // a mistyped alias is recognised too
		"/zzzz":    "", "/x": "", "/": "", "/ab": "", // nothing within two edits (one for short names)
		"/cm": "", // two letters cannot earn a match at all
	} {
		if got := suggestSlashCommand(typed); got != want {
			t.Errorf("suggestSlashCommand(%q) = %q, want %q", typed, got, want)
		}
	}
}

// slashSwitchCaseNames parses slash.go and returns every command name in the
// case clauses of handleSlashCommand's switch on cmd, so the completion pins
// below follow the dispatcher instead of a hand-kept copy of it.
func slashSwitchCaseNames(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "slash.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "handleSlashCommand" || fn.Body == nil {
			return true
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			if id, ok := sw.Tag.(*ast.Ident); !ok || id.Name != "cmd" {
				return true
			}
			found = true
			for _, st := range sw.Body.List {
				cc, ok := st.(*ast.CaseClause)
				if !ok || cc.List == nil {
					continue
				}
				for _, e := range cc.List {
					lit, ok := e.(*ast.BasicLit)
					if !ok {
						continue
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("slash.go: %v", err)
					}
					names = append(names, s)
				}
			}
			return false
		})
		return false
	})
	if !found || len(names) < 50 {
		t.Fatalf("handleSlashCommand's switch on cmd not found in slash.go (%d names)", len(names))
	}
	return names
}

// Every command the dispatcher accepts is either listed in the completion bar
// or a declared alias of a listed one (the house rule keeps aliases out of the
// bar); the 23 commands the audit found missing are listed by name (audit
// follow-up 3), so adding them to slashCommandAliases cannot satisfy this.
func TestSlashSwitchCasesAreKnownToCompletion(t *testing.T) {
	listed := map[string]bool{}
	for _, spec := range slashCommandSpecs {
		listed[strings.TrimPrefix(spec.name, "/")] = true
	}
	cases := slashSwitchCaseNames(t)
	known := map[string]bool{}
	for _, name := range knownSlashCommandNames() {
		known[strings.TrimPrefix(name, "/")] = true
	}
	for _, name := range cases {
		if !known[strings.TrimPrefix(name, "/")] {
			t.Errorf("%s is accepted by handleSlashCommand but neither listed in slashCommandSpecs nor declared in slashCommandAliases", name)
		}
	}
	for _, name := range []string{"allow", "bug", "chat", "continue-task", "context", "export-trace", "forecast", "guidance",
		"image", "impersonate", "init", "lang", "nick", "notify", "reflect", "review", "commit", "stream", "style", "tmux",
		"undo-run", "memory", "memstat"} {
		if !listed[name] {
			t.Errorf("/%s must be listed in the completion bar (audit follow-up 3)", name)
		}
		if !containsString(cases, "/"+name) {
			t.Errorf("/%s is listed but handleSlashCommand no longer accepts it", name)
		}
	}
	// The aliases map names listed commands only.
	for alias, target := range slashCommandAliases {
		if !listed[strings.TrimPrefix(target, "/")] {
			t.Errorf("alias %s points at unlisted %s", alias, target)
		}
	}
}

func TestSlashModeEffortRenameTitleSidebarClear(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	var mu sync.Mutex
	var renamed string
	sh := New(Options{
		App: app, SessionName: "Original", Backend: backend,
		Messages: []Message{{Role: "user", Text: "hello"}},
		OnSessionRename: func(id, title string) error {
			mu.Lock()
			renamed = id + "=" + title
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Original")
	waitText(t, app, sim, "SUPERVISED")

	typeAndEnter(sim, "/mode bypass")
	waitForUI(t, app, "/mode sets bypass", func() bool {
		return backend.info.Mode == "bypass" && sh.modeText.Value == "BYPASS"
	})
	waitText(t, app, sim, "Permission mode: BYPASS")

	typeAndEnter(sim, "/mode")
	waitForUI(t, app, "/mode no args adds system usage row", func() bool {
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.Contains(last.Text, "Permission mode: BYPASS") &&
			strings.Contains(last.Text, "Usage: /mode")
	})

	typeAndEnter(sim, "/mode bogus")
	waitText(t, app, sim, "invalid mode")
	if got := uiEval(t, app, func() string { return backend.info.Mode }); got != "bypass" {
		t.Fatalf("invalid mode changed mode to %q", got)
	}

	typeAndEnter(sim, "/effort high")
	waitForUI(t, app, "/effort high applied", func() bool { return backend.effort == "high" })
	waitText(t, app, sim, "Reasoning effort: high")

	typeAndEnter(sim, "/effort")
	waitForUI(t, app, "/effort cycles high to auto", func() bool { return backend.effort == "" })
	waitText(t, app, sim, "Reasoning effort: auto (adaptive)")

	typeAndEnter(sim, "/effort bogus")
	waitText(t, app, sim, "Invalid or unsupported reasoning effort")
	if got := uiEval(t, app, func() string { return backend.effort }); got != "" {
		t.Fatalf("invalid effort changed effort to %q", got)
	}

	typeAndEnter(sim, "/rename My Slash Title")
	waitNoText(t, app, sim, "Rename session")
	waitForUI(t, app, "/rename applies title and callback", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return renamed == sh.activeSess+"=My Slash Title" && strings.Contains(sh.headerTitle.Value, "My Slash Title")
	})
	waitText(t, app, sim, "Renamed session to My Slash Title")

	typeAndEnter(sim, "/title")
	waitText(t, app, sim, "Current session title: My Slash Title")
	waitForUI(t, app, "/title adds system row", func() bool {
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.Contains(last.Text, "Current session title: My Slash Title")
	})

	if !uiEval(t, app, func() bool { return sh.sidebarShown }) {
		t.Fatal("sidebar should start visible")
	}
	typeAndEnter(sim, "/sidebar")
	waitForUI(t, app, "/sidebar hides sidebar", func() bool { return !sh.sidebarShown })
	typeAndEnter(sim, "/sidebar")
	waitForUI(t, app, "/sidebar shows sidebar again", func() bool { return sh.sidebarShown })

	// /clear is a fresh session (legacy semantics), not a view-only wipe.
	before := uiEval(t, app, func() int { return len(sh.sessions) })
	typeAndEnter(sim, "/clear")
	waitForUI(t, app, "/clear starts a fresh session", func() bool {
		return len(sh.entries) == 0 && len(sh.sessions) == before+1
	})
	waitText(t, app, sim, "Started New session")
}

func TestSlashCommandWhileRunningIsNotQueuedAsPrompt(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "busy", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "work")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	typeAndEnter(sim, "/mode bypass")
	waitForUI(t, app, "slash command executes while running", func() bool {
		return backend.info.Mode == "bypass" && len(sh.queued) == 0 && len(sh.entries) == 1
	})
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "" {
		t.Fatalf("composer not cleared after busy slash command: %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "running turn cancelled", func() bool { return !sh.running })
}

type allowBackend struct {
	*fakeBackend
	allowed []string
}

func (b *allowBackend) AllowToolAlways(name, input string) string {
	b.allowed = append(b.allowed, name)
	return name
}

func TestAllowSlashAddsAlwaysAllowOverride(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &allowBackend{fakeBackend: &fakeBackend{}}
	sh := New(Options{App: app, SessionName: "allow", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/allow bash")
	waitForUI(t, app, "allow override recorded", func() bool {
		return len(backend.allowed) == 1 && backend.allowed[0] == "bash" &&
			strings.Contains(strings.Join(entriesText(sh), "\n"), "Always allowing tool: bash")
	})
}

func TestInitSlashCallsProjectMemoryInitializer(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	called := false
	got := make(chan string, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		got <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "init", Backend: backend,
		OnInitProject: func() (string, error) {
			called = true
			return "Analyze this repository and write AGENTS.md", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/init")
	select {
	case prompt := <-got:
		if prompt != "Analyze this repository and write AGENTS.md" {
			t.Fatalf("agent prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("init prompt did not start an agent turn")
	}
	waitForUI(t, app, "init callback", func() bool {
		return called && strings.Contains(strings.Join(entriesText(sh), "\n"), "/init")
	})
}

func TestOpenInitPromptCreatesProjectMemory(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	got := make(chan string, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		got <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "init-prompt", Backend: backend,
		OnInitProject: func() (string, error) { return "Analyze the repo", nil },
	})
	sh.OpenInitPrompt("/tmp/ws/AGENTS.md")
	if sh.initPromptDLG == nil {
		t.Fatal("init prompt dialog was not opened")
	}
	stop := startRun(t, app)
	defer stop()
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	select {
	case prompt := <-got:
		if prompt != "Analyze the repo" {
			t.Fatalf("agent prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("init prompt create did not start an agent turn")
	}
}

// The [y] / [n] row labels are keys, not decoration: y creates the file, n
// skips (hint audit 2026-12-28).
func TestInitPromptYAndNKeys(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	got := make(chan string, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		got <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "init-keys", Backend: backend,
		OnInitProject: func() (string, error) { return "Analyze the repo", nil },
	})
	sh.OpenInitPrompt("/tmp/ws/AGENTS.md")
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Create AGENTS.md?")
	// n skips: no turn starts.
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app, "n closes the init prompt", func() bool { return sh.initPromptDLG == nil })
	select {
	case prompt := <-got:
		t.Fatalf("n must skip, but a turn started with %q", prompt)
	case <-time.After(300 * time.Millisecond):
	}
	// y creates.
	app.Post(func() { sh.OpenInitPrompt("/tmp/ws/AGENTS.md") })
	waitText(t, app, sim, "Create AGENTS.md?")
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	select {
	case prompt := <-got:
		if prompt != "Analyze the repo" {
			t.Fatalf("agent prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("y did not start the init turn")
	}
	waitForUI(t, app, "y closes the init prompt", func() bool { return sh.initPromptDLG == nil })
}

func TestBatchTwoSlashCommandsUseRuntimeHooks(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	traceExported := false
	sh := New(Options{
		App: app, SessionName: "batch2", Backend: &fakeBackend{},
		OnExportTrace: func(id string, otel bool) (string, error) {
			traceExported = true
			return "Exported trace to trace-test.json", nil
		},
		OnBugReport:     func() string { return "ggcode bug report\nVersion: test" },
		OnLanChatReport: func() string { return "LAN chat status\n\nPeers\nnone" },
		OnGuidance:      func(arg string) string { return "Guidance stats\nIterations: 2" },
		OnForecast:      func(arg string) string { return "Usage forecast\nProvider: test" },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/export-trace --otel")
	waitForUI(t, app, "trace exported", func() bool {
		return traceExported && strings.Contains(strings.Join(entriesText(sh), "\n"), "Exported trace")
	})
	typeAndEnter(sim, "/bug")
	waitForUI(t, app, "bug report", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "ggcode bug report")
	})
	typeAndEnter(sim, "/chat")
	waitForUI(t, app, "lanchat panel", func() bool { return sh.lanChatPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "lanchat closed", func() bool { return sh.lanChatPanel == nil })
	typeAndEnter(sim, "/guidance")
	waitForUI(t, app, "guidance", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "Guidance stats")
	})
	typeAndEnter(sim, "/forecast")
	waitForUI(t, app, "forecast", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "Usage forecast")
	})
}

func TestCommitSlashBuildsPromptAndSubmitsIt(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	promptCh := make(chan string, 1)
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		promptCh <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "commit", Backend: backend,
		OnCommitPrompt: func(amend bool, custom string) (string, error) {
			if !amend || custom != "fix: test" {
				return "", fmt.Errorf("bad args")
			}
			return "commit prompt with staged diff", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	_ = sh
	typeAndEnter(sim, "/commit --amend fix: test")
	select {
	case got := <-promptCh:
		if got != "commit prompt with staged diff" {
			t.Fatalf("prompt = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("commit prompt was not submitted")
	}
}

func TestNickSlashUsesHostIdentityLogic(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var inputs []string
	sh := New(Options{
		App: app, SessionName: "nick", Backend: &fakeBackend{},
		OnNickChange: func(input string) (string, error) {
			inputs = append(inputs, input)
			if input == "" {
				return "Current: alice_dev (role: dev, team: demo, agent: alice_dev_agent)", nil
			}
			return "Set: alice_dev (role: dev, team: team, agent: alice_dev_agent)", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/nick")
	waitForUI(t, app, "current identity hook", func() bool { return len(inputs) == 1 && inputs[0] == "" })
	waitText(t, app, sim, "Current: alice_dev")

	typeAndEnter(sim, "/nick alice@dev@team")
	waitForUI(t, app, "raw identity hook", func() bool { return len(inputs) == 2 && inputs[1] == "alice@dev@team" })
	waitText(t, app, sim, "Set: alice_dev")
	if !strings.Contains(strings.Join(entriesText(sh), "\n"), "Usage: /nick") {
		return
	}
	t.Fatal("empty /nick must report the current identity, not usage")
}

func TestBatchThreeSlashCommandsUseHooks(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{skills: []SkillInfo{{Name: "build-flow", Description: "build"}}}
	var language, style, nick string
	sh := New(Options{
		App: app, SessionName: "batch3", Backend: backend,
		OnLanguageChange: func(lang string) error { language = lang; return nil },
		OnStyleChange:    func(s string) error { style = s; return nil },
		OnNickChange:     func(n string) (string, error) { nick = n; return "Set: " + n, nil },
		OnReflect:        func() (string, error) { return "reflection text", nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/lang zh")
	waitForUI(t, app, "language hook", func() bool { return language == "zh" })
	typeAndEnter(sim, "/style concise")
	waitForUI(t, app, "style hook", func() bool { return style == "concise" })
	typeAndEnter(sim, "/nick alice")
	waitForUI(t, app, "nick hook", func() bool { return nick == "alice" })
	typeAndEnter(sim, "/reflect")
	waitForUI(t, app, "reflect hook", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "reflection text")
	})
	typeAndEnter(sim, "/skill build-flow")
	waitForUI(t, app, "skill prompt inserted", func() bool {
		return strings.Contains(sh.composer.Value(), `Use the "build-flow" skill:`)
	})
	uiEval(t, app, func() bool { sh.composer.SetValue(""); return true })
	typeAndEnter(sim, "/image /tmp/x.png")
	waitForUI(t, app, "image read error", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "Reading image failed")
	})
}

func TestBatchThreeReviewAndContinueTaskSubmitPrompts(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	prompts := make(chan string, 4)
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		prompts <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "batch3-submit", Backend: backend,
		OnReviewPrompt: func() (string, error) { return "review prompt", nil },
		TaskProvider: func() []TaskInfo {
			return []TaskInfo{{ID: "t1", Subject: "port panels", Description: "finish them", Status: "in_progress"}}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/review")
	select {
	case got := <-prompts:
		if got != "review prompt" {
			t.Fatalf("review prompt = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("review prompt not submitted")
	}
	waitForUI(t, app, "review finished", func() bool { return !sh.Running() })

	typeAndEnter(sim, "/continue-task")
	select {
	case got := <-prompts:
		if !strings.Contains(got, "port panels") {
			t.Fatalf("continue prompt = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("continue prompt not submitted")
	}
}

func TestBatchFourSlashCommandsAndPanels(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	shareStarted := false
	notifyArg, tmuxArg := "", ""
	streamAction := ""
	var cbMu sync.Mutex
	sh := New(Options{
		App: app, SessionName: "batch4", Backend: &fakeBackend{},
		OnShareStart: func() (ShareInvite, error) {
			cbMu.Lock()
			shareStarted = true
			cbMu.Unlock()
			return ShareInvite{URL: "https://share.example"}, nil
		},
		OnNotifyChange: func(arg string) (string, error) {
			cbMu.Lock()
			notifyArg = arg
			cbMu.Unlock()
			return "notifications updated", nil
		},
		OnTmuxCommand: func(arg string) (string, error) { cbMu.Lock(); tmuxArg = arg; cbMu.Unlock(); return "tmux status", nil },
		OnImpersonateReport: func() string {
			return "## Current identity\n\nProvider: test\nModel: demo"
		},
		OnStreamReport: func() string { return "## Live stream\n\nStatus: stopped" },
		OnStreamAction: func(action string) error { cbMu.Lock(); streamAction = action; cbMu.Unlock(); return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/share")
	waitForUI(t, app, "share started", func() bool {
		cbMu.Lock()
		ok := shareStarted
		cbMu.Unlock()
		return ok && strings.Contains(strings.Join(entriesText(sh), "\n"), "Share URL: https://share.example")
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "share QR closed", func() bool { return sh.qrDlg == nil })
	typeAndEnter(sim, "/notify mode all")
	waitForUI(t, app, "notify hook", func() bool {
		cbMu.Lock()
		defer cbMu.Unlock()
		return notifyArg == "mode all"
	})
	typeAndEnter(sim, "/tmux status")
	waitForUI(t, app, "tmux hook", func() bool {
		cbMu.Lock()
		defer cbMu.Unlock()
		return tmuxArg == "status"
	})
	typeAndEnter(sim, "/impersonate")
	waitForUI(t, app, "impersonate panel", func() bool { return sh.impersonatePanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "impersonate closed", func() bool { return sh.impersonatePanel == nil })
	typeAndEnter(sim, "/stream")
	waitForUI(t, app, "stream panel", func() bool { return sh.streamPanel != nil })
	clickText(t, sim, app, "Start")
	waitForUI(t, app, "stream start action", func() bool {
		cbMu.Lock()
		defer cbMu.Unlock()
		return streamAction == "start"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "stream closed", func() bool { return sh.streamPanel == nil })
}

func TestUpdateReviewPanelCancelAndConfirm(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var applied atomic.Bool
	sh := New(Options{
		App: app, SessionName: "update-review", Backend: &fakeBackend{},
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true, Notes: "bug fixes"}, nil
		},
		OnUpdateApply: func() (string, error) { applied.Store(true); return "updated", nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })
	clickText(t, sim, app, "Cancel")
	waitForUI(t, app, "update cancelled", func() bool { return sh.updatePanel == nil && !applied.Load() })
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update panel reopened", func() bool { return sh.updatePanel != nil })
	clickText(t, sim, app, "Confirm")
	waitForUI(t, app, "update applied", func() bool { return applied.Load() && sh.updatePanel == nil })
}

func TestOnboardingFlowOpensAndFinishes(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "onboard", Backend: &fakeBackend{}, OnboardingRequired: true, ThemeName: "dark"})
	startRun(t, app)
	waitForUI(t, app, "onboarding open", func() bool { return sh.onboardPanel != nil })
	clickText(t, sim, app, "Finish")
	waitForUI(t, app, "onboarding finished", func() bool { return sh.onboardPanel == nil })
}

func TestLanguageSwitchUpdatesCoreChromeLive(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "lang", Backend: &fakeBackend{}, Language: "zh",
		OnLanguageChange: func(string) error { return nil },
	})
	if !strings.Contains(sh.composer.Placeholder, "输入") {
		t.Fatalf("zh composer placeholder = %q", sh.composer.Placeholder)
	}
	sh.SetLanguage("en")
	if sh.composer.Placeholder != composerIdlePlaceholder {
		t.Fatalf("english placeholder = %q, language=%s", sh.composer.Placeholder, sh.language)
	}
}

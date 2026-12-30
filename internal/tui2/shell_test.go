package tui2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func newSim(t *testing.T, w, h int) tcell.SimulationScreen {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(w, h)
	t.Cleanup(sim.Fini)
	return sim
}

func screenText(sim tcell.SimulationScreen) string {
	w, h := sim.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, _, _, width := sim.GetContent(x, y)
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
			if width > 1 {
				// A wide glyph covers the next cell too; the terminal never
				// shows what the cell buffer still holds there (it can be a
				// stale rune from a longer text drawn before).
				for i := 1; i < width && x+1 < w; i++ {
					b.WriteByte(' ')
					x++
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type fakeBackend struct {
	mu      sync.Mutex
	info    SessionInfo
	effort  string
	allow   []string
	runFn   func(context.Context, string, TurnRequest) error
	runErr  error
	regenFn func() (string, error)

	skills        []SkillInfo
	skillsCalls   int
	tools         []ToolInfo
	contextDocs   ContextDocs
	checkpoints   []CheckpointInfo
	checkpointOps []string
	hooks         []HookInfo
	goal          string

	// floor models a backend on the policy's dangerous floor (ApprovalFloor).
	floor func(toolName, input string) bool

	compactBefore int
	compactAfter  int
	compactErr    error
	compactBlock  <-chan struct{}
	compactBegun  chan struct{}

	// agentCtx serves AgentContext (full-screen agent view); agentCtxErr
	// models a runtime without an event ring. Calls are counted so tests can
	// assert the view's refresh throttling.
	agentCtx     map[string]*AgentContextSnapshot
	agentCtxErr  error
	agentCtxCall int
}

// RegenerateLast makes the fake a Regenerator: the prompt the test wants the
// backend to hand back for /regen ("" = nothing to regenerate).
func (f *fakeBackend) RegenerateLast() (string, error) {
	if f.regenFn == nil {
		return "", nil
	}
	return f.regenFn()
}

func (f *fakeBackend) Info() SessionInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info
}

func (f *fakeBackend) RunTurn(ctx context.Context, prompt string, req TurnRequest) error {
	f.mu.Lock()
	fn := f.runFn
	err := f.runErr
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, prompt, req)
	}
	return err
}

func (f *fakeBackend) Skills() []SkillInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.skillsCalls++
	return append([]SkillInfo(nil), f.skills...)
}

func (f *fakeBackend) Tools() []ToolInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ToolInfo(nil), f.tools...)
}

func (f *fakeBackend) ContextDocs() ContextDocs {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contextDocs
}

func (f *fakeBackend) SetAutopilotGoal(goal string) {
	f.mu.Lock()
	f.goal = goal
	f.mu.Unlock()
}

func (f *fakeBackend) AutopilotGoal() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.goal
}

func (f *fakeBackend) ClearAutopilotGoal() {
	f.mu.Lock()
	f.goal = ""
	f.mu.Unlock()
}

func (f *fakeBackend) HookInfos() []HookInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]HookInfo(nil), f.hooks...)
}

func (f *fakeBackend) Checkpoints() []CheckpointInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]CheckpointInfo(nil), f.checkpoints...)
}

func (f *fakeBackend) UndoLastCheckpoint() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.checkpoints) == 0 {
		return "", errors.New("nothing to undo")
	}
	cp := f.checkpoints[0]
	f.checkpoints = f.checkpoints[1:]
	f.checkpointOps = append(f.checkpointOps, "undo:"+cp.ID)
	return cp.Path, nil
}

func (f *fakeBackend) UndoCheckpointRun() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.checkpoints) == 0 {
		return nil, errors.New("nothing to undo")
	}
	var paths []string
	for _, cp := range f.checkpoints {
		paths = append(paths, cp.Path)
	}
	f.checkpoints = nil
	f.checkpointOps = append(f.checkpointOps, "undo-run")
	return paths, nil
}

func (f *fakeBackend) RevertCheckpoint(id string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := -1
	for i, cp := range f.checkpoints {
		if cp.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, errors.New("not found")
	}
	cp := f.checkpoints[idx]
	f.checkpoints = f.checkpoints[idx+1:]
	f.checkpointOps = append(f.checkpointOps, "revert:"+id)
	return []string{cp.Path}, nil
}

func (f *fakeBackend) RedoCheckpoint() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkpointOps = append(f.checkpointOps, "redo")
	return "/tmp/redo.go", nil
}

func (f *fakeBackend) CompactContext(ctx context.Context) (int, int, error) {
	f.mu.Lock()
	begun := f.compactBegun
	block := f.compactBlock
	before, after, err := f.compactBefore, f.compactAfter, f.compactErr
	f.mu.Unlock()
	if begun != nil {
		select {
		case begun <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return 0, 0, ctx.Err()
		}
	}
	return before, after, err
}

func (f *fakeBackend) AllowToolAlways(toolName, input string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allow = append(f.allow, toolName)
	return toolName
}

// BlocksAlwaysApprove makes fakeBackend an ApprovalFloor backend.
func (f *fakeBackend) BlocksAlwaysApprove(toolName, input string) bool {
	if f.floor == nil {
		return false
	}
	return f.floor(toolName, input)
}

func (f *fakeBackend) AgentContext(ctx context.Context, agentID string) (*AgentContextSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agentCtxCall++
	if f.agentCtxErr != nil {
		return nil, f.agentCtxErr
	}
	snap := f.agentCtx[agentID]
	if snap == nil {
		return nil, fmt.Errorf("unknown worker %q", agentID)
	}
	copySnap := *snap
	copySnap.Events = append([]AgentContextEvent(nil), snap.Events...)
	return &copySnap, nil
}

func (f *fakeBackend) setAgentContext(id string, events ...AgentContextEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.agentCtx == nil {
		f.agentCtx = map[string]*AgentContextSnapshot{}
	}
	f.agentCtx[id] = &AgentContextSnapshot{AgentID: id, Kind: "subagent", Status: "running", Events: events}
}

func (f *fakeBackend) CyclePermissionMode() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.EqualFold(f.info.Mode, "bypass") {
		f.info.Mode = "supervised"
	} else {
		f.info.Mode = "bypass"
	}
	return f.info.Mode, nil
}

func (f *fakeBackend) CycleReasoningEffort() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := "low"
	switch f.effort {
	case "":
		next = "low"
	case "low":
		next = "medium"
	case "medium":
		next = "high"
	case "high":
		next = ""
	}
	f.effort = next
	return next, true
}

func (f *fakeBackend) SetPermissionMode(mode string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := strings.ToLower(strings.TrimSpace(mode))
	switch want {
	case "auto":
		want = "supervised"
	case "autopilot":
		want = "bypass"
	case "supervised", "bypass":
	default:
		return "", fmt.Errorf("invalid mode %q (valid: supervised | bypass)", mode)
	}
	f.info.Mode = want
	return want, nil
}

func (f *fakeBackend) SetReasoningEffort(effort string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := strings.ToLower(strings.TrimSpace(effort))
	switch want {
	case "auto", "adaptive", "default":
		want = ""
	case "", "minimal", "low", "medium", "high":
	default:
		return "", false
	}
	f.effort = want
	return want, true
}

func (f *fakeBackend) allowedTools() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.allow...)
}

func startRun(t *testing.T, app *opentui.App) func() {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app.Run failed before ready: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app.Run not ready in time")
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			app.Quit()
			select {
			case err := <-errCh:
				if err != nil {
					t.Errorf("app.Run returned error: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Errorf("app.Run did not exit after Quit")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func uiEval[T any](t *testing.T, app *opentui.App, fn func() T) T {
	t.Helper()
	ch := make(chan T, 1)
	app.Post(func() { ch <- fn() })
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("ui callback timed out")
		var zero T
		return zero
	}
}

func uiText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen) string {
	t.Helper()
	return uiEval(t, app, func() string { return screenText(sim) })
}

func waitForUI(t *testing.T, app *opentui.App, desc string, cond func() bool) {
	t.Helper()
	// The race detector makes decode-heavy paths (thumbnails, images) several
	// times slower; the perf-shaped tests still fit in the wider deadline.
	deadline := time.Now().Add(3 * time.Second)
	if raceEnabled {
		deadline = time.Now().Add(12 * time.Second)
	}
	for time.Now().Before(deadline) {
		if uiEval(t, app, cond) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func waitText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last = uiText(t, app, sim)
		if strings.Contains(last, want) {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; screen:\n%s", want, last)
	return last
}

func waitNoText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, unwanted string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last = uiText(t, app, sim)
		if !strings.Contains(last, unwanted) {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q to disappear; screen:\n%s", unwanted, last)
	return last
}

func rowContaining(text, want string) int {
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, want) {
			return i
		}
	}
	return -1
}

func clickCell(t *testing.T, sim tcell.SimulationScreen, x, y int) {
	t.Helper()
	sim.InjectMouse(x, y, tcell.Button1, 0)
	sim.InjectMouse(x, y, tcell.ButtonNone, 0)
}

// settledRowContaining waits until the screen stops changing (two identical
// captures in a row) and returns the row holding want. Tool previews and
// markdown bodies are measured asynchronously, so the first frame that shows a
// header may not be the frame a click lands on; clicking from that frame
// misses the row when another test has warmed the measure cache first.
func settledRowContaining(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, want string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var prev string
	for time.Now().Before(deadline) {
		cur := uiText(t, app, sim)
		if cur == prev {
			if row := rowContaining(cur, want); row >= 0 {
				return row
			}
		}
		prev = cur
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("screen never settled on a row containing %q; screen:\n%s", want, prev)
	return -1
}

func typeAndEnter(sim tcell.SimulationScreen, text string) {
	sim.InjectKeyBytes([]byte(text))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
}

func TestShellRendersLayoutWelcomeAndMeter(t *testing.T) {
	sim := newSim(t, 120, 30) // wide enough for the status bar's resident segments plus a long activity
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{
		Vendor:        "test",
		Model:         "demo-model",
		Mode:          "supervised",
		SessionID:     "sess-1",
		ContextUsed:   30000,
		ContextWindow: 128000,
	}}
	sh := New(Options{
		App:             app,
		SessionName:     "demo",
		Backend:         backend,
		ActiveSessionID: "sess-1",
		Sessions: []SessionSummary{
			{ID: "sess-1", Title: "demo", Detail: "demo-model", UpdatedAt: time.Now()},
			{ID: "sess-2", Title: "other", Detail: "opentui", UpdatedAt: time.Now()},
		},
	})
	app.RenderFrame()
	text := screenText(sim)
	for _, want := range []string{
		// The welcome block is the wordmark, its tagline and a few hints.
		"AI CODING CLI TOOL", "SESSIONS", "demo", "other", "demo-model",
		"Ask a question", "Ctrl+P", "Message or /command\u2026", "Ready",
		"SUPERVISED", "ctx", "23%", "30k/128k",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("rendered shell missing %q:\n%s", want, text)
		}
	}
	if app.Focused() != sh.composer.Node {
		t.Fatalf("focused = %v want composer", app.Focused())
	}
	if b := sh.composer.Node.Bounds; b.W <= 0 || b.H <= 0 {
		t.Fatalf("composer bounds %+v", b)
	}
	if b := sh.meter.Node.Bounds; b.W != 36 || b.H != 1 {
		t.Fatalf("meter bounds %+v want width 36", b)
	}
	if sh.list.Node.Visible {
		t.Fatal("list visible with no entries")
	}
}

func TestShellLocalEchoWithoutBridge(t *testing.T) {
	sim := newSim(t, 70, 14)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "local"})
	sh.Submit("echo me")
	if len(sh.entries) != 1 || sh.entries[0].Kind != EntryUser || sh.entries[0].Text != "echo me" {
		t.Fatalf("entries = %#v", sh.entries)
	}
	app.RenderFrame()
	text := screenText(sim)
	if !strings.Contains(text, "\u276f") || !strings.Contains(text, "echo me") {
		t.Fatalf("local echo row not rendered:\n%s", text)
	}
	if strings.Contains(text, "YOU") {
		t.Fatalf("user row should use a marker instead of YOU:\n%s", text)
	}
	if sh.list.Node.Visible != true {
		t.Fatal("list should be visible after local echo")
	}
	if sh.welcomeWrap.Visible {
		t.Fatal("welcome should hide once transcript has entries")
	}
}

func TestShellStreamsToolApprovalAndCancels(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	approvals := make(chan permission.Decision, 2)
	backend := &fakeBackend{info: SessionInfo{
		Model: "demo-model", Mode: "supervised",
		ContextUsed: 1024, ContextWindow: 4096,
	}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		switch prompt {
		case "hello shell":
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventReasoning, Text: "checking the workspace first"})
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Let me inspect **README**.\n\n"})
			req.OnEvent(provider.StreamEvent{
				Type: provider.StreamEventToolCallDone,
				Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"ls -la"}`)},
			})
			d := req.OnApproval(ctx, "bash", `{"command":"ls -la"}`)
			approvals <- d
			if d == permission.Allow {
				req.OnEvent(provider.StreamEvent{
					Type:   provider.StreamEventToolResult,
					Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
					Result: "README.md\nmain.go",
				})
			} else {
				req.OnEvent(provider.StreamEvent{
					Type:   provider.StreamEventToolResult,
					Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
					Result: "denied by user", IsError: true,
				})
			}
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "All done."})
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
			return nil
		case "block me":
			<-ctx.Done()
			return ctx.Err()
		default:
			return nil
		}
	}
	sh := New(Options{App: app, SessionName: "demo", Backend: backend})
	_ = sh
	startRun(t, app)

	typeAndEnter(sim, "hello shell")
	text := waitText(t, app, sim, "Permission required")
	for _, want := range []string{"Allow bash to run?", "Review the arguments"} {
		if !strings.Contains(text, want) {
			t.Fatalf("during approval missing %q:\n%s", want, text)
		}
	}
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	if got := <-approvals; got != permission.Allow {
		t.Fatalf("approval decision = %v want allow", got)
	}
	text = waitText(t, app, sim, "All done.")
	if !strings.Contains(text, "ls -la") {
		t.Fatalf("tool did not finish:\n%s", text)
	}
	if strings.Contains(text, "TOOL") {
		t.Fatalf("tool row should use a dot marker instead of TOOL:\n%s", text)
	}
	if !strings.Contains(text, "Let me inspect") {
		t.Fatalf("assistant markdown missing:\n%s", text)
	}
	waitForUI(t, app, "turn finished", func() bool { return !sh.Running() })

	// Click the tool row to expand args + result.
	y := rowContaining(text, "ls -la")
	if y < 0 {
		t.Fatalf("tool row not found:\n%s", text)
	}
	clickCell(t, sim, 40, y)
	text = waitText(t, app, sim, "README.md")
	if !strings.Contains(text, "ls -la") {
		t.Fatalf("expanded tool args missing:\n%s", text)
	}

	// Click the thinking row (its header reads "Thinking <duration>") to
	// expand reasoning.
	y = rowContaining(text, "Thinking")
	if y < 0 {
		t.Fatalf("thinking row not found:\n%s", text)
	}
	clickCell(t, sim, 40, y)
	waitText(t, app, sim, "checking the workspace first")

	// Second turn: cancel with Esc from the composer.
	waitForUI(t, app, "composer focus after turn", func() bool {
		return app.Focused() == sh.composer.Node
	})
	typeAndEnter(sim, "block me")
	waitForUI(t, app, "second turn running", func() bool { return sh.Running() })
	// Esc is a two-step cancel while a run is active.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	text = waitText(t, app, sim, "Cancelled")
	if !strings.Contains(text, "block me") {
		t.Fatalf("cancelled turn transcript missing prompt:\n%s", text)
	}
	waitForUI(t, app, "cancelled turn finished", func() bool { return !sh.Running() })

	// Third turn: Ctrl+C also cancels the running turn without quitting.
	before := uiEval(t, app, func() int { return len(sh.entries) })
	waitForUI(t, app, "composer focus after cancel", func() bool {
		return app.Focused() == sh.composer.Node
	})
	typeAndEnter(sim, "block me")
	waitForUI(t, app, "third turn running", func() bool { return sh.Running() })
	// Ctrl+C is a two-step cancel while a run is active: the first press
	// only arms the confirmation, the second cancels the turn.
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	waitForUI(t, app, "first ctrl+c keeps run active", func() bool { return sh.Running() })
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitForUI(t, app, "third turn cancelled", func() bool {
		if sh.Running() || len(sh.entries) <= before {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.HasPrefix(last.Text, "Canceled at ")
	})
}

func TestShellPaletteSessionsSidebarAndResize(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	selected := make(chan string, 4)
	backend := &fakeBackend{info: SessionInfo{
		Model: "demo-model", Mode: "auto", ContextUsed: 2048, ContextWindow: 8192,
	}}
	sh := New(Options{
		App:             app,
		SessionName:     "demo",
		Backend:         backend,
		ActiveSessionID: "sess-1",
		Messages:        []Message{{Role: "system", Text: "Welcome message"}},
		Sessions: []SessionSummary{
			{ID: "sess-1", Title: "demo", Detail: "demo-model", UpdatedAt: time.Now()},
			{ID: "sess-2", Title: "other", Detail: "opentui", UpdatedAt: time.Now()},
		},
		OnSessionSelect: func(id string) error { selected <- id; return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Welcome message")

	// Keyboard palette: arrow navigation selects the second command (Clear
	// transcript) and Enter runs it.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	text := waitText(t, app, sim, "Commands")
	if !strings.Contains(text, "Filter commands") {
		t.Fatalf("palette filter missing:\n%s", text)
	}
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "Ask a question")
	if strings.Contains(text, "Welcome message") {
		t.Fatalf("transcript not cleared:\n%s", text)
	}
	waitForUI(t, app, "transcript cleared", func() bool { return len(sh.entries) == 0 })

	// Palette filtering narrows to a command; Enter runs it (Toggle sidebar).
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKeyBytes([]byte("toggle sidebar"))
	waitText(t, app, sim, "Toggle sidebar")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "SESSIONS")
	sim.InjectKey(tcell.KeyCtrlB, 0, 0)
	waitText(t, app, sim, "SESSIONS")

	// Mouse click the second sidebar session row.
	clickText(t, sim, app, "other")
	select {
	case got := <-selected:
		if got != "sess-2" {
			t.Fatalf("selected session = %q want sess-2", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sidebar click did not invoke OnSessionSelect")
	}
	waitForUI(t, app, "header updated to other", func() bool {
		return strings.Contains(sh.headerTitle.Value, "other")
	})

	// Resize keeps layout valid and the shell rendered.
	beforeW := uiEval(t, app, func() int { return sh.welcomeWrap.Bounds.W })
	sim.SetSize(78, 22)
	waitForUI(t, app, "app resized", func() bool {
		return app.Root().Bounds.W == 78 && sh.composer.Node.Bounds.W > 0
	})
	afterW := uiEval(t, app, func() int { return sh.welcomeWrap.Bounds.W })
	if afterW >= beforeW {
		t.Fatalf("list width did not shrink on resize: before=%d after=%d", beforeW, afterW)
	}
	text = uiText(t, app, sim)
	for _, want := range []string{"AI CODING CLI TOOL", "Transcript cleared", "ctx"} {
		if !strings.Contains(text, want) {
			t.Fatalf("after resize missing %q:\n%s", want, text)
		}
	}

	// Ctrl+N creates a local session.
	sim.InjectKey(tcell.KeyCtrlN, 0, 0)
	waitText(t, app, sim, "New session 1")
	waitForUI(t, app, "new session active", func() bool {
		return strings.Contains(sh.headerTitle.Value, "New session 1")
	})

	// Keyboard session switch through the command palette.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKeyBytes([]byte("Switch session: demo"))
	waitText(t, app, sim, "Switch session: demo")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	select {
	case got := <-selected:
		if got != "sess-1" {
			t.Fatalf("palette session switch = %q want sess-1", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("palette session switch did not invoke OnSessionSelect")
	}
	waitForUI(t, app, "header switched back to demo", func() bool {
		return strings.Contains(sh.headerTitle.Value, "demo")
	})
}

func TestShellApprovalDenyAndAlwaysAllow(t *testing.T) {
	sim := newSim(t, 96, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 4)
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		d := req.OnApproval(ctx, "write_file", `{"path":"secret.txt","content":"x"}`)
		decisions <- d
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "approval=" + d.String()})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "demo", Backend: backend})
	startRun(t, app)

	typeAndEnter(sim, "first")
	text := waitText(t, app, sim, "Permission required")
	if !strings.Contains(text, "Allow write_file to run?") {
		t.Fatalf("approval dialog body missing:\n%s", text)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case got := <-decisions:
		if got != permission.Deny {
			t.Fatalf("Esc decision = %v want deny", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Esc did not resolve approval")
	}
	waitText(t, app, sim, "approval=deny")
	waitForUI(t, app, "first turn done", func() bool { return !sh.Running() })
	waitForUI(t, app, "approval cleared", func() bool { return sh.approval == nil })
	waitForUI(t, app, "composer focused after denial", func() bool {
		return app.Focused() == sh.composer.Node
	})

	typeAndEnter(sim, "second")
	waitText(t, app, sim, "Permission required")
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	select {
	case got := <-decisions:
		if got != permission.Allow {
			t.Fatalf("'a' decision = %v want allow", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("'a' did not resolve approval")
	}
	waitText(t, app, sim, "approval=allow")
	waitForUI(t, app, "always allowed recorded", func() bool {
		got := backend.allowedTools()
		return len(got) == 1 && got[0] == "write_file"
	})
	waitForUI(t, app, "second turn done", func() bool { return !sh.Running() })
	waitForUI(t, app, "composer focused after allow", func() bool {
		return app.Focused() == sh.composer.Node
	})

	// Mouse click the Allow button in the approval footer.
	typeAndEnter(sim, "third")
	text = waitText(t, app, sim, "Permission required")
	y := rowContaining(text, "Always allow [a]")
	if y < 0 {
		t.Fatalf("approval footer not found:\n%s", text)
	}
	line := strings.Split(text, "\n")[y]
	x := strings.Index(line, "Always allow")
	if x < 0 {
		t.Fatalf("Allow button not found on row %q", line)
	}
	clickCell(t, sim, x+2, y)
	select {
	case got := <-decisions:
		if got != permission.Allow {
			t.Fatalf("Allow click decision = %v want allow", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Allow click did not resolve approval")
	}
	waitText(t, app, sim, "approval=allow")
	waitForUI(t, app, "third turn done", func() bool { return !sh.Running() })
}

func TestShellKeyboardPageScroll(t *testing.T) {
	sim := newSim(t, 100, 20)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	msgs := make([]Message, 0, 30)
	for i := 0; i < 30; i++ {
		msgs = append(msgs, Message{Role: "user", Text: strings.Repeat("row content ", 8)})
	}
	sh := New(Options{
		App:         app,
		SessionName: "scroll",
		Backend:     &fakeBackend{},
		Messages:    msgs,
	})
	done := make(chan error, 1)
	go func() { done <- app.Run() }()
	t.Cleanup(func() {
		app.Quit()
		<-done
	})
	<-app.Ready()
	waitText(t, app, sim, "row content")
	waitForUI(t, app, "list scrolled to bottom initially", func() bool {
		return sh.list.MaxOffset() > 0 && sh.list.Offset() == sh.list.MaxOffset()
	})
	bottom := uiEval(t, app, func() int { return sh.list.Offset() })
	sim.InjectKey(tcell.KeyPgUp, 0, 0)
	waitForUI(t, app, "pgup scrolls up", func() bool {
		off := sh.list.Offset()
		return off < bottom && off >= 0
	})
	up := uiEval(t, app, func() int { return sh.list.Offset() })
	sim.InjectKey(tcell.KeyPgDn, 0, 0)
	waitForUI(t, app, "pgdn scrolls down", func() bool {
		return sh.list.Offset() > up
	})
}

func TestShellCyclePermissionModeShiftTabAndPalette(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "auto"}}
	sh := New(Options{App: app, SessionName: "demo", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "AUTO")

	sim.InjectKey(tcell.KeyBacktab, 0, 0)
	waitForUI(t, app, "shift+tab switches to bypass", func() bool {
		return backend.Info().Mode == "bypass" && sh.modeText.Value == "BYPASS"
	})
	waitText(t, app, sim, "Permission mode: BYPASS")
	if strings.Contains(waitText(t, app, sim, "BYPASS"), "SUPERVISED") {
		t.Fatalf("mode text still shows old mode:\n%s", uiText(t, app, sim))
	}

	// The palette exposes the same command and switches back.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKeyBytes([]byte("cycle permission"))
	waitText(t, app, sim, "Cycle permission mode")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "palette cycles back to supervised", func() bool {
		return backend.Info().Mode == "supervised" && sh.modeText.Value == "SUPERVISED"
	})
}

func TestShellQueuesFollowUpWhileRunning(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	backend := &fakeBackend{}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		if prompt == "first" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	sh := New(Options{App: app, SessionName: "queue", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })

	typeAndEnter(sim, "second")
	waitForUI(t, app, "second prompt queued", func() bool { return len(sh.queued) == 1 })
	text := waitText(t, app, sim, "queued · sends after this LLM turn")
	if !strings.Contains(text, "second") || !strings.Contains(text, "1 queued") {
		t.Fatalf("queued prompt not surfaced in UI:\n%s", text)
	}
	// The composer is cleared and ready for further follow-ups.
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "" {
		t.Fatalf("composer not cleared after queueing: %q", got)
	}
	typeAndEnter(sim, "third")
	waitForUI(t, app, "third prompt queued", func() bool { return len(sh.queued) == 2 })
	text = waitText(t, app, sim, "2 queued")
	if !strings.Contains(text, "third") {
		t.Fatalf("third queued prompt not surfaced:\n%s", text)
	}

	close(release)
	waitForUI(t, app, "queued prompts auto-started in FIFO order", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 3 && prompts[1] == "second" && prompts[2] == "third" &&
			!sh.running && len(sh.queued) == 0
	})
	text = uiText(t, app, sim)
	if strings.Contains(text, "queued · sends after this LLM turn") {
		t.Fatalf("queued label persisted after promotion:\n%s", text)
	}
	waitForUI(t, app, "queued entries promoted", func() bool {
		if len(sh.entries) < 3 || sh.entries[1].Queued || sh.entries[1].Cancelled ||
			sh.entries[2].Queued || sh.entries[2].Cancelled {
			return false
		}
		stamps := 0
		for _, e := range sh.entries {
			if e.Kind == EntrySystem && strings.HasPrefix(e.Text, "Finished at ") {
				stamps++
			}
		}
		return stamps == 3
	})
}

func TestShellUIIgnoresCallbacksAfterClose(t *testing.T) {
	app := opentui.New(opentui.Options{})
	sh := New(Options{App: app, SessionName: "closed-shell"})
	close(sh.closed)
	called := false
	sh.ui(func() { called = true })
	if called {
		t.Fatal("ui callback ran after the shell was closed")
	}
}

func TestShellCancelRunDropsQueuedFollowUps(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "queue", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second prompt queued", func() bool { return len(sh.queued) == 1 })
	waitText(t, app, sim, "1 queued")

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cancel finishes and queued entry is marked cancelled", func() bool {
		return !sh.running && len(sh.queued) == 0 && len(sh.entries) >= 2 &&
			sh.entries[1].Cancelled && !sh.entries[1].Queued
	})
	waitText(t, app, sim, "cancelled")
	text := waitText(t, app, sim, "Cancelled")
	if strings.Contains(text, "queued · sends after this LLM turn") || strings.Contains(text, "YOU") {
		t.Fatalf("cancelled queued label still visible:\n%s", text)
	}
	mu.Lock()
	got := append([]string(nil), prompts...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "first" {
		t.Fatalf("queued prompt started after cancel: %v", got)
	}
}

package tui2

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// lspFixture is the fake engine behind the /lsp panel: the rows it reports,
// every provider call (workspace and refresh flag) and every install it was
// asked to run. block, when set, holds an install open so the test can look
// at the in-flight row.
type lspFixture struct {
	mu         sync.Mutex
	rows       []LSPServerInfo
	calls      []bool
	workspaces []string
	installs   []string
	block      chan struct{}
	out        string
	err        error
}

func (f *lspFixture) provider(workspace string, refresh bool) []LSPServerInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, refresh)
	f.workspaces = append(f.workspaces, workspace)
	return append([]LSPServerInfo(nil), f.rows...)
}

func (f *lspFixture) install(workspace, languageID, optionID string) (string, error) {
	f.mu.Lock()
	f.installs = append(f.installs, strings.Join([]string{workspace, languageID, optionID}, "\x00"))
	block, out, err := f.block, f.out, f.err
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return out, err
}

func (f *lspFixture) setRows(rows ...LSPServerInfo) {
	f.mu.Lock()
	f.rows = rows
	f.mu.Unlock()
}

func (f *lspFixture) providerCalls() ([]bool, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.calls...), append([]string(nil), f.workspaces...)
}

func (f *lspFixture) installCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.installs...)
}

// lspTestRows covers every state the panel renders: a ready server with a live
// process, one still connecting, two not installed (one install command vs a
// chooser), one unavailable on the platform and a failed configured override.
func lspTestRows() []LSPServerInfo {
	return []LSPServerInfo{
		{ID: "go", DisplayName: "Go", State: LSPReady, Binary: "/usr/local/bin/gopls", PID: 4242, Evidence: []string{"go.mod", ".go"}},
		{ID: "typescript", DisplayName: "TypeScript / JavaScript", State: LSPConnecting, Binary: "typescript-language-server", PID: 7, Evidence: []string{"package.json"}},
		{ID: "python", DisplayName: "Python", State: LSPNotInstalled, Binary: "pyright-langserver", Evidence: []string{".py"},
			InstallOptions: []LSPInstallOption{{ID: "pyright-user", Label: "pyright-langserver (user)", Command: "python3 -m pip install --user pyright", Recommended: true, Scope: "user"}}},
		{ID: "csharp", DisplayName: "C#", State: LSPNotInstalled, Binary: "csharp-ls", Evidence: []string{".cs"},
			InstallOptions: []LSPInstallOption{
				{ID: "csharp-ls-user", Label: "csharp-ls (user)", Command: "dotnet tool install -g csharp-ls", Recommended: true, Scope: "user"},
				{ID: "csharp-ls-project", Label: "csharp-ls (project)", Command: "dotnet new tool-manifest && dotnet tool install csharp-ls", Scope: "project"},
			}},
		{ID: "clang", DisplayName: "C / C++ / Objective-C", State: LSPUnavailable, Binary: "clangd",
			InstallHint: "Automatic clangd installation is not configured for this OS yet. Install clangd manually and ensure it is on PATH."},
		{ID: "rust", DisplayName: "Rust", State: LSPFailed, Binary: "/opt/rust-analyzer", Override: true, Evidence: []string{"Cargo.toml"}},
	}
}

func newLSPTestShell(t *testing.T, fx *lspFixture, lang string) (*Shell, *opentui.App, tcell.SimulationScreen) {
	t.Helper()
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: "/ws/lsp-demo", SessionID: "lsp-test"}}
	sh := New(Options{
		App: app, SessionName: "lsp", Backend: backend, ActiveSessionID: "lsp-test", Language: lang,
		LSPProvider: fx.provider, OnLSPInstall: fx.install,
	})
	stop := startRun(t, app)
	t.Cleanup(stop)
	return sh, app, sim
}

// openLSPForTest reaches the panel the way a user does - /lsp in the composer
// - and waits for the first probe to land.
func openLSPForTest(t *testing.T, sh *Shell, app *opentui.App, sim tcell.SimulationScreen, wantRows int) *lspPanelState {
	t.Helper()
	typeAndEnter(sim, "/lsp")
	waitForUI(t, app, "/lsp panel open with the probed rows", func() bool {
		return sh.lsp != nil && sh.lsp.panel != nil && sh.lsp.loaded && len(sh.lsp.rows) == wantRows
	})
	return sh.lsp
}

// lspDetailOf selects a row and returns the detail pane the panel renders for it.
func lspDetailOf(t *testing.T, app *opentui.App, st *lspPanelState, idx int) string {
	t.Helper()
	return uiEval(t, app, func() string {
		st.panel.sel.SetSelected(idx)
		st.panel.updateDetail()
		return st.panel.cfg.Detail(st.panel, idx)
	})
}

// lspLabels lists the row labels for a query.
func lspLabels(st *lspPanelState, q string) []string {
	items := st.panel.cfg.Items(q)
	labels := make([]string, 0, len(items))
	for _, item := range items {
		labels = append(labels, item.Label)
	}
	return labels
}

func lspEntries(sh *Shell, kind EntryKind) []*Entry {
	var out []*Entry
	for i := range sh.entries {
		if sh.entries[i].Kind == kind {
			out = append(out, sh.entries[i])
		}
	}
	return out
}

func TestLSPSlashOpensPanelAndRendersEveryState(t *testing.T) {
	fx := &lspFixture{}
	fx.setRows(lspTestRows()...)
	sh, app, sim := newLSPTestShell(t, fx, "en")
	st := openLSPForTest(t, sh, app, sim, 6)

	// The slash dispatch reached the panel; the first probe describes the
	// session's workspace and keeps the engine's probe cache.
	calls, workspaces := fx.providerCalls()
	if len(calls) != 1 || calls[0] || workspaces[0] != "/ws/lsp-demo" {
		t.Fatalf("provider calls = %v %v, want one cached probe of /ws/lsp-demo", calls, workspaces)
	}
	if got := st.panel.cfg.Title; got != "Language servers" {
		t.Fatalf("title = %q", got)
	}
	want := []string{
		"\u2713 Go \u00b7 ready",
		"\u2026 TypeScript / JavaScript \u00b7 connecting",
		"+ Python \u00b7 not installed",
		"+ C# \u00b7 not installed",
		"\u2717 C / C++ / Objective-C \u00b7 unavailable",
		"\u2717 Rust \u00b7 failed",
	}
	got := lspLabels(st, "")
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("labels = %q, want %q", got, want)
	}
	if got := lspLabels(st, "rust"); len(got) != 1 || !strings.Contains(got[0], "Rust") {
		t.Fatalf("filter by language id = %q", got)
	}
	if got := lspLabels(st, "not installed"); len(got) != 2 {
		t.Fatalf("filter by state word = %q", got)
	}
	if got := st.panel.cfg.Hint(6); got != "1/6 ready \u00b7 tab list \u00b7 enter or i install \u00b7 r refresh \u00b7 esc close" {
		t.Fatalf("hint = %q", got)
	}

	// Detail pane per state: path and live pid, the install command, the
	// chooser, the manual hint, and why the failed one failed.
	detail := lspDetailOf(t, app, st, 0)
	for _, want := range []string{"language: go", "state: ready", "binary: /usr/local/bin/gopls", "running (pid 4242)", "detected by: go.mod, .go"} {
		if !strings.Contains(detail, want) {
			t.Errorf("go detail lacks %q:\n%s", want, detail)
		}
	}
	detail = lspDetailOf(t, app, st, 1)
	if !strings.Contains(detail, "state: connecting") || !strings.Contains(detail, "running (pid 7)") {
		t.Errorf("typescript detail = %q", detail)
	}
	detail = lspDetailOf(t, app, st, 2)
	for _, want := range []string{"state: not installed", "not found on PATH or in the workspace tools", "install: python3 -m pip install --user pyright"} {
		if !strings.Contains(detail, want) {
			t.Errorf("python detail lacks %q:\n%s", want, detail)
		}
	}
	detail = lspDetailOf(t, app, st, 3)
	for _, want := range []string{"install options:", "csharp-ls (user): dotnet tool install -g csharp-ls (recommended)", "csharp-ls (project): dotnet new tool-manifest"} {
		if !strings.Contains(detail, want) {
			t.Errorf("csharp detail lacks %q:\n%s", want, detail)
		}
	}
	detail = lspDetailOf(t, app, st, 4)
	for _, want := range []string{"state: unavailable", "no automatic install on this platform \u2014 install it manually", "install: Automatic clangd installation is not configured"} {
		if !strings.Contains(detail, want) {
			t.Errorf("clang detail lacks %q:\n%s", want, detail)
		}
	}
	detail = lspDetailOf(t, app, st, 5)
	for _, want := range []string{"state: failed", "configured server binary not found: /opt/rust-analyzer", "configured by lsp_servers.rust"} {
		if !strings.Contains(detail, want) {
			t.Errorf("rust detail lacks %q:\n%s", want, detail)
		}
	}
	// The Install button shows on an installable row only.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(2); st.panel.syncActions(); return true })
	if got := st.panel.actionButton("Install"); got == nil || !got.Node.Visible {
		t.Fatalf("Install button hidden on the not-installed row")
	}
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(0); st.panel.syncActions(); return true })
	if got := st.panel.actionButton("Install"); got != nil && got.Node.Visible {
		t.Fatalf("Install button shown on the ready row")
	}

	if text := uiText(t, app, sim); !strings.Contains(text, "Language servers") || !strings.Contains(text, "gopls") {
		t.Fatalf("screen lacks the panel:\n%s", text)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "/lsp panel closes on esc", func() bool { return st.panel == nil })
}

func TestLSPPanelInstallRunsTheInstaller(t *testing.T) {
	fx := &lspFixture{}
	fx.setRows(lspTestRows()...)
	fx.block = make(chan struct{})
	fx.out = "Collecting pyright\nSuccessfully installed pyright"
	sh, app, sim := newLSPTestShell(t, fx, "en")
	st := openLSPForTest(t, sh, app, sim, 6)

	// Select Python (one option) and press i with the list focused.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(2); st.panel.updateDetail(); return true })
	sim.InjectKey(tcell.KeyTab, 0, 0)
	sim.InjectKey(tcell.KeyRune, 'i', 0)
	waitForUI(t, app, "installer called for python", func() bool { return len(fx.installCalls()) == 1 })
	if got := fx.installCalls()[0]; got != "/ws/lsp-demo\x00python\x00pyright-user" {
		t.Fatalf("install call = %q", got)
	}
	// While it runs the row says installing and the transcript holds the
	// command as a running $ shell row.
	inFlight := uiEval(t, app, func() string {
		return lspLabels(st, "python")[0] + " " + string(st.lspRowState(st.rows[2]))
	})
	if !strings.Contains(inFlight, "installing") {
		t.Fatalf("row while installing = %q", inFlight)
	}
	running := lspEntries(sh, EntryShell)
	if len(running) != 1 || running[0].ShellCommand != "python3 -m pip install --user pyright" || running[0].ShellStatus != "running" {
		t.Fatalf("shell rows = %+v", running)
	}
	fx.block <- struct{}{}
	close(fx.block)
	waitForUI(t, app, "install lands in the transcript", func() bool {
		for _, e := range lspEntries(sh, EntryShell) {
			if e.ShellStatus == "success" {
				return true
			}
		}
		return false
	})
	done := lspEntries(sh, EntryShell)[0]
	if done.ShellOutput != fx.out {
		t.Fatalf("shell output = %q", done.ShellOutput)
	}
	// The row is back to its probed state and the probe after the install
	// dropped the engine's cache (refresh=true).
	calls, _ := fx.providerCalls()
	if len(calls) < 2 || !calls[len(calls)-1] {
		t.Fatalf("provider calls = %v, want a forced probe after the install", calls)
	}
	if got := uiEval(t, app, func() string { return string(st.lspRowState(st.rows[2])) }); got != "not installed" {
		t.Fatalf("row after a probe that still lacks the binary = %q", got)
	}
}

func TestLSPPanelRefreshRequeriesAndSummarizesChanges(t *testing.T) {
	fx := &lspFixture{}
	fx.setRows(lspTestRows()...)
	sh, app, sim := newLSPTestShell(t, fx, "en")
	st := openLSPForTest(t, sh, app, sim, 6)

	// gopls appears in another terminal: the next probe reports it ready.
	rows := lspTestRows()
	rows[2] = LSPServerInfo{ID: "python", DisplayName: "Python", State: LSPReady, Binary: "/ws/lsp-demo/.venv/bin/pyright-langserver", Evidence: []string{".py"}}
	fx.setRows(rows...)
	sim.InjectKey(tcell.KeyTab, 0, 0)
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "refresh re-queried the engine", func() bool {
		calls, _ := fx.providerCalls()
		return len(calls) == 2 && sh.lsp.rows[2].State == LSPReady
	})
	calls, _ := fx.providerCalls()
	if !calls[1] {
		t.Fatalf("r must drop the probe cache: calls = %v", calls)
	}
	if got := lspLabels(st, "python"); len(got) != 1 || !strings.Contains(got[0], "ready") {
		t.Fatalf("python row after refresh = %q", got)
	}
	// A state change while the panel is open lands as one transcript line.
	var summary string
	for _, e := range lspEntries(sh, EntrySystem) {
		if strings.HasPrefix(e.Text, "Language server ") {
			summary = e.Text
		}
	}
	if summary != "Language server Python is now ready." {
		t.Fatalf("state-change summary = %q", summary)
	}
}

func TestLSPPanelChooserRunsTheSelectedOption(t *testing.T) {
	fx := &lspFixture{}
	fx.setRows(lspTestRows()...)
	sh, app, sim := newLSPTestShell(t, fx, "en")
	st := openLSPForTest(t, sh, app, sim, 6)

	// C# has two options: i opens the chooser instead of running one.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(3); st.panel.updateDetail(); return true })
	sim.InjectKey(tcell.KeyTab, 0, 0)
	sim.InjectKey(tcell.KeyRune, 'i', 0)
	waitForUI(t, app, "install chooser opens", func() bool { return sh.lsp.chooser != nil })
	cho := sh.lsp.chooser
	if got := cho.cfg.Title; got != "Install options" {
		t.Fatalf("chooser title = %q", got)
	}
	items := cho.cfg.Items("")
	if len(items) != 2 || items[0].ID != "csharp-ls-user" || !strings.Contains(items[0].Label, "recommended") {
		t.Fatalf("chooser items = %+v", items)
	}
	if got := fx.installCalls(); len(got) != 0 {
		t.Fatalf("the chooser must not install anything before a choice: %v", got)
	}
	// Enter on the second option runs it and returns to the status panel.
	uiEval(t, app, func() bool { cho.sel.SetSelected(1); return true })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "chosen option installed and status panel back", func() bool {
		return len(fx.installCalls()) == 1 && sh.lsp.chooser == nil && sh.lsp.panel != nil
	})
	if got := fx.installCalls()[0]; got != "/ws/lsp-demo\x00csharp\x00csharp-ls-project" {
		t.Fatalf("install call = %q", got)
	}
	// Esc from the chooser returns to the status list as well.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(3); st.panel.updateDetail(); return true })
	sim.InjectKey(tcell.KeyTab, 0, 0)
	sim.InjectKey(tcell.KeyRune, 'i', 0)
	waitForUI(t, app, "chooser reopens", func() bool { return sh.lsp.chooser != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "esc returns to the status panel", func() bool { return sh.lsp.chooser == nil && sh.lsp.panel != nil })
	if got := fx.installCalls(); len(got) != 1 {
		t.Fatalf("esc in the chooser must not install: %v", got)
	}
}

func TestLSPPanelInstallEdgeCases(t *testing.T) {
	fx := &lspFixture{}
	fx.setRows(lspTestRows()...)
	sh, app, sim := newLSPTestShell(t, fx, "en")
	st := openLSPForTest(t, sh, app, sim, 6)

	// A ready row explains itself instead of installing.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(0); return true })
	uiEval(t, app, func() bool { sh.lspInstallSelected(); return true })
	if got := fx.installCalls(); len(got) != 0 {
		t.Fatalf("ready row installed: %v", got)
	}
	// A platform without an install command says so in the transcript.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(4); return true })
	uiEval(t, app, func() bool { sh.lspInstallSelected(); return true })
	var line string
	for _, e := range lspEntries(sh, EntrySystem) {
		if strings.HasPrefix(e.Text, "No install command") {
			line = e.Text
		}
	}
	if line != "No install command is available for C / C++ / Objective-C on this platform." {
		t.Fatalf("unavailable line = %q", line)
	}
	// A failed install is reported and the row leaves the installing state.
	uiEval(t, app, func() bool { st.panel.sel.SetSelected(2); return true })
	fx.mu.Lock()
	fx.err = errors.New("pip exited with status 1")
	fx.mu.Unlock()
	uiEval(t, app, func() bool { sh.lspInstallSelected(); return true })
	waitForUI(t, app, "failed install reported", func() bool {
		if st.lspRowState(st.rows[2]) == lspInstalling {
			return false
		}
		for _, e := range lspEntries(sh, EntryShell) {
			return e.ShellStatus == "failed" && strings.Contains(e.ShellOutput, "pip exited with status 1")
		}
		return false
	})
}

func TestLSPPanelUnavailableWithoutHost(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "lsp", Backend: &fakeBackend{info: SessionInfo{SessionID: "s"}}})
	stop := startRun(t, app)
	defer stop()
	typeAndEnter(sim, "/lsp")
	waitForUI(t, app, "unavailable line", func() bool {
		for _, e := range sh.entries {
			if e.Text == "Language server status is unavailable in this session." {
				return true
			}
		}
		return false
	})
	if sh.lsp != nil && (sh.lsp.panel != nil || sh.lsp.chooser != nil) {
		t.Fatal("a shell without a host must not open the panel")
	}
}

func TestLSPPanelChineseChrome(t *testing.T) {
	fx := &lspFixture{}
	fx.setRows(lspTestRows()...)
	sh, app, sim := newLSPTestShell(t, fx, "zh")
	st := openLSPForTest(t, sh, app, sim, 6)
	if got := st.panel.cfg.Title; got != "语言服务器" {
		t.Fatalf("zh title = %q", got)
	}
	if got := st.panel.cfg.Placeholder; got != "按语言、状态或路径过滤服务器…" {
		t.Fatalf("zh placeholder = %q", got)
	}
	got := lspLabels(st, "")
	if !strings.Contains(got[0], "Go · 就绪") || !strings.Contains(got[2], "Python · 未安装") || !strings.Contains(got[5], "Rust · 失败") {
		t.Fatalf("zh labels = %q", got)
	}
	if got := st.panel.cfg.Hint(6); got != "1/6 就绪 · Tab 列表 · Enter 或 i 安装 · r 刷新 · Esc 关闭" {
		t.Fatalf("zh hint = %q", got)
	}
	if got := lspDetailOf(t, app, st, 5); !strings.Contains(got, "状态：失败") || !strings.Contains(got, "配置的服务器二进制不存在：/opt/rust-analyzer") {
		t.Fatalf("zh detail = %q", got)
	}
	if got := trUILang("zh", "checking… · esc close"); got != "检测中… · Esc 关闭" {
		t.Fatalf("zh checking hint = %q", got)
	}
}

func TestLSPStateChangesListsChangedRowsOnly(t *testing.T) {
	before := []LSPServerInfo{{ID: "go", State: LSPReady}, {ID: "python", State: LSPNotInstalled}, {ID: "rust", State: LSPFailed}}
	after := []LSPServerInfo{{ID: "go", State: LSPReady}, {ID: "python", State: LSPReady}, {ID: "rust", State: LSPFailed}, {ID: "lua", State: LSPNotInstalled}}
	got := lspStateChanges(before, after, map[string]string{"lua": "x"})
	if len(got) != 1 || got[0].id != "python" {
		t.Fatalf("changes = %+v, want python only (go and rust unchanged, lua installing)", got)
	}
	if got := lspStateChanges(nil, after, nil); len(got) != 4 {
		t.Fatalf("a first load lists every row: %+v", got)
	}
}

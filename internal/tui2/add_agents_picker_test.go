package tui2

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// newAddAgentsShell builds a shell on a 120x34 screen with the picker's
// hosts: three directories, the second holding one held session.
func newAddAgentsShell(t *testing.T) (*Shell, *opentui.App, tcell.SimulationScreen, *[]AddAgentsPick, *[]string) {
	return newAddAgentsShellLang(t, "en")
}

func newAddAgentsShellLang(t *testing.T, lang string) (*Shell, *opentui.App, tcell.SimulationScreen, *[]AddAgentsPick, *[]string) {
	t.Helper()
	sim := newSim(t, 120, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, Backend: &fakeBackend{info: SessionInfo{Model: "m"}}, ActiveSessionID: "s1",
		Sessions: []SessionSummary{{ID: "s1", Title: "current"}}, ActiveWorkspace: "/w/home"})
	startRun(t, app)
	sh.SetLanguage(lang)
	var mu sync.Mutex
	var picks []AddAgentsPick
	var listed []string
	open := func() {
		sh.OpenAddAgentsPicker(AddAgentsOptions{
			Current: "/w/home",
			Workspaces: func() []AddAgentsWorkspace {
				return []AddAgentsWorkspace{
					{Path: "/w/other", Name: "other", Sessions: 2, LastUsed: time.Now().Add(-time.Hour)},
					{Path: "/w/home", Name: "home", Here: true, Sessions: 2, LastUsed: time.Now()},
				}
			},
			Sessions: func(ws string) ([]AddAgentsSession, error) {
				mu.Lock()
				listed = append(listed, ws)
				mu.Unlock()
				switch ws {
				case "/w/home":
					return []AddAgentsSession{
						{ID: "h1", Title: "fix login page", Detail: "glm-5.3 · 2h", UpdatedAt: time.Now()},
						{ID: "h2", Title: "home held", Detail: "glm-5.3 · 1d", UpdatedAt: time.Now().Add(-time.Hour), HeldBy: "home"},
					}, nil
				case "/w/other":
					return []AddAgentsSession{
						{ID: "o1", Title: "PR review", Detail: "glm-5.3 · 3d", UpdatedAt: time.Now().Add(-time.Hour)},
						{ID: "o2", Title: "write docs", Detail: "glm-5.3 · 5d", UpdatedAt: time.Now().Add(-2 * time.Hour), Pinned: true},
					}, nil
				case "/w/tree/dev":
					return []AddAgentsSession{{ID: "d1", Title: "dev work", Detail: "glm-5.3 · 1h", UpdatedAt: time.Now()}}, nil
				}
				return nil, nil
			},
			Browse: func(dir string) ([]string, error) {
				if dir == "/w/home" {
					return []string{"/w/home/.ggcode/worktrees", "/w/home/src"}, nil
				}
				if dir == "/w/home/.ggcode/worktrees" {
					return []string{"/w/tree/dev"}, nil
				}
				return nil, nil
			},
			OnAdd: func(got []AddAgentsPick) { mu.Lock(); picks = append(picks, got...); mu.Unlock() },
		})
	}
	app.Post(open)
	return sh, app, sim, &picks, &listed
}

func addAgentsPicks(t *testing.T, app *opentui.App, sh *Shell) (bool, []AddAgentsPick) {
	st := uiEval(t, app, func() struct {
		open  bool
		picks []AddAgentsPick
	} {
		p := sh.addAgentsPanel
		if p == nil {
			return struct {
				open  bool
				picks []AddAgentsPick
			}{false, nil}
		}
		return struct {
			open  bool
			picks []AddAgentsPick
		}{true, p.pickList()}
	})
	return st.open, st.picks
}

func TestAddAgentsPickerListsChecksAndAddsAcrossDirectories(t *testing.T) {
	sh, app, sim, picks, listed := newAddAgentsShell(t)
	text := waitText(t, app, sim, "Add agents")
	for _, want := range []string{"WORKSPACES", "SESSIONS", "home", "other", "here", "New session", "start fresh", "fix login page", "home held", "in use by home", "Browse a directory", "0 selected", "Add 0"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the picker must show %q:\n%s", want, text)
		}
	}
	// The home directory is listed first, exactly once (no reload churn).
	if got := *listed; len(got) != 1 || got[0] != "/w/home" {
		t.Fatalf("listed %v, want [/w/home]", got)
	}
	// Enter on the pinned row checks a new session for the home
	// directory; the next row is its first session.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "1 selected")
	if !strings.Contains(text, "Add 1") || !strings.Contains(text, "☑ New session") || strings.Contains(text, "☑ fix login page") {
		t.Fatalf("the checked new-session row and the button must show one pick:\n%s", text)
	}
	// The first session joins the pick; the held one is dimmed and
	// refuses a click.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "2 selected")
	// The cursor stays on the row just checked: Enter again unchecks that
	// session, not the pinned row (journey 52 regressed to the top).
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "1 selected")
	if !strings.Contains(text, "☑ New session") || !strings.Contains(text, "☐ fix login page") {
		t.Fatalf("Enter must act on the row under the cursor:\n%s", text)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "2 selected")
	y := settledRowContaining(t, app, sim, "home held")
	x := strings.Index(strings.Split(uiText(t, app, sim), "\n")[y], "home held") + 1
	clickCell(t, sim, x, y)
	time.Sleep(120 * time.Millisecond)
	if open, got := addAgentsPicks(t, app, sh); !open || len(got) != 2 {
		t.Fatalf("a held session must not be picked: open=%v picks=%v", open, got)
	}
	// Left moves to the directories; Enter on "other" loads its sessions
	// (pinned first) while the home pick stays checked.
	sim.InjectKey(tcell.KeyLeft, 0, 0)
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "PR review")
	for _, want := range []string{"write docs", "2 selected"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the other directory must list %q with the earlier pick kept:\n%s", want, text)
		}
	}
	if strings.Contains(text, "fix login page") {
		t.Fatalf("the right pane must show only the chosen directory:\n%s", text)
	}
	// Check one there (below its own pinned new-session row), then
	// Ctrl+Enter joins all three with their own directories and closes
	// the dialog.
	sim.InjectKey(tcell.KeyRight, 0, 0)
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "3 selected")
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModCtrl)
	waitForPick(t, 3*time.Second, func() bool { return len(*picks) == 3 })
	if open, _ := addAgentsPicks(t, app, sh); open {
		t.Fatalf("Add must close the dialog")
	}
	got := *picks
	want := []AddAgentsPick{{Workspace: "/w/home"}, {Workspace: "/w/home", SessionID: "h1", Title: "fix login page"}, {Workspace: "/w/other", SessionID: "o2", Title: "write docs"}}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pick %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAddAgentsPickerWalksTheDirectoryTree(t *testing.T) {
	sh, app, sim, _, _ := newAddAgentsShell(t)
	waitText(t, app, sim, "Add agents")
	// To the directories pane, down to the browse row (below the two recent
	// workspaces), Enter opens the tree rooted at the home directory: the
	// way back, "..", then the subdirectories.
	sim.InjectKey(tcell.KeyLeft, 0, 0)
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text := waitText(t, app, sim, "Recent workspaces")
	for _, want := range []string{"../", "src/", ".ggcode/worktrees"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the tree must list %q:\n%s", want, text)
		}
	}
	// Enter on ".ggcode/worktrees" walks into it; Enter on "dev" shows its
	// sessions on the right.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "dev/")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "dev work")
	if !strings.Contains(text, "…/dev") {
		t.Fatalf("the sessions pane must name the walked directory:\n%s", text)
	}
	if open, got := addAgentsPicks(t, app, sh); !open || len(got) != 0 {
		t.Fatalf("walking must not pick anything: open=%v picks=%v", open, got)
	}
	// Esc closes without picks.
	sim.InjectKey(tcell.KeyEscape, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { open, _ := addAgentsPicks(t, app, sh); return !open })
}

func TestAddAgentsPickerIgnoresAddWithNothingChecked(t *testing.T) {
	sh, app, sim, picks, _ := newAddAgentsShell(t)
	waitText(t, app, sim, "Add agents")
	sim.InjectKey(tcell.KeyEnter, 0, tcell.ModCtrl)
	time.Sleep(80 * time.Millisecond)
	if open, got := addAgentsPicks(t, app, sh); !open || len(got) != 0 || len(*picks) != 0 {
		t.Fatalf("Ctrl+Enter with nothing checked must keep the dialog: open=%v picks=%v", open, got)
	}
}

func TestAddAgentsPickerClickTogglesAndButtonAdds(t *testing.T) {
	sh, app, sim, picks, _ := newAddAgentsShell(t)
	waitText(t, app, sim, "Add agents")
	// Clicks land where the layout puts the rows (the hit test reads the
	// node bounds, the same ones the rows are drawn into).
	settledRowContaining(t, app, sim, "fix login page")
	rect := func(n *core.Node) core.Rect { return uiEval(t, app, func() core.Rect { return n.Bounds }) }
	x, y := rect(sh.addAgentsPanel.sess.Node).X+2, rect(sh.addAgentsPanel.sess.Node).Y
	clickCell(t, sim, x, y)
	waitText(t, app, sim, "1 selected")
	// Clicking the Add button joins it.
	settledRowContaining(t, app, sim, "Add 1")
	btn := rect(sh.addAgentsPanel.addBtn.Node)
	x, y = btn.X+btn.W/2, btn.Y
	clickCell(t, sim, x, y)
	waitForPick(t, 3*time.Second, func() bool { return len(*picks) == 1 })
}

// TestAddAgentsPickerSpeaksTheLanguage pins the catalog: the zh screen reads
// the Chinese an owner approved, the en screen carries no CJK.
func TestAddAgentsPickerSpeaksTheLanguage(t *testing.T) {
	_, app, sim, _, _ := newAddAgentsShell(t)
	waitText(t, app, sim, "Add agents")
	if i := strings.IndexFunc(uiText(t, app, sim), func(r rune) bool { return unicode.Is(unicode.Han, r) }); i >= 0 {
		t.Fatalf("the en picker must carry no CJK:\n%s", uiText(t, app, sim))
	}
	// The zh copy is read off the widgets: behind a wide glyph the sim
	// keeps the earlier frame's cell, so the screen text is not a reliable
	// copy of a CJK line (a terminal draws the glyph over both cells).
	sh, app, _, _, _ := newAddAgentsShellLang(t, "zh")
	var got []string
	waitForPick(t, 3*time.Second, func() bool {
		got = uiEval(t, app, func() []string {
			p := sh.addAgentsPanel
			if p == nil || p.dlg == nil {
				return nil
			}
			rows := []string{p.dlg.Title.Value, p.right.Value, p.hint.Value, p.addBtn.Label}
			for _, it := range p.ws.Items {
				rows = append(rows, it.Label, it.Description)
			}
			for _, it := range p.sess.Items {
				rows = append(rows, it.Label, it.Description)
			}
			return rows
		})
		return len(got) > 0
	})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"加入 agent · 选取 session", "会话 · …/home", "已选 0", "加入 0", "当前 · /w/home", "正被 home 使用", "+ 浏览目录…", "从头开始"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the zh picker must show %q:\n%s", want, joined)
		}
	}
}

// A path typed into the filter ("/…", "~/…", "./…") and Enter lands the
// tree on that directory: the keyboard way to a directory neither the
// recent list nor the tree shows nearby.
func TestAddAgentsPickerTypedPathJumpsToTheDirectory(t *testing.T) {
	dir := t.TempDir()
	sim := newSim(t, 120, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, Backend: &fakeBackend{info: SessionInfo{Model: "m"}}, ActiveSessionID: "s1",
		Sessions: []SessionSummary{{ID: "s1", Title: "current"}}, ActiveWorkspace: "/w/home"})
	startRun(t, app)
	app.Post(func() {
		sh.OpenAddAgentsPicker(AddAgentsOptions{
			Current: "/w/home",
			Sessions: func(ws string) ([]AddAgentsSession, error) {
				if ws == dir {
					return []AddAgentsSession{{ID: "t1", Title: "typed path work", UpdatedAt: time.Now()}}, nil
				}
				return nil, nil
			},
			OnAdd: func([]AddAgentsPick) {},
		})
	})
	waitText(t, app, sim, "Add agents")
	sim.InjectKeyBytes([]byte(dir))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text := waitText(t, app, sim, "typed path work")
	if !strings.Contains(text, "Recent workspaces") || !strings.Contains(text, "…/"+filepath.Base(dir)) {
		t.Fatalf("Enter on a typed path must land the tree on it:\n%s", text)
	}
}

package tui2

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestWorkspaceHelpersShowBranch(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/feature/image\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gitBranchForDir(dir); got != "feature/image" {
		t.Fatalf("gitBranchForDir(%q) = %q, want feature/image", dir, got)
	}
	if got := displayWorkspacePath(dir); got == "" {
		t.Fatalf("displayWorkspacePath(%q) is empty", dir)
	}
}

func TestWorkspaceLabelFollowsLinkedWorktreeGitDir(t *testing.T) {
	main := t.TempDir()
	gitDir := filepath.Join(main, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(main, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gitBranchForDir(wt); got != "main" {
		t.Fatalf("gitBranchForDir(worktree) = %q, want main", got)
	}
}

func TestSidebarShowsWorkspaceLabel(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	dir := t.TempDir()
	backend := &fakeBackend{info: SessionInfo{WorkingDir: dir}}
	sh := New(Options{App: app, SessionName: "workspace", Backend: backend})
	startRun(t, app)
	waitForUI(t, app, "workspace label appears", func() bool {
		return sh.workspaceText != nil && sh.workspaceText.Node.Visible && sh.workspaceText.Value != ""
	})
	if got := sh.workspaceText.Value; !strings.Contains(got, filepath.Base(dir)) && !strings.Contains(got, dir) {
		t.Fatalf("workspace label %q does not mention %q", got, dir)
	}
}

func TestAltIOpensLatestImagePreview(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "alt-i", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{
			Kind: EntryImage, Done: true,
			Image: ImageRef{Path: path, Label: "dot.png", Source: "test"},
		}, true)
		return true
	})
	waitText(t, app, sim, "IMAGE")
	sim.InjectKey(tcell.KeyRune, 'i', tcell.ModAlt)
	waitForUI(t, app, "alt+i opens latest image", func() bool { return sh.imagePreview != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "image preview closes", func() bool { return sh.imagePreview == nil })
}

func TestHelpFilterAndClear(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "help-filter", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/help")
	waitForUI(t, app, "help opens", func() bool { return sh.helpOpen })
	waitText(t, app, sim, "Keyboard shortcuts")

	sim.InjectKeyBytes([]byte("sessions"))
	waitForUI(t, app, "help filter shows matching lines", func() bool {
		return strings.Contains(screenText(sim), "/sessions")
	})
	waitNoText(t, app, sim, "Keyboard shortcuts")

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "esc clears the filter first", func() bool {
		return sh.helpOpen && strings.Contains(screenText(sim), "Keyboard shortcuts")
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "second esc closes help", func() bool { return !sh.helpOpen })
}

func TestImagePreviewArrowNavigation(t *testing.T) {
	pathA := writeTestPNG(t)
	pathB := writeTestPNG(t)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-nav", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntryImage, Done: true, Image: ImageRef{Path: pathA, Label: "a.png", Source: "test"}}, true)
		sh.appendEntry(&Entry{Kind: EntryImage, Done: true, Image: ImageRef{Path: pathB, Label: "b.png", Source: "test"}}, true)
		return true
	})
	sim.InjectKey(tcell.KeyRune, 'i', tcell.ModAlt)
	waitForUI(t, app, "image preview opens on latest", func() bool {
		return sh.imagePreview != nil && sh.imagePreview.index == 1
	})
	sim.InjectKey(tcell.KeyLeft, 0, 0)
	waitForUI(t, app, "left arrow moves to previous image", func() bool {
		return sh.imagePreview != nil && sh.imagePreview.index == 0
	})
	sim.InjectKey(tcell.KeyRight, 0, 0)
	waitForUI(t, app, "right arrow moves back to latest", func() bool {
		return sh.imagePreview != nil && sh.imagePreview.index == 1
	})
}

func TestAltCCopiesLastResponse(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "alt-c", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "copy this answer", Done: true}, true)
		return true
	})
	sim.InjectKey(tcell.KeyRune, 'c', tcell.ModAlt)
	waitForUI(t, app, "alt+c copies last response", func() bool {
		return strings.Contains(string(sim.GetClipboardData()), "copy this answer")
	})
}

func TestSlashOnboardReopensSetup(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "onboard-slash", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/onboard")
	waitForUI(t, app, "/onboard opens setup", func() bool { return sh.onboardPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "setup closes", func() bool { return sh.onboardPanel == nil })
}

func TestImagePreviewZoomRotate(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-transform", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntryImage, Done: true, Image: ImageRef{Path: path, Label: "dot.png", Source: "test"}}, true)
		return true
	})
	sim.InjectKey(tcell.KeyRune, 'i', tcell.ModAlt)
	waitForUI(t, app, "image preview opens", func() bool { return sh.imagePreview != nil })

	sim.InjectKey(tcell.KeyRune, '+', 0)
	waitForUI(t, app, "zoom in", func() bool { return sh.imagePreview.zoom == 2 })
	text := waitText(t, app, sim, "zoom 2x")
	if !strings.Contains(text, "zoom 2x") {
		t.Fatalf("zoom title missing:\n%s", text)
	}
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "rotate", func() bool { return sh.imagePreview.rotate == 90 })
	waitText(t, app, sim, "90°")
	sim.InjectKey(tcell.KeyRune, '-', 0)
	waitForUI(t, app, "zoom out", func() bool { return sh.imagePreview.zoom == 1 })
	sim.InjectKey(tcell.KeyRune, '0', 0)
	waitForUI(t, app, "reset transform", func() bool {
		return sh.imagePreview.zoom == 1 && sh.imagePreview.rotate == 0
	})
}

func TestHelpSlashQueryFilters(t *testing.T) {
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "help-query", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/help theme")
	waitText(t, app, sim, "/themes")
	if !sh.helpOpen {
		t.Fatal("help dialog not open")
	}
	waitNoText(t, app, sim, "Keyboard shortcuts")
	if sh.helpMD == nil || !strings.Contains(sh.helpMD.Text, "/themes") {
		t.Fatalf("help body not filtered: %q", sh.helpMD.Text)
	}
}

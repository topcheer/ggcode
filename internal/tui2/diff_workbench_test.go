package tui2

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestGitDiffWorkbenchSwitchesFilesAndShowsLineNumbers(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	for _, f := range []string{"alpha.txt", "beta.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("one\ntwo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "initial")
	if err := os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("one\nALPHA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "beta.txt"), []byte("one\nBETA\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sim := newSim(t, 130, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "diff-workbench", Backend: &fakeBackend{info: SessionInfo{WorkingDir: root}}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/diff")
	waitText(t, app, sim, "Working tree diff")
	waitText(t, app, sim, "alpha.txt")
	waitText(t, app, sim, "beta.txt")
	waitForUI(t, app, "first diff selected", func() bool {
		return sh.diffView != nil && strings.Contains(sh.diffView.Text, "-two") && strings.Contains(sh.diffView.Text, "+ALPHA")
	})
	// Aligned old/new line-number gutter is rendered for context lines.
	waitText(t, app, sim, "   1    1")

	clickText(t, sim, app, "beta.txt")
	waitForUI(t, app, "second diff selected", func() bool {
		return sh.diffView != nil && strings.Contains(sh.diffView.Text, "+BETA") && !strings.Contains(sh.diffView.Text, "+ALPHA")
	})

	// Copy path button reports the selected file.
	clickText(t, sim, app, "Copy path")
	waitText(t, app, sim, "Copied path: beta.txt")

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "diff closed", func() bool { return !sh.diffOpen })
}

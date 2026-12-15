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

func TestInstructionsPanelShowsPromptMemoryAndKeys(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{contextDocs: ContextDocs{
		WorkingDir:         "/tmp/workspace",
		SystemPrompt:       "Always verify your changes.\n\nKeep answers concise.",
		ProjectMemoryFiles: []string{"AGENTS.md", "docs/RULES.md"},
		KeyedInstructions:  []KeyedInstructionInfo{{Key: "style", Value: "Prefer small commits", Actor: "user:tui"}},
	}}
	sh := New(Options{App: app, SessionName: "ctx", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/instructions")
	waitText(t, app, sim, "Instructions & memory")
	waitText(t, app, sim, "workspace:")
	waitText(t, app, sim, "AGENTS.md")
	waitText(t, app, sim, "docs/RULES.md")
	waitForUI(t, app, "instructions open", func() bool { return sh.contextOpen })
	// Scroll to system prompt content.
	sim.InjectKey(tcell.KeyRune, 'G', 0)
	waitText(t, app, sim, "Always verify your changes")
	waitText(t, app, sim, "Keep answers concise")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "instructions closed", func() bool {
		return !sh.contextOpen && app.Focused() == sh.composer.Node
	})
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestGitDiffPanelShowsWorkingTreeChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	file := filepath.Join(root, "hello.txt")
	if err := os.WriteFile(file, []byte("before line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "hello.txt")
	runGit(t, root, "commit", "-q", "-m", "initial")
	if err := os.WriteFile(file, []byte("after line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: root}}
	sh := New(Options{App: app, SessionName: "diff", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/diff")
	waitText(t, app, sim, "Working tree diff")
	waitForUI(t, app, "diff open", func() bool { return sh.diffOpen })
	waitForUI(t, app, "diff contains changes", func() bool {
		return sh.diffView != nil && strings.Contains(sh.diffView.Text, "-before line") && strings.Contains(sh.diffView.Text, "+after line")
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "diff closed", func() bool {
		return !sh.diffOpen && app.Focused() == sh.composer.Node
	})
}

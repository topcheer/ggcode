package tui2

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func mkdirAll(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCompleteWorkspaceDir pins the directory completion used by
// /agent spawn --workspace: directories only, sorted, .git hidden, "../"
// resolved against the parent of the host workspace, files never listed.
func TestCompleteWorkspaceDir(t *testing.T) {
	parent := t.TempDir()
	base := filepath.Join(parent, "host")
	mkdirAll(t, base, filepath.Join(base, "alpha"), filepath.Join(base, "beta"), filepath.Join(base, ".git"),
		filepath.Join(parent, "sibling"), filepath.Join(parent, "shared"))
	if err := os.WriteFile(filepath.Join(base, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := completeWorkspaceDir(base, "./")
	if !ok {
		t.Fatal("./ must list")
	}
	if len(got) != 2 || got[0] != "./alpha/" || got[1] != "./beta/" {
		t.Fatalf("./ matches = %v", got)
	}
	got, _ = completeWorkspaceDir(base, "../s")
	if len(got) != 2 || got[0] != "../shared/" || got[1] != "../sibling/" {
		t.Fatalf("../s matches = %v", got)
	}
	got, _ = completeWorkspaceDir(base, "../host/al")
	if len(got) != 1 || got[0] != "../host/alpha/" {
		t.Fatalf("../host/al matches = %v", got)
	}
	if got, _ = completeWorkspaceDir(base, "../nothing/"); len(got) != 0 {
		t.Fatalf("missing dir must list nothing, got %v", got)
	}
	if got := commonPrefix([]string{"./alpha/", "./alpine/"}); got != "./alp" {
		t.Fatalf("common prefix of two = %q", got)
	}
	if got := commonPrefix([]string{"./alpha/", "./alpine/", "./x/"}); got != "./" {
		t.Fatalf("common prefix of three = %q", got)
	}
}

// TestPathCompleteKey pins Tab completion in the composer after
// "--workspace ": first match, then cycling; the candidates show in the slash
// bar; Tab elsewhere in the text is left alone.
func TestPathCompleteKey(t *testing.T) {
	parent := t.TempDir()
	base := filepath.Join(parent, "host")
	mkdirAll(t, base, filepath.Join(base, "alpha"), filepath.Join(base, "beta"))
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, Backend: &fakeBackend{info: SessionInfo{Model: "m", WorkingDir: base}}, ActiveSessionID: "s1"})
	startRun(t, app)
	app.Post(func() { sh.FocusComposer() })
	value := func() string {
		done := make(chan string, 1)
		app.Post(func() { done <- sh.composer.Value() })
		return <-done
	}
	setValue := func(v string) {
		app.Post(func() { sh.composer.SetValue(v) })
	}
	waitValue := func(step, want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if got := value(); got == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: composer = %q, want %q", step, value(), want)
	}
	setValue("/agent spawn reviewer --workspace ./")
	waitValue("typed", "/agent spawn reviewer --workspace ./")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("first Tab", "/agent spawn reviewer --workspace ./alpha/")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("second Tab cycles", "/agent spawn reviewer --workspace ./beta/")
	// A longer prefix narrows to the only match in one Tab.
	setValue("/agent spawn reviewer --workspace ../ho")
	waitValue("typed ../ho", "/agent spawn reviewer --workspace ../ho")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("unique match", "/agent spawn reviewer --workspace ../host/")
	// Not a workspace argument: Tab is not consumed by the path completer.
	setValue("please look at ./alpha")
	waitValue("typed plain", "please look at ./alpha")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	time.Sleep(150 * time.Millisecond)
	if got := value(); !stringsHasPrefix(got, "please look at ") {
		t.Fatalf("plain text must not be path-completed, got %q", got)
	}
}

func stringsHasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

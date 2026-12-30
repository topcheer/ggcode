// concurrent regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package lsp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from issue1273_test.go ----

func TestServerOverridesConcurrentReadWrite(t *testing.T) {
	SetServerOverrides(map[string]config.LSPServerConfig{
		"go": {Binary: "/usr/local/bin/gopls"},
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				SetServerOverrides(map[string]config.LSPServerConfig{
					"go": {Binary: strings.Repeat("x", 1+n%3)},
				})
			}
		}(i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if m := ServerOverrides(); m == nil {
					t.Error("ServerOverrides must never observe a nil map after initialization")
					return
				}
				if _, ok := lookupServerOverride("go"); !ok {
					t.Error("lookupServerOverride must see the configured go override")
					return
				}

				_, _ = ResolveServerForWorkspace(t.TempDir())
			}
		}()
	}
	wg.Wait()

	SetServerOverrides(map[string]config.LSPServerConfig{
		"python": {Binary: "pyright-langserver"},
	})
	if ov, ok := lookupServerOverride("python"); !ok || ov.Binary != "pyright-langserver" {
		t.Fatalf("post-quiescence read-your-writes failed: %+v ok=%v", ov, ok)
	}
}

// ---- from zz_csharp_compat_lock_test.go ----

// writeFakeDotnet installs a fake `dotnet` first on PATH. `new sln` is slow
// (so concurrent callers overlap), logs every invocation, and creates the
// solution file named by -o; `sln add` just logs. Extra shell lines let a
// test turn `new` into a hang.
func writeFakeDotnet(t *testing.T, extraNewBranch string) (logPath, startedMarker, finishedMarker string) {
	t.Helper()
	fakeDir := t.TempDir()
	logPath = filepath.Join(fakeDir, "dotnet.log")
	startedMarker = filepath.Join(fakeDir, "started")
	finishedMarker = filepath.Join(fakeDir, "finished")
	script := "#!/bin/sh\n" +
		"echo \"$1\" >> \"" + logPath + "\"\n" +
		"case \"$1\" in\n" +
		"new)\n" +
		"  touch \"" + startedMarker + "\"\n" +
		"  out=\"\"\n" +
		"  prev=\"\"\n" +
		"  for a in \"$@\"; do\n" +
		"    if [ \"$prev\" = \"-o\" ]; then out=\"$a\"; fi\n" +
		"    prev=\"$a\"\n" +
		"  done\n" +
		extraNewBranch +
		"  : > \"$out/csharp-ls.sln\"\n" +
		"  touch \"" + finishedMarker + "\"\n" +
		"  ;;\n" +
		"sln)\n" +
		"  ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "dotnet"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath, startedMarker, finishedMarker
}

func writeSLNXWorkspace(t *testing.T) string {
	t.Helper()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "Board.slnx"), []byte("<Solution/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "Board.csproj"), []byte("<Project Sdk=\"Microsoft.NET.Sdk\"/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return workspace
}

func countLogLines(t *testing.T, logPath, prefix string) int {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

// Concurrent resolutions of the same .slnx workspace used to run `dotnet new
// sln --force` and `sln add` against each other in one directory. They are
// now serialized per workspace and the late arrivals reuse the result.
func TestCSharpCompatSolutionConcurrentGenerationRunsOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake dotnet is a POSIX shell script")
	}
	// `new` takes 400ms so every concurrent caller is parked on the lock.
	logPath, _, finished := writeFakeDotnet(t, "  sleep 0.4\n")
	workspace := writeSLNXWorkspace(t)
	compatPath := filepath.Join(workspace, ".ggcode", "lsp", "csharp-ls.sln")

	const callers = 4
	results := make([]string, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			args := csharpSolutionArgs(workspace)
			if len(args) != 2 {
				results[i] = fmt.Sprintf("unexpected args %#v", args)
				return
			}
			results[i] = args[1]
		}(i)
	}
	wg.Wait()

	for i, got := range results {
		if got != compatPath {
			t.Fatalf("caller %d got %q, want the shared compat solution %q", i, got, compatPath)
		}
	}
	if _, err := os.Stat(finished); err != nil {
		t.Fatalf("fake dotnet never completed `new sln`: %v", err)
	}
	if n := countLogLines(t, logPath, "new"); n != 1 {
		t.Fatalf("`dotnet new sln` ran %d times for one workspace, want exactly 1 (log: %s)", n, logPath)
	}
}

// A `dotnet` that never returns must not hang the resolution: the call is
// bounded, the process is killed, and the caller falls back to the raw .slnx.
func TestCSharpCompatSolutionTimesOutAndFallsBackToSLNX(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake dotnet is a POSIX shell script")
	}
	// `exec sleep` replaces the shell so the context kill takes out the sleep
	// itself instead of orphaning it. The deadline is generous enough for a
	// loaded machine to fork+exec the script (so the log line is written)
	// while staying far below the 30s hang.
	logPath, started, finished := writeFakeDotnet(t, "  exec sleep 30\n")
	workspace := writeSLNXWorkspace(t)

	oldTimeout := csharpCompatTimeout
	csharpCompatTimeout = 2 * time.Second
	defer func() { csharpCompatTimeout = oldTimeout }()

	start := time.Now()
	args := csharpSolutionArgs(workspace)
	elapsed := time.Since(start)
	if len(args) != 2 || args[0] != "--solution" {
		t.Fatalf("expected --solution args, got %#v", args)
	}
	if args[1] != filepath.Join(workspace, "Board.slnx") {
		t.Fatalf("a timed-out compat generation must fall back to the raw .slnx, got %q", args[1])
	}
	if elapsed > 10*time.Second {
		t.Fatalf("resolution took %s; the 2s dotnet deadline was not enforced", elapsed)
	}
	if countLogLines(t, logPath, "new") != 1 {
		t.Fatalf("expected exactly one `dotnet new sln` attempt, log: %s", logPath)
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("fake dotnet was never started: %v", err)
	}
	if _, err := os.Stat(finished); err == nil {
		t.Fatal("the hung dotnet process completed; it should have been killed at the deadline")
	}
}

// ---- from zz_issue2144_test.go ----

func TestAcquireRejectedAfterShutdownAll(t *testing.T) {
	m := &sessionManager{sessions: make(map[string]*sessionClient), stopCh: make(chan struct{})}
	m.shutdownAll()

	_, err := m.acquire(context.Background(), "/ws", ResolvedServer{Binary: "gopls"})
	if err == nil {
		t.Fatal("acquire after shutdownAll must be rejected (was: orphan session)")
	}
	if !strings.Contains(err.Error(), "shut down") {
		t.Fatalf("rejection must be explicit, got: %v", err)
	}
}

func TestShutdownAllRejectsConcurrentAcquire(t *testing.T) {
	m := &sessionManager{sessions: make(map[string]*sessionClient), stopCh: make(chan struct{})}

	released := make(chan struct{})
	go func() {
		m.mu.Lock()
		close(released)
		<-time.After(50 * time.Millisecond)
		m.mu.Unlock()
	}()
	<-released
	done := make(chan struct{})
	go func() {
		m.shutdownAll()
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	<-done

	if _, err := m.acquire(context.Background(), "/ws", ResolvedServer{Binary: "gopls"}); err == nil {
		t.Fatal("acquire after a completed shutdownAll must be rejected")
	}
}

// ---- from zz_issue3037_test.go ----

func TestIssue3037_O1_ConcurrentParsersKeepTheirOwnNotes(t *testing.T) {
	rawA := []byte(`{"documentChanges":[{"kind":"rename","oldUri":"file:///wsA/old.go","newUri":"file:///wsA/new.go"}]}`)
	rawB := []byte(`{"documentChanges":[{"kind":"create","uri":"file:///wsB/created.go"}]}`)

	var wg sync.WaitGroup
	notes := make([]string, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw := rawA
			if i%2 == 1 {
				raw = rawB
			}
			_, note := parseWorkspaceEdit(raw)
			notes[i] = note
		}(i)
	}
	wg.Wait()
	for i, note := range notes {
		if note == "" {
			t.Fatalf("parse %d lost its note (global-channel race)", i)
		}
		if i%2 == 0 && !strings.Contains(note, "wsA") {
			t.Fatalf("parse %d expected the wsA rename note, got %q", i, note)
		}
		if i%2 == 1 && !strings.Contains(note, "wsB") {
			t.Fatalf("parse %d expected the wsB create note, got %q", i, note)
		}
	}
}

func TestIssue3037_O1_RenameEditsNoteIsPerCall(t *testing.T) {

	_, noted := parseWorkspaceEdit([]byte(`{"documentChanges":[{"kind":"rename","oldUri":"file:///a/old.go","newUri":"file:///a/new.go"}]}`))
	if noted == "" {
		t.Fatal("unsupported parse must yield a note")
	}
	clean := []byte(`{"documentChanges":[{"textDocument":{"uri":"file:///a/a.go"},"edits":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"x"}]}]}`)
	if edits, note := parseWorkspaceEdit(clean); note != "" || len(edits) != 1 {
		t.Fatalf("clean parse must yield 1 edit and no note, got %d edits note=%q", len(edits), note)
	}
}

func TestIssue3037_S2_AwaitProjectReadyTimesOut(t *testing.T) {
	prev := awaitProjectReadyTimeout
	awaitProjectReadyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { awaitProjectReadyTimeout = prev })

	s := &sessionClient{readySignal: make(chan struct{})}
	s.resolved = ResolvedServer{Binary: "csharp-ls"}
	start := time.Now()
	if err := s.awaitProjectReady(context.Background()); err != nil {
		t.Fatalf("timeout fallback must return nil (treat as ready), got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("bounded wait took %s; fallback did not fire", elapsed)
	}
}

func TestIssue3037_S2_AwaitProjectReadyReadySignalStillWins(t *testing.T) {
	s := &sessionClient{readySignal: make(chan struct{})}
	s.resolved = ResolvedServer{Binary: "csharp-ls"}
	close(s.readySignal)
	if err := s.awaitProjectReady(context.Background()); err != nil {
		t.Fatalf("ready signal path must return nil, got %v", err)
	}

	plain := &sessionClient{readySignal: make(chan struct{})}
	plain.resolved = ResolvedServer{Binary: "gopls"}
	if err := plain.awaitProjectReady(context.Background()); err != nil {
		t.Fatalf("gopls-style session must skip waiting, got %v", err)
	}
}

func TestIssue3037_S1_AcquireDoesNotHoldManagerLockAcrossStartClient(t *testing.T) {

	dir := t.TempDir()
	stub := dir + "/slow-server"
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nsleep 1\n"), 0o755); err != nil {
		t.Skipf("cannot create stub server: %v", err)
	}

	m := &sessionManager{sessions: make(map[string]*sessionClient), stopCh: make(chan struct{})}
	defer m.shutdownAll()

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s, err := m.acquire(context.Background(), dir+"/ws"+string(rune('0'+i)), ResolvedServer{Binary: stub})
			if err == nil && s != nil {
				s.touch()
			}
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	if elapsed >= 1900*time.Millisecond {
		t.Fatalf("concurrent cold starts serialized: took %s (lock held across startClient)", elapsed)
	}
}

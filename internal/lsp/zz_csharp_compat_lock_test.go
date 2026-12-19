package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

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

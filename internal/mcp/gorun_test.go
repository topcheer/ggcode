package mcp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseGoRun(t *testing.T) {
	cases := []struct {
		name    string
		command string
		args    []string
		wantOK  bool
		wantSel string
		wantRes []string
	}{
		{name: "module at latest with args", command: "go", args: []string{"run", "gitea.com/gitea/gitea-mcp@latest", "--port", "1"}, wantOK: true, wantSel: "gitea.com/gitea/gitea-mcp@latest", wantRes: []string{"--port", "1"}},
		{name: "module at exact version", command: "go", args: []string{"run", "example.com/m@v1.2.3"}, wantOK: true, wantSel: "example.com/m@v1.2.3"},
		{name: "bare go run", command: "go", args: []string{"run"}, wantOK: false},
		{name: "directory tracks the tree", command: "go", args: []string{"run", "./cmd/server"}, wantOK: false},
		{name: "dot tracks the tree", command: "go", args: []string{"run", "."}, wantOK: false},
		{name: "flags before the package", command: "go", args: []string{"run", "-tags", "x", "example.com/m@v1.0.0"}, wantOK: false},
		{name: "trailing at is not a version", command: "go", args: []string{"run", "example.com/m@"}, wantOK: false},
		{name: "not go", command: "npx", args: []string{"run", "example.com/m@v1.0.0"}, wantOK: false},
		{name: "go with a path", command: "/usr/local/go/bin/go", args: []string{"run", "example.com/m@v1.0.0"}, wantOK: true, wantSel: "example.com/m@v1.0.0"},
	}
	for _, tc := range cases {
		spec, rest, ok := parseGoRun(tc.command, tc.args)
		if ok != tc.wantOK {
			t.Fatalf("%s: ok = %v, want %v", tc.name, ok, tc.wantOK)
		}
		if spec != tc.wantSel {
			t.Fatalf("%s: spec = %q, want %q", tc.name, spec, tc.wantSel)
		}
		if strings.Join(rest, " ") != strings.Join(tc.wantRes, " ") {
			t.Fatalf("%s: rest = %v, want %v", tc.name, rest, tc.wantRes)
		}
	}
}

// fakeGoShim puts a `go` first on PATH that records every invocation and
// fakes the two the precompiler makes: `list -m -json spec` answers a fixed
// version, `build -o <file> spec` writes the file.
func fakeGoShim(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the go shim is a /bin/sh script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "go.log")
	shim := filepath.Join(dir, "go")
	script := "#!/bin/sh\n" +
		"echo \"$*\" >> \"" + log + "\"\n" +
		"case \"$1\" in\n" +
		"  list) echo '{\"Path\":\"example.com/mcp\",\"Version\":\"v1.2.3\"}' ;;\n" +
		"  build) out=\"\"; shift; while [ $# -gt 0 ]; do if [ \"$1\" = \"-o\" ]; then out=\"$2\"; fi; shift; done; echo fake-binary > \"$out\" ;;\n" +
		"esac\n"
	if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func countLines(t *testing.T, path, prefix string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

// Same version string -> one build, every later start runs the cached binary;
// a different version string -> its own binary; `@latest` is resolved to a
// concrete version first so the cache key follows the release.
func TestResolveGoRunBuildsOncePerVersion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	log := fakeGoShim(t)
	ctx := context.Background()
	goArgs := func(spec string) []string { return []string{"run", spec, "--port", "8080"} }

	bin1, rest1, ok, err := resolveGoRun(ctx, "go", goArgs("example.com/mcp@latest"))
	if !ok || err != nil {
		t.Fatalf("first resolve: ok=%v err=%v", ok, err)
	}
	if _, err := os.Stat(bin1); err != nil {
		t.Fatalf("the shim did not write the binary: %v", err)
	}
	if !strings.Contains(bin1, string(filepath.Separator)+"mcp-bin"+string(filepath.Separator)) {
		t.Fatalf("binary must live under the mcp-bin cache: %s", bin1)
	}
	if strings.Join(rest1, " ") != "--port 8080" {
		t.Fatalf("program args = %v, want [--port 8080]", rest1)
	}

	bin2, _, ok, err := resolveGoRun(ctx, "go", goArgs("example.com/mcp@latest"))
	if !ok || err != nil || bin2 != bin1 {
		t.Fatalf("second resolve: ok=%v err=%v bin=%s, want the cached %s", ok, err, bin2, bin1)
	}
	if got := countLines(t, log, "build "); got != 1 {
		t.Fatalf("build invocations = %d, want 1 (the version string did not change)", got)
	}

	bin3, _, ok, err := resolveGoRun(ctx, "go", goArgs("example.com/mcp@v9.9.9"))
	if !ok || err != nil {
		t.Fatalf("exact-version resolve: ok=%v err=%v", ok, err)
	}
	if bin3 == bin1 {
		t.Fatalf("a different version must get its own binary, got %s twice", bin3)
	}
	if got := countLines(t, log, "build "); got != 2 {
		t.Fatalf("build invocations after a new version = %d, want 2", got)
	}
	if got := countLines(t, log, "list "); got != 2 {
		t.Fatalf("`go list` resolutions = %d, want 2 (only the @latest starts resolve)", got)
	}

	// A failed build falls back: ok stays true so the caller keeps `go run`,
	// and the error says what failed.
	t.Setenv("GGCODE_MCP_GORUN", "off")
	if _, _, ok, _ := resolveGoRun(ctx, "go", goArgs("example.com/mcp@v8.8.8")); ok {
		t.Fatal("GGCODE_MCP_GORUN=off must disable precompiling")
	}
}

// The real toolchain builds the tiny testdata package through the same
// cache path and the binary runs; a second call does not rebuild it.
func TestBuildGoRunBinaryRealToolchain(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain on PATH")
	}
	bin := filepath.Join(t.TempDir(), "cache", "server")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := buildGoRunBinary(ctx, bin, "./testdata/gorunserver"); err != nil {
		t.Fatalf("build: %v", err)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil {
		t.Fatalf("run cached binary: %v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "gorun-ok" {
		t.Fatalf("cached binary printed %q, want gorun-ok", out)
	}

	stale := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(bin, stale, stale); err != nil {
		t.Fatal(err)
	}
	if err := buildGoRunBinary(ctx, bin, "./testdata/gorunserver"); err != nil {
		t.Fatalf("second build: %v", err)
	}
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(stale) {
		t.Fatalf("an existing binary must be reused, not rebuilt (mtime = %v)", info.ModTime())
	}
}

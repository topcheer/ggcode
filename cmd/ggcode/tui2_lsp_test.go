package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lsp"
	"github.com/topcheer/ggcode/internal/tui2"
)

// lspScratchWorkspace is a project with Go and Python evidence and a PATH that
// holds only a fake gopls, so the engine finds Go ready and Python missing.
func lspScratchWorkspace(t *testing.T) (workspace, bin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake gopls is a POSIX shell script")
	}
	workspace = t.TempDir()
	files := map[string]string{
		"go.mod":           "module demo\n\ngo 1.22\n",
		"main.go":          "package main\n\nfunc main() {}\n",
		"requirements.txt": "pyright\n",
		"app.py":           "print('hi')\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin = t.TempDir()
	lspWriteExecutable(t, filepath.Join(bin, "gopls"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")
	t.Cleanup(func() { lsp.SetServerOverrides(nil) })
	return workspace, bin
}

func lspWriteExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func lspInfoByID(infos []tui2.LSPServerInfo, id string) *tui2.LSPServerInfo {
	for i := range infos {
		if infos[i].ID == id {
			return &infos[i]
		}
	}
	return nil
}

// TestLSPProviderMapsEngineStates pins the host mapping the /lsp panel reads
// (S5#12): detection's "available" is ready with the resolved binary, a
// missing server with real install commands is "not installed", an
// lsp_servers override is judged by its configured binary (missing = failed,
// runnable = ready) and the echo / Write-Error placeholders of a platform
// without an installer never count as install options.
func TestLSPProviderMapsEngineStates(t *testing.T) {
	ws, bin := lspScratchWorkspace(t)
	infos := lspProvider(ws, false)
	goInfo := lspInfoByID(infos, "go")
	if goInfo == nil || goInfo.State != tui2.LSPReady || goInfo.Binary != "gopls" {
		t.Fatalf("go row = %+v, want ready on the fake gopls", goInfo)
	}
	if len(goInfo.Evidence) == 0 || goInfo.Evidence[0] != "go.mod" {
		t.Fatalf("go evidence = %v", goInfo.Evidence)
	}
	py := lspInfoByID(infos, "python")
	if py == nil || py.State != tui2.LSPNotInstalled || py.Binary != "pyright-langserver" {
		t.Fatalf("python row = %+v, want not installed", py)
	}
	if len(py.InstallOptions) == 0 || !py.InstallOptions[0].Recommended || py.InstallOptions[0].ID != "pyright-user" {
		t.Fatalf("python install options = %+v", py.InstallOptions)
	}
	for _, opt := range py.InstallOptions {
		if !lspInstallableCommand(opt.Command) {
			t.Fatalf("placeholder command offered as installable: %q", opt.Command)
		}
	}
	if lspInfoByID(infos, "typescript") != nil {
		t.Fatal("typescript listed without package.json evidence")
	}

	// An override pointing at a missing binary fails the row; one pointing at
	// an executable makes it ready with that path.
	missing := filepath.Join(ws, "tools", "pyright-langserver")
	lsp.SetServerOverrides(map[string]config.LSPServerConfig{"python": {Binary: missing}})
	py = lspInfoByID(lspProvider(ws, false), "python")
	if py.State != tui2.LSPFailed || !py.Override || py.Binary != missing {
		t.Fatalf("python row with a missing override = %+v", py)
	}
	runnable := filepath.Join(bin, "pyright-langserver")
	lspWriteExecutable(t, runnable, "#!/bin/sh\nexit 0\n")
	lsp.SetServerOverrides(map[string]config.LSPServerConfig{"python": {Binary: runnable}})
	py = lspInfoByID(lspProvider(ws, false), "python")
	if py.State != tui2.LSPReady || !py.Override || py.Binary != runnable {
		t.Fatalf("python row with a runnable override = %+v", py)
	}
	if !lspBinaryRunnable(runnable) || lspBinaryRunnable(missing) || !lspBinaryRunnable("gopls") || lspBinaryRunnable("") {
		t.Fatal("lspBinaryRunnable must follow the engine's executable check")
	}
}

func TestLSPInstallableCommandAndHintMessage(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"go install golang.org/x/tools/gopls@latest", true},
		{"npm install -g typescript-language-server", true},
		{"echo 'Automatic clangd installation is not configured for this OS yet.' >&2; exit 1", false},
		{"Write-Error 'Automatic install is not configured'; exit 1", false},
		{"   ", false},
	} {
		if got := lspInstallableCommand(tc.command); got != tc.want {
			t.Errorf("lspInstallableCommand(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
	for _, tc := range []struct{ hint, want string }{
		{"echo 'clangd is unavailable. Install Xcode first.' >&2; exit 1", "clangd is unavailable. Install Xcode first."},
		{"Write-Error 'Not configured'; exit 1", "Not configured"},
		{"go install golang.org/x/tools/gopls@latest", "go install golang.org/x/tools/gopls@latest"},
		{"", ""},
	} {
		if got := lspHintMessage(tc.hint); got != tc.want {
			t.Errorf("lspHintMessage(%q) = %q, want %q", tc.hint, got, tc.want)
		}
	}
}

// TestLSPInstallRejectsUnknownOptions: the host installer resolves the option
// through the engine; an unknown id or a language without options is refused
// before anything runs.
func TestLSPInstallRejectsUnknownOptions(t *testing.T) {
	ws, _ := lspScratchWorkspace(t)
	if out, err := lspInstall(ws, "go", "no-such-option"); err == nil || !strings.Contains(err.Error(), "no install option") || out != "" {
		t.Fatalf("unknown option: out=%q err=%v", out, err)
	}
	if _, err := lspInstall(ws, "not-a-language", ""); err == nil {
		t.Fatal("an unknown language must be refused")
	}
}

// TestOpenTUIWiresLSPPanel is a source pin (the tui2_pc_wiring_test.go style):
// deleting either line leaves every test green while /lsp loses its engine.
func TestOpenTUIWiresLSPPanel(t *testing.T) {
	body := runOpenTUISource(t)
	// gofmt realigns a literal's values whenever a neighbouring field changes;
	// the pin is about the wiring, not the column width.
	body = regexp.MustCompile(`[ \t]+`).ReplaceAllString(body, " ")
	for _, line := range []string{"LSPProvider: lspProvider,", "OnLSPInstall: lspInstall,"} {
		if !strings.Contains(body, line) {
			t.Fatalf("runOpenTUI must wire the /lsp panel: %s missing", strings.TrimSpace(line))
		}
	}
}

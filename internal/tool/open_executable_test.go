package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestOpenExecutesPath: the system opener runs or installs scripts, app
// bundles and installers instead of displaying them; documents, extension-less
// files and http(s) URLs are not executable however their path ends.
func TestOpenExecutesPath(t *testing.T) {
	runs := map[string]string{
		"/tmp/install.command":          ".command",
		"setup.sh":                      ".sh",
		"deploy.BASH":                   ".bash",
		"run.zsh":                       ".zsh",
		"/Applications/Foo.app":         ".app",
		"pkg/install.pkg":               ".pkg",
		"mountain.dmg":                  ".dmg",
		"kill.scpt":                     ".scpt",
		"clean.workflow":                ".workflow",
		"/tmp/x.tool":                   ".tool",
		"term.terminal":                 ".terminal",
		"x.action":                      ".action",
		"x.fish":                        ".fish",
		"x.scptd":                       ".scptd",
		`C:\tools\setup.exe`:            ".exe",
		"run.bat":                       ".bat",
		"x.cmd":                         ".cmd",
		"setup.msi":                     ".msi",
		"script.ps1":                    ".ps1",
		"x.vbs":                         ".vbs",
		"x.scr":                         ".scr",
		"file:///Users/me/evil.command": ".command",
	}
	for target, wantExt := range runs {
		ext, ok := openExecutesPath(target)
		if !ok {
			t.Errorf("openExecutesPath(%q) = not executable, want %s", target, wantExt)
			continue
		}
		if ext != wantExt {
			t.Errorf("openExecutesPath(%q) = %q want %q", target, ext, wantExt)
		}
	}
	for _, target := range []string{
		"notes.txt", "main.go", "report.pdf", "image.png", "README", "/tmp/noext",
		"install.sh.bak", "notes.command.txt",
		"https://example.com/download/x.sh", "http://x/y.command", "HTTPS://example.com/z.app",
	} {
		if ext, ok := openExecutesPath(target); ok {
			t.Errorf("openExecutesPath(%q) runs it (%s), want a plain open", target, ext)
		}
	}
}

// TestDesktopOpenOfExecutableNeedsConfirm: `open` of a script / app / installer
// and any `open -a Terminal` are gated like the other risky actions (refused
// before anything runs); documents and URLs keep opening without confirmation.
func TestDesktopOpenOfExecutableNeedsConfirm(t *testing.T) {
	tool := DesktopControlTool{}
	ctx := context.Background()
	for _, in := range []string{
		`{"action":"open","text":"/tmp/install.command"}`,
		`{"action":"open","app":"Terminal","text":"/tmp/notes.txt"}`,
		`{"action":"open","app":"iTerm","text":"~/x.sh"}`,
		`{"action":"open","text":"file:///Users/me/evil.command"}`,
	} {
		res, err := tool.Execute(ctx, json.RawMessage(in))
		if err != nil {
			t.Fatalf("Execute %s: unexpected error %v", in, err)
		}
		if !res.IsError || !strings.Contains(res.Content, "confirm_risky=true") {
			t.Errorf("%s: got %+v want a confirm_risky refusal", in, res)
		}
	}
	// dry_run previews the verdict without opening anything.
	for _, in := range []string{
		`{"action":"open","text":"/tmp/notes.txt","dry_run":true}`,
		`{"action":"open","text":"https://example.com/download/x.sh","dry_run":true}`,
		`{"action":"open","app":"Safari","text":"https://example.com","dry_run":true}`,
	} {
		res, err := tool.Execute(ctx, json.RawMessage(in))
		if err != nil || res.IsError {
			t.Fatalf("%s: err=%v res=%+v", in, err, res)
		}
		if strings.Contains(res.Content, "would require confirm_risky") {
			t.Errorf("%s is gated: %q", in, res.Content)
		}
	}
}

// TestOpenEditorRefusesToRunExecutableViaOpener: when the requested editor is
// not a known editor and open_editor falls back to the platform opener, a
// script must not be handed to it (open x.command runs it in Terminal).
func TestOpenEditorRefusesToRunExecutableViaOpener(t *testing.T) {
	editor := "open"
	if runtime.GOOS == "windows" {
		editor = "start"
	} else if runtime.GOOS != "darwin" {
		if _, err := exec.LookPath("xdg-open"); err != nil {
			t.Skip("no platform opener (xdg-open) on this system")
		}
	}
	path := filepath.Join(t.TempDir(), "install.command")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, info := buildEditorCommand(editor, path, 0, 0); !info.platformOpener {
		t.Skipf("editor %q is not the platform opener on %s", editor, runtime.GOOS)
	}
	input, _ := json.Marshal(map[string]any{"path": path, "editor": editor})
	res, err := OpenEditorTool{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: unexpected error %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "refused") || !strings.Contains(res.Content, ".command") {
		t.Errorf("script via platform opener: got %+v want a refusal naming the extension", res)
	}
}

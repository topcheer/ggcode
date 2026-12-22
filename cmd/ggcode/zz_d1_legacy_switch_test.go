package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/uilang"
)

// Phase 3 D1: cmd/ggcode no longer depends on the legacy Bubble Tea package
// (internal/tui). Only internal/citestselect still names it, and that
// reference goes with the package itself (B4).
func TestCmdGgcodeNoLongerImportsLegacyTUI(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "github.com/topcheer/ggcode/internal/tui" {
				t.Fatalf("%s still imports the legacy Bubble Tea package", name)
			}
		}
	}
	if checked < 50 {
		t.Fatalf("scanned only %d files - the package directory moved?", checked)
	}
}

// The Bubble Tea picker and wizard entry points are gone from the package.
func TestLegacyPickerAndWizardEntryPointsRemoved(t *testing.T) {
	for _, name := range []string{"resume_picker.go", "resume_picker_test.go"} {
		if _, err := os.Stat(name); err == nil {
			t.Fatalf("%s must be removed with the Bubble Tea picker", name)
		}
	}
	src, err := os.ReadFile("root.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"legacyBubbleTeaFrontend", "runOnboardAndRestart", "pickResumeSession(", "toTuiMCPInfos", "tuiWebchatSender"} {
		if strings.Contains(string(src), gone) {
			t.Fatalf("root.go still references the removed legacy symbol %q", gone)
		}
	}
	if !strings.Contains(string(src), "normalizeTUIFrontend(tuiFrontendFlag)") {
		t.Fatal("run() must validate the deprecated --tui flag before starting a frontend")
	}
}

// The plain HOME warning keeps the removed prompt's contract: title and
// message from the catalog, EOF continues, only y/yes continues otherwise.
func TestConfirmHomeDirPlainMatchesLegacyContract(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"y\n", true}, {"YES \n", true}, {"n\n", false}, {"\n", false}, {"", true}, {"maybe\n", false},
	}
	for _, tc := range cases {
		var out bytes.Buffer
		prevIn, prevOut := plainOnboardStdin, plainOnboardStdout
		plainOnboardStdin, plainOnboardStdout = strings.NewReader(tc.in), &out
		got := confirmHomeDirPlain(uilang.LangEnglish)
		plainOnboardStdin, plainOnboardStdout = prevIn, prevOut
		if got != tc.want {
			t.Fatalf("confirmHomeDirPlain(%q) = %v, want %v", tc.in, got, tc.want)
		}
		if !strings.Contains(out.String(), plainCatalogs[uilang.LangEnglish]["home.warn.title"]) ||
			!strings.Contains(out.String(), plainCatalogs[uilang.LangEnglish]["home.warn.message"]) ||
			!strings.Contains(out.String(), "Continue in HOME directory? [y/N]: ") {
			t.Fatalf("transcript must carry the title, the message and the prompt, got %q", out.String())
		}
	}
	for _, lang := range []uilang.Language{uilang.LangEnglish, uilang.LangZhCN} {
		var out bytes.Buffer
		prevIn, prevOut := plainOnboardStdin, plainOnboardStdout
		plainOnboardStdin, plainOnboardStdout = strings.NewReader("n\n"), &out
		confirmHomeDirPlain(lang)
		plainOnboardStdin, plainOnboardStdout = prevIn, prevOut
		if !strings.Contains(out.String(), plainCatalogs[lang]["home.warn.title"]) || strings.TrimSpace(plainCatalogs[lang]["home.warn.title"]) == "" {
			t.Fatalf("%v: the HOME warning title must come from the plain catalog", lang)
		}
	}
}

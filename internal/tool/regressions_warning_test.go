// warning regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/memory"
)

// ---- from conflict_detect_issue1041_test.go ----

func TestFormatConflictWarning_multipleWithUnclosed(t *testing.T) {
	regions := []ConflictRegion{
		{StartLine: 3, EndLine: 7, Branch1: "HEAD", Branch2: "dev"},
		{StartLine: 10, EndLine: 0, Branch1: "HEAD", Branch2: "", Unclosed: true},
	}
	warning := FormatConflictWarning(regions)
	if !strings.Contains(warning, "2 unresolved merge conflicts") {
		t.Errorf("warning should mention multiple conflicts: %q", warning)
	}

	if !strings.Contains(warning, "unclosed") {
		t.Errorf("warning should mention unclosed conflict: %q", warning)
	}
	if strings.Contains(warning, "Lines 10-0") {
		t.Errorf("warning should NOT contain 'Lines 10-0': %q", warning)
	}
}

func TestDetectMergeConflicts_consecutiveStartMarkers(t *testing.T) {
	content := "package main\n\n<<<<<<< HEAD\nprintln(\"first\")\n<<<<<<< HEAD\nprintln(\"second\")\n"
	regions := DetectMergeConflicts(content)
	if len(regions) != 2 {
		t.Fatalf("expected 2 regions (consecutive starts), got %d", len(regions))
	}

	if !regions[0].Unclosed {
		t.Errorf("first region should be Unclosed: %+v", regions[0])
	}
	if regions[0].StartLine != 3 {
		t.Errorf("first region StartLine: expected 3, got %d", regions[0].StartLine)
	}

	if !regions[1].Unclosed {
		t.Errorf("second region should be Unclosed: %+v", regions[1])
	}
	if regions[1].StartLine != 5 {
		t.Errorf("second region StartLine: expected 5, got %d", regions[1].StartLine)
	}
}

// ---- from zz_issue2269_test.go ----

func TestIssue2269CleanRangeNoWarning(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "clean.go")
	if err := os.WriteFile(p, []byte("package main\n\nfunc f() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readFileRangeStreaming(p, 1, 10, readFileRangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "[WARNING]") {
		t.Error("clean file must not carry a conflict warning")
	}
}

func TestIssue2269LoneMarkersNoWarning(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "doc.md")
	body := "Title\n=======\n\nsome text\n\nquoted >>>>>>> arrow\n\nmore\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readFileRangeStreaming(p, 1, 20, readFileRangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "[WARNING]") {
		t.Error("lone ======= / >>>>>>> outside a region must stay quiet")
	}
}

func TestIssue2269StreamingConflictGuardFires(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.go")
	var sb strings.Builder
	sb.WriteString("package main\n")
	for i := 0; i < 50; i++ {
		sb.WriteString("// filler line to grow the file past trivial size\n")
	}
	sb.WriteString("<<<<<<< HEAD\n")
	sb.WriteString("ours\n")
	sb.WriteString("=======\n")
	sb.WriteString("theirs\n")
	sb.WriteString(">>>>>>> dev\n")
	if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readFileRangeStreaming(p, 40, 20, readFileRangeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "[WARNING]") || !strings.Contains(got, "conflict") {
		t.Errorf("streaming read with conflict markers must carry the warning, got tail: %q", tailN(got, 200))
	}

	if !strings.Contains(got, "<<<<<<< HEAD") {
		t.Error("marker line should still be visible in output")
	}
}

func tailN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// ---- from zz_issue5121_test.go ----

// #5121: snapshot-style keys that deliberately overwrite the same key each
// round (r488 contract: intentional update with .history archival) must not
// emit the duplicate warning on every save. Near-duplicate DIFFERENT keys
// must keep firing.
func TestIssue5121SameKeySnapshotOverwriteNoDupWarning(t *testing.T) {
	withTestHome(t)
	am := memory.NewAutoMemory()
	defer os.RemoveAll(am.Dir())

	projectDir := createTestProjectDir(t)
	pm := memory.NewProjectAutoMemory(projectDir)
	if pm == nil {
		t.Fatal("expected non-nil project memory")
	}

	tol := NewSaveMemoryTool(am, pm)

	save := func(key, content string) string {
		t.Helper()
		input, _ := json.Marshal(map[string]string{"key": key, "content": content})
		result, err := tol.Execute(context.Background(), input)
		if err != nil {
			t.Fatalf("Execute(%q): %v", key, err)
		}
		if result.IsError {
			t.Fatalf("Execute(%q) unexpected error: %s", key, result.Content)
		}
		return result.Content
	}

	// Acceptance 1: same snapshot key saved N times with CHANGING content
	// -> zero duplicate warnings across all rounds.
	for i := 0; i < 4; i++ {
		out := save("pool-snapshot", fmt.Sprintf("round %d: entries=%d, drift=%d", i, 40+i, i))
		if strings.Contains(out, "Warning: memory") || strings.Contains(out, "duplicate") {
			t.Fatalf("round %d: same-key snapshot refresh leaked duplicate warning:\n%s", i, out)
		}
		// The overwrite must still be real: current file carries round i.
		data, err := os.ReadFile(filepath.Join(pm.Dir(), "pool-snapshot.md"))
		if err != nil {
			t.Fatalf("round %d: current file missing: %v", i, err)
		}
		if !strings.Contains(string(data), fmt.Sprintf("round %d", i)) {
			t.Fatalf("round %d: current file not refreshed: %q", i, string(data))
		}
	}

	// Optional-differentiator face from the issue: content-identical same-key
	// save (no-op rewrite) may still warn - pin that it DOES.
	out := save("pool-snapshot", "round 3: entries=43, drift=3")
	if !strings.Contains(out, "Warning: memory") {
		t.Errorf("no-op identical rewrite should keep the duplicate warning, got:\n%s", out)
	}

	// Acceptance 2: near-duplicate DIFFERENT key (3 tokens sharing 2 with the
	// existing key -> jaccard 0.67 >= 0.6 threshold) -> warning still fires.
	out = save("pool-snapshot-archive", "round 4: entries=44, drift=4")
	if !strings.Contains(out, "Warning: memory") || !strings.Contains(out, "very similar") {
		t.Errorf("near-duplicate different key must still warn, got:\n%s", out)
	}
}

// ---- from zz_issue5130_test.go ----

// Issue #5130 face 3: a multi-line replacement that ADDS a struct field
// keeps the declaration line intact, yet the #4796 warning misfired because
// the declaration regex match is a truncated prefix ("type X struct",
// stopping at \b before the brace) compared against FULL new-text lines.
// Repro from the reporter: duplicate_check.go field-add during #5121.
func TestIssue5130FieldAddNoSwallowWarning(t *testing.T) {
	oldText := "type DuplicateCheck struct {\n\tSimilarTo       string\n\tSimilarity      float64\n\tExistingContent string\n}"
	newText := "type DuplicateCheck struct {\n\tSimilarTo       string\n\tSimilarity      float64\n\tExistingContent string\n\n\t// SameKey marks an exact same-key hit.\n\tSameKey bool\n}"
	if w := swallowedDeclarationWarning(oldText, newText); w != "" {
		t.Fatalf("field-add with declaration line preserved must NOT warn, got: %s", w)
	}
}

// A genuinely swallowed declaration (renamed/replaced) must still warn.
func TestIssue5130TrueSwallowStillWarns(t *testing.T) {
	oldText := "type GoneStruct struct {\n\tA string\n}"
	newText := "type Replacement struct {\n\tA string\n}"
	w := swallowedDeclarationWarning(oldText, newText)
	if w == "" {
		t.Fatal("a deleted declaration must still warn")
	}
	if !strings.Contains(w, "type GoneStruct struct") {
		t.Errorf("warning should name the vanished declaration, got: %s", w)
	}
}

// Boundary guard: a kept line whose text merely STARTS with the truncated
// match (different identifier) must NOT count as preserved.
func TestIssue5130PrefixBoundaryNotKept(t *testing.T) {
	oldText := "type Foo struct {\n\tA string\n}"
	newText := "type Foo structExtra {\n\tA string\n}"
	if w := swallowedDeclarationWarning(oldText, newText); w == "" {
		t.Fatal("type Foo struct{ swallowed while Foo structExtra{ exists must still warn (word-boundary prefix match)")
	}
}

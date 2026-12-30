// empty regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from issue1006_1007_test.go ----

func TestIssue1007PythonInitPyRealNewline(t *testing.T) {
	dir := t.TempDir()
	tool := ScaffoldProject{WorkingDir: dir}
	input := scaffoldMustMarshal(t, map[string]interface{}{
		"language":     "python",
		"project_name": "myapp",
		"output_dir":   dir,
	})
	if _, err := tool.Execute(context.Background(), input); err != nil {
		t.Fatalf("scaffold failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "myapp", "__init__.py"))
	if err != nil {
		t.Fatalf("read __init__.py: %v", err)
	}
	got := string(data)
	if strings.Contains(got, `\n`) {
		t.Errorf("__init__.py contains literal backslash-n: %q", got)
	}
	if !strings.HasSuffix(got, "package.\"\"\"\n") {
		t.Errorf("__init__.py must end with docstring + real newline, got %q", got)
	}
}

func TestIssue1006ParseGitBlameTrailingEmptyLine(t *testing.T) {

	out := "a1b2c3d 1 1\nauthor Alice\nauthor-mail <a@x.com>\nauthor-time 1700000000\nauthor-tz +0800\nsummary init\n\tline one\n\n"
	if m := parseGitBlame([]byte(out)); len(m) == 0 || m[1].author == "" {
		t.Errorf("expected blame for line 1 with author, got %v", m)
	}

	if m := parseGitBlame([]byte("")); len(m) != 0 {
		t.Errorf("empty input must yield no entries, got %v", m)
	}
	if m := parseGitBlame([]byte("\n")); len(m) != 0 {
		t.Errorf("newline-only input must yield no entries, got %v", m)
	}
}

// ---- from zz_3398_hardening_test.go ----

func TestClickEffectNote_EmptyBaselineNeverConfirms(t *testing.T) {
	note := clickEffectNote("", "https://example.com/after", "", "")
	if strings.Contains(note, "effect: confirmed") {
		t.Fatalf("empty baseline must not confirm navigation, got: %q", note)
	}
	if !strings.Contains(note, "no observable effect") {
		t.Fatalf("empty baseline should fall through to the guidance note, got: %q", note)
	}
}

func TestClickEffectNote_RealNavigationStillConfirms(t *testing.T) {
	note := clickEffectNote("https://example.com/before", "https://example.com/after", "", "")
	if !strings.Contains(note, "effect: confirmed (navigation to https://example.com/after)") {
		t.Fatalf("genuine navigation must still confirm, got: %q", note)
	}
}

func TestClickEffectNote_UnchangedAriaFalseMustNotConfirm(t *testing.T) {
	note := clickEffectNote("https://example.com/page", "https://example.com/page", "false", "false")
	if strings.Contains(note, "effect: confirmed") {
		t.Fatalf("#3407: unchanged aria-expanded=\"false\" must not confirm (zero-evidence marker), got: %q", note)
	}
	if !strings.Contains(note, "no observable effect") {
		t.Fatalf("swallowed click should produce guidance, got: %q", note)
	}
}

func TestClickEffectNote_StateExpandConfirms(t *testing.T) {
	note := clickEffectNote("https://example.com/page", "https://example.com/page", "false", "true")
	if !strings.Contains(note, "effect: confirmed (state: true)") {
		t.Fatalf("false->true expansion must confirm, got: %q", note)
	}
}

func TestClickEffectNote_StateCollapseStillConfirms(t *testing.T) {
	note := clickEffectNote("https://example.com/page", "https://example.com/page", "true", "false")
	if !strings.Contains(note, "effect: confirmed (state: false)") {
		t.Fatalf("true->false collapse is a genuine effect and must confirm, got: %q", note)
	}
}

func TestClickEffectNote_StateAppearingConfirms(t *testing.T) {
	note := clickEffectNote("https://example.com/page", "https://example.com/page", "", "true")
	if !strings.Contains(note, "effect: confirmed (state: true)") {
		t.Fatalf("absent->present state change must confirm, got: %q", note)
	}
}

func TestClickEffectNote_StateReadFailureNeverConfirms(t *testing.T) {
	note := clickEffectNote("https://example.com/page", "https://example.com/page", "false", "")
	if strings.Contains(note, "effect: confirmed") {
		t.Fatalf("state read failure must not confirm, got: %q", note)
	}
}

// ---- from zz_issue4700_test.go ----

func TestIssue4700_EmptyEnumCandidateDoesNotPanic(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"mode":{"type":"string","enum":["","on","off"]},"required":["mode"]}}`)

	out := CoerceEnumValues(schema, []byte(`{"mode":"x"}`))
	if got := string(out); got != `{"mode":"x"}` {
		t.Errorf("single-char value should stay uncorrected, got %s", got)
	}

	out = CoerceEnumValues(schema, []byte(`{"mode":""}`))
	if got := string(out); got != `{"mode":""}` {
		t.Errorf("empty provided value should stay untouched (exact match), got %s", got)
	}

	out = CoerceEnumValues(schema, []byte(`{"mode":"OFF"}`))
	if got := string(out); got != `{"mode":"off"}` {
		t.Errorf("case correction should still apply, got %s", got)
	}
}

// ---- from zz_issue4735_test.go ----

func TestIssue4735_EmptyCacheKeepsExcluded(t *testing.T) {
	dir := t.TempDir()
	m := NewCodeIndexManager(dir)

	m.loadDiskCache()
	m.mu.RLock()
	ready := m.ready
	m.mu.RUnlock()
	if ready {
		t.Fatal("missing cache must leave manager not-ready")
	}
	_ = filepath.Join(dir, "unused")
}

func TestIssue4735_LoadDiskCachePublishesExcludedUnderLock(t *testing.T) {
	dir := t.TempDir()
	m := NewCodeIndexManager(dir)

	pi := persistedIndex{
		Version:   codeIndexVersion,
		UpdatedAt: time.Now(),
		Docs: []persistedDoc{{
			Path: "a.go", TF: map[string]int{"main": 1}, Length: 10, Mtime: time.Now().Unix()}},
		Excluded: []persistedExcluded{
			{Path: "big/generated.go", Mtime: 111},
			{Path: "big/vendor.go", Mtime: 222},
		},
	}
	data, err := json.Marshal(pi)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(m.indexPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.indexPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	m.loadDiskCache()

	m.mu.RLock()
	got := len(m.budgetExcluded)
	m.mu.RUnlock()
	if got != 2 {
		t.Fatalf("budgetExcluded must be restored from disk cache, got %d entries", got)
	}
	if !m.ready {
		t.Fatal("index must be ready after loadDiskCache")
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); m.loadDiskCache() }()
		go func() { defer wg.Done(); m.Search("main", 10) }()
	}
	wg.Wait()
}

// ---- from zz_issue4901_test.go ----

func TestIssue4901_EmptyDeviceGuardAtDispatch(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("iOS backend is darwin-only")
	}
	tool := &MobileDeviceTool{ios: &iosBackend{}}

	for _, action := range []string{"launch", "screenshot", "list_apps", "logs"} {
		input, _ := json.Marshal(map[string]any{
			"action":      action,
			"platform":    "ios",
			"bundle_id":   "com.example.app",
			"description": "probe",
		})
		res, err := tool.Execute(context.Background(), input)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", action, err)
		}
		if !res.IsError {

			t.Skipf("a booted iOS simulator exists on this host; guard not reachable for %s", action)
		}
		if !strings.Contains(res.Content, "no connected/booted device") {
			t.Fatalf("%s: expected the #4901 guard message, got: %s", action, res.Content)
		}

		if strings.Contains(res.Content, "Invalid device") {
			t.Fatalf("%s: guard failed, simctl error leaked: %s", action, res.Content)
		}
	}
}

// ---- from zz_provenance_erasure_test.go ----

func TestProvenanceHeaderAggregates(t *testing.T) {
	h := provenanceHeader(map[string]int{"web_fetch": 3, "browser": 1})
	if !strings.Contains(h, "4 external-source call(s)") {
		t.Fatalf("must aggregate the total, got %q", h)
	}
	if !strings.Contains(h, "web_fetch x3") || !strings.Contains(h, "browser x1") {
		t.Fatalf("must list per-tool counts, got %q", h)
	}
	if !strings.HasPrefix(h, "[provenance:") {
		t.Fatalf("header form, got %q", h)
	}
}

func TestProvenanceHeaderEmptyNoChange(t *testing.T) {
	if provenanceHeader(nil) != "" || provenanceHeader(map[string]int{}) != "" {
		t.Fatal("no external sources must produce zero header (common case unchanged)")
	}
}

func TestProvenanceHeaderDeterministic(t *testing.T) {
	a := provenanceHeader(map[string]int{"z_tool": 1, "a_tool": 1})
	b := provenanceHeader(map[string]int{"a_tool": 1, "z_tool": 1})
	if a != b {
		t.Fatalf("header must be deterministic:\n%q\n%q", a, b)
	}
}

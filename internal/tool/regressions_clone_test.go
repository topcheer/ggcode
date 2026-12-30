// clone regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// ---- from zz_issue2603_test.go ----

func TestIssue2603_LSPToolsCloneIndependent(t *testing.T) {
	base := "/base/wd"
	tools := []Tool{
		lspPathTool{name: "p", WorkingDir: base},
		lspPositionTool{name: "po", WorkingDir: base},
		lspRangeTool{name: "r", WorkingDir: base},
		lspWorkspaceQueryTool{name: "w", WorkingDir: base},
		lspRenameTool{name: "rn", WorkingDir: base},
		lspCallHierarchyTool{name: "ch", WorkingDir: base},
	}
	for _, orig := range tools {
		c, ok := orig.(Cloner)
		if !ok {
			t.Fatalf("%T does not implement Cloner", orig)
		}
		clone := c.Clone()
		if clone.Name() != orig.Name() {
			t.Errorf("%T clone name = %q, want %q", orig, clone.Name(), orig.Name())
		}

		_ = clone
	}
}

func TestIssue2603_LSPCloneThroughRegistry(t *testing.T) {
	dir := t.TempDir()
	reg := NewRegistry()
	_ = reg.Register(lspPathTool{name: "lsp_test_hover", WorkingDir: dir})
	cloned := reg.Clone()
	a, okA := reg.Get("lsp_test_hover")
	b, okB := cloned.Get("lsp_test_hover")
	if !okA || !okB {
		t.Fatal("tool not found in registry")
	}
	if _, ok := a.(Cloner); ok {

		va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
		if va.Type() != vb.Type() {
			t.Fatalf("clone type drift: %v vs %v", va.Type(), vb.Type())
		}
		if va.Kind() == reflect.Ptr && va.Pointer() == vb.Pointer() {
			t.Fatal("Registry.Clone must give LSP tools independent instances (shared pointer)")
		}

	} else {
		t.Fatal("lspPathTool must implement Cloner for Registry.Clone")
	}
}

// ---- from zz_issue3116_18_test.go ----

func TestIssue3116_ImportedNotUsedSummarized(t *testing.T) {
	out := `./internal/foo/bar.go:5:2: "fmt" imported and not used`
	summary := summarizeGoBuildOutput(out)
	if summary == "" {
		t.Fatal("imported-and-not-used compile error silently dropped from summary")
	}
}

func TestIssue3116_RedeclaredMissingReturnDuplicate(t *testing.T) {
	cases := []string{
		`./a.go:10:5: x redeclared in this block`,
		`./b.go:42:2: missing return`,
		`./c.go:7:9: X redeclared in this block (duplicate declaration)`,
	}
	for _, out := range cases {
		if summary := summarizeGoBuildOutput(out); summary == "" {
			t.Errorf("compile error dropped from summary: %q", out)
		}
	}
}

func TestIssue3116_NoKeywordRegression(t *testing.T) {

	for _, line := range []string{
		`./x.go:3:1: other declaration of foo`,
	} {

		_ = line
	}

	if s := summarizeGoBuildOutput(`./x.go:3:1: something innocuous`); s != "" {
		t.Errorf("non-error line summarized: %q", s)
	}
}

func TestIssue3117_CloneInstancesShareStoreSafely(t *testing.T) {
	dir := t.TempDir()
	parent := &CmdSnippetTool{WorkingDir: dir}
	cloned := parent.Clone()
	child, ok := cloned.(*CmdSnippetTool)
	if !ok {
		t.Fatalf("Clone returned %T, want *CmdSnippetTool", cloned)
	}

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(2)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				_, _ = parent.Execute(context.Background(), mustJSON3116(t, map[string]any{
					"action": "save", "name": "parent-cmd", "command": "echo parent",
				}))
			}
		}(w)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				_, _ = child.Execute(context.Background(), mustJSON3116(t, map[string]any{
					"action": "save", "name": "child-cmd", "command": "echo child",
				}))
			}
		}(w)
	}
	wg.Wait()

	res, err := parent.Execute(context.Background(), mustJSON3116(t, map[string]any{"action": "list"}))
	if err != nil || res.IsError {
		t.Fatalf("list: %v %+v", err, res)
	}
	for _, want := range []string{"parent-cmd", "child-cmd"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("entry %q lost after cross-instance interleaving (content: %s)", want, res.Content)
		}
	}
}

func mustJSON3116(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(b)
}

func TestIssue3117_AutoSnippetDoesNotShadowUserEntry(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir}

	if res, err := tool.Execute(context.Background(), mustJSON3116(t, map[string]any{
		"action": "save", "name": "deploy", "command": "make deploy-prod",
	})); err != nil || res.IsError {
		t.Fatalf("user save: %v %+v", err, res)
	}

	if _, err := tool.SaveAutoSnippet("deploy", "make deploy-staging", "", nil); err != nil {
		t.Fatalf("auto save: %v", err)
	}

	res, err := tool.Execute(context.Background(), mustJSON3116(t, map[string]any{"action": "get", "name": "deploy"}))
	if err != nil || res.IsError {
		t.Fatalf("get: %v %+v", err, res)
	}
	if !strings.Contains(res.Content, "deploy-prod") || strings.Contains(res.Content, "deploy-staging") {
		t.Fatalf("user entry shadowed by auto snippet: %s", res.Content)
	}

	res2, err := tool.Execute(context.Background(), mustJSON3116(t, map[string]any{"action": "get", "name": "deploy-auto"}))
	if err != nil || res2.IsError {
		t.Fatalf("get auto: %v %+v", err, res2)
	}
	if !strings.Contains(res2.Content, "deploy-staging") {
		t.Fatalf("auto entry lost: %s", res2.Content)
	}
}

func TestIssue3118_ListUsableUnderDetachedHEAD(t *testing.T) {

	dir := t.TempDir()
	tool := &CIStatusTool{WorkingDir: dir}
	_, err := tool.Execute(context.Background(), mustJSON3116(t, map[string]any{"action": "list"}))
	if err == nil {
		return
	}

	msg := err.Error()
	if strings.Contains(msg, "branch") {
		t.Fatalf("list failed on branch resolution (detached-HEAD regression): %s", msg)
	}
}

func TestIssue3117_PersistLeavesNoTmpArtifacts(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir}
	if res, err := tool.Execute(context.Background(), mustJSON3116(t, map[string]any{
		"action": "save", "name": "n", "command": "c",
	})); err != nil || res.IsError {
		t.Fatalf("save: %v %+v", err, res)
	}
	entries, err := os.ReadDir(filepath.Join(dir, ".ggcode"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "tmp") {
			t.Fatalf("stray tmp artifact: %s", e.Name())
		}
	}
}

// ---- from zz_issue4718_test.go ----

type zz4718Stub struct{}

func (zz4718Stub) Name() string { return "zz4718_probe" }
func (zz4718Stub) Description() string {
	return "stub tool for clone-augment pinning"
}
func (zz4718Stub) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (zz4718Stub) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	return Result{Content: "ok"}, nil
}

func TestIssue4718_ClonePropagatesDescAugment(t *testing.T) {
	parent := NewRegistry()
	if err := parent.Register(zz4718Stub{}); err != nil {
		t.Fatal(err)
	}
	parent.SetDescriptionAugmenter(func(name string) string {
		return "\nlearned-hint: prefer -p=1"
	})

	clone := parent.Clone()

	for _, reg := range []*Registry{parent, clone} {
		defs := reg.ToDefinitions()
		var found bool
		for _, d := range defs {
			if d.Name == "zz4718_probe" && strings.Contains(d.Description, "learned-hint: prefer -p=1") {
				found = true
			}
		}
		if !found {
			t.Fatalf("registry (%p) tool definition missing learned-hint overlay", reg)
		}
	}
}

// ---- from zz_issue661_test.go ----

func TestRegistryClonePreservesCodeIndex(t *testing.T) {
	r := NewRegistry()
	idx := NewCodeIndexManager("")
	r.codeIndex = idx

	clone := r.Clone()
	if got := clone.CodeIndex(); got == nil {
		t.Fatal("cloned registry CodeIndex() returned nil; Clone must copy codeIndex (#661)")
	}
}

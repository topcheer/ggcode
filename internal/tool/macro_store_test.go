package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A session that touched the (empty) store before another session defined a
// macro used to keep answering "no macros saved yet" until it restarted: the
// cache was loaded once per process and never re-read.
func TestMacroStoreSeesAnotherSessionsDefinition(t *testing.T) {
	dir := t.TempDir()
	readOnlyToolNames["zz_probe"] = true
	t.Cleanup(func() { delete(readOnlyToolNames, "zz_probe") })

	stale := &MacroTool{WorkingDir: dir}
	if got := macroExec(t, stale, `{"action":"list"}`); !strings.Contains(got.Content, "no macros") {
		t.Fatalf("precondition: empty store, got %q", got.Content)
	}

	// "Another session": a separate instance on the same workspace.
	other := &MacroTool{WorkingDir: dir, Registry: newProbeRegistry(t)}
	def := macroExec(t, other, `{"action":"define","name":"shared-macro","steps":[{"tool":"zz_probe"}]}`)
	if def.IsError {
		t.Fatalf("define failed: %s", def.Content)
	}

	lst := macroExec(t, stale, `{"action":"list"}`)
	if !strings.Contains(lst.Content, "shared-macro") {
		t.Fatalf("stale instance must see the macro defined by another session, got %q", lst.Content)
	}
	get := macroExec(t, stale, `{"action":"get","name":"shared-macro"}`)
	if get.IsError {
		t.Fatalf("get must see it too: %s", get.Content)
	}

	// And the reverse: a deletion by the other session disappears here.
	if del := macroExec(t, other, `{"action":"delete","name":"shared-macro"}`); del.IsError {
		t.Fatalf("delete failed: %s", del.Content)
	}
	if lst = macroExec(t, stale, `{"action":"list"}`); !strings.Contains(lst.Content, "no macros") {
		t.Fatalf("deleted macro must vanish from the stale instance, got %q", lst.Content)
	}
}

// The agent rebinds a tool's WorkingDir after enter_worktree; the store path
// used to be memoized on first use, so a define after the switch landed in the
// previous tree's .ggcode and the new tree's macros were ignored.
func TestMacroStoreFollowsWorkingDir(t *testing.T) {
	readOnlyToolNames["zz_probe"] = true
	t.Cleanup(func() { delete(readOnlyToolNames, "zz_probe") })

	treeA, treeB := t.TempDir(), t.TempDir()
	m := &MacroTool{WorkingDir: treeA, Registry: newProbeRegistry(t)}
	if res := macroExec(t, m, `{"action":"define","name":"macro-a","steps":[{"tool":"zz_probe"}]}`); res.IsError {
		t.Fatalf("define in tree A: %s", res.Content)
	}

	m.WorkingDir = treeB
	if res := macroExec(t, m, `{"action":"define","name":"macro-b","steps":[{"tool":"zz_probe"}]}`); res.IsError {
		t.Fatalf("define in tree B: %s", res.Content)
	}
	if _, err := os.Stat(filepath.Join(treeB, ".ggcode", macroFileName)); err != nil {
		t.Fatalf("macro-b must be stored in the current tree: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(treeA, ".ggcode", macroFileName)); strings.Contains(string(data), "macro-b") {
		t.Fatal("macro-b leaked into the previous tree's store")
	}
	// Each tree keeps its own store and the switch back sees the right one.
	if lst := macroExec(t, m, `{"action":"list"}`); !strings.Contains(lst.Content, "macro-b") || strings.Contains(lst.Content, "macro-a") {
		t.Fatalf("tree B must list only macro-b, got %q", lst.Content)
	}
	m.WorkingDir = treeA
	if lst := macroExec(t, m, `{"action":"list"}`); !strings.Contains(lst.Content, "macro-a") || strings.Contains(lst.Content, "macro-b") {
		t.Fatalf("tree A must list only macro-a, got %q", lst.Content)
	}
}

// persistLocked writes through a temp file + rename: readers never observe a
// half-written store and no temp file is left behind.
func TestMacroPersistIsAtomicAndLeavesNoTempFiles(t *testing.T) {
	readOnlyToolNames["zz_probe"] = true
	t.Cleanup(func() { delete(readOnlyToolNames, "zz_probe") })

	m := &MacroTool{WorkingDir: t.TempDir(), Registry: newProbeRegistry(t)}
	if res := macroExec(t, m, `{"action":"define","name":"atomic-macro","steps":[{"tool":"zz_probe"}]}`); res.IsError {
		t.Fatalf("define: %s", res.Content)
	}
	dir := filepath.Join(m.WorkingDir, ".ggcode")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	for _, n := range names {
		if strings.HasSuffix(n, ".tmp") {
			t.Fatalf("temp file left behind: %v", names)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, macroFileName))
	if err != nil {
		t.Fatal(err)
	}
	var store macroStore
	if err := json.Unmarshal(data, &store); err != nil {
		t.Fatalf("store must be valid JSON after persist: %v", err)
	}
	if store.Entries["atomic-macro"] == nil {
		t.Fatal("persisted store lacks the macro")
	}
	info, err := os.Stat(filepath.Join(dir, macroFileName))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("store mode = %v, err = %v; want 0644", info.Mode().Perm(), err)
	}
}

// Two sessions defining different macros concurrently must both end up in the
// store (read-modify-write under the store's inter-process lock).
func TestMacroConcurrentDefinesDoNotLoseUpdates(t *testing.T) {
	readOnlyToolNames["zz_probe"] = true
	t.Cleanup(func() { delete(readOnlyToolNames, "zz_probe") })

	dir := t.TempDir()
	reg := newProbeRegistry(t)
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := &MacroTool{WorkingDir: dir, Registry: reg}
			res, err := m.Execute(context.Background(), json.RawMessage(`{"action":"define","name":"parallel-`+string(rune('a'+i))+`","steps":[{"tool":"zz_probe"}]}`))
			if err != nil || res.IsError {
				errs <- "define " + string(rune('a'+i)) + ": " + res.Content
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".ggcode", macroFileName))
	if err != nil {
		t.Fatal(err)
	}
	var store macroStore
	if err := json.Unmarshal(data, &store); err != nil {
		t.Fatal(err)
	}
	if len(store.Entries) != n {
		names := make([]string, 0, len(store.Entries))
		for k := range store.Entries {
			names = append(names, k)
		}
		t.Fatalf("lost updates: %d/%d macros persisted (%v)", len(store.Entries), n, names)
	}
}

// A store that no longer parses is quarantined as <file>.corrupt-<timestamp>
// (the knowledge_graph / goal_graph convention), so a second corruption does
// not overwrite the first copy.
func TestMacroCorruptStoreQuarantineKeepsEveryCopy(t *testing.T) {
	m, _ := newMacroTestEnv(t)
	path := filepath.Join(m.WorkingDir, ".ggcode", macroFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		lst := macroExec(t, m, `{"action":"list"}`)
		if lst.IsError || !strings.Contains(lst.Content, "no macros") {
			t.Fatalf("corrupt store must fail open to an empty store: %+v", lst)
		}
	}
	quarantined, _ := filepath.Glob(path + ".corrupt-*")
	if len(quarantined) != 2 {
		t.Fatalf("expected two quarantined copies, got %v", quarantined)
	}
}

func newProbeRegistry(t *testing.T) *Registry {
	t.Helper()
	reg := NewRegistry()
	if err := reg.Register(&fakeProbeTool{name: "zz_probe", out: "probe"}); err != nil {
		t.Fatal(err)
	}
	return reg
}

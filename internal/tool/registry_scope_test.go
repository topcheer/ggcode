package tool

import (
	"context"
	"encoding/json"
	"testing"
)

// scopeTool is the smallest Tool: a name, a tag its result carries (so two
// tools of one name can be told apart) and a counter its Close bumps.
type scopeTool struct {
	name  string
	tag   string
	calls *int
}

func (t scopeTool) Name() string        { return t.name }
func (t scopeTool) Description() string { return t.name }
func (t scopeTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}

func (t scopeTool) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{Content: t.tag}, nil
}

func (t scopeTool) Close() error {
	if t.calls != nil {
		*t.calls++
	}
	return nil
}

type scopeClonerTool struct {
	scopeTool
	cloned *int
}

func (t scopeClonerTool) Clone() Tool {
	*t.cloned++
	return scopeClonerTool{scopeTool: scopeTool{name: t.name, tag: t.tag + "-clone"}, cloned: t.cloned}
}

func scopeResultOf(t *testing.T, r *Registry, name string) string {
	t.Helper()
	tool, ok := r.Get(name)
	if !ok {
		t.Fatalf("tool %q not found", name)
	}
	res, err := tool.Execute(context.Background(), nil)
	if err != nil {
		t.Fatalf("tool %q: %v", name, err)
	}
	return res.Content
}

func TestRegistryScopeResolvesParentTools(t *testing.T) {
	base := NewRegistry()
	if err := base.Register(scopeTool{name: "read_file", tag: "base"}); err != nil {
		t.Fatal(err)
	}
	scope := base.NewScope()
	if got := scopeResultOf(t, scope, "read_file"); got != "base" {
		t.Fatalf("scope resolved %q, want the parent's tool", got)
	}
	if _, ok := scope.Get("missing"); ok {
		t.Fatal("scope invented a tool")
	}
}

func TestRegistryScopeOverrideStaysInScope(t *testing.T) {
	base := NewRegistry()
	if err := base.Register(scopeTool{name: "ask_user", tag: "base"}); err != nil {
		t.Fatal(err)
	}
	scope := base.NewScope()
	// Same name as the parent's tool: allowed in a scope, it takes precedence.
	if err := scope.Register(scopeTool{name: "ask_user", tag: "scope"}); err != nil {
		t.Fatalf("override in scope: %v", err)
	}
	if got := scopeResultOf(t, scope, "ask_user"); got != "scope" {
		t.Fatalf("scope resolved %q, want its own tool", got)
	}
	if got := scopeResultOf(t, base, "ask_user"); got != "base" {
		t.Fatalf("parent resolved %q: a scope override leaked into the parent", got)
	}

	// Removing the scope's tool makes the parent's visible again.
	if !scope.Unregister("ask_user") {
		t.Fatal("unregister reported no own tool")
	}
	if got := scopeResultOf(t, scope, "ask_user"); got != "base" {
		t.Fatalf("after dropping the override the scope resolved %q, want the parent's tool", got)
	}
}

func TestRegistryScopeSeesLateParentChanges(t *testing.T) {
	base := NewRegistry()
	scope := base.NewScope()

	if err := base.Register(scopeTool{name: "late", tag: "late"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := scope.Get("late"); !ok {
		t.Fatal("tool registered in the parent after NewScope is not visible")
	}
	base.Unregister("late")
	if _, ok := scope.Get("late"); ok {
		t.Fatal("tool removed from the parent is still visible")
	}
}

func TestRegistryScopeListMergesWithoutDuplicates(t *testing.T) {
	base := NewRegistry()
	for _, name := range []string{"shared", "base_only"} {
		if err := base.Register(scopeTool{name: name, tag: "base"}); err != nil {
			t.Fatal(err)
		}
	}
	scope := base.NewScope()
	for _, name := range []string{"shared", "scope_only"} {
		if err := scope.Register(scopeTool{name: name, tag: "scope"}); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{"base_only", "scope_only", "shared"}
	got := scope.ToolNames()
	if len(got) != len(want) {
		t.Fatalf("scope lists %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("scope lists %v, want %v", got, want)
		}
	}
	if got := scopeResultOf(t, scope, "shared"); got != "scope" {
		t.Fatalf("overridden name resolved %q, want the scope's tool", got)
	}
	if got := base.ToolNames(); len(got) != 2 {
		t.Fatalf("parent list changed to %v", got)
	}
	if len(scope.ToDefinitions()) != 3 {
		t.Fatalf("scope exposes %d definitions, want 3", len(scope.ToDefinitions()))
	}
}

func TestRegistryScopeDefinitionsUseInheritedAugmenter(t *testing.T) {
	base := NewRegistry()
	if err := base.Register(scopeTool{name: "read_file"}); err != nil {
		t.Fatal(err)
	}
	base.SetDescriptionAugmenter(func(name string) string { return " (+ctx)" })

	scope := base.NewScope()
	defs := scope.ToDefinitions()
	if len(defs) != 1 || defs[0].Description != "read_file (+ctx)" {
		t.Fatalf("scope definitions = %+v, want the parent's augmented description", defs)
	}
	scope.SetDescriptionAugmenter(func(string) string { return " (scope)" })
	if defs = scope.ToDefinitions(); len(defs) != 1 || defs[0].Description != "read_file (scope)" {
		t.Fatalf("own augmenter not applied: %+v", defs)
	}
}

func TestRegistryScopeSharesParentAttachments(t *testing.T) {
	base := NewRegistry()
	if err := RegisterBuiltinTools(base, nil, t.TempDir(), nil, nil); err != nil {
		t.Fatal(err)
	}
	scope := base.NewScope()
	if scope.JobManager() == nil || scope.JobManager() != base.JobManager() {
		t.Fatal("scope does not resolve the parent's job manager")
	}
	if scope.CodeIndex() == nil || scope.CodeIndex() != base.CodeIndex() {
		t.Fatal("scope does not resolve the parent's code index")
	}
	if scope.SessionIndex() != base.SessionIndex() || scope.Checkpoints() != base.Checkpoints() {
		t.Fatal("scope attachments diverge from the parent's")
	}
}

func TestRegistryScopeCloneIsStandaloneSnapshot(t *testing.T) {
	base := NewRegistry()
	if err := base.Register(scopeTool{name: "base_tool", tag: "base"}); err != nil {
		t.Fatal(err)
	}
	scope := base.NewScope()
	if err := scope.Register(scopeTool{name: "scope_tool", tag: "scope"}); err != nil {
		t.Fatal(err)
	}

	clone := scope.Clone()
	if got := scopeResultOf(t, clone, "base_tool"); got != "base" {
		t.Fatalf("clone of a scope resolved the inherited tool as %q", got)
	}
	if _, ok := clone.Get("scope_tool"); !ok {
		t.Fatal("clone of a scope lost its own tool")
	}
	if err := base.Register(scopeTool{name: "later", tag: "later"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := clone.Get("later"); ok {
		t.Fatal("clone follows later changes of the scope's parent")
	}
	if _, ok := scope.Get("later"); !ok {
		t.Fatal("scope no longer follows its parent")
	}
}

func TestRegistryScopeCloneClonesInheritedCloners(t *testing.T) {
	base := NewRegistry()
	clones := 0
	if err := base.Register(scopeClonerTool{scopeTool: scopeTool{name: "clonable", tag: "orig"}, cloned: &clones}); err != nil {
		t.Fatal(err)
	}
	clone := base.NewScope().Clone()
	if clones != 1 {
		t.Fatalf("inherited Cloner cloned %d times, want 1", clones)
	}
	if got := scopeResultOf(t, clone, "clonable"); got != "orig-clone" {
		t.Fatalf("clone holds %q, want the cloned copy", got)
	}
}

func TestRegistryScopeCloseAllClosesOnlyOwnTools(t *testing.T) {
	base := NewRegistry()
	baseClosed := 0
	if err := base.Register(scopeTool{name: "base_tool", calls: &baseClosed}); err != nil {
		t.Fatal(err)
	}
	scope := base.NewScope()
	scopeClosed := 0
	if err := scope.Register(scopeTool{name: "scope_tool", calls: &scopeClosed}); err != nil {
		t.Fatal(err)
	}

	if errs := scope.CloseAll(); len(errs) != 0 {
		t.Fatalf("scope.CloseAll: %v", errs)
	}
	if baseClosed != 0 || scopeClosed != 1 {
		t.Fatalf("closed base=%d scope=%d, want 0 and 1", baseClosed, scopeClosed)
	}
}

func TestRegistryRegisterRejectsOwnDuplicate(t *testing.T) {
	base := NewRegistry()
	if err := base.Register(scopeTool{name: "tool"}); err != nil {
		t.Fatal(err)
	}
	scope := base.NewScope()
	if err := scope.Register(scopeTool{name: "tool"}); err != nil {
		t.Fatalf("override in scope: %v", err)
	}
	if err := scope.Register(scopeTool{name: "tool"}); err == nil {
		t.Fatal("a second own registration of the same name was accepted")
	}
	if err := base.Register(scopeTool{name: "tool"}); err == nil {
		t.Fatal("parent accepted a duplicate")
	}
}

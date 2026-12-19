package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustExecName(t *testing.T, tle Tool, args string) Result {
	t.Helper()
	res, err := tle.Execute(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", tle.Name(), err)
	}
	return res
}

// Tools registered by value hand out a copy on Get, so a WorkingDir field on
// them could never be updated through the interface: after enter_worktree
// their relative paths still resolved against the tree current at
// registration. WithWorkingDir stores an updated copy under the name.
func TestRegistryWithWorkingDir_ValueToolFollowsNewDir(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	for p, content := range map[string]string{
		filepath.Join(dir1, "old-only.txt"): "1",
		filepath.Join(dir2, "new-only.txt"): "2",
	} {
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	reg := NewRegistry()
	if err := RegisterBuiltinTools(reg, nil, dir1, nil, nil); err != nil {
		t.Fatal(err)
	}
	glob, ok := reg.Get("glob")
	if !ok {
		t.Fatal("glob not registered")
	}
	if k := reflect.ValueOf(glob).Kind(); k != reflect.Struct {
		t.Fatalf("premise: glob is registered by value, got kind %v", k)
	}
	const q = `{"pattern":"*.txt"}`
	if res := mustExecName(t, glob, q); !strings.Contains(res.Content, "old-only.txt") {
		t.Fatalf("registration dir: expected old-only.txt, got %s", res.Content)
	}

	rebound := reg.WithWorkingDir("glob", dir2)
	if rebound == nil {
		t.Fatal("WithWorkingDir returned nil for a registered tool")
	}
	res := mustExecName(t, rebound, q)
	if !strings.Contains(res.Content, "new-only.txt") || strings.Contains(res.Content, "old-only.txt") {
		t.Fatalf("rebound glob must search dir2 only, got %s", res.Content)
	}
	// Later lookups see the rebound copy.
	again, _ := reg.Get("glob")
	if res := mustExecName(t, again, q); !strings.Contains(res.Content, "new-only.txt") {
		t.Fatalf("Get after WithWorkingDir must return the rebound tool, got %s", res.Content)
	}

	// A clone carries its own copy: rebinding it leaves the original alone.
	clone := reg.Clone()
	clone.WithWorkingDir("glob", dir1)
	cloneGlob, _ := clone.Get("glob")
	if res := mustExecName(t, cloneGlob, q); !strings.Contains(res.Content, "old-only.txt") {
		t.Fatalf("clone must be rebindable independently, got %s", res.Content)
	}
	if res := mustExecName(t, again, q); !strings.Contains(res.Content, "new-only.txt") {
		t.Fatalf("rebinding the clone changed the original registry, got %s", res.Content)
	}
}

func TestRegistryWithWorkingDir_PointerInPlaceAndNoField(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	reg := NewRegistry()
	if err := RegisterBuiltinTools(reg, nil, dir1, nil, nil); err != nil {
		t.Fatal(err)
	}
	// run_command is registered by pointer: updated in place, same instance.
	before, _ := reg.Get("run_command")
	after := reg.WithWorkingDir("run_command", dir2)
	if after != before {
		t.Error("pointer registration must be updated in place, not replaced")
	}
	if rc, ok := after.(*RunCommand); !ok || rc.WorkingDir != dir2 {
		t.Errorf("run_command WorkingDir = %v, want %s", after, dir2)
	}
	// A tool without a WorkingDir field is returned unchanged.
	sleep, _ := reg.Get("sleep")
	if got := reg.WithWorkingDir("sleep", dir2); got != sleep {
		t.Error("a tool without WorkingDir must be returned unchanged")
	}
	if got := reg.WithWorkingDir("no-such-tool", dir2); got != nil {
		t.Errorf("unknown tool must yield nil, got %v", got)
	}
	// A scope shadows its parent's value tool with the rebound copy.
	scope := reg.NewScope()
	if res := mustExecName(t, scope.WithWorkingDir("glob", dir2), `{"pattern":"*.txt"}`); res.IsError {
		t.Fatalf("scoped rebind failed: %s", res.Content)
	}
	if parent, _ := reg.Get("glob"); reflect.ValueOf(parent).FieldByName("WorkingDir").String() != dir1 {
		t.Error("rebinding through a scope must not touch the parent's registration")
	}
}

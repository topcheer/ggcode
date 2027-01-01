package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/checkpoint"
)

func TestAtomicWriteFileNoHook(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "test.txt")
	os.WriteFile(fp, []byte("old"), 0644)

	SetPreWriteHook(nil)
	err := atomicWriteFile(context.Background(), fp, []byte("new"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(fp)
	if string(data) != "new" {
		t.Errorf("file content = %q", string(data))
	}
}

func TestCheckpointSaverUndo(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "code.go")

	os.WriteFile(fp, []byte("package main\n\nfunc main() {}\n"), 0644)

	mgr := checkpoint.NewManager(50)
	ctx := checkpoint.WithManager(context.Background(), mgr)

	atomicWriteFile(ctx, fp, []byte("package main\n\nfunc main() { panic(\"oops\") }\n"), 0644)

	cp, err := mgr.Undo("user")
	if err != nil {
		t.Fatal(err)
	}
	if cp.OldContent != "package main\n\nfunc main() {}\n" {
		t.Errorf("restored content = %q", cp.OldContent)
	}

	data, _ := os.ReadFile(fp)
	if string(data) != "package main\n\nfunc main() {}\n" {
		t.Errorf("file after undo = %q", string(data))
	}
}

func TestPreWriteHookAbortsOnError(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "abort.txt")
	os.WriteFile(fp, []byte("original"), 0644)

	SetPreWriteHook(func(_, _, _, _ string) error {
		return fmt.Errorf("hook denied write")
	})
	defer SetPreWriteHook(nil)

	err := atomicWriteFile(context.Background(), fp, []byte("new content"), 0644)
	if err == nil {
		t.Fatal("expected error from hook-aborted write")
	}
	if !strings.Contains(err.Error(), "hook denied write") {
		t.Errorf("error = %q, want hook denied write", err.Error())
	}

	data, _ := os.ReadFile(fp)
	if string(data) != "original" {
		t.Errorf("file should be unchanged, got %q", string(data))
	}
}

func TestPreWriteHookAllowsOnNilError(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "allow.txt")
	os.WriteFile(fp, []byte("old"), 0644)

	var capturedPath string
	SetPreWriteHook(func(p, _, _, _ string) error {
		capturedPath = p
		return nil
	})
	defer SetPreWriteHook(nil)

	err := atomicWriteFile(context.Background(), fp, []byte("new"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	if capturedPath != fp {
		t.Errorf("hook received path = %q, want %q", capturedPath, fp)
	}

	data, _ := os.ReadFile(fp)
	if string(data) != "new" {
		t.Errorf("file = %q, want %q", string(data), "new")
	}
}

func TestAtomicWriteFileCreatesCheckpoint(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "test.txt")

	os.WriteFile(fp, []byte("original"), 0644)

	mgr := checkpoint.NewManager(50)
	ctx := checkpoint.WithManager(context.Background(), mgr)

	err := atomicWriteFile(ctx, fp, []byte("modified"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(fp)
	if string(data) != "modified" {
		t.Errorf("file content = %q, want %q", string(data), "modified")
	}

	cps := mgr.List()
	if len(cps) != 1 {
		t.Fatalf("expected 1 checkpoint, got %d", len(cps))
	}
	if cps[0].OldContent != "original" {
		t.Errorf("old content = %q", cps[0].OldContent)
	}
	if cps[0].NewContent != "modified" {
		t.Errorf("new content = %q", cps[0].NewContent)
	}
	if cps[0].FilePath != fp {
		t.Errorf("file path = %q", cps[0].FilePath)
	}
}

func TestAtomicWriteFileNoCheckpointForNewFile(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "new.txt")

	mgr := checkpoint.NewManager(50)
	ctx := checkpoint.WithManager(context.Background(), mgr)

	err := atomicWriteFile(ctx, fp, []byte("content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	cps := mgr.List()
	if len(cps) != 0 {
		t.Errorf("expected 0 checkpoints for new file, got %d", len(cps))
	}
}

// The checkpoint saver is scoped to the acting agent: the manager comes from
// the write's ctx, never from a process-global hook. Two agents in one
// process (home + seat) used to share every edit through the global hook,
// so undo_edit on one listed and undid the other's edits. Pinned with two
// managers and two ctxs driving the real edit_file tool.
func TestCheckpointSaverRecordsOnlyInActingAgentsManager(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "shared.go")
	if err := os.WriteFile(fp, []byte("package shared\n\nconst V = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	home := checkpoint.NewManager(50)
	seat := checkpoint.NewManager(50)
	homeCtx := checkpoint.WithManager(context.Background(), home)
	seatCtx := checkpoint.WithManager(context.Background(), seat)

	edit := func(ctx context.Context, old, new string) {
		t.Helper()
		input, _ := json.Marshal(map[string]string{"file_path": fp, "old_text": old, "new_text": new})
		res, err := EditFile{}.Execute(ctx, input)
		if err != nil {
			t.Fatalf("edit_file: %v", err)
		}
		if res.IsError {
			t.Fatalf("edit_file failed: %s", res.Content)
		}
	}

	// The home agent's edit lands in the home's manager alone.
	edit(homeCtx, "const V = 0", "const V = 1")
	if n := len(home.List()); n != 1 {
		t.Fatalf("home manager: got %d checkpoints, want 1", n)
	}
	if n := len(seat.List()); n != 0 {
		t.Fatalf("the seat's manager must not record the home's edit, got %d checkpoints", n)
	}

	// The seat's edit lands in the seat's manager alone.
	edit(seatCtx, "const V = 1", "const V = 2")
	if n := len(home.List()); n != 1 {
		t.Fatalf("the home's manager must not record the seat's edit, got %d checkpoints, want 1", n)
	}
	if n := len(seat.List()); n != 1 {
		t.Fatalf("seat manager: got %d checkpoints, want 1", n)
	}

	// A write with no manager in ctx (a tool run outside an agent turn)
	// records nothing anywhere: there is no global manager to fall back to.
	edit(context.Background(), "const V = 2", "const V = 3")
	if n := len(home.List()); n != 1 {
		t.Fatalf("a ctx without a manager must record nothing, home has %d checkpoints", n)
	}
	if n := len(seat.List()); n != 1 {
		t.Fatalf("a ctx without a manager must record nothing, seat has %d checkpoints", n)
	}

	// undo_edit on the seat sees only its own edit (v1 -> v2) and restores
	// its own previous state; the home's stack is untouched.
	cp, err := seat.Undo("agent")
	if err != nil {
		t.Fatalf("seat undo: %v", err)
	}
	if cp.OldContent != "package shared\n\nconst V = 1\n" || cp.NewContent != "package shared\n\nconst V = 2\n" {
		t.Errorf("seat undo picked a foreign checkpoint: old=%q new=%q", cp.OldContent, cp.NewContent)
	}
	if n := len(home.List()); n != 1 {
		t.Fatalf("the seat's undo must not touch the home's stack, home has %d checkpoints", n)
	}
}

// An aborted write leaves nothing to undo: the policy hooks run before the
// checkpoint is recorded, so a hook that denies the write keeps the manager
// as it was.
func TestAbortedWriteRecordsNoCheckpoint(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "denied.go")
	if err := os.WriteFile(fp, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	remove := AddPreWriteHook(func(_, _, _, _ string) error { return fmt.Errorf("policy says no") })
	defer remove()

	mgr := checkpoint.NewManager(50)
	ctx := checkpoint.WithManager(context.Background(), mgr)
	if err := atomicWriteFileAs(ctx, fp, []byte("after\n"), 0o644, "write_file"); err == nil {
		t.Fatal("expected the policy hook to abort the write")
	}
	if n := len(mgr.List()); n != 0 {
		t.Fatalf("an aborted write must record no checkpoint, got %d", n)
	}
	if data, _ := os.ReadFile(fp); string(data) != "before\n" {
		t.Errorf("aborted write changed the file: %q", data)
	}
}

package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/checkpoint"
)

func applyPatchExec(t *testing.T, p ApplyPatch, args string) Result {
	t.Helper()
	return applyPatchExecCtx(t, p, context.Background(), args)
}

// applyPatchExecCtx runs apply_patch under ctx - the checkpoint manager a
// ctx carries (checkpoint.WithManager) is the one undo_edit records in.
func applyPatchExecCtx(t *testing.T, p ApplyPatch, ctx context.Context, args string) Result {
	t.Helper()
	res, err := p.Execute(ctx, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", args, err)
	}
	return res
}

// Regression: apply_patch wrote with os.WriteFile/os.Remove directly, so the
// pre-write hook (checkpoint) never ran, undo_edit could not revert a patch
// (or reverted an older edit_file instead), and nothing serialized it against
// a concurrent edit_file on the same path.
func TestApplyPatchGoesThroughWritePipeline(t *testing.T) {
	var calls int32
	var lastToolCall atomic.Value
	remove := AddPreWriteHook(func(_, _, _, toolCall string) error {
		atomic.AddInt32(&calls, 1)
		lastToolCall.Store(toolCall)
		return nil
	})
	defer remove()

	dir := t.TempDir()
	fp := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(fp, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := ApplyPatch{WorkingDir: dir}

	res := applyPatchExec(t, p, `{"type":"update_file","path":"a.txt","diff":"*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+ONE\n*** End Patch"}`)
	if res.IsError {
		t.Fatalf("update failed: %s", res.Content)
	}
	if data, _ := os.ReadFile(fp); string(data) != "ONE\ntwo\n" {
		t.Fatalf("update not applied: %q", data)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("update must run the pre-write hook once, calls=%d", got)
	}
	if got := lastToolCall.Load(); got != "apply_patch:update_file" {
		t.Errorf("update hook toolCall=%v, want apply_patch:update_file", got)
	}

	res = applyPatchExec(t, p, `{"type":"delete_file","path":"a.txt","diff":"*** Begin Patch\n*** Delete File: a.txt\n*** End Patch"}`)
	if res.IsError {
		t.Fatalf("delete failed: %s", res.Content)
	}
	if _, err := os.Stat(fp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file should be deleted, stat err=%v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("delete must checkpoint the content before removing, calls=%d", got)
	}
	if got := lastToolCall.Load(); got != "apply_patch:delete_file" {
		t.Errorf("delete hook toolCall=%v, want apply_patch:delete_file", got)
	}

	res = applyPatchExec(t, p, `{"type":"create_file","path":"b.txt","diff":"*** Begin Patch\n*** Add File: b.txt\n+new\n*** End Patch"}`)
	if res.IsError {
		t.Fatalf("create failed: %s", res.Content)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "b.txt")); string(data) != "new\n" {
		t.Fatalf("create not applied: %q", data)
	}
	// Same as write_file: a brand-new file has no previous state, so no
	// checkpoint is recorded for it.
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("create of a new file must not add checkpoints, calls=%d", got)
	}
}

func TestApplyPatchHookAbortLeavesFileUntouched(t *testing.T) {
	remove := AddPreWriteHook(func(_, _, _, _ string) error { return errors.New("policy says no") })
	defer remove()
	dir := t.TempDir()
	fp := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(fp, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := ApplyPatch{WorkingDir: dir}

	res := applyPatchExec(t, p, `{"type":"update_file","path":"a.txt","diff":"*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+ONE\n*** End Patch"}`)
	if !res.IsError {
		t.Fatal("update must fail when the pre-write hook aborts")
	}
	if data, _ := os.ReadFile(fp); string(data) != "one\n" {
		t.Errorf("aborted update changed the file: %q", data)
	}
	res = applyPatchExec(t, p, `{"type":"delete_file","path":"a.txt","diff":"*** Begin Patch\n*** Delete File: a.txt\n*** End Patch"}`)
	if !res.IsError {
		t.Fatal("delete must fail when the pre-write hook aborts")
	}
	if _, err := os.Stat(fp); err != nil {
		t.Errorf("aborted delete removed the file: %v", err)
	}
}

func TestApplyPatchUndoRestoresUpdateAndDelete(t *testing.T) {
	mgr := checkpoint.NewManager(50)
	ctx := checkpoint.WithManager(context.Background(), mgr)

	dir := t.TempDir()
	fp := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(fp, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := ApplyPatch{WorkingDir: dir}

	if res := applyPatchExecCtx(t, p, ctx, `{"type":"update_file","path":"a.txt","diff":"*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+ONE\n*** End Patch"}`); res.IsError {
		t.Fatalf("update failed: %s", res.Content)
	}
	cp, err := mgr.Undo("user")
	if err != nil {
		t.Fatalf("undo of apply_patch update: %v", err)
	}
	if cp.ToolCall != "apply_patch:update_file" || cp.OldContent != "one\ntwo\n" {
		t.Errorf("undo picked the wrong checkpoint: %+v", cp)
	}
	if data, _ := os.ReadFile(fp); string(data) != "one\ntwo\n" {
		t.Errorf("undo did not restore the update, file=%q", data)
	}

	if res := applyPatchExecCtx(t, p, ctx, `{"type":"delete_file","path":"a.txt","diff":"*** Begin Patch\n*** Delete File: a.txt\n*** End Patch"}`); res.IsError {
		t.Fatalf("delete failed: %s", res.Content)
	}
	cp, err = mgr.Undo("user")
	if err != nil {
		t.Fatalf("undo of apply_patch delete: %v", err)
	}
	if cp.ToolCall != "apply_patch:delete_file" || cp.OldContent != "one\ntwo\n" {
		t.Errorf("undo picked the wrong checkpoint: %+v", cp)
	}
	if data, err := os.ReadFile(fp); err != nil || string(data) != "one\ntwo\n" {
		t.Errorf("undo did not restore the deleted file, err=%v content=%q", err, data)
	}
}

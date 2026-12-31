package agent

import (
	"testing"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
)

type fakePostCompactNoteSetter struct {
	ctxpkg.ContextManager
	registered func() string
}

func (f *fakePostCompactNoteSetter) SetPostCompactNoteProvider(fn func() string) {
	f.registered = fn
}

func TestSetTaskBoardSnapshotterWiresContextManager(t *testing.T) {
	a := &Agent{}
	fake := &fakePostCompactNoteSetter{}
	a.contextManager = fake

	calls := 0
	a.SetTaskBoardSnapshotter(func() string {
		calls++
		return "Task board: 1 pending"
	})
	if fake.registered == nil {
		t.Fatal("expected provider registered on context manager")
	}
	if got := fake.registered(); got != "Task board: 1 pending" || calls != 1 {
		t.Fatalf("unexpected provider behavior: got=%q calls=%d", got, calls)
	}
}

func TestSetTaskBoardSnapshotterNoCapabilityIsNoOp(t *testing.T) {
	a := &Agent{} // nil context manager: nothing to register the note provider with
	a.SetTaskBoardSnapshotter(func() string { return "x" })
	// Only the context-manager registration is skipped; the snapshotter itself
	// is still remembered for when a capable manager is attached.
	src := a.postCompactNote.Load()
	if src == nil || src.taskBoard == nil {
		t.Fatal("snapshotter must be remembered even without the note capability")
	}
	// A nil snapshotter is ignored - it must not clear the registered one.
	a.SetTaskBoardSnapshotter(nil)
	if src = a.postCompactNote.Load(); src == nil || src.taskBoard == nil {
		t.Fatal("SetTaskBoardSnapshotter(nil) must not clear the registered snapshotter")
	}
	// A nil agent is a no-op.
	(*Agent)(nil).SetTaskBoardSnapshotter(nil)
}

package tool

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/util"
)

// PreWriteHook runs before an atomic write touches the disk. A hook error
// aborts the write before anything changes.
type PreWriteHook func(filePath, oldContent, newContent, toolCall string) error

// The pre-write hooks are PROCESS-GLOBAL: SetPreWriteHook and AddPreWriteHook
// install a hook for every atomic write by every agent in the process, so
// they are for policy only. Per-agent bookkeeping must not go through them:
// a checkpoint saver registered here closed over ONE manager yet fired for
// every agent's writes, so with a home agent and N seats each write was
// recorded in 1+N managers and undo_edit on a seat listed and undid the
// home's or another seat's edits (even across workspaces), and a closed seat
// that dropped its remove func kept recording. Checkpoint recording resolves
// the acting agent's manager from the write's ctx instead (CheckpointSaver).
var (
	preWriteMu     sync.Mutex
	preWriteHook   PreWriteHook
	preWriteExtras []*preWriteEntry
)

type preWriteEntry struct{ fn PreWriteHook }

func SetPreWriteHook(fn PreWriteHook) {
	preWriteMu.Lock()
	preWriteHook = fn
	preWriteMu.Unlock()
}

func AddPreWriteHook(fn PreWriteHook) (remove func()) {
	e := &preWriteEntry{fn: fn}
	preWriteMu.Lock()
	preWriteExtras = append(preWriteExtras, e)
	preWriteMu.Unlock()
	return func() {
		preWriteMu.Lock()
		for i, x := range preWriteExtras {
			if x == e {
				preWriteExtras = append(preWriteExtras[:i], preWriteExtras[i+1:]...)
				break
			}
		}
		preWriteMu.Unlock()
	}
}

// CheckpointSaver records a change in the checkpoint manager of the agent
// that is acting - the one its tool call carried in ctx (see
// checkpoint.WithManager) - so undo_edit on that agent lists and reverts
// its own edits and nothing else. A ctx without a manager (a tool run
// outside an agent turn: a test, a script) records nothing; there is
// deliberately no process-global manager to fall back to. Like write_file and
// edit_file it only records history when the file already exists: a brand-new
// file has no previous state to restore (the agent records a creation itself,
// with Existed=false, after the tool call returns).
func CheckpointSaver(ctx context.Context, filePath, oldContent, newContent, toolCall string) error {
	if mgr := checkpoint.ManagerFromContext(ctx); mgr != nil {
		mgr.Save(filePath, oldContent, newContent, toolCall)
	}
	return nil
}

func atomicWriteFile(ctx context.Context, path string, data []byte, defaultMode os.FileMode) error {
	return atomicWriteFileAs(ctx, path, data, defaultMode, "")
}

// atomicWriteFileAs is atomicWriteFile with the tool call recorded on the
// acting agent's checkpoint (undo_edit shows it). The manager comes from ctx:
// a write by a seat's tool lands in that seat's manager only.
func atomicWriteFileAs(ctx context.Context, path string, data []byte, defaultMode os.FileMode, toolCall string) error {
	if err := runPreWriteHooks(ctx, path, data, toolCall); err != nil {
		return err
	}
	return util.AtomicWriteFile(path, data, defaultMode)
}

// runPreWriteHooks runs, for a change to path, the installed policy hooks
// and then the acting agent's checkpoint saver. Only history for a file that
// already exists is recorded: a brand-new file has no previous state to
// restore. A hook error aborts the change before anything touches the disk -
// and before the checkpoint is recorded, so an aborted write leaves nothing
// to undo.
func runPreWriteHooks(ctx context.Context, path string, newData []byte, toolCall string) error {
	preWriteMu.Lock()
	hooks := make([]PreWriteHook, 0, len(preWriteExtras))
	if preWriteHook != nil {
		hooks = append(hooks, preWriteHook)
	}
	for _, e := range preWriteExtras {
		hooks = append(hooks, e.fn)
	}
	preWriteMu.Unlock()
	if len(hooks) == 0 && checkpoint.ManagerFromContext(ctx) == nil {
		return nil
	}
	oldData, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	for _, h := range hooks {
		if err := h(path, string(oldData), string(newData), toolCall); err != nil {
			return fmt.Errorf("pre-write hook aborted write to %s: %w", path, err)
		}
	}
	if err := CheckpointSaver(ctx, path, string(oldData), string(newData), toolCall); err != nil {
		return fmt.Errorf("pre-write hook aborted write to %s: %w", path, err)
	}
	return nil
}

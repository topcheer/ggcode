package agent

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/tool"
)

// Crash-window replay guard.
//
// A run that crashed may be restored with its tool history, and the model may
// then repeat a call with side effects that already ran before the crash (a
// commit, a push, an IM send). While a run is alive, side-effecting calls are
// appended to a per-session sidecar (tool_dedup_crash.go); on restore the
// sidecar seeds this guard, which refuses the identical call within
// crashDedupTTL with a notice instead of running the side effect twice.
//
// The former 60 s cross-turn dedup ledger was removed: it counted every shell
// command as mutating, so a repeated read-only poll (cat build.log, docker ps,
// git status) inside a minute was skipped and its old output replayed as if
// current. Identical read-only calls inside ONE model response are still
// reused in-turn (chat_tool_loop.go), where nothing can have changed between
// them.

var sideEffectToolNames = map[string]bool{
	"write_file":       true,
	"edit_file":        true,
	"multi_edit_file":  true,
	"multi_file_edit":  true,
	"multi_file_write": true,
	"notebook_edit":    true,
	"batch_replace":    true,
	"lsp_rename":       true,
	"file_ops":         true,
	"git_add":          true,
	"git_commit":       true,
	"git_revert":       true,
	"git_tag":          true,
	"git_stash":        true,
	"git_reset":        true,
	"git_checkout":     true,
	"git_remote":       true,
	"cron_create":      true,
	"cron_delete":      true,
	"cron_update":      true,
	"cron_pause":       true,
	"cron_resume":      true,
	"im":               true,
	"delegate":         true,
	"task_create":      true,
	"task_update":      true,
	"task_stop":        true,
	"browser":          true,
	"open":             true,
}

// isSideEffectTool reports whether re-running the call after a crash could
// duplicate an external effect. A shell command counts unless the fail-closed
// read-only classifier (readonly_cmd.go) positively clears it, so a read-only
// poll (cat build.log, git status, go test) is not a side effect and anything
// unknown stays guarded.
func isSideEffectTool(name, args string) bool {
	if sideEffectToolNames[name] {
		return true
	}
	if strings.HasPrefix(name, "mcp__") {
		return true
	}
	if name != "run_command" && name != "start_command" {
		return false
	}
	cmd := shellCommandFromArgs([]byte(args))
	if cmd == "" {
		return false
	}
	return !classifyShellReadOnly(cmd)
}

type crashReplayGuard struct {
	mu    sync.Mutex
	table map[string]time.Time
}

func newCrashReplayGuard() *crashReplayGuard {
	return &crashReplayGuard{table: make(map[string]time.Time)}
}

// crashReplayGuard returns the guard, constructing it on first use (NewAgent
// and test-constructed agents alike), or nil when disabled with
// GGCODE_TOOL_DEDUP=0.
func (a *Agent) crashReplayGuard() *crashReplayGuard {
	a.crashGuardOnce.Do(func() {
		if os.Getenv("GGCODE_TOOL_DEDUP") == "0" {
			a.crashGuard = nil
			return
		}
		if a.crashGuard == nil {
			a.crashGuard = newCrashReplayGuard()
		}
	})
	return a.crashGuard
}

// suppressCrashReplay returns a notice when the identical side-effecting call
// ran before the previous run crashed, inside the crash window.
func (g *crashReplayGuard) suppressCrashReplay(name, args string) *tool.Result {
	if g == nil || !isSideEffectTool(name, args) {
		return nil
	}
	cfp := crashFingerprint(name, args)
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.table[cfp]
	if !ok {
		return nil
	}
	if now.Sub(at) > crashDedupTTL {
		delete(g.table, cfp)
		return nil
	}
	debug.Log("agent", "crash-replay guard: suppressed replay of %s (%.0fmin old)", name, now.Sub(at).Minutes())
	return &tool.Result{Content: fmt.Sprintf(
		"[crash-window dedup] An identical call %q with side effects succeeded %.0f minutes ago, before the previous run crashed; it was NOT re-executed to avoid duplicating the side effect. The pre-crash output was not persisted - verify the actual state (e.g. git log / message history) before deciding whether a genuine re-run is needed. Vary the arguments if you intentionally want to execute it again.\n\n",
		name, now.Sub(at).Minutes()), IsError: false}
}

// reset drops the seeded window. Fingerprints are tool+args only (no working
// dir), so after a worktree switch an identical call in the new tree must not
// be refused because of the old tree's history.
func (g *crashReplayGuard) reset() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.table = make(map[string]time.Time)
	g.mu.Unlock()
}

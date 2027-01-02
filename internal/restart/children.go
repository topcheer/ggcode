package restart

import (
	"os/exec"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// Live-child bookkeeping for the exec handoff.
//
// The TUI/daemon restart is a syscall.Exec that keeps the pid (armrecord.go),
// so every child the old image started stays a child of the new image - which
// has no bookkeeping for it and never waits for it. A child nobody waits for
// is a zombie for the life of the new image: the Room host's in-place restart
// left 938 of them (35 seats x 9-15 MCP servers, plus earlier leaks). #6396
// made every child the NEW image starts waited (mcp.procWatch, the ffmpeg
// monitors, the browser launcher, ...); the handoff itself was the gap. Before
// the exec, the old image now stops and Waits every child it owns
// (reapChildrenBeforeExec, called by ExecRestart), so the new image inherits
// none; what still slips through (a child that exited earlier and nobody
// waited for) is drained at startup (DrainInheritedZombies).
//
// Why a registry: os/exec keeps no list of the Cmds a process started, each
// subsystem's Close path only knows its own children (MCPManager.Close,
// lsp.ShutdownAll, the stream encoders, the job manager) and the shared MCP
// servers (#6399) outlive any single manager - nothing enumerates the live
// children for the handoff. This is that list, kept minimal: a started Cmd, the
// owner's own graceful stop, and a single-flight Wait so the owner's waiter
// goroutine and the restart path can both wait on the same child without
// calling cmd.Wait twice (os/exec is not built for that: the second Wait
// races on ProcessState and loses with ECHILD).

// reapGrace is how long a child gets to exit after its graceful stop, and
// again after the kill - the same order as the 1s stderr-drain grace #6396
// introduced. Both phases run with a shared deadline, so the handoff costs at
// most 2 x reapGrace however many children are live (a Room host carries 300+).
const reapGrace = time.Second

// reapStopperBudget bounds the whole stopper phase of the handoff.
const reapStopperBudget = 5 * time.Second

// Child is a live child process this image started and must reap before an
// exec restart. Owners get one from Track right after a successful Start and
// wait through Wait/Done instead of cmd.Wait, so the restart path can join the
// same wait.
type Child struct {
	name string
	cmd  *exec.Cmd
	stop func()

	stopOnce sync.Once
	waitOnce sync.Once
	done     chan struct{}
	err      error
}

var (
	childrenMu sync.Mutex
	children   = map[*Child]struct{}{}
)

// Track registers a started Cmd under name. stop is the owner's graceful
// shutdown (nil = none); the restart path runs it at most once, then waits
// reapGrace for the child to exit, then kills it. Wait is single-flight: the
// first caller runs cmd.Wait, every other caller (the restart path included)
// blocks for the same result, and the entry leaves the registry when that
// Wait returns.
func Track(name string, cmd *exec.Cmd, stop func()) *Child {
	c := &Child{name: name, cmd: cmd, stop: stop, done: make(chan struct{})}
	childrenMu.Lock()
	children[c] = struct{}{}
	childrenMu.Unlock()
	return c
}

// Wait reaps the child: the first call runs cmd.Wait and records the result,
// later calls return that result. Safe next to a waiter goroutine that already
// owns the child.
func (c *Child) Wait() error {
	c.waitOnce.Do(func() {
		c.err = c.cmd.Wait()
		childrenMu.Lock()
		delete(children, c)
		childrenMu.Unlock()
		close(c.done)
	})
	return c.err
}

// Done closes once the child has been reaped (Wait returned).
func (c *Child) Done() <-chan struct{} { return c.done }

// Cmd is the tracked command; its ProcessState is set once Wait returned.
func (c *Child) Cmd() *exec.Cmd { return c.cmd }

// Exited reports whether the child has been reaped already.
func (c *Child) Exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// gracefulStop runs the owner's stop once; concurrent callers wait for it.
func (c *Child) gracefulStop() {
	if c.stop == nil {
		return
	}
	c.stopOnce.Do(c.stop)
}

func liveChildren() []*Child {
	childrenMu.Lock()
	defer childrenMu.Unlock()
	out := make([]*Child, 0, len(children))
	for c := range children {
		out = append(out, c)
	}
	return out
}

// Stoppers are subsystem shutdowns for processes the registry cannot wrap:
// hashicorp/go-plugin starts and waits its own Cmd, so the gRPC plugin manager
// registers its Shutdown here and the restart path runs it before the
// tracked children.
type stopper struct {
	name string
	fn   func()
}

var (
	stoppersMu sync.Mutex
	stoppers   []*stopper
)

// RegisterStopper adds a subsystem shutdown to run before an exec restart and
// returns the function that removes it again (a manager that is shut down for
// good calls it).
func RegisterStopper(name string, fn func()) (unregister func()) {
	s := &stopper{name: name, fn: fn}
	stoppersMu.Lock()
	stoppers = append(stoppers, s)
	stoppersMu.Unlock()
	return func() {
		stoppersMu.Lock()
		for i, cur := range stoppers {
			if cur == s {
				stoppers = append(stoppers[:i], stoppers[i+1:]...)
				break
			}
		}
		stoppersMu.Unlock()
	}
}

func snapshotStoppers() []*stopper {
	stoppersMu.Lock()
	defer stoppersMu.Unlock()
	return append([]*stopper(nil), stoppers...)
}

type reapSummary struct {
	stoppers int // shutdown hooks that ran
	children int // tracked children at the start of the handoff
	killed   int // children that did not exit on their graceful stop and were killed
	waited   int // children whose Wait returned before the exec
}

// reapChildrenBeforeExec stops and reaps every child this image knows about so
// the exec hands the new image no zombie: the registered stoppers first (in
// parallel, bounded by reapStopperBudget), then every tracked child - graceful
// stop, Wait in flight for each, reapGrace to exit, kill what is left, another
// reapGrace. A child that is still not reaped by then (unkillable, D-state)
// is left to the new image's startup drain.
func reapChildrenBeforeExec() reapSummary {
	var sum reapSummary
	if hooks := snapshotStoppers(); len(hooks) > 0 {
		sum.stoppers = len(hooks)
		var wg sync.WaitGroup
		for _, s := range hooks {
			hook := s
			wg.Add(1)
			safego.Go("restart.stopper."+hook.name, func() {
				defer wg.Done()
				hook.fn()
			})
		}
		finished := make(chan struct{})
		safego.Go("restart.stopperWait", func() {
			wg.Wait()
			close(finished)
		})
		select {
		case <-finished:
		case <-time.After(reapStopperBudget):
			debug.Log("restart", "reap before exec: stoppers still running after %s; going on", reapStopperBudget)
		}
	}

	kids := liveChildren()
	sum.children = len(kids)
	if len(kids) == 0 {
		return sum
	}
	// A Wait must be in flight for every child before anything is waited
	// on: an owner without a waiter goroutine would otherwise never close
	// Done, and the Wait is the one thing that reaps.
	for _, c := range kids {
		child := c
		// The stop runs beside the Wait: an owner's stop may block (LSP close
		// waits for the server to acknowledge the shutdown) and the handoff
		// must not serialise those across hundreds of children.
		safego.Go("restart.childStop."+child.name, child.gracefulStop)
		safego.Go("restart.childWait."+child.name, func() { _ = child.Wait() })
	}
	if left := waitChildren(kids, reapGrace); len(left) > 0 {
		sum.killed = len(left)
		for _, c := range left {
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
		}
		waitChildren(left, reapGrace)
	}
	for _, c := range kids {
		if c.Exited() {
			sum.waited++
		}
	}
	debug.Log("restart", "reap before exec: stoppers=%d children=%d killed=%d waited=%d",
		sum.stoppers, sum.children, sum.killed, sum.waited)
	return sum
}

// waitChildren gives every child until the same deadline (not one grace per
// child) and returns those still not reaped once it passes.
func waitChildren(kids []*Child, grace time.Duration) []*Child {
	deadline := time.After(grace)
	for {
		pending := notExited(kids)
		if len(pending) == 0 {
			return nil
		}
		select {
		case <-deadline:
			return notExited(kids)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func notExited(kids []*Child) []*Child {
	var pending []*Child
	for _, c := range kids {
		if !c.Exited() {
			pending = append(pending, c)
		}
	}
	return pending
}

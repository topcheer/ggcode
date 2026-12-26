package screencap

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/safego"
)

// The helper's recycling policy: it exits by itself once any budget is hit,
// and the seat respawns it on the next request. That is what bounds the
// ReplayKit reconnect leak to a short-lived process. Vars so tests can
// shorten them.
var (
	// HelperIdleExit is how long the helper waits for a request.
	HelperIdleExit = 5 * time.Minute
	// HelperMaxLife is how long the helper serves, however busy.
	HelperMaxLife = 30 * time.Minute
	// HelperFootprintLimit is how much native memory above its warm-up
	// baseline the helper may hold (the reconnect loop leaks ~150 nodes per
	// attempt, 30-60 attempts per second).
	HelperFootprintLimit uint64 = 256 << 20
	// HelperFootprintPoll is the watchdog's period.
	HelperFootprintPoll = 10 * time.Second
	// HelperWarmup is how long the helper takes its footprint baseline after
	// (the first SCK capture grows the process by ~70 MB of frameworks).
	HelperWarmup = 30 * time.Second
)

// footprintFn reports the process's physical footprint (0 where unknown).
var footprintFn = func() uint64 { return memreclaim.Native().FootprintBytes }

// exitFn ends the helper process; a var so tests can observe it.
var exitFn = os.Exit

// Serve runs the helper: requests on in, responses on out, until in closes
// or the recycling policy ends the process. It is the whole body of the
// hidden `screen-capture-helper` subcommand - no config, no TUI.
func Serve(in io.Reader, out io.Writer) error {
	return serve(in, out, platformBackend(), os.Stderr)
}

// serve is Serve with injectable pieces. The policy exit takes the write
// lock first, so a response in flight is flushed before the process ends.
// The policy vars are snapshot here, on the caller's goroutine, so the
// watchdog never reads a var another goroutine may be changing.
func serve(in io.Reader, out io.Writer, b Backend, log io.Writer) error {
	br := bufio.NewReaderSize(in, 1<<20)
	bw := bufio.NewWriterSize(out, 1<<20)
	var wmu sync.Mutex
	start := time.Now()
	var lastMu sync.Mutex
	last := start
	var busy atomic.Bool // a request is being served: not idle
	touch := func() { lastMu.Lock(); last = time.Now(); lastMu.Unlock() }
	idleFor := func() time.Duration {
		if busy.Load() {
			return 0
		}
		lastMu.Lock()
		defer lastMu.Unlock()
		return time.Since(last)
	}

	policy := recyclingPolicy{idleExit: HelperIdleExit, maxLife: HelperMaxLife, poll: HelperFootprintPoll, warmup: HelperWarmup, footprintLimit: HelperFootprintLimit}
	stop := make(chan struct{})
	defer close(stop)
	args := watchdogArgs{start: start, idleFor: idleFor, policy: policy, exit: exitFn, footprint: footprintFn, wmu: &wmu, bw: bw, log: log, stop: stop}
	safego.Go("screencap.watchdog", func() { watchdog(args) })

	for {
		req, err := readRequest(br)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		touch()
		busy.Store(true)
		resp, payload := dispatch(context.Background(), b, req)
		wmu.Lock()
		werr := writeMessage(bw, resp, payload)
		if ferr := bw.Flush(); werr == nil {
			werr = ferr
		}
		wmu.Unlock()
		busy.Store(false)
		touch()
		if werr != nil {
			return werr
		}
	}
}

// dispatch answers one request.
func dispatch(ctx context.Context, b Backend, req *Request) (*Response, []byte) {
	switch req.Op {
	case OpPing:
		resp := b.Ping()
		return resp, nil
	case OpGrab:
		pix, w, h, stride, err := b.Grab(ctx, req)
		if err != nil {
			return errResponse(err), nil
		}
		return &Response{OK: true, W: w, H: h, Stride: stride}, pix
	case OpGrabWindow:
		pix, w, h, stride, used, err := b.GrabWindow(req)
		if err != nil {
			return errResponse(err), nil
		}
		return &Response{OK: true, W: w, H: h, Stride: stride, Used: used}, pix
	}
	return errResponse(fmt.Errorf("screencap: unknown op %q", req.Op)), nil
}

// recyclingPolicy is the watchdog's copy of the policy vars.
type recyclingPolicy struct {
	idleExit, maxLife, poll, warmup time.Duration
	footprintLimit                  uint64
}

// watchdogArgs carries everything the watchdog touches, snapshot on the
// serve goroutine: it reads no package var, so tests may change the policy
// vars while an earlier helper unwinds.
type watchdogArgs struct {
	start     time.Time
	idleFor   func() time.Duration
	policy    recyclingPolicy
	exit      func(int)
	footprint func() uint64
	wmu       *sync.Mutex
	bw        *bufio.Writer
	log       io.Writer
	stop      <-chan struct{}
}

// watchdog ends the process on the idle, age or footprint budget.
func watchdog(a watchdogArgs) {
	p := a.policy
	t := time.NewTicker(p.poll)
	defer t.Stop()
	var baseline uint64
	warm := false
	for {
		select {
		case <-a.stop:
			return
		case <-t.C:
		}
		reason := ""
		switch {
		case a.idleFor() >= p.idleExit:
			reason = fmt.Sprintf("idle for %s", p.idleExit)
		case time.Since(a.start) >= p.maxLife:
			reason = fmt.Sprintf("alive for %s", p.maxLife)
		}
		if reason == "" {
			if fp := a.footprint(); fp > 0 {
				if !warm && time.Since(a.start) >= p.warmup {
					baseline, warm = fp, true
				} else if warm && fp > baseline+p.footprintLimit {
					reason = fmt.Sprintf("footprint %d MB exceeds baseline %d MB by more than %d MB", fp>>20, baseline>>20, p.footprintLimit>>20)
				}
			}
		}
		if reason == "" {
			continue
		}
		fmt.Fprintf(a.log, "screen-capture-helper: exiting (%s)\n", reason)
		a.wmu.Lock()
		defer a.wmu.Unlock() // os.Exit never returns; the test's exit does
		_ = a.bw.Flush()
		a.exit(0)
		return
	}
}

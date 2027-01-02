package screencap

import (
	"bufio"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/restart"
	"github.com/topcheer/ggcode/internal/safego"
)

// Errors of the client side.
var (
	// ErrUnavailable: the helper cannot be ensured for this process.
	ErrUnavailable = errors.New("screencap: capture helper unavailable")
	// ErrTimeout: the helper did not answer in time and was killed.
	ErrTimeout = errors.New("screencap: capture helper timed out")
)

// callGrace is added to a request's own timeout before the seat gives up
// on the round trip (the helper enforces the request deadline itself).
var callGrace = 5 * time.Second

// closeWait bounds how long Close waits for the helper to exit on stdin EOF.
const closeWait = 3 * time.Second

// A helper that answers ping but dies on every grab would otherwise be
// respawned at the ring rate (4 per second). After transportFailures
// consecutive transport errors the client refuses calls for transportCooldown
// (ErrUnavailable, the callers take their CLI fallback), then allows one
// retry; any OK response resets the count.
const (
	transportFailures = 3
	transportCooldown = time.Minute
)

// stderrCap bounds the helper's stderr the seat keeps for diagnostics.
const stderrCap = 4 << 10

// spawnFn starts a helper and returns its stdin and stdout. A var so tests
// can serve over in-process pipes instead of a real process.
var spawnFn = spawnHelper

// Client talks to one helper process over stdin/stdout. Calls are
// serialized; a helper that exited (its own recycling, a crash) is respawned
// on the next call; a Client without a path is unavailable for the life of
// the process and every call answers ErrUnavailable.
type Client struct {
	path   string
	stderr *lineBuffer

	mu           sync.Mutex
	cmd          *exec.Cmd
	in           io.WriteCloser
	br           *bufio.Reader
	exited       chan struct{} // closed once the current helper's Wait returned
	failures     int           // consecutive transport errors
	blockedUntil time.Time     // no calls until then (see transportFailures)
	closed       bool
}

// New returns a client for the helper binary at path ("" = unavailable).
func New(path string) *Client {
	return &Client{path: path, stderr: newLineBuffer(stderrCap)}
}

// Available reports whether Call can ever work for this client.
func (c *Client) Available() bool { return c != nil && c.path != "" && !c.closed }

// Path is the helper binary's path ("" when unavailable).
func (c *Client) Path() string { return c.path }

// StderrTail returns the helper's recent stderr (why it exited, if it said).
func (c *Client) StderrTail() string {
	if c == nil || c.stderr == nil {
		return ""
	}
	return c.stderr.String()
}

// spawnHelper starts the copied binary in helper mode with pipes.
func spawnHelper(path string, stderr io.Writer) (*exec.Cmd, io.WriteCloser, io.Reader, error) {
	cmd := exec.Command(path, HelperSubcommand)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, err
	}
	return cmd, in, out, nil
}

// goCall launches the round-trip goroutine; a seam so the nil-pipe pin can
// defer it until after a timeout.
var goCall = safego.Go

// Call sends one request and reads one response. A transport error marks the
// helper dead (the next call respawns it) and is returned to the caller,
// which then takes its CLI fallback.
func (c *Client) Call(req *Request) (*Response, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.path == "" {
		return nil, nil, ErrUnavailable
	}
	if time.Now().Before(c.blockedUntil) {
		return nil, nil, ErrUnavailable
	}
	if c.cmd == nil {
		if err := c.start(); err != nil {
			return nil, nil, err
		}
	}
	type result struct {
		resp    *Response
		payload []byte
		err     error
	}
	done := make(chan result, 1)
	// Capture the pipes under the mutex: a timeout or a transport error
	// clears c.in/c.br (kill, markDead) while this goroutine may still be
	// between starting and its first read - on the captured values it sees
	// a dead pipe (an error, or EOF) instead of a nil dereference.
	in, br := c.in, c.br
	goCall("screencap.call", func() {
		if err := writeRequest(in, req); err != nil {
			done <- result{err: err}
			return
		}
		resp, payload, err := readMessage(br)
		done <- result{resp: resp, payload: payload, err: err}
	})
	limit := time.Duration(req.TimeoutMs) * time.Millisecond
	if limit <= 0 {
		limit = defaultTimeout
	}
	limit += callGrace
	select {
	case r := <-done:
		if r.err != nil {
			c.markDead("transport error: " + r.err.Error())
			return nil, nil, r.err
		}
		c.failures = 0
		return r.resp, r.payload, nil
	case <-time.After(limit):
		c.kill("no answer within " + limit.String())
		return nil, nil, ErrTimeout
	}
}

// start spawns the helper and its reaper.
func (c *Client) start() error {
	cmd, in, out, err := spawnFn(c.path, c.stderr)
	if err != nil {
		debug.Log("screen", "capture helper start failed: %v", err)
		return err
	}
	c.cmd, c.in = cmd, in
	c.br = bufio.NewReaderSize(out, 1<<20)
	c.exited = make(chan struct{})
	exited := c.exited
	// #6396 follow-up: register the helper so an in-place restart
	// (syscall.Exec keeps the pid) stops and reaps it before the exec instead
	// of handing a zombie to the new image; stdin EOF (the helper exits on
	// it) is the graceful stop, the reaper and the restart path share the
	// single-flight Wait.
	child := restart.Track("screencap.helper", cmd, func() { _ = in.Close() })
	safego.Go("screencap.reaper", func() {
		child.Wait() // closes the pipes, so a blocked round trip returns
		c.mu.Lock()
		if c.cmd == cmd {
			c.cmd, c.in, c.br = nil, nil, nil
		}
		c.mu.Unlock()
		close(exited)
	})
	return nil
}

// markDead forgets the current helper after a transport error and kills it
// if it is still alive (our own child; its reaper closes exited); the next
// call respawns unless the failure budget says otherwise.
func (c *Client) markDead(why string) {
	c.noteTransportFailure("lost", why)
	if c.cmd != nil {
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		debug.Log("screen", "capture helper lost (%s); respawning on the next call", why)
	}
	c.cmd, c.in, c.br = nil, nil, nil
}

// noteTransportFailure counts a lost round trip and pauses the helper once
// the budget is spent.
func (c *Client) noteTransportFailure(what, why string) {
	c.failures++
	if c.failures < transportFailures {
		return
	}
	c.blockedUntil = time.Now().Add(transportCooldown)
	c.failures = 0
	debug.Log("screen", "capture helper %s %d times in a row (last: %s); pausing it for %s", what, transportFailures, why, transportCooldown)
}

// kill ends a hung helper (our own child) and forgets it; a hang counts
// toward the failure budget like a transport error.
func (c *Client) kill(why string) {
	debug.Log("screen", "capture helper %s; killing it", why)
	c.noteTransportFailure("hung", why)
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	c.cmd, c.in, c.br = nil, nil, nil
}

// Close stops the helper: stdin EOF lets it exit by itself; after closeWait
// it is killed (our own child only).
func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	cmd, in, exited := c.cmd, c.in, c.exited
	c.cmd, c.in, c.br = nil, nil, nil
	c.mu.Unlock()
	if cmd == nil {
		return
	}
	_ = in.Close()
	select {
	case <-exited:
	case <-time.After(closeWait):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
}

// lineBuffer is a bounded, mutex-guarded stderr sink.
type lineBuffer struct {
	mu  sync.Mutex
	buf []byte
	cap int
}

func newLineBuffer(capacity int) *lineBuffer { return &lineBuffer{cap: capacity} }

func (b *lineBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.cap {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.cap:]...)
	}
	return len(p), nil
}

func (b *lineBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

var (
	defaultOnce   sync.Once
	defaultClient *Client
)

// Default is the process-wide client: the boot-disk copy is ensured on
// first use; an unavailable helper stays unavailable for the process.
func Default() *Client {
	defaultOnce.Do(func() {
		path, ok := ensureHelper()
		if !ok {
			defaultClient = &Client{}
			return
		}
		defaultClient = New(path)
	})
	return defaultClient
}

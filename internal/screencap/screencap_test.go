package screencap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// resetEnsureForTest re-runs copyHelper on the next ensureHelper call.
func resetEnsureForTest() {
	ensureOnce = new(sync.Once)
	ensurePath, ensureOK, ensureWhy = "", false, ""
}

func installEnsureSeams(t *testing.T, exeContent string) (dir, dst, exe string, boot *atomic.Bool) {
	t.Helper()
	base := t.TempDir()
	helperDir := filepath.Join(base, "config", "ggcode", "screen-capture")
	exePath := filepath.Join(base, "bin", "ggcode")
	if err := os.MkdirAll(filepath.Dir(exePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte(exeContent), 0o755); err != nil {
		t.Fatal(err)
	}
	boot = &atomic.Bool{}
	boot.Store(true)
	oldDir, oldExe, oldBoot := userConfigDirFn, executableFn, bootDiskFn
	t.Cleanup(func() {
		userConfigDirFn, executableFn, bootDiskFn = oldDir, oldExe, oldBoot
		resetEnsureForTest()
	})
	userConfigDirFn = func() (string, error) { return filepath.Join(base, "config"), nil }
	executableFn = func() (string, error) { return exePath, nil }
	bootDiskFn = func(string) bool { return boot.Load() }
	resetEnsureForTest()
	return helperDir, filepath.Join(helperDir, helperName), exePath, boot
}

// The boot-disk copy is byte-identical to the running binary: a matching copy
// is kept as is, a rebuilt binary replaces it.
func TestEnsureHelperCopiesAndRefreshesTheBinary(t *testing.T) {
	_, dst, exePath, _ := installEnsureSeams(t, "build one")
	path, ok := ensureHelper()
	if !ok || path != dst {
		t.Fatalf("ensureHelper() = %q, %v (%s); want %q, true", path, ok, ensureWhy, dst)
	}
	if got, _ := os.ReadFile(dst); string(got) != "build one" {
		t.Fatalf("copy = %q, want %q", got, "build one")
	}
	st, err := os.Stat(dst)
	if err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("copy mode = %v, %v; want 0755", st.Mode().Perm(), err)
	}

	// Same binary again: no rewrite (the copy's modification time holds).
	resetEnsureForTest()
	if _, ok := ensureHelper(); !ok {
		t.Fatal("ensureHelper() = false for a matching copy, want true")
	}
	st2, _ := os.Stat(dst)
	if !st2.ModTime().Equal(st.ModTime()) {
		t.Fatal("matching copy was rewritten, want no rewrite")
	}

	// Rebuilt binary: the copy is replaced, atomically (no temp file left).
	if err := os.WriteFile(exePath, []byte("build two"), 0o755); err != nil {
		t.Fatal(err)
	}
	resetEnsureForTest()
	if path, ok := ensureHelper(); !ok || path != dst {
		t.Fatalf("ensureHelper() after a rebuild = %q, %v; want %q, true", path, ok, dst)
	}
	if got, _ := os.ReadFile(dst); string(got) != "build two" {
		t.Fatalf("copy after a rebuild = %q, want %q", got, "build two")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), "*.tmp"))
	if len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

// The helper is unavailable - never an error for a capture - when its
// directory is not on the boot disk, cannot be written, or the binary cannot
// be read; each failure is decided once per process.
func TestEnsureHelperUnavailablePaths(t *testing.T) {
	t.Run("not on the boot disk", func(t *testing.T) {
		dir, _, _, boot := installEnsureSeams(t, "build")
		boot.Store(false)
		path, ok := ensureHelper()
		if ok || path != "" {
			t.Fatalf("ensureHelper() off the boot disk = %q, %v; want unavailable", path, ok)
		}
		if _, err := os.Stat(filepath.Join(dir, helperName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a copy was written off the boot disk: %v", err)
		}
	})
	t.Run("unwritable directory", func(t *testing.T) {
		dir, _, _, _ := installEnsureSeams(t, "build")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if path, ok := ensureHelper(); ok || path != "" {
			t.Fatalf("ensureHelper() in an unwritable dir = %q, %v; want unavailable", path, ok)
		}
	})
	t.Run("unreadable binary", func(t *testing.T) {
		_, _, _, _ = installEnsureSeams(t, "build")
		old := executableFn
		executableFn = func() (string, error) { return "/nonexistent/ggcode", nil }
		t.Cleanup(func() { executableFn = old })
		resetEnsureForTest()
		if path, ok := ensureHelper(); ok || path != "" {
			t.Fatalf("ensureHelper() with an unreadable binary = %q, %v; want unavailable", path, ok)
		}
	})
}

func TestHelperDirIsUnderTheUserConfigDir(t *testing.T) {
	old := userConfigDirFn
	t.Cleanup(func() { userConfigDirFn = old })
	userConfigDirFn = func() (string, error) { return "/users/x/config", nil }
	dir, err := HelperDir()
	if err != nil || dir != "/users/x/config/ggcode/screen-capture" {
		t.Fatalf("HelperDir() = %q, %v", dir, err)
	}
}

// The wire format round-trips through a pipe: a header line, then the raw
// payload; an oversized or truncated payload is refused.
func TestProtocolRoundTripOverPipes(t *testing.T) {
	payload := bytes.Repeat([]byte{7, 7, 7, 7}, 64)
	// Each case gets its own pipe variables: a writer goroutine holds its
	// writer until it is done, and must never see the next case's.
	rd1, wr1 := io.Pipe()
	go func() {
		_ = writeMessage(wr1, &Response{OK: true, W: 16, H: 16, Stride: 64}, payload)
		_ = wr1.Close()
	}()
	resp, got, err := readMessage(bufio.NewReader(rd1))
	if err != nil || !resp.OK || resp.W != 16 || resp.Len != len(payload) || !bytes.Equal(got, payload) {
		t.Fatalf("readMessage = %+v, %d bytes, %v", resp, len(got), err)
	}

	rd2, wr2 := io.Pipe()
	go func() {
		_, _ = wr2.Write([]byte("{\"ok\":true,\"len\":4}\n{ab")) // header promises 4, sends 2
		_ = wr2.Close()
	}()
	if _, _, err := readMessage(bufio.NewReader(rd2)); !errors.Is(err, ErrPayload) {
		t.Fatalf("truncated payload err = %v, want ErrPayload", err)
	}

	rd3, wr3 := io.Pipe()
	go func() {
		// Writer stays open: the reader must refuse the header itself, not
		// trip over an EOF - and a reader that forgot the cap would block
		// on a 512 MB read, so the pin waits only briefly.
		_, _ = wr3.Write([]byte("{\"ok\":true,\"len\":536870913}\n")) // > MaxPayload
	}()
	type answer struct {
		err error
	}
	answers := make(chan answer, 1)
	go func() {
		_, _, err := readMessage(bufio.NewReader(rd3))
		answers <- answer{err: err}
	}()
	select {
	case a := <-answers:
		if !errors.Is(a.err, ErrPayload) || !strings.Contains(a.err.Error(), "len 536870913") {
			t.Fatalf("oversized payload err = %v, want ErrPayload naming len 536870913", a.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readMessage did not refuse the oversized header (the MaxPayload cap is gone)")
	}

	var buf bytes.Buffer
	if err := writeRequest(&buf, &Request{Op: OpGrab, DisplayID: 3, MaxEdge: 320, TimeoutMs: 900}); err != nil {
		t.Fatal(err)
	}
	req, err := readRequest(bufio.NewReader(&buf))
	if err != nil || req.Op != OpGrab || req.DisplayID != 3 || req.MaxEdge != 320 || req.TimeoutMs != 900 {
		t.Fatalf("readRequest = %+v, %v", req, err)
	}
}

// fakeBackend answers grabs with a small frame and counts requests.
type fakeBackend struct {
	grabs atomic.Int32
	deny  bool
	perms bool
}

func (f *fakeBackend) Ping() *Response {
	return &Response{OK: true, Version: "test", Perms: &Perms{ScreenCapture: f.perms}}
}

func (f *fakeBackend) Grab(_ context.Context, req *Request) ([]byte, int, int, int, error) {
	f.grabs.Add(1)
	if f.deny {
		return nil, 0, 0, 0, ErrUnsupported
	}
	w, h := 8, 4
	if req.MaxEdge > 0 && req.MaxEdge < w {
		w = req.MaxEdge
	}
	return make([]byte, w*h*4), w, h, w * 4, nil
}

func (f *fakeBackend) GrabWindow(*Request) ([]byte, int, int, int, [4]int, error) {
	return make([]byte, 4*2*4), 4, 2, 16, [4]int{0, 0, 4, 2}, nil
}

// servePipes runs serve over an in-process pipe pair for a test. Closing
// w ends the session (stdin EOF); the goroutine unwinds on its own.
func servePipes(t *testing.T, b Backend) (w *io.PipeWriter, r *bufio.Reader, done chan error) {
	t.Helper()
	pr, pw := io.Pipe()
	cr, cw := io.Pipe()
	done = make(chan error, 1)
	go func() { done <- serve(pr, cw, b, io.Discard) }()
	t.Cleanup(func() { _ = pw.Close() })
	return pw, bufio.NewReader(cr), done
}

// The helper loop answers ping, grab and grab_window in order and ends
// cleanly when its stdin closes.
func TestServeAnswersRequestsOverPipes(t *testing.T) {
	b := &fakeBackend{perms: true}
	w, r, done := servePipes(t, b)
	call := func(req *Request) *Response {
		t.Helper()
		if err := writeRequest(w, req); err != nil {
			t.Fatal(err)
		}
		resp, payload, err := readMessage(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.OK && resp.Len > 0 && len(payload) != resp.Len {
			t.Fatalf("payload %d bytes, header says %d", len(payload), resp.Len)
		}
		return resp
	}
	if resp := call(&Request{Op: OpPing}); !resp.OK || resp.Perms == nil || !resp.Perms.ScreenCapture || resp.Version != "test" {
		t.Fatalf("ping = %+v", resp)
	}
	if resp := call(&Request{Op: OpGrab, MaxEdge: 4}); !resp.OK || resp.W != 4 || resp.H != 4 || resp.Len != 4*4*4 {
		t.Fatalf("grab = %+v", resp)
	}
	if resp := call(&Request{Op: OpGrabWindow, PID: 1}); !resp.OK || resp.Used != [4]int{0, 0, 4, 2} || resp.Len != 32 {
		t.Fatalf("grab_window = %+v", resp)
	}
	if resp := call(&Request{Op: "bogus"}); resp.OK || !strings.Contains(resp.Err, "unknown op") {
		t.Fatalf("unknown op = %+v, want an error response", resp)
	}
	_ = w.Close()
	if err := <-done; err != nil {
		t.Fatalf("serve returned %v after stdin closed, want nil", err)
	}
}

// The recycling policy ends the process: idle past HelperIdleExit (the
// response in flight is flushed first), and age past HelperMaxLife.
func TestServeRecyclesItself(t *testing.T) {
	oldIdle, oldPoll, oldExit := HelperIdleExit, HelperFootprintPoll, exitFn
	t.Cleanup(func() { HelperIdleExit, HelperFootprintPoll, exitFn = oldIdle, oldPoll, oldExit })
	HelperIdleExit, HelperFootprintPoll = 150*time.Millisecond, 50*time.Millisecond

	var log bytes.Buffer
	exited := make(chan int, 1)
	pr, pw := io.Pipe()
	cr, cw := io.Pipe()
	exitFn = func(code int) {
		exited <- code
		// The real os.Exit never returns; here closing both ends lets the
		// blocked readRequest return so serve unwinds.
		_ = cw.Close()
		_ = pr.Close()
	}
	done := make(chan error, 1)
	go func() { done <- serve(pr, cw, &fakeBackend{}, &log) }()
	if err := writeRequest(pw, &Request{Op: OpPing}); err != nil {
		t.Fatal(err)
	}
	if resp, _, err := readMessage(bufio.NewReader(cr)); err != nil || !resp.OK {
		t.Fatalf("ping = %+v, %v", resp, err)
	}
	select {
	case code := <-exited:
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not exit when idle")
	}
	if !strings.Contains(log.String(), "idle for") {
		t.Fatalf("exit log = %q, want the idle reason", log.String())
	}
	<-done // serve unwound after the policy exit
}

// A helper that exits on its own is respawned transparently on the next
// call; one that cannot answer returns a transport error and is respawned
// too. Both run a REAL child process (this test binary in helper mode).
func TestClientRespawnsAfterHelperExit(t *testing.T) {
	spawns := &atomic.Int32{}
	old := spawnFn
	t.Cleanup(func() { spawnFn = old })
	spawnFn = testSpawn(t, spawns, "serve")

	c := New("test-binary")
	t.Cleanup(c.Close)
	resp, _, err := c.Call(&Request{Op: OpPing})
	if err != nil || resp == nil || !resp.OK {
		t.Fatalf("ping = %+v, %v", resp, err)
	}
	// The child recycles after its short idle (3 s, TestHelperProcess): wait
	// for the reaper to notice the exit before asking again, so the test does
	// not depend on timing under load.
	deadline := time.Now().Add(15 * time.Second)
	for c.cmdAlive() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if c.cmdAlive() {
		t.Fatal("helper did not exit when idle")
	}
	resp, _, err = c.Call(&Request{Op: OpPing})
	if err != nil || resp == nil || !resp.OK {
		t.Fatalf("ping after the helper's exit = %+v, %v; want a transparent respawn", resp, err)
	}
	if n := spawns.Load(); n != 2 {
		t.Fatalf("spawns = %d, want 2 (the exit was followed by a respawn)", n)
	}
}

func TestClientTransportErrorRespawns(t *testing.T) {
	spawns := &atomic.Int32{}
	old := spawnFn
	t.Cleanup(func() { spawnFn = old })
	spawnFn = testSpawn(t, spawns, "exit-now")
	c := New("test-binary")
	t.Cleanup(c.Close)
	for i := 0; i < 2; i++ {
		if _, _, err := c.Call(&Request{Op: OpPing}); err == nil {
			t.Fatal("call to a helper that exits at once succeeded, want a transport error")
		}
	}
	if n := spawns.Load(); n != 2 {
		t.Fatalf("spawns = %d, want 2 (each failed call respawned)", n)
	}
}

// A helper that keeps dying is not respawned at the callers' rate: after
// transportFailures consecutive losses the client refuses calls for the
// cooldown without spawning, then allows one retry; an OK response resets
// the count.
func TestClientPausesAfterRepeatedTransportFailures(t *testing.T) {
	spawns := &atomic.Int32{}
	old := spawnFn
	t.Cleanup(func() { spawnFn = old })
	spawnFn = testSpawn(t, spawns, "exit-now")
	c := New("test-binary")
	t.Cleanup(c.Close)
	for i := 0; i < transportFailures; i++ {
		if _, _, err := c.Call(&Request{Op: OpPing}); err == nil {
			t.Fatal("call to a helper that exits at once succeeded, want a transport error")
		}
	}
	if n := spawns.Load(); n != transportFailures {
		t.Fatalf("spawns = %d, want %d", n, transportFailures)
	}
	// Budget spent: the next calls are refused without a spawn...
	for i := 0; i < 3; i++ {
		if _, _, err := c.Call(&Request{Op: OpPing}); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("call during the cooldown err = %v, want ErrUnavailable", err)
		}
	}
	if n := spawns.Load(); n != transportFailures {
		t.Fatalf("spawns during the cooldown = %d, want %d (no respawn while paused)", n, transportFailures)
	}
	// ...until the cooldown passes: one retry, which may fail again.
	c.mu.Lock()
	c.blockedUntil = time.Now().Add(-time.Second)
	c.mu.Unlock()
	if _, _, err := c.Call(&Request{Op: OpPing}); err == nil {
		t.Fatal("retry after the cooldown succeeded against exit-now, want a transport error")
	}
	if n := spawns.Load(); n != transportFailures+1 {
		t.Fatalf("spawns after the cooldown = %d, want %d (exactly one retry)", n, transportFailures+1)
	}
	c.mu.Lock()
	paused := time.Now().Before(c.blockedUntil)
	c.mu.Unlock()
	if paused {
		t.Fatal("client paused again after a single post-cooldown failure, want the budget to start over")
	}

	// An OK answer resets the count: a healthy helper is never paused.
	spawns.Store(0)
	spawnFn = testSpawn(t, spawns, "serve")
	c.mu.Lock()
	c.blockedUntil = time.Time{}
	c.cmd, c.in, c.br = nil, nil, nil
	c.mu.Unlock()
	resp, _, err := c.Call(&Request{Op: OpPing})
	if err != nil || resp == nil || !resp.OK {
		t.Fatalf("ping against a serving helper = %+v, %v", resp, err)
	}
	c.mu.Lock()
	failures := c.failures
	c.mu.Unlock()
	if failures != 0 {
		t.Fatalf("failures after an OK response = %d, want 0", failures)
	}
}

// The round-trip goroutine must never touch the client's pipe fields after a
// timeout cleared them. With the launcher deferred past the timeout (the
// goroutine had not run yet when kill() ran), the captured pipes answer
// with an error on the buffered channel and nothing dereferences nil; a lazy
// field read panics here - a seat crash before #6320's safego, a stderr
// PANIC after it.
func TestClientCallGoroutineSurvivesAClearedHelper(t *testing.T) {
	spawns := &atomic.Int32{}
	oldSpawn, oldGo, oldGrace := spawnFn, goCall, callGrace
	t.Cleanup(func() { spawnFn, goCall, callGrace = oldSpawn, oldGo, oldGrace })
	spawnFn = testSpawn(t, spawns, "serve")
	callGrace = 20 * time.Millisecond
	var deferred func()
	goCall = func(_ string, fn func()) { deferred = fn }
	c := New("test-binary")
	t.Cleanup(c.Close)
	_, _, err := c.Call(&Request{Op: OpPing, TimeoutMs: 10})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("call with a deferred round trip err = %v, want ErrTimeout", err)
	}
	if deferred == nil {
		t.Fatal("the launcher was not called")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		deferred() // the pipes were cleared meanwhile: dead, not nil
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the deferred round trip did not return")
	}
	if c.cmdAlive() {
		t.Fatal("helper still attached after the timeout, want killed")
	}
}

// An unavailable client answers ErrUnavailable without spawning anything.
func TestUnavailableClientNeverSpawns(t *testing.T) {
	old := spawnFn
	t.Cleanup(func() { spawnFn = old })
	spawnFn = func(string, io.Writer) (*exec.Cmd, io.WriteCloser, io.Reader, error) {
		t.Fatal("unavailable client spawned a helper")
		return nil, nil, nil, errors.New("unreachable")
	}
	c := New("")
	if c.Available() {
		t.Fatal("New(\"\").Available() = true, want false")
	}
	if _, _, err := c.Call(&Request{Op: OpPing}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// testSpawn starts this test binary in helper mode (TestHelperProcess) with
// the given mode: "serve" recycles after a short idle, "exit-now" exits
// before answering.
func testSpawn(t *testing.T, spawns *atomic.Int32, mode string) func(string, io.Writer) (*exec.Cmd, io.WriteCloser, io.Reader, error) {
	t.Helper()
	return func(_ string, stderr io.Writer) (*exec.Cmd, io.WriteCloser, io.Reader, error) {
		spawns.Add(1)
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", mode)
		cmd.Env = append(os.Environ(), "GGCODE_TEST_HELPER=1")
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
}

// TestHelperProcess is the child side of the respawn pins: it is not a test
// of its own, it runs Serve when asked to by GGCODE_TEST_HELPER.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GGCODE_TEST_HELPER") != "1" || len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		t.Skip("helper child process, not a test")
	}
	mode := os.Args[len(os.Args)-1]
	// Comfortably longer than a loaded machine's first round trip: a request
	// in flight is never idle (serve's busy flag), but the gap before the
	// first request is.
	HelperIdleExit, HelperFootprintPoll = 3*time.Second, 100*time.Millisecond
	switch mode {
	case "serve":
		if err := Serve(os.Stdin, os.Stdout); err != nil {
			os.Exit(3)
		}
	case "exit-now":
		os.Exit(0)
	}
	os.Exit(0)
}

// cmdAlive reports whether a helper process is currently attached.
func (c *Client) cmdAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cmd != nil
}

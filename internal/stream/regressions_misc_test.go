// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package stream

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from issue1294_test.go ----

func TestIssue1294_ReadAfterStopReturnsEOF(t *testing.T) {
	fakeFFmpegDir(t, "cat > /dev/null\nexit 0\n")
	enc := NewEncoder(4, 4, 26, 1, "")
	if err := enc.Start(); err != nil {
		t.Skipf("fake ffmpeg start failed: %v", err)
	}
	if err := enc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	done := make(chan struct{})
	var gotErr error
	go func() {
		defer close(done)
		_, gotErr = enc.Read(make([]byte, 64))
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Read blocked after the encoder was reaped")
	}
	if gotErr == nil {
		t.Fatal("Read after reaping must return an error (EOF), got nil")
	}
}

func TestIssue1294_ConcurrentReadDuringCrash(t *testing.T) {
	fakeFFmpegDir(t, "sleep 0.05\ncat > /dev/null\nexit 1\n")
	enc := NewEncoder(4, 4, 26, 1, "")
	if err := enc.Start(); err != nil {
		t.Skipf("fake ffmpeg start failed: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64)
			for {
				_, err := enc.Read(buf)
				if err != nil {
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(80 * time.Millisecond)
		_ = enc.Stop()
	}()
	wg.Wait()

	if _, err := enc.Read(make([]byte, 64)); err == nil {
		t.Fatal("Read after Stop must return EOF so the broadcaster exits on its own")
	}
}

// ---- from zz_issue1631_test.go ----

func TestIssue1631Case4_URLSchemeValidated(t *testing.T) {
	bad := []string{"youtube.example/live", "http://example/live", "rtmp:/typo"}
	for _, u := range bad {
		c := StreamConfig{
			Width: 1920, Height: 1080, FPS: 30, Quality: 28,
			Targets: []StreamTarget{{Name: "t", URL: u, Key: "k", Enabled: true}},
		}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "rtmp://") {
			t.Errorf("url %q must be rejected with a scheme hint, got %v", u, err)
		}
	}
	good := StreamConfig{
		Width: 1920, Height: 1080, FPS: 30, Quality: 28,
		Targets: []StreamTarget{{Name: "t", URL: "rtmp://a.example/live", Key: "k", Enabled: true}},
	}
	if err := good.Validate(); err != nil {
		t.Errorf("valid rtmp url must pass, got %v", err)
	}
}

// ---- from zz_issue3094_test.go ----

func TestIssue3094_StopIsIdempotent(t *testing.T) {
	tgt := NewTarget("probe", "rtmp://127.0.0.1:1935/live/probe")

	tgt.Stop()
	tgt.Stop()
	st := tgt.Status()
	if st.State == TargetLive {
		t.Fatalf("never-started target reports running after Stop: %+v", st)
	}
}

func TestIssue3094_StopNeverBlocks(t *testing.T) {
	tgt := NewTarget("probe2", "rtmp://127.0.0.1:1/live/x")
	tgt.Stop()
	tgt.Stop()
	done := make(chan struct{})
	go func() { tgt.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop blocked on an already-stopped target")
	}
}

// ---- from zz_issue4352_test.go ----

func fillPipeBlockingWrite(t *testing.T, w *os.File, r *os.File) (parked <-chan struct{}, drain func()) {
	written := make(chan struct{}, 1)
	go func() {

		buf := make([]byte, 8<<20)
		_, _ = w.Write(buf)
		written <- struct{}{}
	}()

	select {
	case <-written:
		t.Fatal("8MB write unexpectedly completed into a 64KB pipe")
	case <-time.After(50 * time.Millisecond):
	}
	return written, func() {

		go func() {
			buf := make([]byte, 1<<20)
			for {
				if _, err := r.Read(buf); err != nil {
					return
				}
				select {
				case <-written:
					return
				default:
				}
			}
		}()
	}
}

func TestIssue4352WriteFrameDoesNotHoldLockWhileBlocked(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	e := &Encoder{running: true, stdin: pw}

	parked, drain := fillPipeBlockingWrite(t, pw, pr)
	_ = parked

	frameBlocked := make(chan error, 1)
	go func() { frameBlocked <- e.WriteFrame(make([]byte, 8<<20)) }()

	time.Sleep(100 * time.Millisecond)

	lockWait := make(chan struct{})
	go func() {
		_ = e.IsRunning()
		close(lockWait)
	}()
	select {
	case <-lockWait:

	case <-time.After(2 * time.Second):
		t.Fatal("#4352 regression: IsRunning still blocked while WriteFrame is parked in the stdin write - WriteFrame must not hold e.mu across the write")
	}

	pw.Close()
	pr.Close()
	select {
	case <-frameBlocked:
	case <-time.After(5 * time.Second):
		t.Fatal("WriteFrame never returned after pipe close")
	}
	_ = drain
}

func TestIssue4352StopUnblocksDuringParkedWrite(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	e := &Encoder{running: true, stdin: pw}

	var once sync.Once
	exit := make(chan struct{})
	e.exitCh = exit
	e.cmd = nil
	go func() {
		once.Do(func() { close(exit) })
	}()

	frameBlocked := make(chan error, 1)

	_, _ = pw.Write(make([]byte, 64<<10))
	go func() { frameBlocked <- e.WriteFrame(make([]byte, 4<<20)) }()
	time.Sleep(100 * time.Millisecond)

	done := make(chan struct{})
	go func() { _ = e.Stop(); close(done) }()
	select {
	case <-done:

	case <-time.After(3 * time.Second):
		t.Fatal("#4352 regression: Stop blocked behind a parked WriteFrame")
	}

	errCh := make(chan error, 1)
	go func() { errCh <- e.WriteFrame([]byte("x")) }()
	select {
	case err := <-errCh:
		if err == nil || err.Error() != "encoder not running" {
			t.Fatalf("post-Stop WriteFrame = %v, want encoder not running", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("post-Stop WriteFrame blocked - lock still wedged")
	}
}

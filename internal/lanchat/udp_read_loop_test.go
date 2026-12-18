package lanchat

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeUDPReadConn stands in for *net.UDPConn: every read fails with err
// and the number of read attempts is counted.
type fakeUDPReadConn struct {
	reads atomic.Int32
	err   error
}

func (f *fakeUDPReadConn) ReadFromUDP([]byte) (int, *net.UDPAddr, error) {
	f.reads.Add(1)
	return 0, nil, f.err
}

type fakeTemporaryNetError struct{}

func (fakeTemporaryNetError) Error() string   { return "resource temporarily unavailable" }
func (fakeTemporaryNetError) Timeout() bool   { return false }
func (fakeTemporaryNetError) Temporary() bool { return true }

func TestUDPReadBackoffSchedule(t *testing.T) {
	cases := []struct {
		err  error
		prev time.Duration
		want time.Duration
	}{
		{errors.New("socket destroyed"), 0, udpReadBackoffInitial},
		{errors.New("socket destroyed"), udpReadBackoffInitial, 2 * udpReadBackoffInitial},
		{errors.New("socket destroyed"), udpReadBackoffMax / 2, udpReadBackoffMax},
		{errors.New("socket destroyed"), udpReadBackoffMax, udpReadBackoffMax},
		{fakeTemporaryNetError{}, udpReadBackoffMax, udpReadTemporaryBackoff},
	}
	for _, c := range cases {
		if got := udpReadBackoff(c.err, c.prev); got != c.want {
			t.Errorf("udpReadBackoff(%v, %s) = %s, want %s", c.err, c.prev, got, c.want)
		}
	}
}

func newReadLoopTransport() *UDPTransport {
	return &UDPTransport{
		stopCh:    make(chan struct{}),
		fragments: make(map[string]*fragmentAssembly),
		acks:      make(map[string]chan struct{}),
	}
}

// A persistent read error used to be answered with a bare `continue`, so
// ReadFromUDP failed again at once and the loop pinned a core.
func TestUDPReadLoopPersistentErrorBacksOff(t *testing.T) {
	tr := newReadLoopTransport()
	conn := &fakeUDPReadConn{err: errors.New("sendmsg: network is unreachable")}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tr.readLoop(conn, "test")
	}()

	// 50+100+200+400 = 750ms of scheduled backoff in an 800ms window: a
	// handful of attempts, versus tens of thousands with a bare continue.
	time.Sleep(800 * time.Millisecond)
	reads := conn.reads.Load()
	close(tr.stopCh)
	wg.Wait()

	if reads > 10 {
		t.Errorf("persistent read error retried %d times in 800ms; loop is not backing off", reads)
	}
	if reads < 3 {
		t.Errorf("persistent read error retried only %d times; loop exited instead of retrying", reads)
	}
}

func TestUDPReadLoopStopUnblocksDuringBackoff(t *testing.T) {
	tr := newReadLoopTransport()
	conn := &fakeUDPReadConn{err: errors.New("interface gone")}

	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.readLoop(conn, "test")
	}()

	deadline := time.Now().Add(2 * time.Second)
	for conn.reads.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if conn.reads.Load() < 2 {
		t.Fatalf("read loop made %d attempts; expected it to be running", conn.reads.Load())
	}

	close(tr.stopCh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not interrupt the read loop's backoff sleep")
	}
}

func TestUDPReadLoopExitsOnClosedSocket(t *testing.T) {
	tr := newReadLoopTransport()
	conn := &fakeUDPReadConn{err: net.ErrClosed}

	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.readLoop(conn, "test")
	}()
	defer close(tr.stopCh)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a closed socket must end the read loop without waiting for Stop")
	}
}

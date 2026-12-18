package sessionidx

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Leader-election pins for the Windows loopback transport: an ephemeral
// 127.0.0.1 port can be bound by every process at once, so the lock file is
// the single leader slot. These run on every platform - the net code and the
// lock are platform-neutral.

func newElectionLoopback(t *testing.T) *LoopbackTransport {
	t.Helper()
	disc := filepath.Join(t.TempDir(), "idxd.discovery")
	return &LoopbackTransport{discPath: disc, lockPath: disc + ".lock", tokenPath: disc + ".token"}
}

func TestLoopbackTransport_LeaderElectionSequential(t *testing.T) {
	a := newElectionLoopback(t)
	b := &LoopbackTransport{discPath: a.discPath, lockPath: a.lockPath, tokenPath: a.tokenPath}

	ln, err := a.Listen()
	if err != nil {
		t.Fatalf("first listen: %v", err)
	}
	if _, err := b.Listen(); !errors.Is(err, ErrLeaderAlive) {
		t.Fatalf("second listen must report ErrLeaderAlive, got %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	// The slot is free again: the next starter takes over.
	ln2, err := b.Listen()
	if err != nil {
		t.Fatalf("listen after the leader exited: %v", err)
	}
	ln2.Close()
}

func TestLoopbackTransport_LeaderElectionConcurrent(t *testing.T) {
	disc := filepath.Join(t.TempDir(), "idxd.discovery")
	var wins atomic.Int32
	var mu sync.Mutex
	var listeners []net.Listener
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := &LoopbackTransport{discPath: disc, lockPath: disc + ".lock", tokenPath: disc + ".token"}
			<-start
			ln, err := tr.Listen()
			if err != nil {
				if !errors.Is(err, ErrLeaderAlive) {
					t.Errorf("listen: %v", err)
				}
				return
			}
			wins.Add(1)
			mu.Lock()
			listeners = append(listeners, ln)
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()

	if got := wins.Load(); got != 1 {
		t.Fatalf("want exactly 1 leader, got %d", got)
	}
	for _, ln := range listeners {
		ln.Close()
	}
}

// The leader publishes a 0600 token runfile; the same transport type reads
// it back on the client side.
func TestLoopbackTransport_TokenRunfile(t *testing.T) {
	tr := newElectionLoopback(t)
	ln, err := tr.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	token := tr.AuthToken()
	if token == "" {
		t.Fatal("leader must expose a bearer token")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(tr.tokenFile())
		if err != nil {
			t.Fatalf("stat token file: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("token file mode = %o, want 600", got)
		}
	}

	client := &LoopbackTransport{discPath: tr.discPath, lockPath: tr.lockPath, tokenPath: tr.tokenPath}
	if got := client.AuthToken(); got != token {
		t.Fatalf("client token = %q, want the leader's %q", got, token)
	}
}

// A request without the token (or with a wrong one) must be rejected: the
// loopback port is reachable by every local process.
func TestLoopbackTransport_BearerAuthRejectsMissingOrWrongToken(t *testing.T) {
	tr := newElectionLoopback(t)
	ln, err := tr.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := httptest.NewUnstartedServer(BearerAuth(tr.AuthToken())(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })))
	srv.Listener = ln
	srv.Start()
	defer srv.Close()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext:       dialContextFor(tr, 500*time.Millisecond),
			DisableKeepAlives: true,
		},
		Timeout: 2 * time.Second,
	}
	do := func(token string) int {
		// http:// with a dummy host: the custom DialContext ignores the
		// address and routes over the loopback transport, so TLS does not
		// apply (same shape as TestLoopbackTransport_CarriesHTTP).
		req, err := http.NewRequest(http.MethodGet, "http://idxd.invalid/status", nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("request (token=%q): %v", token, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := do(""); code != http.StatusUnauthorized {
		t.Fatalf("request without token = %d, want 401", code)
	}
	if code := do("not-the-token"); code != http.StatusUnauthorized {
		t.Fatalf("request with wrong token = %d, want 401", code)
	}
	if code := do(tr.AuthToken()); code != http.StatusOK {
		t.Fatalf("request with the leader token = %d, want 200", code)
	}
}

// The holder steps down when its lock file is unlinked/replaced underneath
// it - the only way a live flock/LockFileEx holder can lose the slot.
func TestLoopbackTransport_LeaderStepsDownWhenLockFileReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows refuses to delete a file another handle holds open (no
		// FILE_SHARE_DELETE), so a live leader's lock file cannot be pulled
		// out from under it there: the trigger this test exercises cannot
		// occur, and the unlink below would simply fail.
		t.Skip("lock file replacement is not possible under a live Windows LockFileEx holder")
	}
	old := loopbackWatchEvery
	loopbackWatchEvery = 20 * time.Millisecond
	defer func() { loopbackWatchEvery = old }()

	tr := newElectionLoopback(t)
	ln, err := tr.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	if err := os.Remove(tr.lockFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr.lockFile(), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, derr := tr.Dial(100 * time.Millisecond); derr != nil {
			return // leader stepped down: the listener is closed
		} else {
			c.Close()
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("leader still serving after its lock file was replaced")
}

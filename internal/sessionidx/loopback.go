package sessionidx

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
)

// loopbackWatchEvery is how often the leader re-checks that the lock file it
// owns is still the file on disk (see leaderListener.watch). Package-level
// var so tests can shorten it.
var loopbackWatchEvery = time.Second

// LoopbackTransport is the leader endpoint used on Windows (and
// testable everywhere): a 127.0.0.1-bound TCP listener with an
// ephemeral port (:0), published via a discovery file. QA correction B
// (#5149): loopback binds do not trigger the Windows firewall prompt
// and the ephemeral port removes fixed-port collisions, replacing the
// non-stdlib named pipe.
//
// The whole implementation is platform-neutral net code, so it is
// fully testable on darwin/linux; only the NewTransport dispatch is
// Windows-specific.
//
// Leader election: unlike the unix transport (whose socket file is the
// single leader slot), an ephemeral loopback port can be bound by every
// process at once, so the discovery file alone cannot elect. The lock file
// next to it is the slot: Listen() takes it with util.TryFileLock - success
// means this process is the leader; util.ErrLockBusy means a live leader
// already holds it and the caller stays a client. A crashed holder releases
// the lock with its process, so the next starter takes over. The returned
// listener releases the lock on Close and steps down if the lock file is
// unlinked/replaced underneath it.
//
// Authentication: 127.0.0.1 is reachable by every process on the machine,
// so the leader generates a random per-run bearer token, publishes it in a
// 0600 runfile next to the discovery file, and requires it on every request
// (sessionidxd wraps its handlers with BearerAuth). Clients read the same
// file (same-user access) and send Authorization: Bearer <token>; a request
// without it is rejected, so an unrelated local process can neither read the
// index nor drive the host.
type LoopbackTransport struct {
	discPath  string
	lockPath  string
	tokenPath string
	lastPort  int    // set by Listen; 0 when not bound
	token     string // set on the leader that generated it
}

func (t *LoopbackTransport) Name() string { return "loopback" }

func (t *LoopbackTransport) lockFile() string {
	if t.lockPath != "" {
		return t.lockPath
	}
	return t.discPath + ".lock"
}

func (t *LoopbackTransport) tokenFile() string {
	if t.tokenPath != "" {
		return t.tokenPath
	}
	return t.discPath + ".token"
}

func (t *LoopbackTransport) Listen() (net.Listener, error) {
	// Election first: exactly one process can hold the lock, and that
	// process is the leader.
	unlock, err := util.TryFileLock(t.lockFile())
	if err != nil {
		if errors.Is(err, util.ErrLockBusy) {
			return nil, fmt.Errorf("%w: %s", ErrLeaderAlive, t.lockFile())
		}
		return nil, fmt.Errorf("sessionidx: acquire leader lock %s: %w", t.lockFile(), err)
	}

	// Stale discovery from a dead leader never blocks us: we always
	// bind a fresh ephemeral port and atomically overwrite the file.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		unlock()
		return nil, err
	}
	tcp, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		ln.Close()
		unlock()
		return nil, fmt.Errorf("sessionidx: loopback listener addr %v is not TCP", ln.Addr())
	}

	token, err := loopbackNewToken()
	if err != nil {
		ln.Close()
		unlock()
		return nil, err
	}
	if terr := writeLoopbackToken(t.tokenFile(), token); terr != nil {
		ln.Close()
		unlock()
		return nil, fmt.Errorf("sessionidx: publish token %s: %w", t.tokenFile(), terr)
	}
	d := discovery{Port: tcp.Port, PID: os.Getpid(), Started: time.Now().UnixNano()}
	if werr := writeDiscovery(t.discPath, d); werr != nil {
		ln.Close()
		unlock()
		return nil, fmt.Errorf("sessionidx: publish discovery %s: %w", t.discPath, werr)
	}
	t.lastPort = tcp.Port
	t.token = token
	lockFi, _ := os.Stat(t.lockFile()) // identity of the slot we own
	return newLeaderListener(ln, unlock, t, lockFi), nil
}

func (t *LoopbackTransport) Dial(timeout time.Duration) (net.Conn, error) {
	d, err := readDiscovery(t.discPath)
	if err != nil {
		return nil, err
	}
	return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", d.Port), timeout)
}

// AuthToken implements AuthTokenProvider: the leader returns the token it
// generated, a client reads the 0600 runfile the leader published.
func (t *LoopbackTransport) AuthToken() string {
	if t.token != "" {
		return t.token
	}
	body, err := os.ReadFile(t.tokenFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(body))
}

func (t *LoopbackTransport) Cleanup() {
	// Only remove the discovery artifacts when nobody answers it; a live
	// leader must keep its published port and token. The lock file is never
	// removed here: it is the election slot, and a live holder's watchdog
	// would treat an unlink as a lost election.
	if c, derr := t.Dial(200 * time.Millisecond); derr == nil {
		c.Close()
		return
	}
	_ = os.Remove(t.discPath)
	_ = os.Remove(t.tokenFile())
}

func (t *LoopbackTransport) Descriptor() string {
	if t.lastPort <= 0 {
		return ""
	}
	return fmt.Sprintf("tcp:127.0.0.1:%d", t.lastPort)
}

// leaderListener ties the leader endpoint to the leader lock: Close releases
// the lock and the published artifacts. A watcher steps the leader down when
// the lock file it owns is unlinked or replaced - the only way a live
// flock/LockFileEx holder can lose the slot.
type leaderListener struct {
	net.Listener
	once      sync.Once
	stopCh    chan struct{}
	release   func()
	discPath  string
	tokenPath string
}

func newLeaderListener(ln net.Listener, release func(), t *LoopbackTransport, lockFi os.FileInfo) *leaderListener {
	ll := &leaderListener{
		Listener:  ln,
		stopCh:    make(chan struct{}),
		release:   release,
		discPath:  t.discPath,
		tokenPath: t.tokenFile(),
	}
	if lockFi != nil {
		// Capture the interval here, on the caller's goroutine, instead of
		// reading the package var inside the watcher: the var is a test knob
		// that a later test may rewrite while a closed listener's watcher is
		// still starting up, which the race detector flags.
		every := loopbackWatchEvery
		safego.Go("sessionidx.leader-watch", func() { ll.watch(t.lockFile(), lockFi, every) })
	}
	return ll
}

func (l *leaderListener) Close() error { return l.close(true) }

func (l *leaderListener) close(removeArtifacts bool) error {
	err := l.Listener.Close()
	l.once.Do(func() {
		close(l.stopCh)
		if removeArtifacts {
			_ = os.Remove(l.discPath)
			_ = os.Remove(l.tokenPath)
		}
		l.release()
	})
	return err
}

func (l *leaderListener) watch(lockPath string, own os.FileInfo, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-l.stopCh:
			return
		case <-tick.C:
			fi, err := os.Stat(lockPath)
			if err == nil && os.SameFile(own, fi) {
				continue
			}
			// The slot was unlinked or replaced: another process may take
			// it. Step down without removing the artifacts - they may
			// already belong to the new leader.
			debug.Log("sessionidx", "leader lock %s lost; stepping down", lockPath)
			_ = l.close(false)
			return
		}
	}
}

func loopbackNewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// writeLoopbackToken publishes the per-run bearer token. Same 0600/atomic
// discipline as the discovery file: only the owning user may read it.
func writeLoopbackToken(path, token string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// BearerAuth wraps an HTTP handler and rejects any request that does not
// carry the leader's per-run token. Used for the loopback endpoint, which -
// unlike a filesystem-scoped unix socket - is reachable by every process on
// the machine.
func BearerAuth(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token == "" || !bearerTokenMatch(r, token) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="sessionidxd"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func bearerTokenMatch(r *http.Request, token string) bool {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(h[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

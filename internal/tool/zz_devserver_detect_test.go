package tool

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestExtractDevServerURLs(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []string
	}{
		{"vite", "  ➜  Local:   http://localhost:5173/", []string{"http://localhost:5173"}},
		// Only loopback is a preview target: a LAN address in job output is
		// untrusted text and must not be probed (and must not occupy the port
		// slot either, or the Local line printed after it would be dropped).
		{"vite network only", "  ➜  Network: http://10.0.0.5:5173/", nil},
		{"vite local+network same port: loopback wins", "  Local:   http://localhost:5173/\n  Network: http://10.0.0.5:5173/", []string{"http://localhost:5173"}},
		{"vite network line then local line", "  ➜  Network: http://192.168.1.7:5173/\n  ➜  Local:   http://localhost:5173/", []string{"http://localhost:5173"}},
		{"next", "- Local:        http://localhost:3000", []string{"http://localhost:3000"}},
		{"cra", "You can now view client in the browser.\n\n  Local:            http://localhost:3000/", []string{"http://localhost:3000"}},
		{"uvicorn wildcard", "Uvicorn running on http://0.0.0.0:8000 (Press CTRL+C to quit)", []string{"http://127.0.0.1:8000"}},
		{"rails", "* Listening on http://localhost:3000", []string{"http://localhost:3000"}},
		{"ipv6 wildcard", "Listening on http://[::]:8080/", []string{"http://127.0.0.1:8080"}},
		{"ipv6 loopback", "Local: http://[::1]:8080/", []string{"http://127.0.0.1:8080"}},
		{"ipv4 loopback literal kept", "Local: http://127.8.8.8:8080/", []string{"http://127.8.8.8:8080"}},
		{"dotlocal dropped", "Serving at http://myapp.local:4000", nil},
		{"python http.server", "Serving HTTP on 0.0.0.0 port 8000 (http://0.0.0.0:8000/) ...", []string{"http://127.0.0.1:8000"}},
		{"custom node server port only", "Server listening on port 3000", []string{"http://127.0.0.1:3000"}},
		{"port too low ignored", "listening on port 80", nil},
		{"not a port banner", "Listening on port", nil},
		{"external host ignored", "see https://example.com:8443/docs", nil},
		{"port out of range", "http://localhost:99999/", nil},
	}
	for _, c := range cases {
		got := extractDevServerURLs(c.line)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestProbeDevServer(t *testing.T) {
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><title>app</title>"))
	}))
	defer html.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer api.Close()

	if !probeDevServer(html.URL) {
		t.Fatal("HTML root must be accepted")
	}
	if probeDevServer(api.URL) {
		t.Fatal("JSON API must be rejected (nothing to preview)")
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	addr := closed.URL
	closed.Close()
	prevAttempts, prevEvery := devServerProbeAttempts, devServerProbeEvery
	devServerProbeAttempts, devServerProbeEvery = 2, 50*time.Millisecond
	defer func() { devServerProbeAttempts, devServerProbeEvery = prevAttempts, prevEvery }()
	start := time.Now()
	if probeDevServer(addr) {
		t.Fatal("closed port must be rejected")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("closed-port probe took too long: %s", time.Since(start))
	}
}

// A job's output can name any address. The probe must not dial or GET a
// non-loopback one even when handed the URL directly: a fake dial counts the
// attempts, and the HTML server on loopback proves the counter sees dials.
func TestProbeDevServer_NonLoopbackNotProbed(t *testing.T) {
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>hi</h1>"))
	}))
	defer html.Close()

	var dials atomic.Int32
	origDial := devServerDial
	devServerDial = func(network, addr string, d time.Duration) (net.Conn, error) {
		dials.Add(1)
		return net.DialTimeout(network, addr, d)
	}
	t.Cleanup(func() { devServerDial = origDial })

	for _, url := range []string{
		"http://10.0.0.5:5173", "http://192.168.1.7:3000", "http://myapp.local:4000",
		"http://[fe80::1]:8080", "http://example.com:8443",
	} {
		if probeDevServer(url) {
			t.Errorf("non-loopback %s must not be probed, let alone accepted", url)
		}
	}
	if n := dials.Load(); n != 0 {
		t.Fatalf("non-loopback URLs caused %d dial(s), want 0", n)
	}
	if !probeDevServer(html.URL) {
		t.Fatal("loopback HTML server must still be accepted")
	}
	if dials.Load() == 0 {
		t.Fatal("test setup: the loopback probe must go through the counting dial")
	}
}

// End to end through the job buffer: the URL is sniffed once per port, the
// probe confirms HTML, the hook receives one event; a repeated line does
// not re-emit. Without a hook nothing is probed.
func TestCommandJobSniffDevServers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>hi</h1>"))
	}))
	defer srv.Close()
	port := devServerPort(srv.URL)

	var mu sync.Mutex
	var events []DevServerEvent
	defer SetDevServerHook(nil)

	job := &CommandJob{ID: "job-1", Command: "npm run dev", sniffDev: true}
	job.appendOutput("  ➜  Local:   http://localhost:" + strconv.Itoa(port) + "/\n")
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if len(events) != 0 {
		t.Fatalf("no hook installed, got events: %+v", events)
	}

	if len(job.devPorts) != 0 {
		t.Fatalf("ports must not be marked sniffed without a hook: %v", job.devPorts)
	}
	mu.Unlock()

	SetDevServerHook(func(ev DevServerEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})

	plain := &CommandJob{ID: "job-2", Command: "curl -s http://localhost:" + strconv.Itoa(port)}
	plain.appendOutput("ok http://localhost:" + strconv.Itoa(port) + "/\n")
	job.appendOutput("  ➜  Local:   http://localhost:" + strconv.Itoa(port) + "/\n")
	job.appendOutput("  ➜  Local:   http://localhost:" + strconv.Itoa(port) + "/\n")
	waitFor(t, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) > 0
	})
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 {
		t.Fatalf("expected exactly one event per port, got %d: %+v", len(events), events)
	}
	if events[0].JobID != "job-1" {
		t.Fatalf("only the start_command job may emit, got job %q", events[0].JobID)
	}
	if events[0].Port != port || events[0].Source != "npm run dev" {
		t.Fatalf("unexpected event: %+v", events[0])
	}
}

// A LAN address in job output is not a preview target: no port is recorded
// (so a later "Local:" line for the same port is still sniffed) and no
// probe goroutine is started, so no event can follow.
func TestCommandJobSniff_IgnoresNonLoopback(t *testing.T) {
	var events atomic.Int32
	SetDevServerHook(func(DevServerEvent) { events.Add(1) })
	t.Cleanup(func() { SetDevServerHook(nil) })

	job := &CommandJob{ID: "job-lan", Command: "npm run dev", sniffDev: true}
	job.appendOutput("  ➜  Network: http://10.0.0.5:5173/\n  ➜  Network: http://192.168.1.7:5173/\n")
	job.mu.Lock()
	ports := len(job.devPorts)
	job.mu.Unlock()
	if ports != 0 {
		t.Fatalf("non-loopback banners must not be recorded as candidate ports, got %d", ports)
	}
	time.Sleep(150 * time.Millisecond)
	if n := events.Load(); n != 0 {
		t.Fatalf("non-loopback banners produced %d event(s), want 0", n)
	}
}

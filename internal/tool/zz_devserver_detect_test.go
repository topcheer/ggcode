package tool

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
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
		{"vite network only", "  ➜  Network: http://10.0.0.5:5173/", []string{"http://10.0.0.5:5173"}},
		{"vite local+network same port: loopback wins", "  Local:   http://localhost:5173/\n  Network: http://10.0.0.5:5173/", []string{"http://localhost:5173"}},
		{"next", "- Local:        http://localhost:3000", []string{"http://localhost:3000"}},
		{"cra", "You can now view client in the browser.\n\n  Local:            http://localhost:3000/", []string{"http://localhost:3000"}},
		{"uvicorn wildcard", "Uvicorn running on http://0.0.0.0:8000 (Press CTRL+C to quit)", []string{"http://127.0.0.1:8000"}},
		{"rails", "* Listening on http://localhost:3000", []string{"http://localhost:3000"}},
		{"ipv6 loopback", "Local: http://[::1]:8080/", []string{"http://127.0.0.1:8080"}},
		{"dotlocal", "Serving at http://myapp.local:4000", []string{"http://myapp.local:4000"}},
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

	// No hook installed: nothing is probed, nothing is emitted.
	job := &CommandJob{ID: "job-1", Command: "npm run dev", sniffDev: true}
	job.appendOutput("  ➜  Local:   http://localhost:" + strconv.Itoa(port) + "/\n")
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if len(events) != 0 {
		t.Fatalf("no hook installed, got events: %+v", events)
	}
	// The port was NOT consumed while no hook was installed.
	if len(job.devPorts) != 0 {
		t.Fatalf("ports must not be marked sniffed without a hook: %v", job.devPorts)
	}
	mu.Unlock()

	SetDevServerHook(func(ev DevServerEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	// run_command-style jobs (sniffDev=false) are never sniffed, hook or not.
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

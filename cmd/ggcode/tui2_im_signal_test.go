package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

// fakeSignalPaths records what a fake signal-cli-rest-api was asked for.
type fakeSignalPaths struct {
	mu sync.Mutex
	// status is the answer for /v1/about (0 = 200).
	status int
	paths  []string
}

func (f *fakeSignalPaths) record(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, path)
	code := f.status
	if code == 0 {
		code = http.StatusOK
	}
	return code
}

func (f *fakeSignalPaths) setStatus(code int) {
	f.mu.Lock()
	f.status = code
	f.mu.Unlock()
}

func (f *fakeSignalPaths) joined() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.paths, ",")
}

// The Signal form's host probe reaches im.CheckSignalDaemonContext at the
// entered base URL - GET {base}/v1/about on a fake signal-cli-rest-api - and
// keeps the legacy rules through the 3 s deadline: a 404 is still reachable,
// a dead host is not (S4#10).
func TestSignalDaemonCheckOpenTUIProbesTheEnteredBaseURL(t *testing.T) {
	fake := &fakeSignalPaths{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(fake.record(r.URL.Path))
	}))
	defer srv.Close()
	if err := signalDaemonCheckOpenTUI(srv.URL); err != nil {
		t.Fatalf("probe of the fake daemon: %v", err)
	}
	// A trailing slash (how a config value may be written) and a bare
	// host:port both probe the same endpoint.
	fake.setStatus(http.StatusNotFound)
	if err := signalDaemonCheckOpenTUI(srv.URL + "/"); err != nil {
		t.Fatalf("a 404 from the daemon must still count as reachable: %v", err)
	}
	if err := signalDaemonCheckOpenTUI(strings.TrimPrefix(srv.URL, "http://")); err != nil {
		t.Fatalf("bare host:port: %v", err)
	}
	if got := fake.joined(); got != "/v1/about,/v1/about,/v1/about" {
		t.Fatalf("probed %v, want /v1/about each time", got)
	}
	fake.setStatus(http.StatusInternalServerError)
	if err := signalDaemonCheckOpenTUI(srv.URL); err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("a 500 must be an error: %v", err)
	}
	dead := srv.URL
	srv.Close()
	if err := signalDaemonCheckOpenTUI(dead); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("a dead daemon must be an error: %v", err)
	}
}

// signalDaemonInstallOpenTUI runs exactly the legacy Docker command under a
// 120 s context and hands the combined output back; a failure carries it.
// The runner is a recorder here - docker is never really run.
func TestSignalDaemonInstallOpenTUIRunsTheLegacyCommand(t *testing.T) {
	real := signalDaemonRunner
	restored := swapSignalDaemonRunner(t, func(ctx context.Context, command string) (string, error) {
		if command != im.SignalDaemonInstallCommand() {
			t.Errorf("command = %q, want the legacy install command", command)
		}
		if want := "docker run -d --name signal-cli-rest-api -p 8080:8080 -v signal-cli-config:/home/.local/share/signal-cli/ bbernhard/signal-cli-rest-api:latest"; command != want {
			t.Errorf("the legacy command changed:\n got %q\nwant %q", command, want)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 120*time.Second || time.Until(deadline) < 110*time.Second {
			t.Errorf("install context deadline = %v, want the legacy 120 s", time.Until(deadline))
		}
		return "container-id\n", nil
	})
	if out, err := signalDaemonInstallOpenTUI(); err != nil || out != "container-id\n" {
		t.Fatalf("install = %q, %v; want the runner's output", out, err)
	}
	restored()
	swapSignalDaemonRunner(t, func(context.Context, string) (string, error) {
		return "docker: permission denied", context.DeadlineExceeded
	})
	out, err := signalDaemonInstallOpenTUI()
	if err == nil || !strings.HasPrefix(err.Error(), "install failed: ") || !strings.Contains(err.Error(), "context deadline exceeded") || !strings.Contains(err.Error(), "docker: permission denied") {
		t.Fatalf("failed install = %q, %v; want install failed with the output", out, err)
	}
	// The real runner goes through util.NewShellCommandContext (the legacy
	// panel's path): a harmless command proves the shell, the combined output
	// and the error path.
	if out, err := real(context.Background(), "echo runner-ok"); err != nil || strings.TrimSpace(out) != "runner-ok" {
		t.Fatalf("real runner = %q, %v", out, err)
	}
	if _, err := real(context.Background(), "exit 3"); err == nil {
		t.Fatal("the real runner must report a failing command")
	}
}

// swapSignalDaemonRunner installs a recording runner for the test and returns
// the restore func (also run at cleanup).
func swapSignalDaemonRunner(t *testing.T, runner func(context.Context, string) (string, error)) (restore func()) {
	t.Helper()
	old := signalDaemonRunner
	signalDaemonRunner = runner
	restore = func() { signalDaemonRunner = old }
	t.Cleanup(restore)
	return restore
}

// docker on PATH gates the install offer: exec.LookPath finds an executable
// named docker in PATH, and does not when PATH has none (the real host
// function; t.Setenv scopes the PATH to a temp dir). Windows resolves a bare
// name through PATHEXT only, so the fixture is docker.exe there - LookPath
// only stats the file, the body never runs - and PATHEXT stays intact.
func TestSignalDaemonDockerAvailableOpenTUI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if signalDaemonDockerAvailableOpenTUI() {
		t.Fatal("no docker in PATH must report unavailable")
	}
	name := "docker"
	if runtime.GOOS == "windows" {
		name = "docker.exe"
	}
	docker := filepath.Join(dir, name)
	if err := os.WriteFile(docker, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !signalDaemonDockerAvailableOpenTUI() {
		t.Fatal("an executable docker on PATH must report available")
	}
}

// The host function asks LookPath for "docker" exactly once per call and
// reports availability from its error alone - checked through the seam, since
// a PATH fixture cannot show which name was looked up.
func TestSignalDaemonDockerAvailableUsesLookPath(t *testing.T) {
	var asked []string
	if dockerAvailable(func(name string) (string, error) {
		asked = append(asked, name)
		return "", errors.New("exec: \"docker\": executable file not found in $PATH")
	}) {
		t.Fatal("a LookPath error must report unavailable")
	}
	if !dockerAvailable(func(name string) (string, error) {
		asked = append(asked, name)
		return "/usr/local/bin/docker", nil
	}) {
		t.Fatal("a resolved docker must report available")
	}
	if len(asked) != 2 || asked[0] != "docker" || asked[1] != "docker" {
		t.Fatalf("LookPath asked for %v, want \"docker\" each time", asked)
	}
}

// The save half of the real path: a Signal adapter saved the way the form
// saves it (base_url + account, enabled) starts through im.StartNamedAdapter
// and connects to the fake daemon (health, then the receive stream).
func TestSaveOpenTUIIMAdapterSignalStartsAgainstFakeDaemon(t *testing.T) {
	fake := &fakeSignalPaths{}
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = fake.record(r.URL.Path)
		switch r.URL.Path {
		case "/v1/health":
			_, _ = w.Write([]byte(`{}`))
		case "/v1/receive/+15551234567":
			select {
			case <-done:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	defer close(done)
	cfg, cfgPath := loadIMSaveTestConfig(t)
	mgr := newTestIMManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := imSaveDeps{cfg: cfg, mgr: mgr, workingDir: "/tmp/ws", startNamed: func(name string) error {
		return im.StartNamedAdapter(ctx, cfg.IMSnapshot(), name, mgr)
	}}
	in := tui2.IMAdapterConfigInfo{Name: "sig-main", Platform: "signal", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"base_url": srv.URL, "account": "+15551234567"}}
	if _, err := saveOpenTUIIMAdapter(d, "", in); err != nil {
		t.Fatalf("save: %v", err)
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "sig-main")
	if !saved.Enabled || saved.Platform != "signal" || saved.Extra["base_url"] != srv.URL || saved.Extra["account"] != "+15551234567" {
		t.Fatalf("persisted sig-main = %+v", saved)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		connected := false
		for _, a := range mgr.Snapshot().Adapters {
			if a.Name == "sig-main" && a.Status == "connected" {
				connected = true
			}
		}
		if connected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, a := range mgr.Snapshot().Adapters {
		if a.Name == "sig-main" && a.Status != "connected" {
			t.Fatalf("adapter state = %+v, want connected against the fake daemon (paths %s)", a, fake.joined())
		}
	}
	// "connected" is published right after the health check; the receive long
	// poll follows at once, so wait for it rather than race it.
	deadline = time.Now().Add(3 * time.Second)
	var saw string
	for time.Now().Before(deadline) {
		if saw = fake.joined(); strings.Contains(saw, "/v1/receive/+15551234567") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(saw, "/v1/health") || !strings.Contains(saw, "/v1/receive/+15551234567") {
		t.Fatalf("fake daemon saw %s, want the adapter's health check and receive poll", saw)
	}
}

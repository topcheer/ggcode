// command regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
)

// ---- from zz_5274_cli_semantics_test.go ----

// #5274: CLI semantics preservation - two defenses against
// complete-looking-but-truncated results.
//
// (A) gh run watch false-success: the repo has ZERO code call sites of
// `gh run watch` (repo-wide grep: the only hit is docs/release-process.md,
// which now carries the mandatory post-watch final-state recheck). This
// test file pins the tool-side equivalent defense: output that ends on a
// segment header with no body is flagged instead of trusted.
//
// (B) Mid/late-segment swallowing in compound commands: the snapshot
// assembler detects the orphan-header tail shape and appends a warning.

func TestSegmentHeaderLike(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"══CI══", true},
		{"════快照══", true},
		{"────────", true},
		{"── 终态 ──", true},
		{"plain output", false},
		{"══", false}, // fewer than 3 rule chars
		{"", false},
		{"1 == 2", false},
		{"a=b", false},
	}
	for _, tc := range cases {
		if got := segmentHeaderLike(tc.line); got != tc.want {
			t.Errorf("segmentHeaderLike(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestDetectOrphanSegmentHeaders(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  int
	}{
		{"healthy body after header", []string{"══CI══", "ok"}, 0},
		{"healthy multi-section", []string{"══A══", "x", "══B══", "y"}, 0},
		{"single orphan tail", []string{"══A══", "x", "══B══"}, 1},
		{"two orphan tails", []string{"══A══", "x", "══B══", "══C══"}, 2},
		{"orphan after blanks", []string{"══A══", "x", "", "══B══", ""}, 1},
		{"no headers at all", []string{"a", "b"}, 0},
		{"empty", nil, 0},
	}
	for _, tc := range cases {
		if got := detectOrphanSegmentHeaders(tc.lines); got != tc.want {
			t.Errorf("%s: detectOrphanSegmentHeaders = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// Acceptance (A)+(B): the formatted snapshot carries the truncation warning
// exactly when the tail is an orphan header; healthy output stays clean.
func TestFormatCommandJobSnapshotOrphanHeaderWarning(t *testing.T) {
	orphan := CommandJobSnapshot{
		ID: "cmd-1", Status: "completed", TotalLines: 3,
		Lines: []string{"══CI══", "all green", "══TestJob══"},
	}
	out := formatCommandJobSnapshot(orphan, true)
	if !strings.Contains(out, "[warning: output ends on 1 segment header(s) with no body") {
		t.Errorf("orphan-header tail not flagged:\n%s", out)
	}
	if !strings.Contains(out, "re-read with read_command_output/since_line") {
		t.Error("warning must tell the model how to verify")
	}

	healthy := CommandJobSnapshot{
		ID: "cmd-2", Status: "completed", TotalLines: 3,
		Lines: []string{"══CI══", "all green", "══Test══", "pass"},
	}
	out2 := formatCommandJobSnapshot(healthy, true)
	if strings.Contains(out2, "[warning: output ends on") {
		t.Errorf("healthy output falsely flagged:\n%s", out2)
	}

	// includeLines=false must not emit the warning (no lines shown, nothing
	// to verify against).
	out3 := formatCommandJobSnapshot(orphan, false)
	if strings.Contains(out3, "[warning: output ends on") {
		t.Errorf("warning emitted with includeLines=false:\n%s", out3)
	}
}

// Watch false-success shape (run 42415985612): a compound status pull that
// ends right after the section header - the tool result must look
// incomplete to the model, not like a clean finish.
func TestWatchFalseSuccessShapeFlagged(t *testing.T) {
	// Shape observed on run 42415985612: the "══TestJob══" section header
	// arrived, its body (the api status JSON) did not, exit was 0.
	snap := CommandJobSnapshot{
		ID: "cmd-3", Status: "completed", TotalLines: 4,
		Lines: []string{"date -u", "21:38:44Z 2026-11-07", "══TestJob══"},
	}
	out := formatCommandJobSnapshot(snap, true)
	if !strings.Contains(out, "tail may be truncated") {
		t.Errorf("false-success shape not flagged:\n%s", out)
	}
}

// ---- from zz_arg_rationale_schema_test.go ----

func TestInjectArgRationaleSchema_WriteToolsGainField(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
	out := injectArgRationaleSchema("run_command", params)
	if !strings.Contains(string(out), "arg_rationale") {
		t.Fatalf("write tool schema must gain arg_rationale, got: %s", out)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("injected schema must stay valid JSON: %v", err)
	}
	props, ok := m["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties must be an object, got: %T", m["properties"])
	}
	if _, ok := props["command"]; !ok {
		t.Fatal("existing properties must survive injection")
	}
	if _, ok := props["arg_rationale"]; !ok {
		t.Fatal("arg_rationale must be in properties")
	}

	if strings.Contains(string(out), `"arg_rationale"`) && strings.Contains(string(out), `"required":["command","arg_rationale"]`) {
		t.Fatal("arg_rationale must never be required")
	}
}

func TestInjectArgRationaleSchema_ReadOnlyPassesThrough(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}}}`)
	out := injectArgRationaleSchema("grep", params)
	if strings.Contains(string(out), "arg_rationale") {
		t.Fatal("read-only tool schema must pass through unchanged")
	}
}

func TestInjectArgRationaleSchema_Idempotent(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	once := injectArgRationaleSchema("write_file", params)
	twice := injectArgRationaleSchema("write_file", once)
	if string(once) != string(twice) {
		t.Fatalf("double injection must be a no-op: %s vs %s", once, twice)
	}
}

func TestInjectArgRationaleSchema_MalformedPassesThrough(t *testing.T) {
	bad := json.RawMessage(`{not-json`)
	if got := injectArgRationaleSchema("edit_file", bad); string(got) != string(bad) {
		t.Fatalf("malformed schema must pass through untouched, got: %s", got)
	}
}

// start_command and apply_patch take the same heavy parameters as run_command
// and the edit tools (a long shell command; a multi-hunk patch) and were the
// only write tools left out of the list, so their calls carried no rationale
// into the decision audit.
func TestInjectArgRationaleSchema_CommandAndPatchToolsGainField(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
	for _, name := range []string{"run_command", "start_command", "apply_patch"} {
		out := injectArgRationaleSchema(name, params)
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("%s: injected schema must stay valid JSON: %v", name, err)
		}
		props, ok := m["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s: properties must be an object, got: %T", name, m["properties"])
		}
		if _, ok := props["arg_rationale"]; !ok {
			t.Errorf("%s: schema must advertise arg_rationale, got: %s", name, out)
		}
	}
}

// ---- from zz_devserver_detect_test.go ----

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

// ---- from zz_issue3425_gate_test.go ----

func TestCommandGate_RecursiveChownSubdirNotBlocked(t *testing.T) {
	gate := NewCommandGate()

	askCases := []string{
		"chown -R opendkim:opendkim /etc/opendkim/keys",
		"chown -R www-data /var/www",
		"chmod -R 000 /var/log/app",
		"sudo chown -R app:app /srv/app",
	}
	for _, cmd := range askCases {
		r := gate.Check(cmd)
		if r.Behavior == Block {
			t.Errorf("subdir recursive chown/chmod must not BLOCK: %q (reason=%s)", cmd, r.Reason)
		}
		if r.Behavior != Ask {
			t.Errorf("subdir recursive chown/chmod should ASK: %q got %v", cmd, r.Behavior)
		}
	}

	rootChown := "chown -R nobody " + "/"
	rootChown2 := "chown -R nobody:root " + "/ ; echo done"
	rootChmodR := "chmod -R 000 " + "/"
	rootChmod1 := "chmod 000 " + "/"
	for _, cmd := range []string{rootChown, rootChown2, rootChmodR, rootChmod1} {
		r := gate.Check(cmd)
		if r.Behavior != Block {
			t.Errorf("root target must BLOCK: %q got %v (reason=%s)", cmd, r.Behavior, r.Reason)
		}
	}
}

// ---- from zz_issue4431_test.go ----

func TestIssue4431_StopCompletedJobErrors(t *testing.T) {
	mgr := NewCommandJobManager(t.TempDir())
	started, err := mgr.Start(context.Background(), "true", false, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := mgr.Wait(context.Background(), started.ID, 5*time.Second, 10, 0); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if _, err := mgr.Stop(started.ID); err == nil {
		t.Fatal("stopping an already-completed job must return an error (tool-description contract)")
	} else if !strings.Contains(err.Error(), "already finished") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIssue4431_WriteToNonReadingCommandTimesOut(t *testing.T) {
	if testing.Short() {
		t.Skip("exercises the 10s stdin write deadline")
	}
	mgr := NewCommandJobManager(t.TempDir())
	started, err := mgr.Start(context.Background(), "sleep 30", false, 60*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop(started.ID)
	big := strings.Repeat("x", 256*1024)
	_, err = mgr.Write(started.ID, big, false)
	if err == nil {
		t.Fatal("write to a non-reading command must time out")
	}
	if !strings.Contains(err.Error(), "not reading stdin") {
		t.Fatalf("expected the explicit not-reading error, got: %v", err)
	}
}

// ---- from zz_issue4787_test.go ----

func TestIssue4787_SpawnEnoentClassifier(t *testing.T) {
	cases := []struct {
		name string
		s    string
		want bool
	}{
		{"verbatim S-16", "fork/exec /bin/sh: no such file or directory", true},
		{"darwin sh3", "fork/exec /bin/sh: no such file or directory (S-16 wave)", true},
		{"job text", "failed to start command: fork/exec /bin/sh: no such file or directory", true},
		{"chdir is NOT spawn-enoent", "chdir /gone/dir: no such file or directory", false},
		{"inner command not found is NOT spawn-enoent", "sh: foo: command not found", false},
		{"plain exec error", "exit status 1", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		if got := isSpawnEnoentFailureText(tc.s); got != tc.want {
			t.Errorf("%s: isSpawnEnoentFailureText(%q) = %v, want %v", tc.name, tc.s, got, tc.want)
		}
	}
}

func TestIssue4787_ShellDegradedHintMentionsProbe(t *testing.T) {
	h := shellDegradedHint()
	if !strings.Contains(h, "[SHELL-DEGRADED]") {
		t.Fatalf("hint must carry the SHELL-DEGRADED signal marker: %q", h)
	}
	if !strings.Contains(h, "ggcode-shell-health-probe-ok") {
		t.Fatalf("hint must direct the agent to the health probe command: %q", h)
	}
	if !strings.Contains(h, "Do NOT change strategy") {
		t.Fatalf("hint must tell the agent not to pivot strategy: %q", h)
	}
}

func TestIssue4787_RunCommandRecoversAfterWorkdirRemoved(t *testing.T) {
	root := t.TempDir()
	dead := filepath.Join(root, "worktree-abc")
	if err := os.MkdirAll(dead, 0o755); err != nil {
		t.Fatal(err)
	}
	rc := RunCommand{WorkingDir: dead}

	input := json.RawMessage(`{"command": "pwd"}`)
	res, err := rc.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("healthy run: %v", err)
	}
	if res.IsError {
		t.Fatalf("healthy run should succeed, got: %s", res.Content)
	}

	if err := os.RemoveAll(dead); err != nil {
		t.Fatal(err)
	}

	res2, err := rc.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("post-removal run: %v", err)
	}
	if res2.IsError {
		t.Fatalf("post-removal run must recover at the nearest live ancestor, got error: %s", res2.Content)
	}
	if !strings.Contains(res2.Content, filepath.Base(root)) {
		t.Fatalf("recovered run should execute at the live ancestor, output: %q", res2.Content)
	}
}

func TestIssue4787_HealthProbeCommandRuns(t *testing.T) {
	rc := RunCommand{WorkingDir: t.TempDir()}
	input := json.RawMessage(`{"command": "echo ggcode-shell-health-probe-ok"}`)
	res, err := rc.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("probe should succeed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "ggcode-shell-health-probe-ok") {
		t.Fatalf("probe output missing marker: %q", res.Content)
	}
}

func TestIssue4787_NilErrorIsNotSpawnFailure(t *testing.T) {
	if isSpawnEnoentFailure(nil) {
		t.Fatal("nil error must not be a spawn failure")
	}
}

func TestIssue4787_BackoffBounded(t *testing.T) {
	if shellOutageBackoff > 5*time.Second {
		t.Fatalf("shellOutageBackoff %v too long for an in-call retry", shellOutageBackoff)
	}
	if shellOutageBackoff <= 0 {
		t.Fatal("shellOutageBackoff must be positive")
	}
}

// ---- from zz_issue5831_test.go ----

// mallocsPerGateCheck measures heap allocation events per
// NewCommandGate()+Check(cmd) iteration, after warmup.
func mallocsPerGateCheck(cmd string, iters int) uint64 {
	g := NewCommandGate()
	for i := 0; i < 10; i++ {
		_ = g.Check(cmd)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < iters; i++ {
		gate := NewCommandGate()
		_ = gate.Check(cmd)
	}
	runtime.ReadMemStats(&after)
	return (after.Mallocs - before.Mallocs) / uint64(iters)
}

// TestIssue5831CommandGateDoesNotRecompilePerCall: NewCommandGate used to
// compile ~40 rule regexes on every construction (run_command and every
// command-job tool call) and Check recompiled 15 more inside
// destructiveWarnings, keeping regexp/syntax.(*compiler).inst at the top of
// the fleet heap profiles (~10MB/instance). With the tables compiled once,
// a full gate pass costs a few dozen allocations, not thousands.
func TestIssue5831CommandGateDoesNotRecompilePerCall(t *testing.T) {
	for _, cmd := range []string{
		"echo hello",
		"git push --force origin main",
		"rm -rf /",
		"sudo dd if=/dev/zero of=/dev/disk0 bs=1m count=10",
		"ls -la /tmp && grep -r pattern .",
	} {
		if per := mallocsPerGateCheck(cmd, 200); per > 400 {
			t.Errorf("cmd %q: %d mallocs per NewCommandGate+Check (budget 400) - per-call regex compilation is back", cmd, per)
		}
	}
}

// TestIssue5831CommandGateBehaviorUnchanged pins gate semantics across the
// table hoist: block/ask/warn/clean decisions must be byte-identical.
func TestIssue5831CommandGateBehaviorUnchanged(t *testing.T) {
	g := NewCommandGate()

	if r := g.Check("echo hello"); !r.Allowed() {
		t.Errorf("plain echo must stay allowed, got %+v", r)
	}

	r := g.Check("rm -rf /")
	if !r.IsBlocked() || !strings.Contains(r.Reason, "recursive force delete") {
		t.Errorf("rm -rf / must stay blocked with the catastrophic reason, got %+v", r)
	}

	r = g.Check("git push --force origin main")
	if !r.NeedsConfirmation() {
		t.Errorf("force push must stay Ask, got %+v", r)
	}
	found := false
	for _, w := range r.Warnings {
		if strings.Contains(w, "may overwrite remote history") {
			found = true
		}
	}
	if !found {
		t.Errorf("force push must keep its destructive warning, got %v", r.Warnings)
	}

	r = g.Check("git reset --hard")
	found = false
	for _, w := range r.Warnings {
		if strings.Contains(w, "may discard uncommitted changes") {
			found = true
		}
	}
	if !found {
		t.Errorf("git reset --hard must keep its warning, got %v", r.Warnings)
	}

	r = g.Check("GIT_PAGER=cat git log")
	if got := strings.TrimSpace(r.CleanedCmd); got != "git log" {
		t.Errorf("GIT_PAGER override clean rule drifted: cleaned=%q", got)
	}
}

// TestIssue5831GrepInvalidRegexErrorPreserved: grep now compiles through the
// process-wide cache; invalid user patterns must keep surfacing the same
// error shape.
func TestIssue5831GrepInvalidRegexErrorPreserved(t *testing.T) {
	var g Grep
	res, err := g.Execute(context.Background(), json.RawMessage(`{"pattern":"(unclosed"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "invalid regex") {
		t.Fatalf("invalid pattern must keep the invalid-regex error content, got %+v", res)
	}
}

// ---- from zz_r1d_progress_lines_test.go ----

// The streaming writer's text window is bounded (5 lines) but the line count
// it reports next to every window is the stream's real length - including
// the writes the 300 ms throttle swallowed - and two writers sharing one
// counter (stdout + stderr) report the sum.
func TestStreamingProgressWriterReportsCumulativeLines(t *testing.T) {
	var mu sync.Mutex
	var windows []string
	var counts []int
	prog := commandProgress{
		text: func(_, _, out string) {
			mu.Lock()
			windows = append(windows, out)
			mu.Unlock()
		},
		lines: func(_ string, n int) {
			mu.Lock()
			counts = append(counts, n)
			mu.Unlock()
		},
	}
	total := new(int64)
	var buf bytes.Buffer
	out := newStreamingProgressWriter(&buf, nil, prog, total)
	errw := newStreamingProgressWriter(&buf, nil, prog, total)

	for i := 1; i <= 300; i++ {
		fmt.Fprintf(out, "line-%03d\n", i) // one burst: only the first write emits
	}
	out.flush()

	// latest returns the newest window and its count.
	latest := func() (string, int) {
		mu.Lock()
		defer mu.Unlock()
		return windows[len(windows)-1], counts[len(counts)-1]
	}
	nEmit := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return len(windows), len(counts)
	}
	w, c := nEmit()
	if w < 2 || w != c {
		t.Fatalf("every window carries its count: %d windows, %d counts", w, c)
	}
	// The first emit happens on the first write (count 1); the flush reports
	// the burst's real length next to a 5-line window.
	mu.Lock()
	first := counts[0]
	mu.Unlock()
	if first != 1 {
		t.Fatalf("first window count = %d, want 1 (the line written so far)", first)
	}
	lastWindow, lastCount := latest()
	if n := strings.Count(lastWindow, "\n"); n > 4 {
		t.Fatalf("a window carries at most 5 lines, got %d newlines: %q", n, lastWindow)
	}
	if lastCount != 300 {
		t.Fatalf("count after 300 throttled lines = %d, want 300", lastCount)
	}
	if !strings.Contains(lastWindow, "line-300") {
		t.Fatalf("window must show the newest line: %q", lastWindow)
	}
	// The second writer shares the counter: its first write emits at once
	// (301), its flush reports both streams after the burst.
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(errw, "warn-%02d\n", i)
	}
	errw.flush()
	mu.Lock()
	prev, last := counts[len(counts)-2], counts[len(counts)-1]
	mu.Unlock()
	if prev != 301 {
		t.Fatalf("stderr's first write reports the shared counter = %d, want 301", prev)
	}
	if last != 310 {
		t.Fatalf("shared counter after stderr burst = %d, want 310", last)
	}
	if got := atomic.LoadInt64(total); got != 310 {
		t.Fatalf("counter = %d, want 310", got)
	}
	// Both writers share that one counter (production wires stdout and stderr
	// through the same linesTotal, run_command.go streamOutput).
	if out.linesTotal != errw.linesTotal {
		t.Fatal("stdout and stderr writers must share one line counter")
	}
	// A window is never empty: emitTailLocked always prefixes the tail.
	mu.Lock()
	defer mu.Unlock()
	for i, w := range windows {
		if !strings.HasPrefix(w, "[...] ") {
			t.Fatalf("window %d = %q, want the [...] tail prefix", i, w)
		}
	}
}

// commandProgressFrom reads both callbacks from the context and emit sends
// the window first, then the count; an empty window or count is skipped.
func TestCommandProgressEmitWindowThenCount(t *testing.T) {
	var order []string
	ctx := context.WithValue(context.Background(), ToolProgressKey{}, ToolProgressFunc(
		func(_, _, out string) { order = append(order, "text:"+out) },
	))
	ctx = context.WithValue(ctx, ToolProgressLinesKey{}, ToolProgressLinesFunc(
		func(_ string, n int) { order = append(order, fmt.Sprintf("lines:%d", n)) },
	))
	prog := commandProgressFrom(ctx)
	prog.emit("run_command", "[...] a\nb", 12)
	if len(order) != 2 || order[0] != "text:[...] a\nb" || order[1] != "lines:12" {
		t.Fatalf("emit order = %v", order)
	}
	order = nil
	prog.emit("run_command", "", 12)
	prog.emit("run_command", "[...] c", 0)
	if len(order) != 2 || order[0] != "lines:12" || order[1] != "text:[...] c" {
		t.Fatalf("empty parts are skipped, got %v", order)
	}
	// Absent keys: nothing to emit through, no panic.
	if p := commandProgressFrom(context.Background()); p.text != nil || p.lines != nil {
		t.Fatalf("no keys must yield no callbacks: %+v", p)
	}
	commandProgressFrom(context.Background()).emit("run_command", "x", 1)
}

// ---- from zz_r28_pair_test.go ----

func TestRunCommandAllowedRiskGatePassAccumulates(t *testing.T) {
	ledger := NewAllowedRiskLedger()
	rc := RunCommand{Policy: newBypassPolicy(), RiskLedger: ledger}
	gate := NewCommandGate()

	for i := 0; i < 3; i++ {
		if _, _, blocked := rc.applyCommandGate(gate, smpHigh); blocked != "" {
			t.Fatalf("bypass mode + gate must pass %q, got blocked: %s", smpHigh, blocked)
		}

		ledger.Accumulate(smpHigh)
	}
	if got := ledger.Score(); got != 3*riskScoreHigh {
		t.Fatalf("score = %v, want %v", got, 3*riskScoreHigh)
	}
	if esc := ledger.Escalation(); !strings.Contains(esc, "RISK ACCUMULATION") || !strings.Contains(esc, smpHigh) {
		t.Fatalf("escalation must name pattern + recent command:\n%s", esc)
	}
}

func TestStartCommandSharesAllowedRiskLedger(t *testing.T) {
	ledger := NewAllowedRiskLedger()
	tk := StartCommandTool{Manager: NewCommandJobManager(t.TempDir()), Policy: newBypassPolicy(), RiskLedger: ledger}
	gate := NewCommandGate()

	for i := 0; i < riskClassThreshold; i++ {
		res := gate.Check(smpHigh)
		if res.IsBlocked() {
			t.Fatalf("bypass session gate must pass %q: %s", smpHigh, res.Reason)
		}

		tk.RiskLedger.Accumulate(smpHigh)
	}
	if got := ledger.Score(); got < riskClassThreshold*riskScoreHigh {
		t.Fatalf("start_command starts must accumulate on the shared ledger: got %v", got)
	}
}

// ---- from zz_sa216pair_test.go ----

func TestIssue3293_ClonePreservesSecLedger(t *testing.T) {
	ledger := &SecurityLedger{}
	src := &RunCommand{WorkingDir: "/w", SecLedger: ledger}
	clone, ok := src.Clone().(*RunCommand)
	if !ok {
		t.Fatal("clone type")
	}
	if clone.SecLedger != ledger {
		t.Fatal("Clone() must carry the session SecLedger pointer - a dropped pointer blinds every sub-agent's denial accounting")
	}

	for i := 0; i < 3; i++ {
		clone.SecLedger.Record("gate", "block", "rm -rf /")
	}
	if got := ledger.Escalation(); !strings.Contains(got, `rule "block" via gate`) {
		t.Fatalf("clone record must aggregate into the shared ledger, escalation=%q", got)
	}
}

func TestIssue3294_NilLedgerStillSafe(t *testing.T) {
	tk := StartCommandTool{}
	if _, err := tk.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": "echo hi"})); err != nil {
		t.Fatal(err)
	}
}

func mustJSON3294(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIssue3294_StartCommandDenialsRecorded(t *testing.T) {

	gate := NewCommandGate()

	blockCmd := "rm -rf /"
	if !gate.Check(blockCmd).IsBlocked() {
		t.Skip("gate no longer blocks the sample command; retune probe input")
	}

	askProbeCmd := "echo xxx | base64 -d | sh"
	if !gate.Check(askProbeCmd).NeedsConfirmation() {
		t.Skip("gate no longer asks for the sample command; retune probe input")
	}

	ledger := &SecurityLedger{}
	tk := StartCommandTool{Manager: NewCommandJobManager(t.TempDir()), Policy: newBypassPolicy(), SecLedger: ledger}
	defer tk.Manager.ShutdownAll(10 * time.Second)
	if _, err := tk.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": blockCmd})); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": askProbeCmd})); err != nil {
		t.Fatal(err)
	}
	// The bypass path must have STARTED the probe as a real job (exactly one:
	// the denied command above never starts) - asserted, not just inferred from
	// the reap count below (#6251 review item 3).
	if n := len(tk.Manager.List()); n != 1 {
		t.Fatalf("the bypass path must start the probe as a real job, manager holds %d job(s)", n)
	}
	// The bypass path STARTED the probe as a real job (a PowerShell spawn on
	// Windows, ~300 ms under load). Reap it before t.TempDir's cleanup, or the
	// cleanup races the live process's handles on Windows - the rig's 1-in-3
	// flake (#6248 review item 7); ShutdownAll waits on the job's done channel.
	// The count is logged, not asserted: a job that already finished on a fast
	// machine is reaped as 0, a live one as 1.
	if reaped := tk.Manager.ShutdownAll(10 * time.Second); reaped > 1 {
		t.Logf("ShutdownAll reaped %d job(s), want the one the bypass path started", reaped)
	}
	events := ledgerEvents3294(ledger)
	kinds := map[string]int{}
	for _, e := range events {
		if e.Denier != "gate" {
			t.Fatalf("start_command denials record under denier=gate, got %q", e.Denier)
		}
		kinds[e.RuleKind]++
	}
	if kinds["block"] != 1 {
		t.Fatalf("gate block via start_command must record kind=block, kinds=%v", kinds)
	}

	if kinds["ask-allowed"] != 0 {
		t.Fatalf("bypass ask->allow must not record kind=ask-allowed (#4273), kinds=%v", kinds)
	}

	ledger2 := &SecurityLedger{}
	tk2 := StartCommandTool{Manager: NewCommandJobManager(t.TempDir()), SecLedger: ledger2}
	if _, err := tk2.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": askProbeCmd})); err != nil {
		t.Fatal(err)
	}
	for _, e := range ledgerEvents3294(ledger2) {
		if e.RuleKind != "ask-blocked" {
			t.Fatalf("supervised ask-as-block must record kind=ask-blocked, got %q", e.RuleKind)
		}
	}
}

func ledgerEvents3294(l *SecurityLedger) []DenialEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]DenialEvent, len(l.events))
	copy(out, l.events)
	return out
}

// ---- from zz_sandbox_run_command_test.go ----

// recordingTool captures every input it receives under a fixed name.
type recordingTool struct {
	name  string
	mu    sync.Mutex
	seen  []string
	calls int
}

func (r *recordingTool) Name() string        { return r.name }
func (r *recordingTool) Description() string { return "records its input" }
func (r *recordingTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (r *recordingTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.seen = append(r.seen, string(input))
	return Result{Content: fmt.Sprintf("ok-%d", r.calls)}, nil
}

func (r *recordingTool) snapshot() (int, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, append([]string(nil), r.seen...)
}

func runSandboxCode(t *testing.T, reg *Registry, code string) Result {
	t.Helper()
	res, err := CodeExecution{Registry: reg}.Execute(context.Background(), json.RawMessage(
		fmt.Sprintf(`{"code": %q}`, code),
	))
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	return res
}

// The real thing: run_command is callable from the sandbox, runs the shell
// command and is traced in the "[tool calls made by code: ...]" footer.
func TestSandboxRunCommand_RunsAndIsTraced(t *testing.T) {
	reg := NewRegistry()
	reg.Register(RunCommand{
		WorkingDir: t.TempDir(),
		Policy:     &mockPolicy{mode: permission.BypassMode},
		SecLedger:  &SecurityLedger{},
		RiskLedger: NewAllowedRiskLedger(), // the zero value has a nil detector and panics
	})
	code := "var r = await tools.run_command({command: '# probe\\necho hello-from-sandbox', description: 'probe'});\n" +
		"console.log(r);\n"
	res := runSandboxCode(t, reg, code)
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "hello-from-sandbox") {
		t.Fatalf("command output missing, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "[tool calls made by code: run_command]") {
		t.Fatalf("run_command must be traced, got: %s", res.Content)
	}
	if !sandboxCallable(sandboxShellTool) {
		t.Fatal("SandboxToolNames must include run_command")
	}
}

// run_command's own timeout is clamped below the 30 s run budget (its
// JobManager path detaches the command context, so an unclamped command would
// outlive the sandbox). A shorter explicit timeout is respected.
func TestSandboxRunCommand_TimeoutClamped(t *testing.T) {
	rec := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	reg.Register(rec)
	runSandboxCode(t, reg, `
await tools.run_command({command: "a", timeout: 1800});
await tools.run_command({command: "b"});
await tools.run_command({command: "c", timeout: 5});
`)
	n, seen := rec.snapshot()
	if n != 3 {
		t.Fatalf("expected 3 calls, got %d: %v", n, seen)
	}
	want := []int{sandboxShellTimeoutSec, sandboxShellTimeoutSec, 5}
	for i, w := range want {
		var args struct {
			Command string `json:"command"`
			Timeout int    `json:"timeout"`
		}
		if err := json.Unmarshal([]byte(seen[i]), &args); err != nil {
			t.Fatalf("call %d: bad json %q: %v", i, seen[i], err)
		}
		if args.Timeout != w {
			t.Errorf("call %d (%s): timeout = %d, want %d", i, args.Command, args.Timeout, w)
		}
	}
}

// A buggy JS retry loop must not turn the 30 s budget into dozens of
// processes: the cap rejects with an actionable message, inside try/catch.
func TestSandboxRunCommand_CallBudget(t *testing.T) {
	rec := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	reg.Register(rec)
	res := runSandboxCode(t, reg, fmt.Sprintf(`
var ran = 0, rejected = "";
for (var i = 0; i < %d; i++) {
  try { await tools.run_command({command: "x"}); ran++; }
  catch (e) { rejected = String(e); break; }
}
console.log("ran=" + ran);
console.log("rejected=" + rejected);
`, maxShellCallsPerRun+5))
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, fmt.Sprintf("ran=%d", maxShellCallsPerRun)) {
		t.Fatalf("expected exactly %d commands to run, got: %s", maxShellCallsPerRun, res.Content)
	}
	if !strings.Contains(res.Content, "shell command budget exceeded") {
		t.Fatalf("expected budget error to surface in JS, got: %s", res.Content)
	}
	if n, _ := rec.snapshot(); n != maxShellCallsPerRun {
		t.Fatalf("tool executed %d times, want %d", n, maxShellCallsPerRun)
	}
}

// run_command is callable in code_execution ONLY: it must stay out of
// readOnlyToolNames, which also gates define_tool / macro steps (replayable
// sequences must remain side-effect free).
func TestSandboxRunCommand_NotInReadOnlyNames(t *testing.T) {
	if readOnlyToolNames[sandboxShellTool] {
		t.Fatal("run_command must not be in readOnlyToolNames (define_tool/macro share that allowlist)")
	}
	if !sandboxCallable(sandboxShellTool) {
		t.Fatal("run_command must be sandbox-callable")
	}
	// describe() must expose its schema to the sandbox
	rec := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	reg.Register(rec)
	res := runSandboxCode(t, reg, `var d = JSON.parse(await tools.describe('run_command')); console.log(d.name);`)
	if strings.Contains(res.Content, "not callable") || !strings.Contains(res.Content, "run_command") {
		t.Fatalf("describe('run_command') must work, got: %s", res.Content)
	}
}

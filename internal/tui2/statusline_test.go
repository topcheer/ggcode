package tui2

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/go-opentui/opentui"
)

// statusLineConfigFor builds the shell's statusline option from a command
// (the documented default timeout applies).
func statusLineConfigFor(command string) config.StatusLineConfig {
	return config.StatusLineConfig{Command: command}
}

// statuslineCommand skips sh-based scripts on Windows.
func statuslineCommand(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh-based statusline script test is unix-only")
	}
	return script
}

func TestRunStatusLineCommandFirstLineAndStdin(t *testing.T) {
	cmd := statuslineCommand(t, `grep -q '"model"' && printf 'AAA\nBBB\n'`)
	payload := statusLinePayload{Version: "ggcode"}
	payload.Model.ID = "test-model"
	got, ok := runStatusLineCommand(cmd, payload, 2*time.Second)
	if !ok || got != "AAA" {
		t.Fatalf("runStatusLineCommand = (%q, %v), want (AAA, true): first stdout line only", got, ok)
	}
}

func TestRunStatusLineCommandTimeout(t *testing.T) {
	cmd := statuslineCommand(t, `sleep 5`)
	start := time.Now()
	got, ok := runStatusLineCommand(cmd, statusLinePayload{}, 80*time.Millisecond)
	if ok || got != "" {
		t.Fatalf("timeout run = (%q, %v), want (empty, false)", got, ok)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout not enforced, took %s", elapsed)
	}
}

func TestRunStatusLineCommandFailureReportsNothing(t *testing.T) {
	cmd := statuslineCommand(t, `exit 3`)
	if got, ok := runStatusLineCommand(cmd, statusLinePayload{}, time.Second); ok || got != "" {
		t.Fatalf("failing run = (%q, %v), want (empty, false)", got, ok)
	}
}

// The script receives the documented JSON schema on stdin: the core Claude
// Code fields plus the ggcode context/cost extensions.
func TestRunStatusLineCommandStdinCarriesTheDocumentedSchema(t *testing.T) {
	out := filepath.Join(t.TempDir(), "stdin.json")
	cmd := statuslineCommand(t, `cat > '`+out+`' && printf 'ok\n'`)
	dir := t.TempDir()
	payload := buildStatusLinePayload(SessionInfo{
		SessionID: "ses-1", Model: "glm-4.7", WorkingDir: dir,
		ContextUsed: 52300, ContextWindow: 262144,
		InputTokens: 1000, OutputTokens: 500,
	}, "")
	if _, ok := runStatusLineCommand(cmd, payload, 2*time.Second); !ok {
		t.Fatal("the capturing script did not succeed")
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("stdin is not JSON: %v\n%s", err, raw)
	}
	for _, key := range []string{"hook_event_name", "session_id", "version", "model", "workspace", "context", "cost"} {
		if _, ok := got[key]; !ok {
			t.Errorf("payload JSON missing the documented key %q: %s", key, raw)
		}
	}
	if got["hook_event_name"] != "statusline" || got["session_id"] != "ses-1" || got["version"] != "ggcode" {
		t.Fatalf("core fields = %v", got)
	}
	model, _ := got["model"].(map[string]any)
	if model["id"] != "glm-4.7" || model["display_name"] != "glm-4.7" {
		t.Fatalf("model = %v, want id and display_name", model)
	}
	ws, _ := got["workspace"].(map[string]any)
	if ws["current_dir"] != dir || ws["project_dir"] != dir {
		t.Fatalf("workspace = %v, want both dirs to be the working directory", ws)
	}
	ctxInfo, _ := got["context"].(map[string]any)
	if ctxInfo["used_tokens"] != float64(52300) || ctxInfo["total_tokens"] != float64(262144) {
		t.Fatalf("context = %v, want the meter's tokens", ctxInfo)
	}
	if pct, _ := ctxInfo["percent_used"].(float64); pct < 19.9 || pct > 20.0 {
		t.Fatalf("percent_used = %v, want ~19.95", pct)
	}
	costInfo, _ := got["cost"].(map[string]any)
	if _, ok := costInfo["session_usd"]; !ok {
		t.Fatalf("cost = %v, want session_usd", costInfo)
	}
}

func TestBuildStatusLinePayloadFallsBackToConfiguredModelAndCwd(t *testing.T) {
	cwd, _ := os.Getwd()
	p := buildStatusLinePayload(SessionInfo{ContextUsed: 10, ContextWindow: 0}, "fallback-model")
	if p.Model.ID != "fallback-model" || p.Model.DisplayName != "fallback-model" {
		t.Fatalf("model = %+v, want the configured fallback", p.Model)
	}
	if p.Workspace.CurrentDir != cwd || p.Workspace.ProjectDir != cwd {
		t.Fatalf("workspace = %+v, want the process cwd", p.Workspace)
	}
	if p.Context.PercentUsed != 0 {
		t.Fatalf("percent_used without a window = %v, want 0", p.Context.PercentUsed)
	}
}

// The cost estimate follows the legacy formula on a metered rate and reports
// nothing for subscriptions, free tiers and unknown models.
func TestStatusLineSessionCost(t *testing.T) {
	orig := statusLineResolveRate
	t.Cleanup(func() { statusLineResolveRate = orig })
	perToken := cost.ModelRate{Type: cost.PricingPerToken, InputPerM: 2, OutputPerM: 8, CacheReadPerM: 0.2, CacheWritePerM: 1}
	statusLineResolveRate = func(_, _, _ string) cost.ModelRate { return perToken }
	// Input excludes cached reads: 1200 prompt tokens of which 200 were cached
	// reads normalize the input to 1000 (never above the recorded input).
	got := statusLineSessionCost(SessionInfo{InputTokens: 1100, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 100, PromptTokensTotal: 1200})
	want := 1000*2/1e6 + 500*8/1e6 + 200*0.2/1e6 + 100*1/1e6
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("cost = %v, want %v", got, want)
	}
	statusLineResolveRate = func(_, _, _ string) cost.ModelRate {
		return cost.ModelRate{Type: cost.PricingSubscription, Plan: "GitHub Copilot"}
	}
	if got := statusLineSessionCost(SessionInfo{InputTokens: 5000, OutputTokens: 100}); got != 0 {
		t.Fatalf("subscription cost = %v, want 0", got)
	}
	statusLineResolveRate = func(_, _, _ string) cost.ModelRate { return cost.ModelRate{} }
	if got := statusLineSessionCost(SessionInfo{InputTokens: 5000}); got != 0 {
		t.Fatalf("unknown-model cost = %v, want 0", got)
	}
}

// The refresh state machine: a request while one is in flight is coalesced
// into a single follow-up, so five rapid boundaries spawn exactly two; the
// follow-up is the runner's own loop, and the latest payload is the one it
// hands the script.
func TestStatusLineRunnerCoalescesWhileInFlight(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan string, 4)
	var mu sync.Mutex
	delivered := 0
	r := newStatusLineRunner("unused", time.Second, func(_ string, _ bool) {
		mu.Lock()
		delivered++
		mu.Unlock()
	})
	r.run = func(_ string, payload statusLinePayload, _ time.Duration) (string, bool) {
		entered <- payload.SessionID
		<-release
		return "line", true
	}
	for i := 0; i < 5; i++ {
		r.request(statusLinePayload{SessionID: fmt.Sprint(i)})
	}
	if got := <-entered; got != "0" {
		t.Fatalf("first invocation got payload %q, want the first request's", got)
	}
	if _, running, spawns := r.snapshot(); !running || spawns != 1 {
		t.Fatalf("after 5 rapid requests: running=%v spawns=%d, want 1 in flight and 1 spawn", running, spawns)
	}
	// Every in-flight request is coalesced into ONE follow-up carrying the
	// latest payload.
	for i := 0; i < 3; i++ {
		r.request(statusLinePayload{SessionID: fmt.Sprint(10 + i)})
	}
	release <- struct{}{}
	select {
	case got := <-entered:
		if got != "12" {
			t.Fatalf("follow-up got payload %q, want the latest request's (12)", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the coalesced follow-up never ran")
	}
	release <- struct{}{}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := delivered
		mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deliveries = %d, want 2", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, running, spawns := r.snapshot(); running || spawns != 2 {
		t.Fatalf("spawns = %d (running %v), want exactly 2", spawns, running)
	}
}

// A failed or timed-out invocation keeps the last good output; nothing is
// rendered until the first success.
func TestStatusLineRunnerKeepsLastGoodOutput(t *testing.T) {
	var mu sync.Mutex
	var shown []string
	r := newStatusLineRunner("unused", time.Second, func(text string, ok bool) {
		mu.Lock()
		defer mu.Unlock()
		if ok {
			shown = append(shown, text)
		}
	})
	results := []struct {
		text string
		ok   bool
	}{{"", false}, {"good", true}, {"", false}, {"bad-exit", false}, {"better", true}}
	i := 0
	r.run = func(_ string, _ statusLinePayload, _ time.Duration) (string, bool) {
		res := results[i]
		i++
		return res.text, res.ok
	}
	done := make(chan struct{}, 8)
	r.deliver = func(text string, ok bool) {
		mu.Lock()
		if ok {
			shown = append(shown, text)
		}
		mu.Unlock()
		done <- struct{}{}
	}
	// The runner's text after each outcome: a failure (or a timeout) must
	// leave the previous good line in place, never its own output.
	wantText := []string{"", "good", "good", "good", "better"}
	for i := range results {
		r.request(statusLinePayload{})
		<-done
		if text, _, _ := r.snapshot(); text != wantText[i] {
			t.Fatalf("after outcome %v: last good output = %q, want %q", results[i], text, wantText[i])
		}
	}
	if text, _, _ := r.snapshot(); text != "better" {
		t.Fatalf("last good output = %q, want better", text)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(shown, "|") != "good|better" {
		t.Fatalf("rendered lines = %v, want only the successes [good better]", shown)
	}
}

// The same coalescing through real processes: a script that records every
// spawn and lingers is started at most twice for five rapid boundaries.
func TestStatusLineRunnerCoalescesRealProcesses(t *testing.T) {
	count := filepath.Join(t.TempDir(), "spawns")
	script := `echo x >> '` + count + `'; sleep 0.3; printf 'ok\n'`
	var mu sync.Mutex
	delivered := 0
	done := make(chan struct{}, 8)
	r := newStatusLineRunner(script, 5*time.Second, func(_ string, _ bool) {
		mu.Lock()
		delivered++
		mu.Unlock()
		done <- struct{}{}
	})
	if runtime.GOOS == "windows" {
		t.Skip("sh-based statusline script test is unix-only")
	}
	for i := 0; i < 5; i++ {
		r.request(statusLinePayload{})
	}
	<-done
	<-done
	raw, err := os.ReadFile(count)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "x"); n != 2 {
		t.Fatalf("the script ran %d times for 5 rapid boundaries, want 2 (one in flight + one follow-up)", n)
	}
	if _, _, spawns := r.snapshot(); spawns != 2 {
		t.Fatalf("spawns = %d, want 2", spawns)
	}
}

// The bar above the composer stays hidden until the first successful refresh
// at a run boundary, then shows the script's line verbatim.
func TestStatusLineBarRendersAboveTheComposerAtRunBoundaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based statusline script test is unix-only")
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "statusline", Model: "m1"}}
	backend.runFn = func(_ context.Context, _ string, _ TurnRequest) error {
		<-release
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "statusline", Backend: backend,
		StatusLine: statusLineConfigFor("printf 'SL model=%s ctx=%s%%\\n' \"$(cat | sed 's/.*\"display_name\":\"\\([^\"]*\\)\".*/\\1/')\" 7"),
	})
	if sh.statusLine == nil || sh.statusLineBar == nil || sh.statusLineBar.Node.Visible {
		t.Fatal("an enabled status line must build a hidden bar")
	}
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	// No run boundary yet: the bar has not rendered anything.
	if text := screenText(sim); strings.Contains(text, "SL model=") {
		t.Fatalf("status line rendered before a run boundary:\n%s", text)
	}
	typeAndEnter(sim, "hello")
	waitText(t, app, sim, "SL model=m1 ctx=7%")
	screen := screenText(sim)
	barRow, composerRow := -1, -1
	for i, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, "SL model=m1") && barRow < 0 {
			barRow = i
		}
		if strings.Contains(line, "❯") && i > barRow && barRow >= 0 {
			composerRow = i
			break
		}
	}
	if barRow < 0 || composerRow < 0 || barRow >= composerRow {
		t.Fatalf("status line row %d must sit above the composer row %d:\n%s", barRow, composerRow, screen)
	}
	if _, running, spawns := sh.statusLine.snapshot(); running || spawns != 1 {
		t.Fatalf("one run boundary must spawn exactly one refresh: running=%v spawns=%d", running, spawns)
	}
	close(release)
	waitForUI(t, app, "run finished", func() bool { return !sh.Running() })
	// The run boundary refreshes again (the script runs a second time).
	waitForUI(t, app, "second refresh", func() bool {
		_, _, spawns := sh.statusLine.snapshot()
		return spawns == 2
	})
	if !strings.Contains(screenText(sim), "SL model=m1 ctx=7%") {
		t.Fatal("the bar must keep showing the status line after the run")
	}
}

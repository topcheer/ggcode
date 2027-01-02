package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- fake stdio MCP server (the test binary re-executed) ----

// TestMCPServerHelperProcess is the body of the fake server the shared
// instance tests spawn: NDJSON JSON-RPC on stdin/stdout with one tool, and a
// line appended to $GGCODE_MCP_FAKE_STARTS on every start so the tests can
// count processes. It only runs when the env marker is set.
func TestMCPServerHelperProcess(t *testing.T) {
	if os.Getenv("GGCODE_MCP_FAKE_SERVER") != "1" {
		t.Skip("helper process body, not a test")
	}
	if path := os.Getenv("GGCODE_MCP_FAKE_STARTS"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("start " + fmt.Sprint(os.Getpid()) + "\n")
			_ = f.Close()
		}
		// A sibling marker makes this start fail before the handshake, so a
		// test can exercise the lazy-start error path with the same config.
		if _, err := os.Stat(path + ".fail"); err == nil {
			_, _ = fmt.Fprintln(os.Stderr, "fake server: failing on request (marker file)")
			os.Exit(3)
		}
	}
	// Every request method is recorded in <starts>.methods, and a <starts>.slow
	// marker delays the initialize reply, so a test can prove that no request
	// reaches the server before the handshake completed.
	methodsLog := os.Getenv("GGCODE_MCP_FAKE_STARTS") + ".methods"
	slowHandshake := false
	if _, err := os.Stat(os.Getenv("GGCODE_MCP_FAKE_STARTS") + ".slow"); err == nil {
		slowHandshake = true
	}
	out := bufio.NewWriter(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if f, err := os.OpenFile(methodsLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(req.Method + "\n")
			_ = f.Close()
		}
		if strings.HasPrefix(req.Method, "notifications/") {
			continue
		}
		if req.Method == "initialize" && slowHandshake {
			time.Sleep(300 * time.Millisecond)
		}
		var reply mcp.Response
		reply.JSONRPC = "2.0"
		reply.ID = req.ID
		// GGCODE_MCP_FAKE_LISTING=empty: a complete handshake that lists no
		// tools (a prompts-only server, #4042) - the zero-tools regression.
		emptyListing := os.Getenv("GGCODE_MCP_FAKE_LISTING") == "empty"
		switch req.Method {
		case "initialize":
			reply.Result = json.RawMessage(`{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fake","version":"1"},"instructions":"fake instructions"}`)
		case "tools/list":
			if emptyListing {
				reply.Result = json.RawMessage(`{"tools":[]}`)
			} else {
				reply.Result = json.RawMessage(`{"tools":[{"name":"ping","description":"Ping the fake server","inputSchema":{"type":"object","properties":{}}}]}`)
			}
		case "tools/call":
			var params struct {
				Params struct {
					Name string `json:"name"`
				} `json:"params"`
			}
			_ = json.Unmarshal([]byte(line), &params)
			if params.Params.Name == "ping" {
				reply.Result = json.RawMessage(`{"content":[{"type":"text","text":"pong"}]}`)
			} else {
				reply.Error = &mcp.Error{Code: -32602, Message: "unknown tool " + params.Params.Name}
			}
		case "prompts/list":
			reply.Result = json.RawMessage(`{"prompts":[]}`)
		case "resources/list":
			reply.Result = json.RawMessage(`{"resources":[]}`)
		case "resources/templates/list":
			reply.Result = json.RawMessage(`{"resourceTemplates":[]}`)
		case "ping":
			reply.Result = json.RawMessage(`{}`)
		default:
			reply.Error = &mcp.Error{Code: -32601, Message: "method not found: " + req.Method}
		}
		data, err := json.Marshal(reply)
		if err != nil {
			continue
		}
		_, _ = out.Write(append(data, '\n'))
		_ = out.Flush()
	}
	os.Exit(0)
}

// fakeServerConfig is a stdio server config that runs the helper process.
func fakeServerConfig(t *testing.T, name, startsLog string, extraEnv map[string]string) config.MCPServerConfig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"GGCODE_MCP_FAKE_SERVER": "1",
		"GGCODE_MCP_FAKE_STARTS": startsLog,
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	return config.MCPServerConfig{
		Name:    name,
		Type:    "stdio",
		Command: exe,
		Args:    []string{"-test.run=^TestMCPServerHelperProcess$"},
		Env:     env,
	}
}

func countStarts(t *testing.T, log string) int {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return strings.Count(string(data), "start ")
}

func callPing(t *testing.T, reg *tool.Registry, server string) string {
	t.Helper()
	tl, ok := reg.Get("mcp__" + server + "__ping")
	if !ok {
		t.Fatalf("tool mcp__%s__ping not registered", server)
	}
	res, err := tl.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ping: %v", err)
	}
	return res.Content
}

func waitStarts(t *testing.T, log string, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if countStarts(t, log) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("server starts = %d, want %d", countStarts(t, log), want)
}

// Two agents (managers) with the same transport config - here under different
// server names - resolve to ONE server instance; a third with a different env
// gets its own. Tool names stay per-agent (only the transport is shared).
func TestSharedServerSameConfigOneInstance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "starts.log")
	cfgA := fakeServerConfig(t, "alpha", starts, nil)
	cfgB := fakeServerConfig(t, "beta", starts, nil)
	cfgC := fakeServerConfig(t, "gamma", starts, map[string]string{"GGCODE_MCP_FAKE_TAG": "other"})

	regA, regB, regC := tool.NewRegistry(), tool.NewRegistry(), tool.NewRegistry()
	mA := NewMCPManager([]config.MCPServerConfig{cfgA}, regA, "")
	mB := NewMCPManager([]config.MCPServerConfig{cfgB}, regB, "")
	t.Cleanup(func() { _ = mA.Close(); _ = mB.Close() })

	if warnings := mA.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("alpha connect warnings: %v", warnings)
	}
	if warnings := mB.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("beta connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 1)
	time.Sleep(100 * time.Millisecond)
	if got := countStarts(t, starts); got != 1 {
		t.Fatalf("two agents with the same config started %d servers, want 1", got)
	}

	pA, pB := mA.pluginByName("alpha"), mB.pluginByName("beta")
	if pA.shared == nil || pA.shared != pB.shared {
		t.Fatalf("alpha and beta must resolve to the same shared instance: %v vs %v", pA.shared, pB.shared)
	}
	if pA.client == nil || pA.client != pB.client {
		t.Fatal("alpha and beta must share one transport client")
	}
	for _, reg := range []*tool.Registry{regA, regB} {
		if _, ok := reg.Get("mcp__alpha__ping"); ok != (reg == regA) {
			t.Fatal("alpha's registry must carry mcp__alpha__ping and only alpha's")
		}
		if _, ok := reg.Get("mcp__beta__ping"); ok != (reg == regB) {
			t.Fatal("beta's registry must carry mcp__beta__ping and only beta's")
		}
	}
	if got := callPing(t, regA, "alpha"); got != "pong" {
		t.Fatalf("alpha ping = %q, want pong", got)
	}
	if got := callPing(t, regB, "beta"); got != "pong" {
		t.Fatalf("beta ping = %q, want pong", got)
	}

	// A different env diff is a different server: its own process.
	mC := NewMCPManager([]config.MCPServerConfig{cfgC}, regC, "")
	t.Cleanup(func() { _ = mC.Close() })
	if warnings := mC.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("gamma connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 2)
	pC := mC.pluginByName("gamma")
	if pC.shared == nil || pC.shared == pA.shared {
		t.Fatal("gamma (different env) must get its own shared instance")
	}
	if pC.client == pA.client {
		t.Fatal("gamma must not share alpha's transport")
	}
	if got := callPing(t, regC, "gamma"); got != "pong" {
		t.Fatalf("gamma ping = %q, want pong", got)
	}
}

// Lazy start: once a listing is cached, a session builds and registers its
// MCP tools without starting the server; the first tool call starts it. The
// last reference out closes the process in between.
func TestSharedServerLazyStart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "starts.log")
	cfg := fakeServerConfig(t, "lazy", starts, nil)

	// First ever: nothing knows the listing, so the build starts it once and
	// the listing is cached on disk.
	reg1 := tool.NewRegistry()
	m1 := NewMCPManager([]config.MCPServerConfig{cfg}, reg1, "")
	if warnings := m1.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("first connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 1)
	if err := m1.Close(); err != nil {
		t.Fatal(err)
	}
	if got := countStarts(t, starts); got != 1 {
		t.Fatalf("starts after first session = %d, want 1", got)
	}
	if _, err := os.Stat(filepath.Join(config.HomeDir(), ".ggcode", "mcp-listing", sharedAcquire(cfg).key+".json")); err != nil {
		t.Fatalf("listing cache not written: %v", err)
	}

	// Second session: built, tools registered, ZERO starts.
	reg2 := tool.NewRegistry()
	m2 := NewMCPManager([]config.MCPServerConfig{cfg}, reg2, "")
	t.Cleanup(func() { _ = m2.Close() })
	if warnings := m2.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("second connect warnings: %v", warnings)
	}
	p2 := m2.pluginByName("lazy")
	if !p2.IsConnected() || p2.Status() != MCPStatusConnected {
		t.Fatalf("a lazily armed server reports connected (tools work), got status=%v", p2.Status())
	}
	if p2.client.Started() {
		t.Fatal("session build must not start the server")
	}
	if _, ok := reg2.Get("mcp__lazy__ping"); !ok {
		t.Fatal("tools must be registered from the cached listing")
	}
	if got := countStarts(t, starts); got != 1 {
		t.Fatalf("a session that never calls an MCP tool started %d servers, want 0 new", got-1)
	}

	// The first tool call starts it (single-flight) and answers.
	if got := callPing(t, reg2, "lazy"); got != "pong" {
		t.Fatalf("lazy ping = %q, want pong", got)
	}
	waitStarts(t, starts, 2)
	if !p2.client.Started() {
		t.Fatal("the tool call must have started the transport")
	}
	// A second call reuses the running process.
	if got := callPing(t, reg2, "lazy"); got != "pong" {
		t.Fatalf("second ping = %q, want pong", got)
	}
	time.Sleep(50 * time.Millisecond)
	if got := countStarts(t, starts); got != 2 {
		t.Fatalf("starts after tool calls = %d, want 2 (one per session, none per call)", got)
	}
}

// The shared key follows the transport, not the plugin around it.
func TestSharedServerKey(t *testing.T) {
	t.Setenv("GGCODE_SHARED_KEY_PROBE", "same")
	base := config.MCPServerConfig{Name: "a", Type: "stdio", Command: "npx", Args: []string{"-y", "server"}}
	renamed := base
	renamed.Name = "b"
	renamed.ReadOnly = true
	if sharedServerKey(base) != sharedServerKey(renamed) {
		t.Fatal("stdio servers differing only in name / read-only must share one instance")
	}
	noisy := base
	noisy.Env = map[string]string{"GGCODE_SHARED_KEY_PROBE": "same", "OTHER": "x"}
	quiet := base
	quiet.Env = map[string]string{"OTHER": "x"}
	if sharedServerKey(noisy) != sharedServerKey(quiet) {
		t.Fatal("an env entry equal to the process env is a no-op and must not split instances")
	}
	other := base
	other.Env = map[string]string{"GGCODE_SHARED_KEY_PROBE": "different"}
	if sharedServerKey(base) == sharedServerKey(other) {
		t.Fatal("a different env diff is a different server")
	}
	httpA := config.MCPServerConfig{Name: "cf", Type: "http", URL: "https://example.test/mcp"}
	httpB := httpA
	httpB.Name = "cf2"
	if sharedServerKey(httpA) == sharedServerKey(httpB) {
		t.Fatal("remote servers keep their name: the OAuth credential store is keyed by it (cf / cf2 are different accounts)")
	}
	sse := httpA
	sse.Type = "sse"
	if sharedServerKey(httpA) != sharedServerKey(sse) {
		t.Fatal("sse normalizes to http and must share")
	}
	inferred := httpA
	inferred.Type = ""
	if sharedServerKey(httpA) != sharedServerKey(inferred) {
		t.Fatal("a url without type infers http and must share")
	}
	if sharedServerKey(base) == sharedServerKey(config.MCPServerConfig{Name: "a", Type: "stdio", Command: "go", Args: []string{"run", "x@v1"}}) {
		t.Fatal("different commands are different servers")
	}
}

// Startup errors reach the first caller: a lazily armed server whose process
// dies before the handshake fails the tool call with a message naming the
// server, and the plugin is marked failed.
func TestSharedServerLazyStartErrorSurfacesToCaller(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "starts.log")
	cfg := fakeServerConfig(t, "gone", starts, nil)
	reg1 := tool.NewRegistry()
	m1 := NewMCPManager([]config.MCPServerConfig{cfg}, reg1, "")
	if warnings := m1.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("first connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 1)
	if err := m1.Close(); err != nil {
		t.Fatal(err)
	}

	// Same config (same listing cache), but the helper now dies before the
	// handshake: the build arms it lazily, the first call must say what failed.
	if err := os.WriteFile(starts+".fail", []byte("die"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg2 := tool.NewRegistry()
	m2 := NewMCPManager([]config.MCPServerConfig{cfg}, reg2, "")
	t.Cleanup(func() { _ = m2.Close() })
	if warnings := m2.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("lazy connect warnings: %v", warnings)
	}
	tl, ok := reg2.Get("mcp__gone__ping")
	if !ok {
		t.Fatal("tools must be registered from the cached listing")
	}
	res, err := tl.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("the first tool call must surface the start failure, got %q", res.Content)
	}
	if !strings.Contains(res.Content, "gone") || !strings.Contains(res.Content, "starting server") {
		t.Fatalf("error must name the server and the start: %q", res.Content)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && m2.pluginByName("gone").Status() != MCPStatusFailed {
		time.Sleep(10 * time.Millisecond)
	}
	if got := m2.pluginByName("gone").Status(); got != MCPStatusFailed {
		t.Fatalf("status after failed lazy start = %v, want failed", got)
	}
	_ = os.Remove(starts + ".fail")
}

// The first tool call on a lazily armed server is a single-flight that also
// runs the handshake: a second agent's call arriving while the (slowed)
// handshake is still in flight waits for it and then succeeds on the same
// process - one start for both callers, both answered.
func TestSharedServerLazyStartSingleFlightHandshake(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "starts.log")
	cfg := fakeServerConfig(t, "race", starts, nil)
	reg1 := tool.NewRegistry()
	m1 := NewMCPManager([]config.MCPServerConfig{cfg}, reg1, "")
	if warnings := m1.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("first connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 1)
	if err := m1.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(starts+".slow", []byte("slow"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(starts + ".slow") })

	// The methods log restarts here, so it holds only the lazy start.
	_ = os.Remove(starts + ".methods")
	// Two agents, both armed lazily from the cache, call their tool at once.
	regA, regB := tool.NewRegistry(), tool.NewRegistry()
	mA := NewMCPManager([]config.MCPServerConfig{cfg}, regA, "")
	mB := NewMCPManager([]config.MCPServerConfig{fakeServerConfig(t, "race-b", starts, nil)}, regB, "")
	t.Cleanup(func() { _ = mA.Close(); _ = mB.Close() })
	for _, m := range []*MCPManager{mA, mB} {
		if warnings := m.ConnectAll(t.Context()); len(warnings) != 0 {
			t.Fatalf("lazy connect warnings: %v", warnings)
		}
	}
	if got := countStarts(t, starts); got != 1 {
		t.Fatalf("arming two agents started %d servers, want 0", got-1)
	}
	type outcome struct {
		server  string
		content string
		err     error
	}
	results := make(chan outcome, 2)
	for _, c := range []struct {
		server string
		reg    *tool.Registry
	}{{"race", regA}, {"race-b", regB}} {
		go func(server string, reg *tool.Registry) {
			tl, ok := reg.Get("mcp__" + server + "__ping")
			if !ok {
				results <- outcome{server: server, err: fmt.Errorf("tool not registered")}
				return
			}
			res, err := tl.Execute(context.Background(), json.RawMessage(`{}`))
			results <- outcome{server: server, content: res.Content, err: err}
		}(c.server, c.reg)
	}
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err != nil || r.content != "pong" {
			t.Fatalf("%s: ping = (%q, %v), want pong", r.server, r.content, r.err)
		}
	}
	waitStarts(t, starts, 2)
	time.Sleep(100 * time.Millisecond)
	if got := countStarts(t, starts); got != 2 {
		t.Fatalf("two concurrent first calls started %d servers, want 1", got-1)
	}
	data, err := os.ReadFile(starts + ".methods")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 || lines[0] != "initialize" {
		t.Fatalf("the lazy start must begin with the handshake, got %v", lines)
	}
	for i, l := range lines {
		if l == "tools/call" {
			if i == 0 {
				t.Fatalf("a tools/call reached the server before the handshake: %v", lines)
			}
			break
		}
	}
}

// ---- failed start / failed handshake must stay failed (#6399) ----

// waitRegistered polls the registry until name is registered: a reconnect
// reports connected a moment before its tools are re-registered.
func waitRegistered(t *testing.T, reg *tool.Registry, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := reg.Get(name); ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("tool %s not registered after reconnect", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForStatus polls the plugin's status until it reaches want or the
// timeout; it returns every status seen meanwhile so a test can assert that
// a failed server was never reported connected in between.
func waitForStatus(t *testing.T, p *MCPPlugin, want MCPStatus, timeout time.Duration) (MCPStatus, map[MCPStatus]bool) {
	t.Helper()
	seen := map[MCPStatus]bool{}
	deadline := time.Now().Add(timeout)
	for {
		st := p.Status()
		seen[st] = true
		if st == want {
			return st, seen
		}
		if time.Now().After(deadline) {
			return st, seen
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// The live regression: a stdio server that dies during initialize used to be
// reported connected with 0 tools and no error on every seat, because the
// failed handshake left an empty listing behind that the next attach took
// for a server with zero tools. It must stay failed with the stderr summary
// (what main showed), through connectWithRetry's whole backoff window, no
// listing cache may be written, and a later seat must start it again rather
// than arm from nothing.
func TestSharedServerFailedStartStaysFailedAndIsRetried(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "boom.starts")
	cfg := config.MCPServerConfig{
		Name:    "boom",
		Type:    "stdio",
		Command: "/bin/sh",
		Args:    []string{"-c", `echo "start $$" >> "$GGCODE_BOOM_STARTS"; echo boom-stderr 1>&2; exit 3`},
		Env:     map[string]string{"GGCODE_BOOM_STARTS": starts},
	}
	ctx, cancel := context.WithCancel(context.Background())

	// Seat 1: session build. connectWithRetry tries at 0s, 1s and 3s.
	reg1 := tool.NewRegistry()
	m1 := NewMCPManager([]config.MCPServerConfig{cfg}, reg1, "")
	t.Cleanup(func() { _ = m1.Close() })
	m1.StartBackground(ctx)
	st, _ := waitForStatus(t, m1.pluginByName("boom"), MCPStatusFailed, 10*time.Second)
	info := m1.pluginByName("boom").Info()
	if st != MCPStatusFailed {
		t.Fatalf("a server that dies at initialize reports %v (%d tools, error=%q), want failed", st, len(info.ToolNames), info.Error)
	}
	if !strings.Contains(info.Error, "boom-stderr") || !strings.Contains(info.Error, "initialize") {
		t.Fatalf("the error must carry the handshake failure and the server stderr, got %q", info.Error)
	}
	// Through the rest of the backoff window (the 1s and 3s retries) the
	// server is retried for real - never reported connected from a failed
	// start - and ends failed with the reason.
	seen := map[MCPStatus]bool{}
	deadline := time.Now().Add(5500 * time.Millisecond)
	for time.Now().Before(deadline) {
		seen[m1.pluginByName("boom").Status()] = true
		time.Sleep(25 * time.Millisecond)
	}
	if seen[MCPStatusConnected] {
		t.Fatal("a failed start was reported connected during the retry window")
	}
	if got := countStarts(t, starts); got < 3 {
		t.Fatalf("connectWithRetry started the server %d times, want the 3 attempts of its backoff", got)
	}
	if got := m1.pluginByName("boom").LastError(); !strings.Contains(got, "boom-stderr") {
		t.Fatalf("last error after the retries = %q, want the stderr summary", got)
	}

	// Nothing from the failure may arm a later attach: no in-memory listing,
	// no cache file.
	s := sharedAcquire(cfg)
	if _, ok := s.cachedListing(); ok {
		t.Fatal("a failed handshake must not satisfy cachedListing()")
	}
	if path := s.listingPath(); path != "" {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("listing cache %s written for a server that never completed a handshake (stat err=%v)", path, err)
		}
	}

	// Seat 2, built after the failure: it must start the server again (a
	// real attempt, counted) instead of inheriting connected-with-0-tools.
	before := countStarts(t, starts)
	reg2 := tool.NewRegistry()
	m2 := NewMCPManager([]config.MCPServerConfig{cfg}, reg2, "")
	t.Cleanup(func() { _ = m2.Close() })
	m2.StartBackground(ctx)
	st2, seen2 := waitForStatus(t, m2.pluginByName("boom"), MCPStatusFailed, 10*time.Second)
	if st2 != MCPStatusFailed || seen2[MCPStatusConnected] {
		t.Fatalf("seat 2 reports %v (seen %v), want failed and never connected", st2, seen2)
	}
	if got := countStarts(t, starts); got <= before {
		t.Fatalf("seat 2 armed from a poisoned listing: starts %d, want more than %d", got, before)
	}
	if got := m2.pluginByName("boom").LastError(); !strings.Contains(got, "boom-stderr") {
		t.Fatalf("seat 2 error = %q, want the stderr summary", got)
	}
	cancel()
}

// The other side of the rule: a server whose handshake succeeds and lists
// zero tools is connected with zero tools - the handshake decides, not the
// tool count - and its listing is cached, so the next session arms from it.
func TestSharedServerZeroToolsAfterHandshakeIsConnected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "starts.log")
	cfg := fakeServerConfig(t, "empty", starts, map[string]string{"GGCODE_MCP_FAKE_LISTING": "empty"})

	reg1 := tool.NewRegistry()
	m1 := NewMCPManager([]config.MCPServerConfig{cfg}, reg1, "")
	if warnings := m1.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("zero-tool connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 1)
	info := m1.pluginByName("empty").Info()
	if info.Status != MCPStatusConnected || len(info.ToolNames) != 0 || info.Error != "" {
		t.Fatalf("zero-tool server: status=%v tools=%d error=%q, want connected / 0 / \"\"", info.Status, len(info.ToolNames), info.Error)
	}
	s := sharedAcquire(cfg)
	data, err := os.ReadFile(s.listingPath())
	if err != nil {
		t.Fatalf("a successful zero-tool handshake must be cached: %v", err)
	}
	var cached sharedListing
	if err := json.Unmarshal(data, &cached); err != nil || !cached.HandshakeOK || len(cached.Tools) != 0 {
		t.Fatalf("cache = (%+v, %v), want handshake_ok with 0 tools", cached.Tools, err)
	}
	if err := m1.Close(); err != nil {
		t.Fatal(err)
	}

	// The next session arms from the cache: connected with 0 tools, no start.
	reg2 := tool.NewRegistry()
	m2 := NewMCPManager([]config.MCPServerConfig{cfg}, reg2, "")
	t.Cleanup(func() { _ = m2.Close() })
	if warnings := m2.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("armed zero-tool connect warnings: %v", warnings)
	}
	info = m2.pluginByName("empty").Info()
	if info.Status != MCPStatusConnected || len(info.ToolNames) != 0 || info.Error != "" {
		t.Fatalf("armed zero-tool server: status=%v tools=%d error=%q, want connected / 0 / \"\"", info.Status, len(info.ToolNames), info.Error)
	}
	if got := countStarts(t, starts); got != 1 {
		t.Fatalf("arming from the cached zero-tool listing started %d servers, want 0 new", got-1)
	}
}

// A lazily armed server whose first start fails (the tool call got the
// error) is retried by the recovery loop with the reconnect backoff, so a
// transient startup failure heals: the fault is removed and the next retry
// reconnects the plugin on a fresh process and the tool answers.
func TestSharedServerLazyStartFailureHeals(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	starts := filepath.Join(t.TempDir(), "starts.log")
	cfg := fakeServerConfig(t, "heal", starts, nil)
	reg1 := tool.NewRegistry()
	m1 := NewMCPManager([]config.MCPServerConfig{cfg}, reg1, "")
	if warnings := m1.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("first connect warnings: %v", warnings)
	}
	waitStarts(t, starts, 1)
	if err := m1.Close(); err != nil {
		t.Fatal(err)
	}

	// Armed from the cache; the helper now dies before the handshake.
	if err := os.WriteFile(starts+".fail", []byte("die"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(starts + ".fail") })
	reg2 := tool.NewRegistry()
	m2 := NewMCPManager([]config.MCPServerConfig{cfg}, reg2, "")
	t.Cleanup(func() { _ = m2.Close() })
	if warnings := m2.ConnectAll(t.Context()); len(warnings) != 0 {
		t.Fatalf("lazy connect warnings: %v", warnings)
	}
	tl, ok := reg2.Get("mcp__heal__ping")
	if !ok {
		t.Fatal("tools must be registered from the cached listing")
	}
	res, err := tl.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil || !res.IsError {
		t.Fatalf("the first tool call must fail the start, got (%q, %v)", res.Content, err)
	}
	if !strings.Contains(res.Content, "failing on request") {
		t.Fatalf("the start error must carry the server stderr, got %q", res.Content)
	}
	if st, _ := waitForStatus(t, m2.pluginByName("heal"), MCPStatusFailed, 5*time.Second); st != MCPStatusFailed {
		t.Fatalf("status after the failed lazy start = %v, want failed", st)
	}
	if got := m2.pluginByName("heal").LastError(); !strings.Contains(got, "failing on request") {
		t.Fatalf("last error = %q, want the server stderr", got)
	}
	// The good listing survived the failure: it is what the retry arms from.
	if l, ok := sharedAcquire(cfg).cachedListing(); !ok || len(l.Tools) != 1 {
		t.Fatalf("the cached listing must survive a failed start, got (%d tools, %v)", len(l.Tools), ok)
	}

	// The fault goes away; the recovery loop's first retry (2s) heals it.
	if err := os.Remove(starts + ".fail"); err != nil {
		t.Fatal(err)
	}
	if st, _ := waitForStatus(t, m2.pluginByName("heal"), MCPStatusConnected, 10*time.Second); st != MCPStatusConnected {
		t.Fatalf("the recovery loop did not reconnect the server: status=%v error=%q", st, m2.pluginByName("heal").LastError())
	}
	waitStarts(t, starts, 2)
	waitRegistered(t, reg2, "mcp__heal__ping")
	if got := m2.pluginByName("heal").LastError(); got != "" {
		t.Fatalf("error after healing = %q, want \"\"", got)
	}
	if got := callPing(t, reg2, "heal"); got != "pong" {
		t.Fatalf("ping after healing = %q, want pong", got)
	}
}

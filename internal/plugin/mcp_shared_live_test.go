package plugin_test

// Live verification of the shared MCP server registry (#6399) against the
// REAL configured servers of a user account. Opt-in:
//
//	GGCODE_LIVE_MCP=1 GGCODE_LIVE_SEATS=35 go test -tags goolm -count=1 \
//	  -run TestLiveSharedMCP -v -timeout 25m ./internal/plugin/
//
// GGCODE_LIVE_HOME (default: the invoking account's home from the user
// database - not $HOME, which the package's TestMain already points at a
// throwaway dir) is the home whose ~/.ggcode holds ggcode.yaml, mcp_servers.yaml, keys.env and
// mcp_baselines.json. The account is only ever READ: the test runs under a
// temp HOME (see liveLoadRealConfig) and never calls config.Load on the
// account's ggcode.yaml - that rewrites the owner's config files and fires
// every hot-reload watcher of the live host. The test builds N seat-level
// MCP managers the way a Room host does and checks what the sharing
// promises: identical per-seat listings and tool definitions, approved tool
// counts, one server process per distinct stdio config, a real call through
// the shared instance from a seat that did not start it, and no process left
// after the last seat closes. Every server is also checked for status/error
// consistency: "connected" with zero tools while the server died is the
// regression this pins (it hid unresolved credential placeholders behind
// three seats showing "connected, 0 tools").

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/tool"
)

func liveEnvInt(name string, def int) int {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// livePinGoCaches captures the account's Go caches (GOMODCACHE, GOCACHE,
// GOPATH default to $HOME) before HOME is moved, so a `go run pkg@version`
// server precompiles from the warm cache like in the host instead of
// downloading and building into the temp HOME (slow, and the module cache's
// read-only files would break the temp dir's cleanup).
func livePinGoCaches(t *testing.T) {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		return
	}
	for _, name := range []string{"GOMODCACHE", "GOCACHE", "GOPATH"} {
		if os.Getenv(name) != "" {
			continue
		}
		out, err := exec.Command(goBin, "env", name).Output()
		if err != nil || len(strings.TrimSpace(string(out))) == 0 {
			continue
		}
		t.Setenv(name, strings.TrimSpace(string(out)))
	}
}

// liveMirrorHome symlinks every top-level entry of the account home except
// .ggcode into the temp HOME, so a server finds the same ~/.npm, ~/.cache,
// ~/go, ~/Library, shell rc files ... as under the host (the config package
// also resolves ${VAR} placeholders from the shell rc files under $HOME).
// Only .ggcode is fresh: ggcode's own state (listing cache, mcp-bin, the
// keys.env copy) is created under the temp dir, never in the account.
// t.TempDir's cleanup removes the links, never their targets.
func liveMirrorHome(t *testing.T, liveHome, home string) {
	t.Helper()
	entries, err := os.ReadDir(liveHome)
	if err != nil {
		t.Fatalf("reading %s: %v", liveHome, err)
	}
	linked := 0
	for _, e := range entries {
		if e.Name() == ".ggcode" {
			continue
		}
		if err := os.Symlink(filepath.Join(liveHome, e.Name()), filepath.Join(home, e.Name())); err != nil {
			t.Logf("home mirror: %s not linked: %v", e.Name(), err)
			continue
		}
		linked++
	}
	t.Logf("temp HOME mirrors %s by symlink: %d entries linked, .ggcode is fresh", liveHome, linked)
}

// liveLoadRealConfig loads the account's MCP servers exactly the way the TUI
// does, without writing anything back to the account and without ever
// calling config.Load on the account's ggcode.yaml:
//
//   - HOME is moved to a temp dir that mirrors the account home by symlink
//     for everything except .ggcode (liveMirrorHome), so servers and the
//     placeholder resolution see the same files as under the host, while
//     ggcode's own state goes to the temp .ggcode. The Go caches are pinned
//     to the account's first (livePinGoCaches).
//   - Inside the temp .ggcode, the account's keys.env is copied to where
//     KeysEnvPath() looks and loaded through config.LoadKeysEnv - the TUI's
//     loader, which understands its `export NAME=value` lines and registers
//     the names as secrets so they are masked in logs. The account's
//     ~/.ggcode/secrets is mirrored by symlink: servers resolve
//     ~/.ggcode/secrets/<name>/... from HOME at runtime (the msstore
//     client's entra-app.env, for one).
//   - The servers come from config.LoadMCPServersPublic, the function
//     Load's loadExternalSections uses, so every `${GGCODE_MCP_*}`
//     placeholder resolves through runtimeEnvLookup (process env + keys.env)
//     as in the host; the deleted list from config.LoadMCPDeleted. Both only
//     read.
func liveLoadRealConfig(t *testing.T, liveHome string) ([]config.MCPServerConfig, []string, int) {
	t.Helper()
	cfgDir := filepath.Join(liveHome, ".ggcode")
	if _, err := os.Stat(filepath.Join(cfgDir, "ggcode.yaml")); err != nil {
		t.Skipf("no ggcode.yaml under %s: %v", cfgDir, err)
	}
	livePinGoCaches(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	liveMirrorHome(t, liveHome, home)
	ggDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(ggDir, 0o700); err != nil {
		t.Fatalf("temp .ggcode: %v", err)
	}

	keysLoaded := 0
	if data, err := os.ReadFile(filepath.Join(cfgDir, "keys.env")); err == nil {
		if err := os.WriteFile(config.KeysEnvPath(), data, 0o600); err != nil {
			t.Fatalf("staging keys.env: %v", err)
		}
		// Restore is implicit: the temp HOME goes away with the test.
		if err := config.LoadKeysEnv(); err != nil {
			t.Fatalf("LoadKeysEnv: %v", err)
		}
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GGCODE_MCP_") {
				keysLoaded++
			}
		}
	} else {
		t.Logf("no keys.env under %s (%v): ${GGCODE_MCP_*} placeholders resolve from the process env only", cfgDir, err)
	}
	t.Logf("keys.env loaded through config.LoadKeysEnv: %d GGCODE_MCP_* variables resolved (values never logged)", keysLoaded)
	if secrets := filepath.Join(cfgDir, "secrets"); dirExists(secrets) {
		if err := os.Symlink(secrets, filepath.Join(ggDir, "secrets")); err != nil && !os.IsExist(err) {
			t.Fatalf("mirroring ~/.ggcode/secrets: %v", err)
		}
		t.Logf("~/.ggcode/secrets mirrored into the temp HOME (servers read ~/.ggcode/secrets/<name>/ at runtime)")
	}

	// Read-only from here on: the account's ggcode.yaml is never opened.
	// GGCODE_SKIP_AUTOCONFIG additionally keeps any migration save in the
	// code under test switched off.
	t.Setenv("GGCODE_SKIP_AUTOCONFIG", "1")
	servers := config.LoadMCPServersPublic(config.MCPServersPath(cfgDir))
	deleted := config.LoadMCPDeleted(cfgDir)
	t.Logf("servers loaded read-only from %s: %d servers, %d deleted", config.MCPServersPath(cfgDir), len(servers), len(deleted))
	return servers, deleted, keysLoaded
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

type liveBaselineFile struct {
	Servers map[string]struct {
		ToolNames []string `json:"tool_names"`
	} `json:"servers"`
}

func liveLoadBaselines(t *testing.T, liveHome string) liveBaselineFile {
	t.Helper()
	var b liveBaselineFile
	path := filepath.Join(liveHome, ".ggcode", "mcp_baselines.json")
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
	} else {
		t.Logf("no approved baselines at %s (%v): tool counts are reported, not asserted", path, err)
	}
	return b
}

// liveProc is one line of ps.
type liveProc struct {
	pid, ppid int
	cmd       string
}

func liveProcs(t *testing.T) []liveProc {
	t.Helper()
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	var procs []liveProc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		// The ps that produced this listing is a child of the test while it
		// runs; it is gone by the time the caller looks.
		cmd := strings.Join(f[2:], " ")
		if ppid == os.Getpid() && strings.HasPrefix(cmd, "ps ") {
			continue
		}
		procs = append(procs, liveProc{pid: pid, ppid: ppid, cmd: cmd})
	}
	return procs
}

// liveChildren returns the processes the test process spawned itself (the
// server processes: one exec per transport), keyed by their argv.
func liveChildren(root int, procs []liveProc) map[string]int {
	out := map[string]int{}
	for _, p := range procs {
		if p.ppid == root {
			out[p.cmd]++
		}
	}
	return out
}

// liveDescendantCount counts every process below root (servers and whatever
// they spawned: node under npx, python under uvx, ...).
func liveDescendantCount(root int, procs []liveProc) int {
	children := map[int][]int{}
	for _, p := range procs {
		children[p.ppid] = append(children[p.ppid], p.pid)
	}
	seen := map[int]bool{}
	var walk func(int)
	walk = func(pid int) {
		for _, c := range children[pid] {
			if !seen[c] {
				seen[c] = true
				walk(c)
			}
		}
	}
	walk(root)
	return len(seen)
}

func liveTransportOf(s config.MCPServerConfig) string {
	t := strings.ToLower(strings.TrimSpace(s.Type))
	if t == "" {
		if s.Command == "" && strings.TrimSpace(s.URL) != "" {
			return "http"
		}
		return "stdio"
	}
	if t == "sse" {
		return "http"
	}
	return t
}

// liveConfigResolvable reports whether a stdio server's config can be
// launched as-is: the command exists and no `${...}` placeholder is left.
func liveConfigResolvable(s config.MCPServerConfig) (string, bool) {
	values := []string{s.Command}
	values = append(values, s.Args...)
	for _, v := range s.Env {
		values = append(values, v)
	}
	for _, v := range s.Headers {
		values = append(values, v)
	}
	values = append(values, s.URL)
	for _, v := range values {
		if strings.Contains(v, "${") {
			return "unresolved placeholder " + v, false
		}
	}
	if s.Command == "" {
		return "no command", false
	}
	if _, err := exec.LookPath(s.Command); err != nil {
		return "command not found: " + s.Command, false
	}
	return "", true
}

func liveRawToolNames(server string, registered []string) []string {
	prefix := "mcp__" + server + "__"
	out := make([]string, 0, len(registered))
	for _, n := range registered {
		if strings.HasPrefix(n, prefix) {
			out = append(out, strings.TrimPrefix(n, prefix))
		}
	}
	return out
}

func liveDiff(base, got []string) (missing, extra []string) {
	bm, gm := map[string]bool{}, map[string]bool{}
	for _, x := range base {
		bm[x] = true
	}
	for _, x := range got {
		gm[x] = true
	}
	for x := range bm {
		if !gm[x] {
			missing = append(missing, x)
		}
	}
	for x := range gm {
		if !bm[x] {
			extra = append(extra, x)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return
}

type liveSeat struct {
	reg *tool.Registry
	mgr *plugin.MCPManager
}

func TestLiveSharedMCP(t *testing.T) {
	if os.Getenv("GGCODE_LIVE_MCP") == "" {
		t.Skip("set GGCODE_LIVE_MCP=1 to run against the real configured servers")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("needs ps for the process-count assertions")
	}
	// The account home, read before HOME is moved - from the user database,
	// not $HOME: the package's TestMain already points $HOME at a throwaway dir.
	liveHome := strings.TrimSpace(os.Getenv("GGCODE_LIVE_HOME"))
	if liveHome == "" {
		if u, err := user.Current(); err == nil {
			liveHome = strings.TrimSpace(u.HomeDir)
		}
	}
	if liveHome == "" {
		t.Fatal("GGCODE_LIVE_HOME unset and the account home is not in the user database")
	}
	seats := liveEnvInt("GGCODE_LIVE_SEATS", 8)
	settleTimeout := time.Duration(liveEnvInt("GGCODE_LIVE_TIMEOUT_SECS", 480)) * time.Second

	servers, deleted, _ := liveLoadRealConfig(t, liveHome)
	deletedSet := map[string]bool{}
	for _, d := range deleted {
		deletedSet[d] = true
	}
	configured := servers[:0]
	for _, s := range servers {
		if !deletedSet[s.Name] {
			configured = append(configured, s)
		}
	}
	servers = configured
	if len(servers) == 0 {
		t.Fatalf("no MCP servers configured under %s", filepath.Join(liveHome, ".ggcode"))
	}
	baselines := liveLoadBaselines(t, liveHome)
	stdioConfigs := map[string]bool{}
	for _, s := range servers {
		if liveTransportOf(s) == "stdio" {
			stdioConfigs[s.Name] = true
		}
	}
	names := make([]string, 0, len(servers))
	for _, s := range servers {
		names = append(names, s.Name)
	}
	t.Logf("home=%s seats=%d servers=%d (%d stdio): %v", liveHome, seats, len(servers), len(stdioConfigs), names)

	if n := liveDescendantCount(os.Getpid(), liveProcs(t)); n != 0 {
		t.Fatalf("the test process already has %d descendants before any seat is built", n)
	}

	// N seat-level managers, each with its own registry, as a Room host
	// builds them. StartBackground is the host's path: connectWithRetry per
	// server with the backoff, then the cooldown recovery loop.
	ctx := context.Background()
	start := time.Now()
	ss := make([]liveSeat, 0, seats)
	for i := 0; i < seats; i++ {
		reg := tool.NewRegistry()
		mgr := plugin.NewMCPManager(servers, reg, "")
		mgr.StartBackground(ctx)
		ss = append(ss, liveSeat{reg: reg, mgr: mgr})
	}
	t.Cleanup(func() {
		for _, s := range ss {
			_ = s.mgr.Close()
		}
	})
	t.Logf("built %d seat managers in %s", seats, time.Since(start).Round(time.Millisecond))

	// Every server of every seat reaches a terminal state (connected or
	// failed, or waiting for OAuth); remote servers and a config with no
	// listing cache start at build, so this bounds the handshakes.
	deadline := time.Now().Add(settleTimeout)
	for {
		pending := []string{}
		for i, s := range ss {
			for _, info := range s.mgr.Snapshot() {
				if info.Status == plugin.MCPStatusPending && !info.OAuthRequired {
					pending = append(pending, fmt.Sprintf("seat%d/%s", i, info.Name))
				}
			}
		}
		if len(pending) == 0 || time.Now().After(deadline) {
			if len(pending) > 0 {
				t.Errorf("%d (seat, server) pairs still pending after %s: %v", len(pending), settleTimeout, pending)
			}
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("all seats settled after %s", time.Since(start).Round(time.Millisecond))

	// Per-seat listings and MCP tool-definition hashes, compared with seat 0.
	type listing map[string][]string
	listings := make([]listing, seats)
	defHashes := make([]string, seats)
	for i, s := range ss {
		l := listing{}
		for _, info := range s.mgr.Snapshot() {
			names := append([]string(nil), info.ToolNames...)
			sort.Strings(names)
			l[info.Name] = names
		}
		listings[i] = l
		h := sha256.New()
		regNames := append([]string(nil), s.reg.ToolNames()...)
		sort.Strings(regNames)
		for _, name := range regNames {
			if !strings.HasPrefix(name, "mcp__") {
				continue
			}
			tl, ok := s.reg.Get(name)
			if !ok {
				continue
			}
			h.Write([]byte(name))
			h.Write([]byte{0})
			h.Write(tl.Parameters())
			h.Write([]byte{0})
		}
		defHashes[i] = hex.EncodeToString(h.Sum(nil))
	}
	sameListings, sameDefs := 0, 0
	for i := 1; i < seats; i++ {
		a, _ := json.Marshal(listings[i])
		b, _ := json.Marshal(listings[0])
		if string(a) == string(b) {
			sameListings++
		} else {
			t.Errorf("seat %d: per-server tool listing differs from seat 0", i)
		}
		if defHashes[i] == defHashes[0] {
			sameDefs++
		} else {
			t.Errorf("seat %d: MCP tool definitions differ from seat 0", i)
		}
	}
	t.Logf("listings identical to seat 0: %d/%d; MCP definition hashes identical: %d/%d", sameListings, seats-1, sameDefs, seats-1)
	if sameListings != seats-1 || sameDefs != seats-1 {
		t.Fatalf("the shared instances did not give every seat the same tools")
	}

	// Per-server table and consistency. Seat 0 stands for all (identical above).
	t.Logf("per-server table (seat 0; all seats identical):")
	t.Logf("  %-18s %-7s %-10s %5s  %s", "server", "transp", "status", "tools", "baseline / note")
	regMCP, stdioConnected := 0, 0
	for _, name := range names {
		var info plugin.MCPServerInfo
		for _, in := range ss[0].mgr.Snapshot() {
			if in.Name == name {
				info = in
			}
		}
		base := baselines.Servers[name].ToolNames
		note := "baseline n/a"
		if base != nil {
			note = fmt.Sprintf("baseline %d", len(base))
		}
		switch info.Status {
		case plugin.MCPStatusConnected:
			if info.Error != "" {
				t.Errorf("%s: connected with an error: %q", name, info.Error)
			}
			if len(info.ToolNames) == 0 && (base == nil || len(base) != 0) {
				t.Errorf("%s: connected with 0 tools and no error while the baseline expects %v - the failed-start regression", name, base)
				note += "  <-- connected with 0 tools"
			}
			if base != nil {
				missing, extra := liveDiff(base, liveRawToolNames(name, info.ToolNames))
				note += fmt.Sprintf(": missing=%v extra=%v", missing, extra)
				if len(info.ToolNames) != len(base) || len(missing) > 0 || len(extra) > 0 {
					t.Errorf("%s: connected with %d tools, approved baseline has %d (missing=%v extra=%v)", name, len(info.ToolNames), len(base), missing, extra)
				}
			}
			if stdioConfigs[name] {
				stdioConnected++
			}
		case plugin.MCPStatusFailed:
			if info.Error == "" {
				t.Errorf("%s: failed without an error", name)
			}
			note += fmt.Sprintf(" (not connected)  error=%.160s", info.Error)
			if stdioConfigs[name] {
				if why, ok := liveConfigResolvable(serverByName(servers, name)); ok {
					t.Errorf("%s: stdio server with a resolvable config failed: %s", name, info.Error)
					note += "  <-- stdio config resolvable, must connect"
				} else {
					note += "  (config not resolvable: " + why + ")"
				}
			}
		case plugin.MCPStatusPending:
			if info.OAuthRequired {
				note += " (not connected: OAuth required)"
			} else {
				t.Errorf("%s: still pending and not waiting for OAuth", name)
			}
		}
		if info.Disabled {
			note += " (disabled)"
		}
		t.Logf("  %-18s %-7s %-10s %5d  %s", name, info.Transport, info.Status, len(info.ToolNames), note)
	}
	for _, n := range ss[0].reg.ToolNames() {
		if strings.HasPrefix(n, "mcp__") {
			regMCP++
		}
	}
	t.Logf("seat 0 registry: %d MCP tools registered (mcp__*)", regMCP)

	// Process count: the test process spawned exactly one server per distinct
	// stdio config (one transport per config, however many seats), and no
	// argv twice.
	children := liveChildren(os.Getpid(), liveProcs(t))
	totalChildren := 0
	argvs := make([]string, 0, len(children))
	for argv, n := range children {
		totalChildren += n
		if n > 1 {
			t.Errorf("%d server processes share one argv (%.120s): seats do not share the instance", n, argv)
		}
		argvs = append(argvs, fmt.Sprintf("%dx %s", n, argv))
	}
	sort.Strings(argvs)
	desc := liveDescendantCount(os.Getpid(), liveProcs(t))
	t.Logf("processes started by %d seats: %d server processes directly under the test pid (%d distinct stdio configs, %d connected), %d descendants in total", seats, totalChildren, len(stdioConfigs), stdioConnected, desc)
	for _, a := range argvs {
		t.Logf("  %s", a)
	}
	// One transport per distinct stdio config: every config that connected
	// has exactly one process directly under this test (a config that failed
	// to start has none - its failure is asserted above), whatever the seats.
	if totalChildren != stdioConnected {
		t.Errorf("%d server processes for %d connected stdio configs, want exactly one per config", totalChildren, stdioConnected)
	}

	// A real read-only call through the shared instance, from the LAST seat -
	// which did not start any process (the first seat's build did). Prefers
	// the App Store Connect category list; falls back to another read-only
	// catalog tool that is connected; skipped with a log if none is.
	callPrefs := []struct{ server, tool string }{
		{"appstore-connect", "list_categories"},
		{"microsoft-store", "list_categories"},
		{"google-play", "list_categories"},
		{"image-gen", "list_models"},
	}
	last := ss[seats-1]
	called := ""
	for _, p := range callPrefs {
		name := "mcp__" + p.server + "__" + p.tool
		tl, ok := last.reg.Get(name)
		if !ok {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		t0 := time.Now()
		res, err := tl.Execute(callCtx, json.RawMessage(`{}`))
		cancel()
		if err != nil {
			t.Errorf("seat %d: %s: %v", seats-1, name, err)
			called = name
			break
		}
		if res.IsError {
			t.Errorf("seat %d: %s returned is_error: %.200s", seats-1, name, res.Content)
			called = name
			break
		}
		t.Logf("seat %d: %s ok in %s (%d bytes) through the shared instance", seats-1, name, time.Since(t0).Round(time.Millisecond), len(res.Content))
		called = name
		break
	}
	if called == "" {
		t.Logf("read-only call skipped: none of the catalog servers is connected on the last seat")
	}
	childrenAfter := liveChildren(os.Getpid(), liveProcs(t))
	nAfter := 0
	for _, n := range childrenAfter {
		nAfter += n
	}
	t.Logf("server processes after the call: %d (unchanged means no per-call spawn)", nAfter)
	if nAfter != totalChildren {
		t.Errorf("server processes changed across the tool call: %d before, %d after", totalChildren, nAfter)
	}

	// Refcount close: the servers exit with the last seat.
	for _, s := range ss {
		_ = s.mgr.Close()
	}
	left := -1
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		left = liveDescendantCount(os.Getpid(), liveProcs(t))
		if left == 0 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Logf("processes after closing all %d seats: %d", seats, left)
	if left != 0 {
		var remaining []string
		for argv, n := range liveChildren(os.Getpid(), liveProcs(t)) {
			remaining = append(remaining, fmt.Sprintf("%dx %s", n, argv))
		}
		t.Errorf("servers still running after closing every seat: %s", strings.Join(remaining, " | "))
	}
}

func serverByName(servers []config.MCPServerConfig, name string) config.MCPServerConfig {
	for _, s := range servers {
		if s.Name == name {
			return s
		}
	}
	return config.MCPServerConfig{Name: name}
}

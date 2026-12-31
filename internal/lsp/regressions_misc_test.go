// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ---- from issue993_test.go ----

const (
	fake993InitResult = `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{},"serverInfo":{"name":"fake993"}}}`
	fake993PingResult = `{"jsonrpc":"2.0","id":2,"result":{}}`
	fake993ReadyLog   = `{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":3,"message":"Finished loading solution"}}`
)

func fake993Frame(body string) string {
	return fmt.Sprintf("printf 'Content-Length: %d\\r\\n\\r\\n%s'\n", len(body), body)
}

func fake993KillScript(t *testing.T, dir string) string {
	t.Helper()
	script := filepath.Join(dir, "fake993-kill.sh")
	body := "#!/bin/sh\n" +
		fake993Frame(fake993InitResult) +
		// #5483: a fixed read budget raced the client's protocol writes -
		// any extra pre-acquire notification consumed a read, the script
		// exited mid-acquire, and the next client write hit EPIPE
		// ("first acquire: broken pipe"). Sentinel + watchdog instead:
		// consume any traffic and die on the crash method, or after 5s of
		// silence (the final notify body has no trailing newline, so the
		// sentinel alone would block on the partial last line). All POSIX:
		// the script runs under its #!/bin/sh shebang, which is dash on
		// Ubuntu CI runners - `read -t` is a bashism dash rejects (v2 of
		// this fix died instantly on CI for exactly that reason; macOS
		// /bin/sh is bash-as-sh, which is why local runs stayed green).
		"( sleep 5; kill $$ ) &\n" +
		"while read line; do\n" +
		"  case \"$line\" in *x/crash*) exit 1;; esac\n" +
		"done\n" +
		"exit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write kill script: %v", err)
	}
	return script
}

func fake993EarlyNotifyScript(t *testing.T, dir, name string) string {
	t.Helper()
	script := filepath.Join(dir, name)
	body := "#!/bin/sh\n" +
		fake993Frame(fake993ReadyLog) +
		fake993Frame(fake993InitResult) +
		"read line\nread line\nread line\n" +
		"while read line; do\n" +
		fake993Frame(fake993PingResult) +
		"done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write early-notify script: %v", err)
	}
	return script
}

func fake993Resolved(binary string, languageID string) ResolvedServer {
	return ResolvedServer{
		LanguageID:  languageID,
		DisplayName: "fake993",
		Binary:      binary,
		Args:        []string{},
	}
}

func withIsolatedManager(t *testing.T, fn func()) {
	t.Helper()
	prev := globalSessions
	fresh := &sessionManager{sessions: make(map[string]*sessionClient), stopCh: make(chan struct{})}
	globalSessions = fresh
	defer func() {
		close(fresh.stopCh)
		globalSessions = prev
	}()
	fn()
}

func fake993Workspace(t *testing.T, dir string) string {
	t.Helper()
	ws := filepath.Join(dir, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	return ws
}

func TestIssue993IsFailedSemantics(t *testing.T) {
	var nilClient *stdioClient
	if !nilClient.isFailed() {
		t.Fatal("nil client must report isFailed=true")
	}
	fresh := &stdioClient{}
	if fresh.isFailed() {
		t.Fatal("fresh client must not be failed")
	}
	fresh.failMu.Lock()
	fresh.failed = true
	fresh.failMu.Unlock()
	if !fresh.isFailed() {
		t.Fatal("client with failed=true must report isFailed")
	}
}

func TestIssue993AcquireRebuildsAfterServerCrash(t *testing.T) {
	dir := t.TempDir()
	script := fake993KillScript(t, dir)
	resolved := fake993Resolved(script, "bash")
	workspace := fake993Workspace(t, dir)

	withIsolatedManager(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		first, err := globalSessions.acquire(ctx, workspace, resolved)
		if err != nil {
			t.Fatalf("first acquire: %v", err)
		}
		firstPID := first.client.cmd.Process.Pid

		_ = first.client.notify(ctx, "x/crash", map[string]any{})

		deadline := time.Now().Add(10 * time.Second)
		for !first.client.isFailed() {
			if time.Now().After(deadline) {
				t.Fatal("client never reported failed after server exit")
			}
			time.Sleep(20 * time.Millisecond)
		}

		second, err := globalSessions.acquire(ctx, workspace, resolved)
		if err != nil {
			t.Fatalf("second acquire after crash: %v", err)
		}
		if second == first {
			t.Fatal("acquire returned the dead cached session instead of rebuilding")
		}
		if second.client == nil || second.client.isFailed() {
			t.Fatal("rebuilt session must have a live client")
		}
		if second.client.cmd.Process.Pid == firstPID {
			t.Fatal("rebuilt session reuses the dead process")
		}
		if got := len(globalSessions.sessions); got != 1 {
			t.Fatalf("sessions cache size = %d, want 1", got)
		}
		second.close()
	})
}

func TestIssue993HandlerInstalledBeforeHandshake(t *testing.T) {
	dir := t.TempDir()
	script := fake993EarlyNotifyScript(t, dir, "fake993-early.sh")
	resolved := fake993Resolved(script, "bash")
	workspace := fake993Workspace(t, dir)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	seen := make(chan string, 1)
	handler := func(method string, params json.RawMessage) {
		select {
		case seen <- method + ":" + string(params):
		default:
		}
	}
	client, err := startClient(ctx, workspace, resolved, handler)
	if err != nil {
		t.Fatalf("startClient: %v", err)
	}
	defer client.close()

	var raw json.RawMessage
	if err := client.call(ctx, "x/ping", map[string]any{}, &raw); err != nil {
		t.Fatalf("ping: %v", err)
	}
	select {
	case got := <-seen:
		if !strings.Contains(got, "window/logMessage") ||
			!strings.Contains(got, "Finished loading solution") {
			t.Fatalf("unexpected notification captured: %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handshake-window notification was dropped (handler not installed before handshake)")
	}
}

func TestIssue993SessionReadySignalSurvivesFastServer(t *testing.T) {
	dir := t.TempDir()

	script := fake993EarlyNotifyScript(t, dir, "csharp-ls")
	resolved := fake993Resolved(script, "csharp")
	if base := binaryBaseName(resolved.Binary); base != "csharp-ls" {
		t.Fatalf("test setup: binary base name = %q, want csharp-ls", base)
	}
	workspace := fake993Workspace(t, dir)

	withIsolatedManager(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		session, err := globalSessions.acquire(ctx, workspace, resolved)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		defer session.close()

		if !session.shouldRetryEmptyResults() {
			t.Fatal("test setup: expected csharp-ls retry semantics")
		}
		readyCtx, readyCancel := context.WithTimeout(ctx, 5*time.Second)
		defer readyCancel()
		if err := session.awaitProjectReady(readyCtx); err != nil {
			t.Fatalf("awaitProjectReady did not resolve from handshake-window notification: %v", err)
		}
	})
}

// ---- from zz_covboost_test.go ----

func buildFakeGopls(t *testing.T, binDir string) {
	t.Helper()
	src := filepath.Join("testdata", "fakelsp", "main.go")
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("fakelsp source: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", filepath.Join(binDir, "gopls"), src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakelsp: %v\n%s", err, out)
	}
}

func TestFakeGoplsFullStackQueries(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/fake\n"), 0o644); err != nil {
		t.Fatalf("go.mod: %v", err)
	}
	mainPath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("main.go: %v", err)
	}
	binDir := t.TempDir()
	buildFakeGopls(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	withIsolatedManager(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		mainFile := mainPath
		pos := Position{Line: 1, Character: 5}

		hov, err := Hover(ctx, ws, mainFile, pos)
		if err != nil || hov != "func Foo() int" {
			t.Fatalf("Hover = %q, %v", hov, err)
		}

		defs, err := Definition(ctx, ws, mainFile, pos)
		if err != nil || len(defs) != 1 || defs[0].Path != mainFile || defs[0].Range.Start.Line != 2 {
			t.Fatalf("Definition = %+v, %v", defs, err)
		}

		refs, err := References(ctx, ws, mainFile, pos)
		if err != nil || len(refs) != 2 {
			t.Fatalf("References = %+v, %v", refs, err)
		}

		impls, err := Implementation(ctx, ws, mainFile, pos)
		if err != nil || len(impls) != 1 {
			t.Fatalf("Implementation = %+v, %v", impls, err)
		}

		hl, err := DocumentHighlights(ctx, ws, mainFile, pos)
		if err != nil || len(hl) != 1 || hl[0].Kind != 2 || hl[0].Range.Start.Line != 2 {
			t.Fatalf("DocumentHighlights = %+v, %v", hl, err)
		}

		syms, err := DocumentSymbols(ctx, ws, mainFile)
		if err != nil || len(sysHaveName(syms, "Foo")) == 0 {
			t.Fatalf("DocumentSymbols = %+v, %v", syms, err)
		}

		items, err := PrepareCallHierarchy(ctx, ws, mainFile, pos)
		if err != nil || len(items) != 1 || items[0].Name != "main" || items[0].Path != mainFile {
			t.Fatalf("PrepareCallHierarchy = %+v, %v", items, err)
		}
		inc, err := IncomingCalls(ctx, ws, items[0])
		if err != nil || len(inc) != 1 || inc[0].From.Name != "caller" || len(inc[0].FromRanges) != 1 {
			t.Fatalf("IncomingCalls = %+v, %v", inc, err)
		}
		out, err := OutgoingCalls(ctx, ws, items[0])
		if err != nil || len(out) != 1 || out[0].To.Name != "callee" || len(out[0].FromRanges) != 1 {
			t.Fatalf("OutgoingCalls = %+v, %v", out, err)
		}

		diags, err := Diagnostics(ctx, ws, mainFile)
		if err != nil || len(diags) != 1 || diags[0].Message != "undefined: x" || diags[0].Severity != 1 {
			t.Fatalf("Diagnostics = %+v, %v", diags, err)
		}
	})
}

func sysHaveName(syms []Symbol, name string) []Symbol {
	var out []Symbol
	for _, s := range syms {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func TestParseHoverVariants(t *testing.T) {
	if got := parseHover(json.RawMessage(`{"contents":{"kind":"markdown","value":"x\ny"}}`)); got != "x\ny" {
		t.Errorf("markdown hover = %q", got)
	}
	if got := parseHover(json.RawMessage(`{"contents":"plain text"}`)); got != "plain text" {
		t.Errorf("plaintext hover = %q", got)
	}
	if got := parseHover(json.RawMessage(`null`)); got != "" {
		t.Errorf("null hover = %q", got)
	}
	if got := parseHover(json.RawMessage(`bad json`)); got != "" {
		t.Errorf("bad json hover = %q", got)
	}
}

func TestParseLocationsVariants(t *testing.T) {
	two := parseLocations(json.RawMessage(`[{"uri":"file:///a.go","range":{"start":{"line":0,"character":1},"end":{"line":0,"character":2}}},{"uri":"file:///b.go","range":{"start":{"line":3,"character":0},"end":{"line":4,"character":0}}}]`))
	if len(two) != 2 || two[1].Range.Start.Line != 4 {
		t.Fatalf("array = %+v", two)
	}
	one := parseLocations(json.RawMessage(`{"uri":"file:///c.go","range":{"start":{"line":7,"character":0},"end":{"line":7,"character":1}}}`))
	if len(one) != 1 || one[0].Range.Start.Line != 8 {
		t.Fatalf("single object = %+v", one)
	}
	if got := parseLocations(json.RawMessage(`null`)); len(got) != 0 {
		t.Fatalf("null = %+v", got)
	}
	if got := parseLocations(json.RawMessage(`{bad`)); len(got) != 0 {
		t.Fatalf("bad = %+v", got)
	}
}

func TestParseSymbolsShapes(t *testing.T) {

	tree := parseSymbols(json.RawMessage(`[{"name":"Outer","kind":12,"range":{"start":{"line":0,"character":0},"end":{"line":9,"character":0}},"children":[{"name":"inner","kind":8,"range":{"start":{"line":1,"character":0},"end":{"line":2,"character":0}}}]}]`))
	if len(tree) != 2 || tree[0].Name != "Outer" || tree[1].Name != "inner" {
		t.Fatalf("documentSymbol tree = %+v", tree)
	}

	flat := parseSymbols(json.RawMessage(`[{"name":"Sym","kind":6,"location":{"uri":"file:///x.go","range":{"start":{"line":2,"character":0},"end":{"line":2,"character":3}}}}]`))
	if len(flat) != 1 || flat[0].Name != "Sym" || flat[0].Range.Start.Line != 3 {
		t.Fatalf("symbolInformation = %+v", flat)
	}
	if got := parseSymbols(json.RawMessage(`null`)); len(got) != 0 {
		t.Fatalf("null = %+v", got)
	}
}

func TestParseCallHierarchyHelpers(t *testing.T) {
	items := parseCallHierarchyItems(json.RawMessage(`[{"name":"fn","kind":12,"detail":"func()","uri":"file:///m.go","range":{"start":{"line":0,"character":0},"end":{"line":1,"character":0}},"selectionRange":{"start":{"line":0,"character":4},"end":{"line":0,"character":6}}}]`))
	if len(items) != 1 || items[0].Name != "fn" || items[0].rawURI != "file:///m.go" {
		t.Fatalf("items = %+v", items)
	}
	if got := parseCallHierarchyItems(json.RawMessage(`null`)); len(got) != 0 {
		t.Fatalf("null items = %+v", got)
	}
	inc := parseCallHierarchyCalls(json.RawMessage(`[{"from":{"name":"a","kind":12,"uri":"file:///m.go","range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"selectionRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}}},"fromRanges":[{"start":{"line":2,"character":0},"end":{"line":2,"character":1}}]}]`), true)
	if len(inc) != 1 || inc[0].From.Name != "a" || len(inc[0].FromRanges) != 1 || inc[0].FromRanges[0].Start.Line != 3 {
		t.Fatalf("incoming = %+v", inc)
	}
	out := parseCallHierarchyCalls(json.RawMessage(`[{"to":{"name":"b","kind":12,"uri":"file:///m.go","range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"selectionRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}}}}]`), false)
	if len(out) != 1 || out[0].To.Name != "b" {
		t.Fatalf("outgoing = %+v", out)
	}
	if got := parseCallHierarchyCalls(json.RawMessage(`{bad`), true); len(got) != 0 {
		t.Fatalf("bad calls = %+v", got)
	}
	rngs := parseFromRanges(json.RawMessage(`[{"start":{"line":8,"character":1},"end":{"line":8,"character":2}}]`))
	if len(rngs) != 1 || rngs[0].Start.Line != 9 || rngs[0].Start.Character != 2 {
		t.Fatalf("fromRanges = %+v", rngs)
	}
	if got := parseFromRanges(json.RawMessage(`null`)); len(got) != 0 {
		t.Fatalf("null fromRanges = %+v", got)
	}
}

func TestParseDocumentDiagnosticsVariants(t *testing.T) {
	ds := parseDocumentDiagnostics(json.RawMessage(`{"kind":"full","items":[{"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":2}},"severity":2,"message":"unused var","source":"fake"}]}`))
	if len(ds) != 1 || ds[0].Severity != 2 || ds[0].Source != "fake" {
		t.Fatalf("diags = %+v", ds)
	}
	if got := parseDocumentDiagnostics(json.RawMessage(`{"kind":"full","items":[]}`)); len(got) != 0 {
		t.Fatalf("empty items = %+v", got)
	}
	if got := parseDocumentDiagnostics(json.RawMessage(`null`)); len(got) != 0 {
		t.Fatalf("null = %+v", got)
	}
}

func TestRetryEmptyStringResultSemantics(t *testing.T) {

	plain := &sessionClient{resolved: ResolvedServer{Binary: "gopls"}}
	calls := 0
	got, err := retryEmptyStringResult(context.Background(), plain, func() (string, error) {
		calls++
		return "", nil
	})
	if err != nil || calls != 1 || got != "" {
		t.Fatalf("no-retry path: got=%q calls=%d err=%v", got, calls, err)
	}

	csharp := &sessionClient{resolved: ResolvedServer{Binary: "/tools/csharp-ls"}}
	calls = 0
	got, err = retryEmptyStringResult(context.Background(), csharp, func() (string, error) {
		calls++
		if calls == 1 {
			return "", nil
		}
		return "warmed", nil
	})
	if err != nil || calls != 2 || got != "warmed" {
		t.Fatalf("csharp retry path: got=%q calls=%d err=%v", got, calls, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls = 0
	_, err = retryEmptyStringResult(ctx, csharp, func() (string, error) { calls++; return "", nil })
	if err == nil {
		t.Fatal("cancelled ctx must surface an error, not a clean empty string")
	}
}

func TestRetryEmptySliceResultSemantics(t *testing.T) {
	plain := &sessionClient{resolved: ResolvedServer{Binary: "gopls"}}
	calls := 0
	got, err := retryEmptySliceResult(context.Background(), plain, func() ([]Location, error) {
		calls++
		return nil, nil
	})
	if err != nil || calls != 1 || len(got) != 0 {
		t.Fatalf("no-retry path: calls=%d err=%v", calls, err)
	}

	csharp := &sessionClient{resolved: ResolvedServer{Binary: "csharp-ls"}}
	calls = 0
	got, err = retryEmptySliceResult(context.Background(), csharp, func() ([]Location, error) {
		calls++
		if calls == 1 {
			return nil, nil
		}
		return []Location{{Path: "/a.go"}}, nil
	})
	if err != nil || calls != 2 || len(got) != 1 {
		t.Fatalf("csharp retry path: calls=%d got=%v err=%v", calls, got, err)
	}
}

func TestRetryCallHierarchyItemsSemantics(t *testing.T) {
	plain := &sessionClient{resolved: ResolvedServer{Binary: "gopls"}}
	calls := 0
	items, err := retryCallHierarchyItems(context.Background(), plain, func() ([]CallHierarchyItem, error) {
		calls++
		return nil, nil
	})
	if err != nil || calls != 1 || len(items) != 0 {
		t.Fatalf("no-retry path: calls=%d err=%v", calls, err)
	}

	csharp := &sessionClient{resolved: ResolvedServer{Binary: "csharp-ls"}}
	calls = 0
	items, err = retryCallHierarchyItems(context.Background(), csharp, func() ([]CallHierarchyItem, error) {
		calls++
		if calls == 1 {
			return nil, nil
		}
		return []CallHierarchyItem{{Name: "fn"}}, nil
	})
	if err != nil || calls != 2 || len(items) != 1 || items[0].Name != "fn" {
		t.Fatalf("csharp retry path: calls=%d err=%v", calls, err)
	}
}

func TestSleepWithContext(t *testing.T) {
	if err := sleepWithContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("normal sleep: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepWithContext(ctx, time.Minute); err == nil {
		t.Fatal("cancelled ctx must abort the sleep")
	}
}

func TestLockedBufferKeepsTail(t *testing.T) {
	var lb lockedBuffer
	chunk := strings.Repeat("x", 32<<10)
	if _, err := lb.Write([]byte(chunk)); err != nil {
		t.Fatalf("write1: %v", err)
	}
	if _, err := lb.Write([]byte("TAIL-MARKER")); err != nil {
		t.Fatalf("write2: %v", err)
	}
	got := lb.String()
	if len(got) > stderrMaxBytes {
		t.Fatalf("buffer exceeded cap: %d", len(got))
	}
	if !strings.HasSuffix(got, "TAIL-MARKER") {
		t.Fatal("tail must be preserved when the cap kicks in")
	}
}

// ---- from zz_issue3035_test.go ----

func TestIssue3035_ExecutableExistsRequiresExecBit(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "gopls")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0644); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "gopls-ok")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		if executableExists(plain) {
			t.Fatal("#3035: a 0644 file without any execute bit must not count as an executable server")
		}
	}
	if !executableExists(executable) {
		t.Fatal("0755 file must be accepted")
	}

	if executableExists(dir) {
		t.Fatal("directory must not count")
	}
	if executableExists(filepath.Join(dir, "nope")) {
		t.Fatal("missing path must not count")
	}
}

func TestIssue3035_ExternalProbeTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script probe is unix-shaped; windows CI covers the build")
	}
	dir := t.TempDir()
	slow := filepath.Join(dir, "slowprobe")
	script := "#!/bin/sh\nsleep 30\n"
	if err := os.WriteFile(slow, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	_, err := runExternalProbe(slow)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("a 30s sleeper must fail via the probe timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline-exceeded error, got: %v", err)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("probe must return near the 8s bound, took %s", elapsed)
	}

	echo := filepath.Join(dir, "fastprobe")
	if err := os.WriteFile(echo, []byte("#!/bin/sh\necho hello\n"), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := runExternalProbe(echo)
	if err != nil || strings.TrimSpace(string(out)) != "hello" {
		t.Fatalf("fast probe must succeed, out=%q err=%v", out, err)
	}
}

// ---- from zz_issue3731_test.go ----

func TestIssue3731_ContentLengthCapRejectsHugeHeader(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("Content-Length: 4000000000\r\n\r\n"))
	if _, err := readRPCMessage(r); err == nil {
		t.Fatal("huge Content-Length must be rejected as a protocol error")
	}
}

func TestIssue3731_NormalMessageStillReads(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"result":{}}`
	r := bufio.NewReader(strings.NewReader("Content-Length: " + itoa(len(body)) + "\r\n\r\n" + body))
	msg, err := readRPCMessage(r)
	if err != nil {
		t.Fatalf("normal message must still parse: %v", err)
	}
	if string(msg.ID) != "1" {
		t.Fatalf("unexpected message: %+v", msg)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ---- from zz_issue3746_test.go ----

func TestIssue3746_WriteTimeoutOnStuckPipe(t *testing.T) {

	pr, pw := io.Pipe()
	defer pr.Close()

	c := &stdioClient{stdin: pw, resolved: ResolvedServer{Binary: "probe"}}
	msg := rpcEnvelope{JSONRPC: "2.0", Method: "probe"}

	start := time.Now()
	err := c.write(msg)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("write to an undrained pipe must time out with an error")
	}
	if elapsed >= writeTimeout+5*time.Second {
		t.Fatalf("write must be bounded by ~%v, took %v", writeTimeout, elapsed)
	}
	if !c.isFailed() {
		t.Fatal("timed-out write must mark the client failed (fail-fast)")
	}

	if err := c.write(msg); err == nil {
		t.Fatal("subsequent write on the closed session must fail")
	}
}

func TestIssue3746_NormalWriteUnaffected(t *testing.T) {

	pr, pw, _ := os.Pipe()
	defer pr.Close()
	go io.Copy(io.Discard, pr)

	c := &stdioClient{stdin: pw, resolved: ResolvedServer{Binary: "probe"}}
	if err := c.write(rpcEnvelope{JSONRPC: "2.0", Method: "probe"}); err != nil {
		t.Fatalf("normal write must succeed: %v", err)
	}
	if c.isFailed() {
		t.Fatal("a successful write must not mark the client failed")
	}
	pw.Close()
}

// ---- from zz_issue548_test.go ----

func TestIssue548FileURIRoundTripWindowsDrivePreserved(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"lower drive", `C:/foo/bar.go`},
		{"upper drive", `D:\\Projects\\app\\main.go`},
		{"root only", `Q:/`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uri := fileURI(tc.path)
			got := uriToPath(uri)

			if !equalDrivePath(got, tc.path) {
				t.Errorf("roundtrip %q → %q → %q: drive letter lost or path mangled", tc.path, uri, got)
			}
		})
	}
}

func TestIssue548FileURIWindowsProducesThreeSlashes(t *testing.T) {
	uri := fileURI(`C:/foo/bar.go`)

	if uri != "file:///C:/foo/bar.go" {
		t.Errorf("fileURI(C:/foo/bar.go) = %q, want file:///C:/foo/bar.go", uri)
	}
}

func TestIssue548URIToPathAcceptsCanonicalThreeSlashWindowsURI(t *testing.T) {
	got := uriToPath("file:///C:/foo/bar.go")
	if got != "C:/foo/bar.go" {
		t.Errorf("uriToPath(file:///C:/foo/bar.go) = %q, want C:/foo/bar.go", got)
	}
}

func TestIssue548URIToPathAcceptsLegacyTwoSlashWindowsURI(t *testing.T) {

	got := uriToPath("file://C:/foo/bar.go")
	if got != "C:/foo/bar.go" {
		t.Errorf("uriToPath(file://C:/foo/bar.go) = %q, want C:/foo/bar.go", got)
	}
}

func TestIssue548URIToPathPosixUnchanged(t *testing.T) {
	got := uriToPath("file:///tmp/x/y.go")
	want := "/tmp/x/y.go"
	if got != want {
		t.Errorf("uriToPath(file:///tmp/x/y.go) = %q, want %q", got, want)
	}
}

func TestIssue548URIToPathNonFileSchemeReturnedRaw(t *testing.T) {
	got := uriToPath("https://example.com/x")
	if got != "https://example.com/x" {
		t.Errorf("uriToPath(non-file) = %q, want raw passthrough", got)
	}
}

func equalDrivePath(a, b string) bool {
	if len(a) > 1 && len(b) > 1 && a[1] == ':' && b[1] == ':' {
		if (a[0] | 0x20) != (b[0] | 0x20) {
			return false
		}
		return a[2:] == b[2:]
	}
	return a == b
}

// ---- from zz_rpc_header_cap_test.go ----

// endlessReader never emits a newline: the old ReadString('\n') header read
// buffered all of it, so a misbehaving server could grow memory without bound.
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	return len(p), nil
}

func TestRPCHeaderLineWithoutNewlineIsRejected(t *testing.T) {
	r := bufio.NewReaderSize(io.LimitReader(endlessReader{}, 64<<20), 64<<10)
	_, err := readRPCMessage(r)
	if err == nil {
		t.Fatal("an endless header line must fail with the header cap error, not buffer forever")
	}
	if !strings.Contains(err.Error(), "header line exceeds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRPCHeaderBlockTooLargeIsRejected(t *testing.T) {
	// Many short, well-formed header lines that together blow the block cap.
	var sb strings.Builder
	for sb.Len() <= maxRPCHeaderBytes {
		sb.WriteString("X-Pad: 0123456789abcdef0123456789abcdef\r\n")
	}
	sb.WriteString("Content-Length: 2\r\n\r\n{}")
	r := bufio.NewReader(strings.NewReader(sb.String()))
	if _, err := readRPCMessage(r); err == nil || !strings.Contains(err.Error(), "header block exceeds") {
		t.Fatalf("expected header block cap error, got %v", err)
	}
}

func TestRPCHeaderJustUnderCapStillReads(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"result":{}}`
	pad := strings.Repeat("p", maxRPCHeaderBytes-len("X-Pad: \r\n")-len("Content-Length: 34\r\n")-8) // leave room for the second header and the CRLF terminator
	head := "X-Pad: " + pad + "\r\nContent-Length: " + itoa(len(body)) + "\r\n\r\n"
	if len(head) > maxRPCHeaderBytes {
		t.Fatalf("test fixture header %d bytes exceeds cap %d", len(head), maxRPCHeaderBytes)
	}
	msg, err := readRPCMessage(bufio.NewReader(strings.NewReader(head + body)))
	if err != nil {
		t.Fatalf("a header block within the cap must still parse: %v", err)
	}
	if string(msg.ID) != "1" {
		t.Fatalf("unexpected message: %+v", msg)
	}
}

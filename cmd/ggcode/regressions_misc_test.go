// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/topcheer/ggcode/internal/audit"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/util"
)

// ---- from zz_audit_viz_test.go ----

func vizTestLedger(t *testing.T) (string, []audit.Entry) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	l, err := audit.Open(path, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, ev := range []audit.Event{
		{Tool: "edit_file", Status: "ok", InputHash: "a", Session: "s1", Rationale: "fix login: <script>alert('xss')</script> stale cache"},
		{Tool: "run_command", Status: "invalid", InputHash: "b", Session: "s1", Err: "blocked by invariant", InvariantID: "inv-1"},
		{Tool: "grep", Status: "ok", InputHash: "c", Session: "s2"},
	} {
		if _, err := l.Append(ev); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	entries, err := audit.Timeline(path, "")
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	return path, entries
}

// TestAuditVizEscapesRationale pins the XSS line of defense: a malicious
// rationale must render escaped, never as live script tags.
func TestAuditVizEscapesRationale(t *testing.T) {
	path, entries := vizTestLedger(t)
	rep, err := audit.Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	htm := renderAuditViz(path, "", entries, rep)
	if strings.Contains(htm, "<script>alert") {
		t.Fatal("raw script tag leaked into HTML")
	}
	if !strings.Contains(htm, "&lt;script&gt;alert(&#39;xss&#39;)&lt;/script&gt;") {
		t.Fatal("rationale not escaped as expected")
	}
	if !strings.Contains(htm, "Chain VERIFIED") {
		t.Fatal("clean chain must show VERIFIED banner")
	}
	if !strings.Contains(htm, "st-denied") || !strings.Contains(htm, "inv-1") {
		t.Fatal("denied entry class / invariant badge missing")
	}
}

// TestAuditVizTamperBannerDegrades pins the loud-degrade contract: a
// broken chain must show a FAILED banner, never a silent pretty view.
func TestAuditVizTamperBannerDegrades(t *testing.T) {
	path, entries := vizTestLedger(t)
	// Tamper: flip a byte inside the first data line.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	idx := strings.Index(string(data), `"tool":"edit_file"`)
	if idx < 0 {
		t.Fatal("anchor not found")
	}
	data[idx] = 'X'
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	rep, err := audit.Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	htm := renderAuditViz(path, "", entries, rep)
	if !strings.Contains(htm, "Chain verification FAILED") {
		t.Fatal("tampered chain must degrade the banner")
	}
}

// ---- from zz_cron_inbox_test.go ----

// The scheduler's metadata-aware enqueue (cronInboxEnqueue) keeps the fired
// job through the real shell: a one-shot that finishes while the user is
// away files a cron_result item named after the job, a recurring success
// files nothing. The away threshold is the Options override.
func TestCronInboxEnqueueKeepsTheJobMeta(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("off", 0), time.Hour)
	sh := newNotifyShell(t, &notifyTestBackend{}, n, func(o *tui2.Options) {
		o.InboxAwayAfter = time.Nanosecond
	})
	enqueue := cronInboxEnqueue(sh)

	enqueue("re-check CI", false, cron.EnqueueMeta{ID: "oneshot-z", Recurring: false})
	waitForTUI2Inbox(t, sh, 1)
	items, _ := inboxState(sh)
	if len(items) != 1 || items[0].Kind != tui2.InboxCronResult || items[0].Title != "Cron job oneshot-z finished" {
		t.Fatalf("one-shot items = %+v", items)
	}
	if items[0].Open == nil {
		t.Fatal("a cron result must open the cron panel")
	}

	enqueue("tick", false, cron.EnqueueMeta{ID: "daily-z", Recurring: true})
	waitForTUI2Idle(t, sh)
	time.Sleep(50 * time.Millisecond)
	if got, _ := inboxState(sh); len(got) != 1 {
		t.Fatalf("a recurring success filed an item: %+v", got)
	}
}

func waitForTUI2Inbox(t *testing.T, sh *tui2.Shell, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		items, running := inboxState(sh)
		if len(items) >= want && !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("inbox did not reach %d items in time", want)
}

func waitForTUI2Idle(t *testing.T, sh *tui2.Shell) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, running := inboxState(sh); !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the run did not finish")
}

// inboxState reads the store and the run flag on the UI thread (the shell is
// confined; an off-thread Running() read is a data race).
func inboxState(sh *tui2.Shell) ([]tui2.InboxItem, bool) {
	type pair struct {
		items   []tui2.InboxItem
		running bool
	}
	ch := make(chan pair, 1)
	sh.Post(func() {
		ch <- pair{items: sh.InboxItems(), running: sh.Running()}
	})
	select {
	case p := <-ch:
		return p.items, p.running
	case <-time.After(2 * time.Second):
		return nil, true
	}
}

// The bell subscription contract (U2): filing an approval or ask_user item
// arms the delayed bell and resolving it cancels the pending ring - that
// explicit cancel is what makes "answered before the delay" silent even
// while a dialog would still count as pending; the other kinds never touch
// the bell.
func TestInboxNotifyHooksArmAndCancel(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), time.Hour)
	added, resolved := inboxNotifyHooks(n)

	added(tui2.InboxItem{Kind: tui2.InboxApproval, Title: "Approval needed: bash"})
	if !notifierArmed(n) {
		t.Fatal("an approval item must arm the input bell")
	}
	resolved(tui2.InboxItem{Kind: tui2.InboxApproval})
	if notifierArmed(n) {
		t.Fatal("resolving the approval item must cancel the bell")
	}
	added(tui2.InboxItem{Kind: tui2.InboxAskUser, Title: "Question: x"})
	if !notifierArmed(n) {
		t.Fatal("an ask_user item must arm the input bell")
	}
	resolved(tui2.InboxItem{Kind: tui2.InboxAskUser})
	if notifierArmed(n) {
		t.Fatal("resolving the ask_user item must cancel the bell")
	}
	for _, k := range []tui2.InboxKind{tui2.InboxLANDM, tui2.InboxLANDMApproval, tui2.InboxCronResult, tui2.InboxSubagentDone, tui2.InboxLeaderReport} {
		added(tui2.InboxItem{Kind: k})
		if notifierArmed(n) {
			t.Fatalf("kind %v must not arm the input bell", k)
		}
		resolved(tui2.InboxItem{Kind: k})
	}
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("input events = %d, want 0", got)
	}
}

func notifierArmed(n *tui2Notifier) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.timer != nil
}

// ---- from zz_issue1189_test.go ----

func TestIssue1189PortFileCreatedForNewSessions(t *testing.T) {

	tmpDir := t.TempDir()

	pfEmpty := runfile.PortFile{
		Addr:      "127.0.0.1:12345",
		Token:     "test-token",
		PID:       os.Getpid(),
		SessionID: "",
		Workspace: tmpDir,
		Mode:      "auto",
	}

	err := runfile.Write(pfEmpty)
	if err == nil {
		t.Error("runfile.Write with empty SessionID should fail, but succeeded")
	}

	pfReal := runfile.PortFile{
		Addr:      "127.0.0.1:12346",
		Token:     "test-token-2",
		PID:       os.Getpid(),
		SessionID: "test-session-id-123",
		Workspace: tmpDir,
		Mode:      "supervised",
	}

	if err := runfile.Write(pfReal); err != nil {
		t.Fatalf("runfile.Write with real SessionID failed: %v", err)
	}

	homeDir := util.HomeDir()
	if homeDir == "" {
		t.Fatal("failed to get home directory: empty")
	}
	portFilePath := filepath.Join(homeDir, ".ggcode", "run", pfReal.SessionID+".json")
	content, err := os.ReadFile(portFilePath)
	if err != nil {
		t.Fatalf("failed to read port file: %v", err)
	}

	fileContent := string(content)
	if !strings.Contains(fileContent, pfReal.SessionID) {
		t.Errorf("port file does not contain expected session ID %s", pfReal.SessionID)
	}

	runfile.Remove(pfReal.SessionID)
}

// ---- from zz_issue1537_test.go ----

func TestIssue1537TurnJSONCarriesLLMCalls(t *testing.T) {
	src := mustRead1537(t, "report_data.go")
	if !strings.Contains(src, `json:"llmCalls"`) {
		t.Fatal("turnJSON must carry a llmCalls json field (#1537-B)")
	}
	if !strings.Contains(src, "sj.LLMCalls - llmCallsBefore") {
		t.Fatal("turn llmCalls must be the per-turn delta, not the session cumulative")
	}
}

func TestIssue1537HTMLCardsUseLLMCalls(t *testing.T) {
	src := mustRead1537(t, "report_html.go")
	for _, ghost := range []string{
		"tLLM=turns.length",
		"card('LLM Calls', filtered.length,",
		"card('LLM Calls', dayTurns.length)",
	} {
		if strings.Contains(src, ghost) {
			t.Fatalf("display layer still counts turns: %s", ghost)
		}
	}
	for _, want := range []string{
		"t.llmCalls||0",
		"filtered.reduce((a,t)=>a+(t.llmCalls||0),0)",
		"dayTurns.reduce((a,t)=>a+(t.llmCalls||0),0)",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("card aggregation missing: %s", want)
		}
	}
}

func TestIssue1537ZeroTTFTExcludedFromAvg(t *testing.T) {
	src := mustRead1537(t, "report_data.go")
	if !strings.Contains(src, "if t.TTFTMs > 0 {") {
		t.Fatal("zero TTFT must be excluded from the AvgTTFT denominator (#1537-D)")
	}
}

func TestIssue1537SendExactlyOnceViaDefer(t *testing.T) {
	src := mustRead1537(t, "report_scan.go")
	if !strings.Contains(src, "defer func() {") {
		t.Fatal("scan goroutine must send via defer (#1537-C)")
	}
	if strings.Contains(src, "ch <- fileResult{idx: i, sr: sr}\n\t\t\t}\n\t\t})") {
		t.Fatal("bare mid-closure send left behind - double send would overflow the buffer")
	}
}

func mustRead1537(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Skipf("source layout changed: %v", err)
	}
	return string(b)
}

// ---- from zz_issue2191_test.go ----

func TestMaskedAdapterExtraRecursesNested(t *testing.T) {
	extra := map[string]interface{}{
		"private_key": "nsec1xyz",
		"display":     "ok",
		"stt": map[string]interface{}{
			"api_key": "sk-nested",
			"apiKey":  "sk-camel",
			"model":   "whisper",
		},
	}
	masked := maskedAdapterExtra(extra)

	if s, _ := masked["private_key"].(string); !strings.Contains(s, "*") || strings.Contains(s, "nsec1xyz") {
		t.Fatalf("top-level secret must mask: %v", masked["private_key"])
	}
	if masked["display"] != "ok" {
		t.Fatalf("benign top-level must pass: %v", masked["display"])
	}
	stt, ok := masked["stt"].(map[string]interface{})
	if !ok {
		t.Fatalf("nested must stay a map, got %T", masked["stt"])
	}
	for _, c := range []struct{ k, full string }{{"api_key", "sk-nested"}, {"apiKey", "sk-camel"}} {
		if s, _ := stt[c.k].(string); s == c.full {
			t.Fatalf("nested %s must mask, got full plaintext %v", c.k, stt[c.k])
		}
	}
	if stt["model"] != "whisper" {
		t.Fatalf("nested benign must pass: %v", stt["model"])
	}

	blob, _ := json.Marshal(masked)
	if strings.Contains(string(blob), "nsec1xyz") || strings.Contains(string(blob), "sk-nested****FULL") || strings.Contains(string(blob), "sk-camel****FULL") {
		t.Fatalf("masked JSON still carries secrets: %s", blob)
	}
}

// ---- from zz_issue2221_test.go ----

func TestIssue2221OverviewNoDoubleCount(t *testing.T) {
	b, err := os.ReadFile("report_html.go")
	if err != nil {
		t.Skipf("layout changed: %v", err)
	}
	src := string(b)
	if strings.Contains(src, "tIn += t.input; tOut += t.output; tCache += t.cache;\n      if (t.ttftMs") {
		t.Fatal("forEach must not re-sum the aggregates (2x Overview cards)")
	}

	if !strings.Contains(src, "for (const t of turns) { tIn+=t.input; tOut+=t.output; tCache+=t.cache;") {
		t.Fatal("the aggregate for-loop must remain")
	}
}

// ---- from zz_issue2245_test.go ----

func TestIssue2245LockErrorBranchClearsResumeID(t *testing.T) {
	data, err := os.ReadFile("root.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	for _, msg := range []string{
		"session lock check for %s failed",
		"is locked by another instance",
	} {
		idx := strings.Index(src, msg)
		if idx < 0 {
			t.Fatalf("branch message %q not found - root.go changed shape", msg)
		}

		window := src[idx : idx+400]
		if !strings.Contains(window, `resumeID = ""`) {
			t.Fatalf("branch %q does not clear resumeID within its body (double-writer regression)", msg)
		}
	}
}

// ---- from zz_issue2417_test.go ----

func sliceFunc(t *testing.T, src, startMarker, endMarker string) string {
	t.Helper()
	i := strings.Index(src, startMarker)
	if i < 0 {
		t.Fatalf("marker %q not found", startMarker)
	}
	rest := src[i:]
	j := strings.Index(rest[len(startMarker):], endMarker)
	if j < 0 {
		t.Fatalf("end marker %q not found after %q", endMarker, startMarker)
	}
	return rest[:len(startMarker)+j]
}

func TestIssue2417AddEntryValidatesPlatform(t *testing.T) {
	b, err := os.ReadFile("im_cmd.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	block := sliceFunc(t, src, "--platform is required", "loadIMConfig")
	if !strings.Contains(block, "imValidatePlatform") {
		t.Fatal("#2417: `im config add` must validate/canonicalize the platform before persisting")
	}
}

func TestIssue2417SetPlatformValidates(t *testing.T) {
	b, err := os.ReadFile("im_cmd.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	block := sliceFunc(t, src, `case "platform":`, "PatchIMAdapter")
	if !strings.Contains(block, "imValidatePlatform") {
		t.Fatal("#2417: `im config set <name> platform` must validate/canonicalize the value before persisting")
	}
	if !strings.Contains(block, "adapter.Platform = value") {
		t.Fatal("#2417: set-platform must still persist the (canonicalized) value")
	}
}

func TestIssue2417WizardRawInputValidates(t *testing.T) {
	b, err := os.ReadFile("im_cmd.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	block := sliceFunc(t, src, "platformMap[platformChoice]", "Step 3")
	if !strings.Contains(block, "imValidatePlatform") {
		t.Fatal("#2417: wizard raw-input branch must validate the platform instead of passing typos through")
	}

	if strings.Contains(block, "allow raw input") {
		t.Fatal("#2417: wizard must not blindly `plt = platformChoice // allow raw input`")
	}
}

func TestIssue2417CanonicalizerSemantics(t *testing.T) {

	cases := map[string]string{
		"qq":       "qq",
		"Telegram": "telegram",
		"TELEGARM": "",
		"telegarm": "",
		"slack":    "slack",
		"SlAcK":    "slack",
		"nope":     "",
	}
	for in, want := range cases {
		got, err := imValidatePlatform(in)
		if want == "" {
			if err == nil {
				t.Errorf("imValidatePlatform(%q) = %q, want rejection", in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("imValidatePlatform(%q) unexpected error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("imValidatePlatform(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- from zz_issue2739_test.go ----

func TestIssue2739_DaemonizedFlagParsesWithRestartFlags(t *testing.T) {

	root := NewRootCmd()

	var daemonCmd *cobra.Command
	for _, c := range root.Commands() {
		if c.Name() == "daemon" {
			daemonCmd = c
			break
		}
	}
	if daemonCmd == nil {
		t.Fatalf("daemon subcommand not found")
	}
	if err := daemonCmd.ParseFlags([]string{
		"--follow", "--__daemonized", "--bypass",
	}); err != nil {
		t.Fatalf("exec-restart flag combo must parse: %v", err)
	}
	f := daemonCmd.Flags()
	if v, _ := f.GetBool("__daemonized"); !v {
		t.Fatalf("__daemonized must be settable via combined restart argv")
	}
}

// ---- from zz_issue2781_test.go ----

func TestIssue2781OIDCPlaceholderCheckParity(t *testing.T) {
	data, err := os.ReadFile("root.go")
	if err != nil {
		t.Fatalf("read root.go: %v", err)
	}
	src := string(data)

	n := strings.Count(src, "AUTH0_TENANT") + strings.Count(src, "AZURE_TENANT")

	if n < 4 {
		t.Fatalf("root.go mentions preset placeholders %d times - want >= 4 (oauth2 + oidc blocks both carrying the #1503 fail-fast; pre-fix only the oauth2 block had it, #2781)", n)
	}

	oidcIdx := strings.Index(src, `fmt.Errorf("a2a oidc: no issuer available`)
	if oidcIdx < 0 {
		t.Fatal("oidc issuer empty-check not found in root.go")
	}
	window := src[oidcIdx : oidcIdx+900]
	if !strings.Contains(window, "AUTH0_TENANT") {
		t.Fatal("oidc block lacks the preset-placeholder fail-fast check after its issuer empty-check (#2781) - placeholder issuers start the server and every request 401s silently")
	}
}

// ---- from zz_issue2868_test.go ----

func TestIssue2868NoShadowAndLockedReassign(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "daemon.go", nil, 0)
	if err != nil {
		t.Fatalf("parse daemon.go: %v", err)
	}

	foundHook := false
	foundReassign := false
	ast.Inspect(f, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncLit)
		if !ok {
			return true
		}

		paramNames := 0
		if fn.Type.Params != nil {
			for _, p := range fn.Type.Params.List {
				paramNames += len(p.Names)
			}
		}
		if paramNames != 3 {
			return true
		}
		callsActivate := false
		ast.Inspect(fn.Body, func(inner ast.Node) bool {
			if call, ok := inner.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ActivateCurrentSelection" {
					callsActivate = true
				}
			}
			return true
		})
		if !callsActivate {
			return true
		}
		foundHook = true

		for _, st := range fn.Body.List {
			if assign, ok := st.(*ast.AssignStmt); ok && assign.Tok == token.DEFINE {
				for _, lhs := range assign.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name == "resolved" {
						t.Errorf("#2868 hook still declares shadowed `resolved` at %s", fset.Position(id.Pos()))
					}
				}
			}
		}

		ast.Inspect(fn.Body, func(inner ast.Node) bool {
			if assign, ok := inner.(*ast.AssignStmt); ok && assign.Tok == token.ASSIGN && len(assign.Lhs) == 1 {
				if id, ok := assign.Lhs[0].(*ast.Ident); ok && id.Name == "resolved" {
					foundReassign = true
				}
			}
			return true
		})
		return true
	})
	if !foundHook {
		t.Fatal("provider-switch hook closure not found - probe stale")
	}
	if !foundReassign {
		t.Error("#2868 hook never reassigns the outer `resolved` - tunnel paths stay stale")
	}
}

func TestIssue2868TunnelSnapshotsUseCurrentResolved(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "daemon.go", nil, 0)
	if err != nil {
		t.Fatalf("parse daemon.go: %v", err)
	}
	snapshotClosures := 0
	ast.Inspect(f, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncLit)
		if !ok {
			return true
		}
		usesDaemonSnapshot := false
		usesCurrentResolved := false
		usesBareResolved := false
		ast.Inspect(fn, func(inner ast.Node) bool {
			call, ok := inner.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.Ident); ok && sel.Name == "daemonSnapshot" {
				usesDaemonSnapshot = true
				for _, arg := range call.Args {
					switch a := arg.(type) {
					case *ast.Ident:
						if a.Name == "resolved" {
							usesBareResolved = true
						}
					case *ast.CallExpr:
						if id, ok := a.Fun.(*ast.Ident); ok && id.Name == "currentResolved" {
							usesCurrentResolved = true
						}
					}
				}
			}
			return true
		})
		if usesDaemonSnapshot {
			snapshotClosures++
			if usesBareResolved {
				t.Errorf("#2868 snapshot closure at %s still captures the raw outer `resolved`", fset.Position(fn.Pos()))
			}
			if !usesCurrentResolved {
				t.Errorf("#2868 snapshot closure at %s does not read via currentResolved()", fset.Position(fn.Pos()))
			}
		}
		return true
	})
	if snapshotClosures < 2 {
		t.Errorf("#2868 expected both tunnel snapshot closures, found %d", snapshotClosures)
	}
}

// ---- from zz_issue3457_test.go ----

func TestIssue3457_SanitizeHandsBackConfigValue(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		args []string
		cfg  string
	}{
		{
			name: "tail space form",
			in:   []string{"srv", "stdio", "--config", "/alt.yaml", "--", "npx", "-y", "x"},
			args: []string{"srv", "stdio", "--", "npx", "-y", "x"},
			cfg:  "/alt.yaml",
		},
		{
			name: "equals form",
			in:   []string{"--config=/b.yaml", "srv", "http", "https://x.example"},
			args: []string{"srv", "http", "https://x.example"},
			cfg:  "/b.yaml",
		},
		{
			name: "leading form (root-level position)",
			in:   []string{"--config", "/c.yaml", "srv", "stdio", "--", "run"},
			args: []string{"srv", "stdio", "--", "run"},
			cfg:  "/c.yaml",
		},
		{
			name: "no flag untouched",
			in:   []string{"srv", "stdio", "--", "npx", "-y", "x"},
			args: []string{"srv", "stdio", "--", "npx", "-y", "x"},
			cfg:  "",
		},
		{
			name: "bare --config without value",
			in:   []string{"srv", "--config"},
			args: []string{"srv"},
			cfg:  "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, cfg := sanitizeMCPInstallArgs(tc.in)
			if cfg != tc.cfg {
				t.Fatalf("config value = %q, want %q", cfg, tc.cfg)
			}
			if !reflect.DeepEqual(args, tc.args) {
				t.Fatalf("args = %v, want %v", args, tc.args)
			}
		})
	}
}

// ---- from zz_issue3994_test.go ----

func Test3994ProviderSwitchHookReadsLocalSnapshot(t *testing.T) {
	src, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatalf("read daemon.go: %v", err)
	}
	text := string(src)

	start := strings.Index(text, "SetProviderSwitchHook(func(")
	if start < 0 {
		t.Fatal("provider-switch hook not found in daemon.go")
	}

	endRel := strings.Index(text[start:], "\n\t})")
	if endRel < 0 {
		t.Fatal("hook body end marker not found")
	}
	body := text[start : start+endRel]

	for i, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(line, "resolved.") && !strings.HasPrefix(trimmed, "//") {
			t.Fatalf("hook reads the outer `resolved` without the lock (line %d: %q) - a concurrent switch races it again (#3994 regression); use the local r snapshot", i, trimmed)
		}
	}
	if !strings.Contains(body, "resolved = r") {
		t.Fatal("locked write-back assignment missing - #2868 regression")
	}
	if !strings.Contains(body, "#3994") {
		t.Fatal("#3994 rationale comment missing at the hook")
	}
}

// ---- from zz_issue4148_test.go ----

func TestRuntimeBypassActive(t *testing.T) {
	cp := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	if runtimeBypassActive(cp, permission.SupervisedMode) {
		t.Fatalf("supervised policy must not report bypass")
	}

	cp.SetMode(permission.BypassMode)
	if !runtimeBypassActive(cp, permission.SupervisedMode) {
		t.Fatalf("live ConfigPolicy bypass must win over stale start-time mode copy")
	}

	if runtimeBypassActive(nil, permission.BypassMode) != true {
		t.Fatalf("fallback must use the provided mode copy")
	}
	if runtimeBypassActive(nil, permission.AutoMode) {
		t.Fatalf("fallback must not report bypass for auto mode")
	}
}

// ---- from zz_issue4393_test.go ----

func captureStderrInt(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	v := fn()
	w.Close()
	os.Stderr = old
	b, _ := io.ReadAll(r)
	return v, string(b)
}

func TestIssue4393AdhocIntWarnsOnInvalidEnv(t *testing.T) {
	cases := []struct {
		name        string
		flagVal     int
		env         string
		wantValue   int
		wantWarning bool
		wantText    string
	}{
		{
			name:        "unparseable value warns",
			env:         "64k",
			wantValue:   0,
			wantWarning: true,
			wantText:    `GGCODE_LLM_CONTEXT_WINDOW="64k"`,
		},
		{
			name:        "zero warns",
			env:         "0",
			wantValue:   0,
			wantWarning: true,
			wantText:    "must be a positive integer",
		},
		{
			name:        "negative warns",
			env:         "-5",
			wantValue:   0,
			wantWarning: true,
			wantText:    "must be a positive integer",
		},
		{
			name:      "valid value returns silently",
			env:       "65536",
			wantValue: 65536,
		},
		{
			name:      "unset env stays silent",
			env:       "",
			wantValue: 0,
		},
		{
			name:      "whitespace-only env stays silent",
			env:       "   ",
			wantValue: 0,
		},
		{
			name:      "flag wins over invalid env, no env read, no warning",
			flagVal:   4096,
			env:       "64k",
			wantValue: 4096,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env == "" {
				os.Unsetenv(adhocEnvContextWindow)
			} else {
				t.Setenv(adhocEnvContextWindow, tc.env)
			}
			got, stderr := captureStderrInt(t, func() int {
				return adhocInt(tc.flagVal, adhocEnvContextWindow)
			})
			if got != tc.wantValue {
				t.Fatalf("adhocInt(%d, %q) = %d, want %d", tc.flagVal, tc.env, got, tc.wantValue)
			}
			if tc.wantWarning {
				if !strings.Contains(stderr, "WARNING: ignoring invalid") {
					t.Fatalf("missing WARNING on stderr, got: %q", stderr)
				}
				if !strings.Contains(stderr, tc.wantText) {
					t.Fatalf("warning missing %q, got: %q", tc.wantText, stderr)
				}
			} else if strings.Contains(stderr, "WARNING") {
				t.Fatalf("unexpected warning on stderr: %q", stderr)
			}
		})
	}
}

// ---- from zz_issue4570_test.go ----

func TestIssue4570_ReplBuilderDetectsGitLazily(t *testing.T) {
	src, err := os.ReadFile("root.go")
	if err != nil {

		t.Fatalf("#4570 pin test cannot read root.go: %v", err)
	}
	s := string(src)

	if strings.Contains(s, "func() string { return gitStatus }") {
		t.Fatal("#4570: a builder still returns the startup gitStatus snapshot - repl sub-agents would carry stale branch/dirty state")
	}

	n := strings.Count(s, "func() string { return detectGitStatus(")
	if n < 2 {
		t.Fatalf("#4570: expected lazy detectGitStatus in both the skillTool and repl builders, found %d", n)
	}

	if strings.Contains(s, "gitStatus := detectGitStatus(") {
		t.Fatal("#4570: unused startup snapshot declaration remains")
	}
}

// ---- from zz_issue537_pipe_test.go ----

func withStdinPipe(t *testing.T, r *os.File, f func()) {
	t.Helper()
	orig := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = orig }()
	f()
}

func TestReadStdinEmptyPipeReturnsNil(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	w.Close()

	withStdinPipe(t, r, func() {
		data, err := readStdin()
		if err != nil {
			t.Fatalf("readStdin: %v", err)
		}
		if data != nil {
			t.Fatalf("readStdin on empty pipe = %#v, want nil", data)
		}
	})
	r.Close()
}

func TestBuildPipePromptEmptyStdinNoPrefix(t *testing.T) {
	prompt, blocks, err := buildPipePrompt("hi", nil)
	if err != nil {
		t.Fatalf("buildPipePrompt: %v", err)
	}
	if blocks != nil {
		t.Fatalf("expected nil blocks, got %v", blocks)
	}
	if prompt != "hi" {
		t.Fatalf("prompt = %q, want %q", prompt, "hi")
	}
}

func TestReadStdinStalledPipeTimesOut(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	origTimeout := stdinIdleTimeout
	stdinIdleTimeout = 100 * time.Millisecond
	defer func() { stdinIdleTimeout = origTimeout }()

	withStdinPipe(t, r, func() {
		done := make(chan struct{})
		var data []byte
		var readErr error
		go func() {
			data, readErr = readStdin()
			close(done)
		}()

		select {
		case <-done:
			if readErr != nil {
				t.Fatalf("readStdin returned error: %v", readErr)
			}
			if data != nil {
				t.Fatalf("stalled pipe data = %#v, want nil", data)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("readStdin blocked forever on a stalled pipe (no idle timeout)")
		}
	})
}

func TestReadStdinSlowButFlowingPipeCompletes(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}

	origTimeout := stdinIdleTimeout
	stdinIdleTimeout = 500 * time.Millisecond
	defer func() { stdinIdleTimeout = origTimeout }()

	go func() {
		for i := 0; i < 4; i++ {
			w.WriteString("chunk\n")
			time.Sleep(100 * time.Millisecond)
		}
		w.Close()
	}()

	withStdinPipe(t, r, func() {
		done := make(chan struct{})
		var data []byte
		var readErr error
		go func() {
			data, readErr = readStdin()
			close(done)
		}()

		select {
		case <-done:
			if readErr != nil {
				t.Fatalf("readStdin: %v", readErr)
			}
			if len(data) != 24 {
				t.Fatalf("data = %d bytes, want 24", len(data))
			}
		case <-time.After(3 * time.Second):
			t.Fatal("readStdin did not complete for a flowing pipe")
		}
	})
	r.Close()
}

func TestReadStdinRegularFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stdin-*.txt")
	if err != nil {
		t.Fatalf("temp file: %v", err)
	}
	if _, err := f.WriteString("file contents here"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek: %v", err)
	}
	defer f.Close()

	withStdinPipe(t, f, func() {
		data, err := readStdin()
		if err != nil {
			t.Fatalf("readStdin: %v", err)
		}
		if string(data) != "file contents here" {
			t.Fatalf("data = %q", string(data))
		}
	})
}

func TestReadStdinCharDeviceSkipped(t *testing.T) {
	if info, err := os.Stdin.Stat(); err == nil && (info.Mode()&os.ModeCharDevice) != 0 {
		data, err := readStdin()
		if err != nil {
			t.Fatalf("readStdin on char device: %v", err)
		}
		if data != nil {
			t.Fatalf("char device data = %#v, want nil", data)
		}
	}
}

// ---- from zz_issue722_test.go ----

func TestReadStdinEnforcesLimit(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()

	const limit = int64(64)
	origLimit := stdinMaxBytes
	stdinMaxBytes = limit
	defer func() { stdinMaxBytes = origLimit }()

	if _, err := w.WriteString(strings.Repeat("a", 512)); err != nil {
		t.Fatalf("write: %v", err)
	}
	w.Close()

	withStdinPipe(t, r, func() {
		data, err := readStdin()
		if err == nil {
			t.Fatalf("readStdin accepted oversized input (%d bytes)", len(data))
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("%d", limit)) {
			t.Fatalf("error %q does not mention the %d byte limit", err.Error(), limit)
		}
		if !strings.Contains(err.Error(), "exceeded") {
			t.Fatalf("error %q does not read as an over-limit error", err.Error())
		}
	})
}

func TestReadStdinWithinLimitUnaffected(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	if _, err := w.WriteString("hello pipe"); err != nil {
		t.Fatalf("write: %v", err)
	}
	w.Close()

	withStdinPipe(t, r, func() {
		data, err := readStdin()
		if err != nil {
			t.Fatalf("readStdin: %v", err)
		}
		if string(data) != "hello pipe" {
			t.Fatalf("data = %q, want %q", string(data), "hello pipe")
		}
	})
	r.Close()
}

func TestBuildPipePromptRejectsBinaryText(t *testing.T) {
	binary := []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0xfd, 0x80}
	_, _, err := buildPipePrompt("hi", binary)
	if err == nil {
		t.Fatal("buildPipePrompt accepted invalid UTF-8 stdin")
	}
	if !strings.Contains(err.Error(), "UTF-8") && !strings.Contains(err.Error(), "binary") {
		t.Fatalf("error %q does not explain the binary/UTF-8 problem", err.Error())
	}
}

func TestBuildPipePromptSmallTextUnaffected(t *testing.T) {
	prompt, blocks, err := buildPipePrompt("hi", []byte("some context"))
	if err != nil {
		t.Fatalf("buildPipePrompt: %v", err)
	}
	if blocks != nil {
		t.Fatalf("expected nil blocks, got %v", blocks)
	}
	if prompt != "some context\n\nhi" {
		t.Fatalf("prompt = %q", prompt)
	}
}

func TestBuildPipePromptImageStdinBypassesUTF8Check(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	prompt, blocks, err := buildPipePrompt("describe", b.Bytes())
	if err != nil {
		t.Fatalf("buildPipePrompt: %v", err)
	}
	if blocks == nil {
		t.Fatalf("expected image blocks; prompt=%q", prompt)
	}
}

// ---- from zz_issue745_mask_test.go ----

func TestMaskSecretMultibyte(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"3 CJK runes (9 bytes, previously panicked)", "中中中", "****"},
		{"4 CJK runes (12 bytes, previously unmasked)", "密码令牌", "****"},
		{"7 CJK runes (21 bytes, fully masked under rune guard)", "密码测试一二三", "****"},
		{"ASCII short", "abcd", "****"},
		{"ASCII exactly 8", "abcdefgh", "****"},
		{"ASCII 12", "abcdefghijkl", "abcd********"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := maskSecret(tc.input); got != tc.want {
				t.Errorf("maskSecret(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// ---- from zz_issue746_probe_test.go ----

func TestPerCallTimeoutFreshBudgetAndCancelsPrior(t *testing.T) {
	prior, priorCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer priorCancel()

	gotCtx, gotCancel := perCallTimeout(prior, priorCancel, 20)
	defer gotCancel()

	if err := prior.Err(); err != context.Canceled {
		t.Errorf("prior context must be cancelled, got %v", err)
	}
	dl, ok := gotCtx.Deadline()
	if !ok {
		t.Fatal("new context must carry a deadline")
	}

	if remain := time.Until(dl); remain < 19*time.Second {
		t.Errorf("new context budget = %v, want ~20s (full per-call budget)", remain)
	}
	if err := gotCtx.Err(); err != nil {
		t.Errorf("new context must be live, got %v", err)
	}
}

// ---- from zz_windows_plain_test.go ----

// Windows terminals (cmd/PowerShell/Windows Terminal) do not set TERM by
// default; an empty TERM there must NOT select the plain frontend
// (regression reported 2026-11-04, introduced by #4964's detection).
func TestTermLooksDumbWindowsEmptyTerm(t *testing.T) {
	if termLooksDumb("", true) {
		t.Fatal("windows: empty TERM must not be treated as dumb")
	}
	if termLooksDumb("xterm-256color", true) {
		t.Fatal("windows: real TERM value must not be treated as dumb")
	}
	if !termLooksDumb("dumb", true) {
		t.Fatal("windows: explicit TERM=dumb must select plain")
	}
	if !termLooksDumb("DUMB", true) {
		t.Fatal("windows: TERM=dumb is case-insensitive")
	}
}

// Unix behavior unchanged: empty TERM still means dumb/non-standard env.
func TestTermLooksDumbUnix(t *testing.T) {
	if !termLooksDumb("", false) {
		t.Fatal("unix: empty TERM must be treated as dumb")
	}
	if !termLooksDumb("dumb", false) {
		t.Fatal("unix: TERM=dumb must select plain")
	}
	if termLooksDumb("xterm", false) {
		t.Fatal("unix: real TERM must not be treated as dumb")
	}
}

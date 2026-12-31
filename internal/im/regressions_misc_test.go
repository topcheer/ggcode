// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/util"
	"maunium.net/go/mautrix"
)

// ---- from issue_967_test.go ----

type okBridge967 struct{}

type countingSink967 struct {
	mu     sync.Mutex
	closed int
}

// ---- from tool_format_issue971_test.go ----

func TestFormatSpecialIMToolResult_LSPToolsHidden(t *testing.T) {
	lspTools := []string{
		"lsp_definition", "lsp_references", "lsp_document_highlights",
		"lsp_hover", "lsp_symbols", "lsp_workspace_symbols",
		"lsp_diagnostics", "lsp_code_actions", "lsp_rename",
		"lsp_implementation", "lsp_incoming_calls", "lsp_outgoing_calls",
		"lsp_prepare_call_hierarchy",
	}
	for _, name := range lspTools {
		tr := &ToolResultInfo{
			ToolName: name,
			Result:   `{"line": 10, "character": 4}`,
			Lang:     "en",
		}
		handled, msg := formatSpecialIMToolResult(tr)
		if !handled {
			t.Fatalf("%s: expected handled=true", name)
		}
		if msg != "" {
			t.Fatalf("%s: expected empty hidden message, got %q", name, msg)
		}
		if strings.Contains(msg, "🔧") || strings.Contains(msg, "Lsp") {
			t.Fatalf("%s: result leaked MCP formatting: %q", name, msg)
		}
	}
}

func TestIMLabel_Issue971MissingKeys(t *testing.T) {
	cases := []struct {
		key string
		en  string
		zh  string
	}{
		{"matches", "matches", "处匹配"},
		{"command_failed", "Command failed", "命令失败"},
		{"git_stash_list", "Git stash list", "储藏列表"},
	}
	for _, tc := range cases {
		if got := imLabel(ToolLangEn, tc.key); got != tc.en {
			t.Errorf("imLabel(en, %q) = %q, want %q", tc.key, got, tc.en)
		}
		if got := imLabel(ToolLangZhCN, tc.key); got != tc.zh {
			t.Errorf("imLabel(zh-CN, %q) = %q, want %q", tc.key, got, tc.zh)
		}
	}
}

func TestImFenceLen(t *testing.T) {
	cases := []struct {
		content string
		want    int
	}{
		{"plain text", 3},
		{"has `single` backtick", 3},
		{"has ``` triple fence", 4},
		{"has ```` quad run", 5},
		{"trailing ``", 3},
	}
	for _, tc := range cases {
		if got := imFenceLen(tc.content); got != tc.want {
			t.Errorf("imFenceLen(%q) = %d, want %d", tc.content, got, tc.want)
		}
	}
}

func TestImCodeBlock_FenceSafe(t *testing.T) {
	content := "func main() {\n\tfmt.Println(```go nested```)\n}"
	block := imCodeBlock(content)

	if !strings.HasPrefix(block, "````\n") || !strings.HasSuffix(block, "\n````") {
		t.Fatalf("imCodeBlock did not use extended fence: %q", block)
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(block, "````\n"), "\n````")
	if inner != content {
		t.Fatalf("imCodeBlock altered content: %q", inner)
	}

	simple := imCodeBlock("echo hello")
	if !strings.HasPrefix(simple, "```\n") || !strings.HasSuffix(simple, "\n```") {
		t.Fatalf("imCodeBlock should use 3-tick fence for plain content: %q", simple)
	}
}

func TestFormatSpecialIMToolResult_GrepMatchesLabel(t *testing.T) {
	tr := &ToolResultInfo{
		ToolName: "grep",
		Args:     `{"pattern":"foo","path":"/tmp"}`,
		Result:   "file1.go:1:foo",
		Lang:     "en",
	}
	msg := formatToolResultText(tr)
	if !strings.Contains(msg, "matches") {
		t.Fatalf("expected 'matches' label in grep result, got %q", msg)
	}
	if strings.Contains(msg, "\"matches\"") && strings.Contains(msg, "imLabel") {
		t.Fatalf("raw key leaked: %q", msg)
	}
}

// ---- from zz_issue1560_test.go ----

func TestIssue1560GitDiffErrorNotStderrBody(t *testing.T) {
	b := &DaemonBridge{workingDir: t.TempDir()}
	out, err := b.GitDiff([]string{"HEAD~999"})
	if err == nil {
		t.Fatalf("expected error, got output %q", out)
	}
	if strings.Contains(out, "usage:") {
		t.Fatal("stderr/usage must not be returned as the diff body")
	}
}

func TestIssue1560GitDiffCleanTree(t *testing.T) {
	dir := t.TempDir()
	if err := exec.Command("git", "-C", dir, "init", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	b := &DaemonBridge{workingDir: dir}
	out, err := b.GitDiff(nil)
	if err != nil {
		t.Fatalf("clean tree must not error: %v", err)
	}
	if !strings.Contains(out, "No changes.") {
		t.Fatalf("clean tree message, got %q", out)
	}
}

// ---- from zz_issue2126_test.go ----

func TestOpenPersistentCryptoStoreOpens(t *testing.T) {

	t.Setenv("HOME", t.TempDir())

	a := &matrixAdapter{
		name:       "e2ee-test",
		homeserver: "https://example.org",
		userID:     "@alice:example.org",
		client:     &mautrix.Client{},
	}
	store, err := a.openPersistentCryptoStore()
	if err != nil {
		t.Fatalf("persistent crypto store must open (was: driver-name mismatch -> MemoryStore fallback): %v", err)
	}
	if store == nil {
		t.Fatal("nil store without error")
	}

	a.mu.RLock()
	closer := a.cryptoDBCloser
	a.mu.RUnlock()
	if closer == nil {
		t.Fatal("crypto db handle must be registered for close on runOnce re-entry")
	}

	if _, err := a.openPersistentCryptoStore(); err != nil {
		t.Fatalf("re-open failed: %v", err)
	}

	a.mu.RLock()
	closer = a.cryptoDBCloser
	a.mu.RUnlock()
	if closer != nil {
		_ = closer.Close()
	}
}

func TestCryptoStoreDSNShape(t *testing.T) {
	a := &matrixAdapter{name: "dsn", userID: "@u:e.org"}
	dir := filepath.Join(t.TempDir(), "matrix-crypto")

	p := newCryptoDBForAdapter(dir, a.name, a.userID)
	if !filepath.IsAbs(p) || filepath.Ext(p) != ".db" {
		t.Fatalf("unexpected crypto db path shape: %q", p)
	}
}

// ---- from zz_issue2205_test.go ----

func TestIssue2205DaemonShellPassthroughGated(t *testing.T) {
	em := &captureEmitter{}
	b := &DaemonBridge{emitTextOverride: em.EmitText}

	if err := b.SubmitInboundMessage(context.Background(), InboundMessage{Text: "$ printf leak-2205"}); err != nil {
		t.Fatalf("SubmitInboundMessage: %v", err)
	}

	found := false
	for i := 0; i < 50 && !found; i++ {
		em.mu.Lock()
		texts := append([]string(nil), em.texts...)
		em.mu.Unlock()
		for _, tx := range texts {
			if strings.Contains(tx, "remote_dangerous_commands") {
				found = true
			}
			if strings.Contains(tx, "leak-2205") {
				t.Fatalf("gate closed: shell command executed anyway")
			}
		}
		sleepMs(20)
	}
	if !found {
		t.Fatal("gate closed: expected the opt-in refusal notice")
	}
}

func TestIssue2205DaemonShellPassthroughAllowedWithOptIn(t *testing.T) {
	em := &captureEmitter{}
	allow := true
	b := &DaemonBridge{emitTextOverride: em.EmitText, remoteDangerousOverride: &allow}

	if err := b.SubmitInboundMessage(context.Background(), InboundMessage{Text: "$ printf ok-2205"}); err != nil {
		t.Fatalf("SubmitInboundMessage: %v", err)
	}
	for i := 0; i < 150; i++ {
		em.mu.Lock()
		texts := append([]string(nil), em.texts...)
		em.mu.Unlock()
		for _, tx := range texts {
			if strings.Contains(tx, "ok-2205") {
				return
			}
			if strings.Contains(tx, "remote_dangerous_commands") {
				t.Fatal("gate open: refusal sent anyway")
			}
		}
		sleepMs(20)
	}
	t.Fatal("opt-in open: shell command never produced a result push")
}

func TestIssue2205RemoteDangerousAllowedSemantics(t *testing.T) {
	allow := true
	if !(&DaemonBridge{remoteDangerousOverride: &allow}).remoteDangerousAllowed() {
		t.Fatal("override true must allow")
	}
	deny := false
	if (&DaemonBridge{remoteDangerousOverride: &deny}).remoteDangerousAllowed() {
		t.Fatal("override false must deny")
	}

	if (&DaemonBridge{}).remoteDangerousAllowed() {
		t.Fatal("nil config must fail closed")
	}

	err := (&DaemonBridge{}).SwitchMode("not-a-mode")
	if err == nil || !strings.Contains(err.Error(), "unknown permission mode") {
		t.Fatalf("garbage mode name must error with validation message, got %v", err)
	}
}

func TestIssue2185DaemonSwitchModeEscalationGate(t *testing.T) {

	err := (&DaemonBridge{}).SwitchMode("bypass")
	if err == nil || !strings.Contains(err.Error(), "remote_dangerous_commands") {
		t.Fatalf("escalation without opt-in must hit the gate, got %v", err)
	}

	allow := true
	err = (&DaemonBridge{remoteDangerousOverride: &allow}).SwitchMode("bypass")
	if err == nil || !strings.Contains(err.Error(), "no agent attached") {
		t.Fatalf("opt-in must open the gate and reach the agent lookup, got %v", err)
	}

	err = (&DaemonBridge{}).SwitchMode("auto")
	if err == nil || !strings.Contains(err.Error(), "no agent attached") {
		t.Fatalf("non-escalation switch must not be gated, got %v", err)
	}
}

// ---- from zz_issue2399_test.go ----

func TestIssue2399IMSlashPicksProbeByURL(t *testing.T) {
	b, err := os.ReadFile("slash_agent.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "imUsageService().Resolve(baseURL)") {
		t.Fatal("IM /usage must Resolve the probe from the endpoint URL")
	}
	if strings.Contains(src, "Get(ctx, cfg.Vendor,") {
		t.Fatal("IM /usage must never Get by config vendor name")
	}
	if !strings.Contains(src, "15*time.Second") {
		t.Fatal("#2400: outer budget must be 15s (TUI baseline)")
	}
}

// ---- from zz_issue2973_test.go ----

func TestIssue2973ReplaySinceWindow(t *testing.T) {
	b := newSSEBroker(8)
	for i := 0; i < 5; i++ {
		b.push("tick", []byte(fmt.Sprintf(`{"n":%d}`, i)))
	}
	got := b.replaySince(2)
	if len(got) != 3 {
		t.Fatalf("#2973: want 3 replayed entries, got %d", len(got))
	}
	for i, e := range got {
		if e.seq != int64(3+i) {
			t.Fatalf("#2973: replay order broken, pos %d seq %d", i, e.seq)
		}
	}
	if r := b.replaySince(5); len(r) != 0 {
		t.Fatalf("#2973: since=head must replay nothing, got %d", len(r))
	}
}

func TestIssue2973ReplayRingWraparound(t *testing.T) {

	b := &sseBroker{
		buffer:  make([]sseEntry, 8),
		bufSize: 8,
		subs:    make(map[chan sseEntry]struct{}),
	}
	for i := 0; i < 13; i++ {
		b.push("tick", []byte(fmt.Sprintf(`{"n":%d}`, i)))
	}
	got := b.replaySince(0)
	if len(got) != 8 {
		t.Fatalf("#2973: wrapped window must hold 8, got %d", len(got))
	}
	for i, e := range got {
		if e.seq != int64(6+i) {
			t.Fatalf("#2973: wraparound order broken, pos %d seq %d", i, e.seq)
		}
	}
}

func TestIssue2973LastEventIDReplayedOnConnect(t *testing.T) {
	s := newHTTPServer(&dummyAdapter{})
	srv := httptest.NewServer(http.HandlerFunc(s.handleEvents))
	defer srv.Close()

	s.sseBroker.push("already_seen", []byte(`{"old":true}`))
	s.sseBroker.push("tool_result", []byte(`{"t":2}`))

	client := util.NewInsecureAwareClient(5 * time.Second)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/events", nil)
	req.Header.Set("Last-Event-ID", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req = req.WithContext(ctx)

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("#2973: GET /events: %v", err)
	}
	defer resp.Body.Close()

	sawHello, sawReplay := false, false
	sc := bufio.NewScanner(resp.Body)
	sc.Split(bufio.ScanLines)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: hello") {
			sawHello = true
		}

		if strings.Contains(line, `"old":true`) {
			t.Fatalf("#2973: pre-since event must not be replayed")
		}
		if strings.Contains(line, `"t":2`) {
			sawReplay = true
			cancel()
			break
		}
	}
	if !sawHello {
		t.Fatalf("#2973: hello event missing")
	}
	if !sawReplay {
		t.Fatalf("#2973: Last-Event-ID=1 did not replay seq-2 round_done event")
	}
}

// ---- from zz_issue3091_test.go ----

func TestIssue3091_TurnIndexUsesSnapshots(t *testing.T) {
	if got := daemonSessionTurnIndex(nil); got != 0 {
		t.Fatalf("nil session: got %d, want 0", got)
	}
	ses := &session.Session{}
	if got := daemonSessionTurnIndex(ses); got != 0 {
		t.Fatalf("empty session: got %d, want 0", got)
	}

	ses.AddUsageHistoryEntry(session.UsageEntry{TurnIndex: 3})
	ses.AppendMetricEvent(metrics.MetricEvent{TurnIndex: 1})
	if got := daemonSessionTurnIndex(ses); got != 3 {
		t.Fatalf("usage-max: got %d, want 3", got)
	}

	ses.AppendMetricEvent(metrics.MetricEvent{TurnIndex: 7})
	if got := daemonSessionTurnIndex(ses); got != 7 {
		t.Fatalf("metric-max: got %d, want 7", got)
	}
}

// ---- from zz_issue3345_test.go ----

func TestIssue3345_TypingRecordsConsumedSlot(t *testing.T) {
	adapter, sent := newQQSendTestAdapter(t)
	adapter.chatTypes["user-9"] = "c2c"
	mgr := NewManager()
	stored := &ChannelBinding{
		Workspace:            "ws",
		Adapter:              "hermes",
		ChannelID:            "user-9",
		LastInboundMessageID: "msg-42",
		PassiveReplyCount:    1,
	}
	mgr.currentBindings["hermes"] = stored
	adapter.manager = mgr

	if err := adapter.TriggerTyping(context.Background(), *stored); err != nil {
		t.Fatalf("TriggerTyping failed: %v", err)
	}

	typed := false
	for _, r := range *sent {
		if r.Body["msg_type"] == nil {
			continue
		}
		if f, ok := r.Body["msg_type"].(float64); ok && int(f) == 6 {
			typed = true
			if s, _ := r.Body["msg_seq"].(float64); int(s) != 2 {
				t.Fatalf("typing must carry seq=2 (count+1), got %v", r.Body["msg_seq"])
			}
		}
	}
	if !typed {
		t.Fatal("no typing notify (msg_type=6) request captured")
	}

	if stored.PassiveReplyCount != 2 {
		t.Fatalf("typing must record its consumed slot: count=%d, want 2", stored.PassiveReplyCount)
	}

	if err := adapter.Send(context.Background(), *stored, OutboundEvent{Kind: OutboundEventText, Text: "reply"}); err != nil {
		t.Fatalf("regular send failed: %v", err)
	}
	for _, r := range *sent {
		f, ok := r.Body["msg_seq"].(float64)
		if !ok || r.Body["msg_type"] == nil {
			continue
		}
		if mt, _ := r.Body["msg_type"].(float64); int(mt) == 6 {
			continue
		}
		if int(f) == 2 {
			t.Fatalf("regular Send reused slot 2 burned by the typing notify (server would dedup it): %s", r.RawBody)
		}
	}
}

// ---- from zz_issue3565_test.go ----

func TestIssue3565_HealthyLadderRule(t *testing.T) {
	backoffs := []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, 60 * time.Second}

	reset := func(healthyFor time.Duration, attempt int) int {
		if healthyFor >= mattermostHealthySession {
			return 0
		}
		return attempt
	}
	if got := reset(2*time.Hour, 4); got != 0 {
		t.Fatalf("healthy session must reset ladder, got index %d", got)
	}
	if got := reset(60*time.Second, 4); got != 0 {
		t.Fatalf("threshold-long session must reset, got index %d", got)
	}
	if got := reset(30*time.Second, 4); got != 4 {
		t.Fatalf("short session must keep ladder index 4, got %d", got)
	}
	_ = backoffs
}

// ---- from zz_issue3572_test.go ----

func TestIssue3572_ExpandingFoldNoMisalignment(t *testing.T) {

	text := "İstanbul @alice harika"
	got := stripLocalPartMention(text, "alice")
	if got != "İstanbul  harika" {
		t.Fatalf("expanding-fold text mangled: got %q", got)
	}
}

func TestIssue3572_CaseInsensitiveAndBoundaryKept(t *testing.T) {
	if got := stripLocalPartMention("hey @Alice hi", "alice"); got != "hey  hi" {
		t.Fatalf("case-insensitive match regressed: %q", got)
	}

	if got := stripLocalPartMention("hey @alicebot hi", "alice"); got != "hey @alicebot hi" {
		t.Fatalf("boundary rule regressed: %q", got)
	}

	if got := stripLocalPartMention("hey @aliceé hi", "alice"); got != "hey é hi" {
		t.Fatalf("non-ASCII boundary should strip: %q", got)
	}
}

func TestIssue3572_MultibyteBeforeAndAfter(t *testing.T) {
	text := "中文 @bob 讯息 İmotion @bob end"
	got := stripLocalPartMention(text, "bob")
	if strings.Contains(got, "@bob") {
		t.Fatalf("mentions after multibyte runs not stripped: %q", got)
	}

	for _, want := range []string{"中文", "讯息", "İmotion", "end"} {
		if !strings.Contains(got, want) {
			t.Fatalf("multibyte content lost: %q missing %q", got, want)
		}
	}
}

// ---- from zz_issue3576_test.go ----

func issue3576Adapter(t *testing.T) (*pcAdapter, *MemoryPCSessionStore) {
	t.Helper()
	store := NewMemoryPCSessionStore()
	a, err := newPCAdapter("test", config.IMConfig{}, config.IMAdapterConfig{
		Extra: map[string]any{},
	}, nil, store)
	if err != nil {
		t.Fatalf("newPCAdapter: %v", err)
	}
	sess := newPCSession(PCInvite{SessionID: "s1", SessionKey: "k"}, "lbl", false, time.Now().Add(time.Hour))
	a.sessions.Store("s1", sess)
	a.saveSessionsToStore()
	if got, _ := store.LoadAll(); len(got) != 1 {
		t.Fatalf("seed store must hold 1 session, got %d", len(got))
	}
	return a, store
}

func TestIssue3576_RelayClosePersists(t *testing.T) {
	a, store := issue3576Adapter(t)
	a.handleSessionClosed("s1", "relay_closed")
	if _, ok := a.sessions.Load("s1"); ok {
		t.Fatal("memory session must be deleted")
	}
	got, err := store.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("ghost session survived restart store: %d entries", len(got))
	}
}

func TestIssue3576_AppCloseFramePersists(t *testing.T) {
	a, store := issue3576Adapter(t)
	a.handleSessionCloseFromApp("s1", pcPayload{"reason": "user_exit"})
	got, _ := store.LoadAll()
	if len(got) != 0 {
		t.Fatalf("app-side close must also persist, ghost survived: %d entries", len(got))
	}
}

// ---- from zz_issue4465_test.go ----

func TestMattermostSeenNotWrittenForFilteredMessages(t *testing.T) {
	a := &mattermostAdapter{
		botUserID:      "bot123",
		botUsername:    "testbot",
		requireMention: true,
		freeChannels:   []string{"free-ch"},
		seen:           make(map[string]time.Time),
		manager:        nil,
	}

	mkEvent := func(postID, channelType, channelID, message string) map[string]any {
		return map[string]any{
			"event": "posted",
			"data": map[string]any{
				"post":         `{"id":"` + postID + `","user_id":"user1","message":"` + message + `","channel_id":"` + channelID + `"}`,
				"channel_type": channelType,
				"sender_name":  "testuser",
			},
		}
	}

	a.handleWSEvent(nil, mkEvent("p-filtered", "O", "ch1", "hello"))
	if _, ok := a.seen["p-filtered"]; ok {
		t.Errorf("filtered (no-mention) message must not be marked seen, seen map = %v", a.seen)
	}

	a.handleWSEvent(nil, mkEvent("p-live", "D", "dm1", "hello"))
	if _, ok := a.seen["p-live"]; !ok {
		t.Errorf("message that passed all filters must be marked seen, seen map = %v", a.seen)
	}

	before := len(a.seen)
	a.handleWSEvent(nil, mkEvent("p-live", "D", "dm1", "hello"))
	if len(a.seen) != before {
		t.Errorf("replayed post changed seen size: before=%d after=%d", before, len(a.seen))
	}
}

// ---- from zz_issue4587_setbridge_test.go ----

type detachableFakeBridge struct {
	detached int
}

func (b *detachableFakeBridge) SubmitInboundMessage(ctx context.Context, msg InboundMessage) error {
	return nil
}

func (b *detachableFakeBridge) detach() { b.detached++ }

func TestIssue4587_SetBridgeDetachesOld(t *testing.T) {
	m := &Manager{}
	old := &detachableFakeBridge{}
	m.SetBridge(old)
	if old.detached != 0 {
		t.Fatalf("fresh bridge must not be detached, got %d", old.detached)
	}

	next := &detachableFakeBridge{}
	m.SetBridge(next)
	if old.detached != 1 {
		t.Fatalf("replaced bridge must be detached exactly once, got %d", old.detached)
	}
	if next.detached != 0 {
		t.Fatalf("newly installed bridge must not be detached, got %d", next.detached)
	}
}

type plainFakeBridge struct{}

func (b *plainFakeBridge) SubmitInboundMessage(ctx context.Context, msg InboundMessage) error {
	return nil
}

func TestIssue4587_SetBridgePlainBridgeSafe(t *testing.T) {
	m := &Manager{}
	m.SetBridge(&plainFakeBridge{})
	// A bridge without detach() must not trip the type assertion and must be installed.
	second := &plainFakeBridge{}
	m.SetBridge(second)
	if m.bridge != second {
		t.Fatalf("bridge = %T, want the second plain bridge installed", m.bridge)
	}
}

// ---- from zz_issue4645_4646_test.go ----

func TestIssue4645_DMLookupFailsOpen(t *testing.T) {
	data, err := os.ReadFile("matrix_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	fn := strings.Index(text, "func (a *matrixAdapter) checkIsDMViaAPI")
	if fn < 0 {
		t.Fatal("checkIsDMViaAPI not found")
	}
	end := fn + 2200
	if end > len(text) {
		end = len(text)
	}
	body := text[fn:end]

	for _, want := range []string{
		"m.direct lookup room=%s error (failing open)",
		"checkIsDMViaAPI room=%s error (failing open)",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("fail-open error path missing: %q (#4645)", want)
		}
	}
	if strings.Count(body, "failing open") != 2 {
		t.Fatalf("expected exactly 2 fail-open error paths, found %d (#4645)", strings.Count(body, "failing open"))
	}

	if !strings.Contains(body, "len(members.Joined) == 2") {
		t.Fatal("2-member DM heuristic must be preserved (#961)")
	}
}

func TestIssue4646_ReplaceUsesNewContent(t *testing.T) {
	data, err := os.ReadFile("matrix_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "rel.Type == event.RelReplace") {
		t.Fatal("m.replace classification missing on the inbound path (#4646)")
	}
	if !strings.Contains(text, "content.NewContent.Body") {
		t.Fatal("edit handling must take the m.new_content body (#4646)")
	}
	if !strings.Contains(text, `strings.TrimPrefix(strings.TrimLeft(body, " "), "* ")`) {
		t.Fatal("malformed-edit fallback must strip the '* ' prefix (#4646)")
	}
}

// ---- from zz_issue4811_test.go ----

func TestIssue4811_UploadFileRetriesOn429(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	a := &slackAdapter{name: "sl", apiBase: srv.URL, httpClient: srv.Client(), botToken: "xoxb"}
	if err := a.uploadFile(context.Background(), "C1", "", "img.png", []byte("png"), ""); err != nil {
		t.Fatalf("#4811: uploadFile should succeed after one 429, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("#4811: expected 2 calls (1x429 + 1 success), got %d", calls)
	}
}

func TestIssue4811_UploadFileRateLimitExhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	a := &slackAdapter{name: "sl", apiBase: srv.URL, httpClient: srv.Client(), botToken: "xoxb"}
	start := time.Now()
	err := a.uploadFile(context.Background(), "C1", "", "img.png", []byte("png"), "")
	if err == nil {
		t.Fatal("#4811: expected error after exhausting retries")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("#4811: retry backoff runaway: took %v", time.Since(start))
	}
}

// ---- from zz_issue603_test.go ----

func TestIssue603_PruneApprovalsBelowThresholdDenies(t *testing.T) {
	mgr := NewManager()

	const staleCount = 3
	chans := make([]<-chan permission.Decision, 0, staleCount)
	for i := 0; i < staleCount; i++ {
		_, ch := mgr.RegisterApproval(ApprovalRequest{
			ToolName:    "run_command",
			Input:       `{"command":"ls"}`,
			RequestedAt: time.Now().Add(-2 * time.Hour),
		})
		chans = append(chans, ch)
	}

	for i, ch := range chans {
		select {
		case d, ok := <-ch:
			if !ok {
				t.Fatalf("stale approval %d: channel closed without a decision", i)
			}
			if d != permission.Deny {
				t.Fatalf("stale approval %d: expected Deny, got %v", i, d)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("stale approval %d: timed out waiting for Deny (prune gated by size?)", i)
		}
	}

	mgr.mu.RLock()
	remaining := len(mgr.approvals)
	mgr.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("expected 0 approvals left after pruning stale entries, got %d", remaining)
	}

	_, freshCh := mgr.RegisterApproval(ApprovalRequest{
		ToolName:    "run_command",
		Input:       `{"command":"pwd"}`,
		RequestedAt: time.Now(),
	})
	select {
	case d := <-freshCh:
		t.Fatalf("fresh approval must not be pruned, but got decision %v", d)
	default:
	}
}

func TestIssue603_PruneApprovalsTimeDrivenDeny(t *testing.T) {
	orig := approvalPruneInterval()
	setApprovalPruneInterval(30 * time.Millisecond)
	t.Cleanup(func() { setApprovalPruneInterval(orig) })

	mgr := NewManager()
	_, ch := mgr.RegisterApproval(ApprovalRequest{
		ToolName:    "run_command",
		Input:       `{"command":"ls"}`,
		RequestedAt: time.Now(),
	})

	mgr.mu.Lock()
	for _, ap := range mgr.approvals {
		ap.state.Request.RequestedAt = time.Now().Add(-2 * time.Hour)
	}
	mgr.mu.Unlock()

	select {
	case d, ok := <-ch:
		if !ok {
			t.Fatal("time-driven pruner closed the channel without a Deny")
		}
		if d != permission.Deny {
			t.Fatalf("expected Deny from time-driven pruner, got %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("time-driven pruner never denied the abandoned approval (#603: waiters hang forever)")
	}
}

func TestIssue603_ApprovalPrunerSelfTerminates(t *testing.T) {
	orig := approvalPruneInterval()
	setApprovalPruneInterval(20 * time.Millisecond)
	t.Cleanup(func() { setApprovalPruneInterval(orig) })

	mgr := NewManager()
	_, ch := mgr.RegisterApproval(ApprovalRequest{
		ToolName:    "run_command",
		Input:       `{"command":"ls"}`,
		RequestedAt: time.Now(),
	})
	mgr.mu.Lock()
	for _, ap := range mgr.approvals {
		ap.state.Request.RequestedAt = time.Now().Add(-2 * time.Hour)
	}
	mgr.mu.Unlock()

	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("pruner did not deny the stale approval")
	}

	deadline := time.After(3 * time.Second)
	for {
		mgr.mu.Lock()
		active := mgr.approvalPrunerActive
		remaining := len(mgr.approvals)
		mgr.mu.Unlock()
		if !active && remaining == 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("pruner did not self-terminate: active=%v remaining=%d", active, remaining)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestIssue603_WhatsAppBackoffUnboundedCapped(t *testing.T) {
	maxBackoff := waBackoffs[len(waBackoffs)-1]
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{0, waBackoffs[0]},
		{1, waBackoffs[1]},
		{len(waBackoffs) - 1, maxBackoff},
		{len(waBackoffs), maxBackoff},
		{100, maxBackoff},
		{1000000, maxBackoff},
	}
	for _, tc := range cases {
		if got := waNextBackoff(tc.attempt); got != tc.want {
			t.Fatalf("waNextBackoff(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
}

func TestIssue603_WhatsAppTerminalOnlyLoggedOut(t *testing.T) {
	if !waTerminal(errWhatsAppLoggedOut) {
		t.Fatal("errWhatsAppLoggedOut must be terminal")
	}
	if !waTerminal(fmt.Errorf("wrapped: %w", errWhatsAppLoggedOut)) {
		t.Fatal("wrapped errWhatsAppLoggedOut must be terminal")
	}
	netErr := errors.New("dial tcp: i/o timeout")
	if waTerminal(netErr) {
		t.Fatal("network error must NOT be terminal (a ~2min outage must not kill the adapter)")
	}
	if waTerminal(nil) {
		t.Fatal("nil error must not be terminal")
	}
	if waTerminal(errors.New("EOF")) {
		t.Fatal("EOF must not be terminal")
	}
}

func TestIssue603_SlackTerminalAuthStopsRetrying(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":false,"error":"invalid_auth"}`)
	}))
	defer srv.Close()

	a := &slackAdapter{
		name:       "slack-terminal",
		httpClient: &http.Client{Timeout: 5 * time.Second},
		botToken:   "xoxb-bad",
		appToken:   "xapp-bad",
		apiBase:    srv.URL,
		manager:    NewManager(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { a.run(ctx); close(done) }()

	select {
	case <-done:

	case <-time.After(5 * time.Second):
		t.Fatal("run loop still retrying a deterministic invalid_auth failure (#603)")
	}
}

func TestIssue603_SlackTransientAuthKeepsRetrying(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":false,"error":"internal_error"}`)
	}))
	defer srv.Close()

	a := &slackAdapter{
		name:       "slack-transient",
		httpClient: &http.Client{Timeout: 5 * time.Second},
		botToken:   "xoxb-ok",
		appToken:   "xapp-ok",
		apiBase:    srv.URL,
		manager:    NewManager(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { a.run(ctx); close(done) }()

	select {
	case <-done:
		t.Fatal("run loop exited on a transient error — retry semantics broken")
	case <-time.After(400 * time.Millisecond):
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run loop did not stop after context cancellation")
	}
}

func TestIssue603_EmitterCloseAfterEnqueue(t *testing.T) {
	s := newIMEmitterState()
	s.enqueue(NewManager(), OutboundEvent{Kind: OutboundEventText, Text: "hello"}, "")

	s.close()

	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-s.ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("emitter channel never closed — close() is dead-on-arrival after enqueue (#603)")
		}
	}
}

func TestIssue603_EmitterCloseIdempotentAndDropAfterClose(t *testing.T) {
	s := newIMEmitterState()
	s.close()
	s.close()

	s.enqueue(NewManager(), OutboundEvent{Kind: OutboundEventText, Text: "dropped"}, "")

	s.mu.Lock()
	closed := s.closed
	started := s.started
	s.mu.Unlock()
	if !closed {
		t.Fatal("emitter state must be marked closed")
	}
	if started {
		t.Fatal("enqueue after close must not start the dispatcher")
	}
}

func TestIssue603_BindingStatChangedMatrix(t *testing.T) {
	t0 := time.Now()
	t1 := t0.Add(2 * time.Second)

	cases := []struct {
		name           string
		mod, lastMod   time.Time
		size, lastSize int64
		want           bool
	}{
		{"first poll (zero lastMod)", t0, time.Time{}, 100, 0, true},
		{"mtime advanced", t1, t0, 100, 100, true},
		{"same mtime, size changed (takeover swallowed before fix)", t0, t0, 200, 100, true},
		{"same mtime, same size", t0, t0, 100, 100, false},
		{"older mtime", t0.Add(-time.Second), t0, 100, 100, false},
	}
	for _, tc := range cases {
		if got := bindingStatChanged(tc.mod, tc.size, tc.lastMod, tc.lastSize); got != tc.want {
			t.Fatalf("%s: bindingStatChanged = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// ---- from zz_issue758_proxy_test.go ----

func TestHostProxyInterceptor(t *testing.T) {
	const host = "relay.example.test:443"
	const proxy = "socks5://127.0.0.1:1080"

	if err := RegisterHostProxy(host, proxy); err != nil {
		t.Fatalf("register: %v", err)
	}
	defer UnregisterHostProxy(host)

	req := &http.Request{URL: &url.URL{Scheme: "https", Host: host}}
	got, hit := pinnedProxyFor(req)
	if !hit || got == nil || got.String() != proxy {
		t.Fatalf("registered host must use pinned proxy, got %v hit=%v", got, hit)
	}

	other := &http.Request{URL: &url.URL{Scheme: "https", Host: "other.example.test:443"}}
	got2, _ := pinnedProxyFor(other)
	if got2 != nil && got2.String() == proxy {
		t.Fatal("unregistered host must not be routed through the pinned proxy")
	}

	UnregisterHostProxy(host)
	got3, _ := pinnedProxyFor(req)
	if got3 != nil && got3.String() == proxy {
		t.Fatal("unregistered host must lose its pinned proxy")
	}

	if err := RegisterHostProxy("bad.test:443", "://invalid"); err == nil {
		UnregisterHostProxy("bad.test:443")
		t.Fatal("invalid proxy URL must return an error")
	}
}

// ---- from zz_issue942_test.go ----

func TestTryQueueOrBeginRunPreservesQueuedInterruptions(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("openai", "api", "test-model")
	prov := &daemonBridgeMetricsProvider{
		events: []provider.StreamEvent{{Type: provider.StreamEventDone}},
	}
	ag := agent.NewAgent(prov, tool.NewRegistry(), "", 3)
	mgr := NewManager()
	b := NewDaemonBridge(mgr, ag, nil, store, ses)

	ctx1, queued := b.tryQueueOrBeginRun([]provider.ContentBlock{{Type: "text", Text: "first run"}}, "test: ")
	if queued {
		t.Fatal("first call should begin a run, not queue")
	}
	if ctx1 == nil {
		t.Fatal("begin-run must return a non-nil context")
	}

	if _, queued = b.tryQueueOrBeginRun([]provider.ContentBlock{{Type: "text", Text: "queued during run"}}, "test: "); !queued {
		t.Fatal("second call should queue while a run is active")
	}

	b.finishRunSlot()

	if _, queued = b.tryQueueOrBeginRun([]provider.ContentBlock{{Type: "text", Text: "second run"}}, "test: "); queued {
		t.Fatal("third call should begin a new run")
	}

	b.mu.Lock()
	pending := len(b.pendingInterruptions)
	b.mu.Unlock()
	if pending != 1 {
		t.Fatalf("pendingInterruptions len = %d after begin-run, want 1 (queued message must survive, #942)", pending)
	}

	b.finishRunSlot()
}

// ---- from zz_slack_dedup_4654_4655_test.go ----

func newDedupTestAdapter() *slackAdapter {
	return &slackAdapter{name: "test", seen: make(map[string]time.Time)}
}

func TestSlackDedupCheckDoesNotLatch(t *testing.T) {
	a := newDedupTestAdapter()
	if !a.checkSeenDedup("C1", "1.2") {
		t.Fatal("first check must pass")
	}
	a.mu.Lock()
	n := len(a.seen)
	a.mu.Unlock()
	if n != 0 {
		t.Fatalf("checkSeenDedup must not latch, wrote %d keys", n)
	}

	if !a.checkSeenDedup("C1", "1.2") {
		t.Fatal("read-only check must not consume the key")
	}
}

func TestSlackDedupLateLatchDropsReplay(t *testing.T) {
	a := newDedupTestAdapter()
	if !a.markSeenDedup("C1", "1.2") {
		t.Fatal("first latch must succeed")
	}
	if a.markSeenDedup("C1", "1.2") {
		t.Fatal("replayed (channel, ts) must be dropped")
	}
	if !a.markSeenDedup("C1", "9.9") {
		t.Fatal("different ts must pass")
	}
}

func TestSlackInteractiveDedupOnTriggerID(t *testing.T) {
	a := newDedupTestAdapter()
	payload := map[string]any{
		"type":       "block_actions",
		"trigger_id": "trig-abc",
		"actions": []any{
			map[string]any{"value": "approve"},
		},
		"user": map[string]any{"id": "U1"},
	}
	handleForTest := func(p map[string]any) {
		a.handleInteractive(context.Background(), p)
	}

	handleForTest(payload)
	a.mu.Lock()
	_, latched := a.seen["interactive:trig-abc"]
	a.mu.Unlock()
	if !latched {
		t.Fatal("block_actions with trigger_id must latch the dedup key")
	}

	handleForTest(payload)

	payload["trigger_id"] = "trig-xyz"
	if !a.checkSeenDedup("interactive", "trig-xyz") {
		t.Fatal("distinct trigger_id must not collide")
	}
}

// ---- from zz_test_store_test.go ----

// mustTestBindingStore returns an isolated, real binding store. The in-memory
// test-only store was removed; production only ships the JSON file store.
func mustTestBindingStore(t *testing.T) BindingStore {
	t.Helper()
	s, err := NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatalf("NewJSONFileBindingStore: %v", err)
	}
	return s
}

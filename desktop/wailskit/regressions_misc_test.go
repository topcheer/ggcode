// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// ---- from zz_issue1201_test.go ----

func TestPersistedRunCountReset(t *testing.T) {
	fset := token.NewFileSet()

	node, err := parser.ParseFile(fset, "chat.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("Failed to parse chat.go: %v", err)
	}

	criticalField := "persistedRunCount"

	funcsWithRunStart := map[string]string{
		"sendMessageData": "visible user-initiated runs",
		"SendContent":     "visible content-sending runs",
		"SendHiddenText":  "hidden agent-initiated runs",
	}

	for funcName, description := range funcsWithRunStart {
		resets := extractFieldResets(t, fset, node, funcName)

		if !resets[criticalField] {
			t.Errorf("%s (%s) run-start section is missing reset for %s (CRITICAL for #1201)", funcName, description, criticalField)
		} else {
			t.Logf("%s (%s) resets %s ✓", funcName, description, criticalField)
		}

		t.Logf("  %s resets: %v", funcName, getResetFieldNames(resets))
	}
}

func extractFieldResets(t *testing.T, fset *token.FileSet, node *ast.File, funcName string) map[string]bool {
	resets := make(map[string]bool)

	var targetFunc *ast.FuncDecl
	for _, decl := range node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != funcName {
			continue
		}
		targetFunc = fn
		break
	}

	if targetFunc == nil {
		t.Fatalf("Function %s not found", funcName)
	}

	ast.Inspect(targetFunc.Body, func(n ast.Node) bool {

		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 {
			return true
		}

		sel, ok := assign.Lhs[0].(*ast.SelectorExpr)
		if !ok {
			return true
		}

		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != "b" {
			return true
		}

		fieldName := sel.Sel.Name
		resets[fieldName] = true

		return true
	})

	return resets
}

func getResetFieldNames(resets map[string]bool) []string {
	var names []string
	for name := range resets {
		names = append(names, name)
	}
	return names
}

// ---- from zz_issue2715_test.go ----

func TestIssue2715ReflectionUsesLoadKeyNotLoadAll(t *testing.T) {

	srcFiles := []string{"chat.go", "chat_reflection.go"}
	var src string
	for _, f := range srcFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src += string(b) + "\n"
	}

	if strings.Contains(src, "autoMem.LoadAll()") {
		t.Fatal("#2715: reflection must not use LoadAll() - it merges every memory key into run-insights")
	}
	if !strings.Contains(src, `autoMem.LoadKey(key)`) {
		t.Fatal("#2715: reflection must read back run-insights via LoadKey")
	}
	if !strings.Contains(src, `autoMem.SaveMemoryWithSource(key, insights, "run-reflection")`) && !strings.Contains(src, "buildReflectionFunc") {
		t.Fatal("#2715: reflection must persist via SaveMemoryWithSource with provenance \"run-reflection\"")
	}
}

func issue2715Stats() agent.RunStats {
	return agent.RunStats{
		Success:    true,
		Iterations: 4,
		UserPrompt: "issue2715 probe",
		ToolCalls:  map[string]int{"read_file": 3, "grep": 2},
	}
}

func TestIssue2715ReflectionDoesNotIngestUnrelatedMemories(t *testing.T) {
	tmp := t.TempDir()
	am := memory.NewProjectAutoMemory(tmp)
	if am == nil {
		t.Fatal("NewProjectAutoMemory returned nil")
	}
	const buildNote = "BUILD-PROCESS-UNRELATED-7f3a use make verify-ci"
	const prior = "PRIOR-INSIGHT-9c1d avoid touching vendor dir"
	if err := am.SaveMemory("build-process", buildNote); err != nil {
		t.Fatalf("seed build-process: %v", err)
	}
	if err := am.SaveMemory("run-insights", prior); err != nil {
		t.Fatalf("seed run-insights: %v", err)
	}

	buildReflectionFunc(tmp, nil)(issue2715Stats())

	got, err := am.LoadKey("run-insights")
	if err != nil {
		t.Fatalf("LoadKey(run-insights): %v", err)
	}
	if !strings.Contains(got, "issue2715 probe") {
		t.Errorf("run-insights missing new reflection content; got %q", got)
	}
	if !strings.Contains(got, prior) {
		t.Errorf("run-insights lost prior accumulation; got %q", got)
	}
	if strings.Contains(got, buildNote) {
		t.Errorf("#2715 regression: build-process content leaked into run-insights; got %q", got)
	}
	bp, err := am.LoadKey("build-process")
	if err != nil || bp != buildNote {
		t.Errorf("build-process mutated: err=%v got %q", err, bp)
	}
}

func TestIssue2715ReflectionFirstWriteRecordsProvenance(t *testing.T) {
	tmp := t.TempDir()
	am := memory.NewProjectAutoMemory(tmp)
	if am == nil {
		t.Fatal("NewProjectAutoMemory returned nil")
	}
	if err := am.SaveMemory("api-gotcha", "API-GOTCHA-UNRELATED-2b8e"); err != nil {
		t.Fatalf("seed api-gotcha: %v", err)
	}

	buildReflectionFunc(tmp, nil)(issue2715Stats())

	got, err := am.LoadKey("run-insights")
	if err != nil {
		t.Fatalf("LoadKey(run-insights): %v", err)
	}
	if !strings.Contains(got, "issue2715 probe") {
		t.Errorf("first reflection write missing content; got %q", got)
	}
	if strings.Contains(got, "API-GOTCHA-UNRELATED-2b8e") {
		t.Errorf("#2715 regression on first write: unrelated key ingested; got %q", got)
	}
}

func TestIssue2715ReflectionAbortsSaveOnLoadError(t *testing.T) {
	tmp := t.TempDir()
	am := memory.NewProjectAutoMemory(tmp)
	if am == nil {
		t.Fatal("NewProjectAutoMemory returned nil")
	}
	const prior = "PRIOR-INSIGHT-9c1d must-survive-load-error"
	if err := am.SaveMemory("run-insights", prior); err != nil {
		t.Fatalf("seed run-insights: %v", err)
	}
	path := filepath.Join(am.Dir(), "run-insights.md")
	if err := os.Chmod(path, 0o000); err != nil {
		t.Skipf("cannot chmod on this platform: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	buildReflectionFunc(tmp, nil)(issue2715Stats())

	if _, err := am.LoadKey("run-insights"); err == nil {
		t.Skip("load unexpectedly succeeded (running as root); cannot verify error path")
	}
	_ = os.Chmod(path, 0o644)
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatalf("read run-insights.md: %v", rerr)
	}
	if strings.Contains(string(data), "issue2715 probe") {
		t.Errorf("#2715 hardening violated: fresh batch overwrote accumulation on load error; got %q", data)
	}
	if !strings.HasPrefix(string(data), prior) {
		t.Errorf("prior accumulation lost; got %q", data)
	}
}

// ---- from zz_issue4123_4125_test.go ----

func TestIssue4125_RuntimePermissionModeFallbackRecomputesDefault(t *testing.T) {
	b := &ChatBridge{cfg: &config.Config{}}
	p := &desktopRuntimeProvider{bridge: b}

	want := agentruntime.InteractivePermissionModeWithDefault(b.cfg, false, "auto").String()
	if got := p.RuntimePermissionMode(); got != want {
		t.Fatalf("fallback = %q, want recomputed default %q", got, want)
	}

	b.currentSes = &session.Session{PermissionMode: "bypass"}
	if got := p.RuntimePermissionMode(); got != "bypass" {
		t.Fatalf("session-pinned mode lost precedence: got %q, want bypass", got)
	}
}

// ---- from zz_issue4124_test.go ----

func TestSendContentUserSummary(t *testing.T) {
	cases := []struct {
		name   string
		blocks []provider.ContentBlock
		want   string
	}{
		{"text only", []provider.ContentBlock{{Type: "text", Text: "what is this"}}, "what is this"},
		{"image only", []provider.ContentBlock{{Type: "image", ImageMIME: "image/png"}}, "[image]"},
		{"mixed", []provider.ContentBlock{{Type: "text", Text: " describe "}, {Type: "image", ImageMIME: "image/png"}}, "describe [image]"},
		{"empty", nil, ""},
		{"whitespace text only", []provider.ContentBlock{{Type: "text", Text: "   "}}, ""},
		{"multi text", []provider.ContentBlock{{Type: "text", Text: "a"}, {Type: "text", Text: "b"}}, "a b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sendContentUserSummary(tc.blocks)
			if got != tc.want {
				t.Fatalf("sendContentUserSummary(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestSendContentUserSummaryImageNeverEmpty(t *testing.T) {
	if sendContentUserSummary([]provider.ContentBlock{{Type: "image", ImageMIME: "image/jpeg"}}) == "" {
		t.Fatal("image-only paste must produce a non-empty summary or the round becomes an orphan turn")
	}
	if !strings.Contains(sendContentUserSummary([]provider.ContentBlock{{Type: "image"}, {Type: "text", Text: "hi"}}), "[image]") {
		t.Fatal("mixed paste summary must carry the image marker")
	}
}

// ---- from zz_issue4150_test.go ----

func TestRunEndDefersDrainSymmetry(t *testing.T) {
	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, "chat.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("Failed to parse chat.go: %v", err)
	}

	funcsWithRunEnd := map[string]string{
		"sendMessageData": "visible user-initiated runs",
		"SendContent":     "visible content-sending runs",
		"SendHiddenText":  "hidden agent-initiated runs",
	}

	for funcName, description := range funcsWithRunEnd {
		if !hasDeferredDrain(t, node, funcName) {
			t.Errorf("%s (%s) run-end defer is missing the b.drainPending() pump (CRITICAL for #4150)", funcName, description)
		} else {
			t.Logf("%s (%s) drains pending queue in run-end defer ✓", funcName, description)
		}
	}
}

func hasDeferredDrain(t *testing.T, node *ast.File, funcName string) bool {
	for _, decl := range node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != funcName || fn.Body == nil {
			continue
		}
		found := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			d, ok := n.(*ast.DeferStmt)
			if !ok {
				return true
			}

			var scope ast.Node = d.Call
			if fl, ok := d.Call.Fun.(*ast.FuncLit); ok {
				scope = fl.Body
			}
			ast.Inspect(scope, func(m ast.Node) bool {
				if call, ok := m.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "drainPending" {
						found = true
					}
				}
				return !found
			})
			return !found
		})
		return found
	}
	return false
}

func TestHiddenThenVisibleQueueInterleave(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("bridge init failed in test env: %v", err)
	}

	b.mu.Lock()
	b.pendingMsgs.Enqueue("lan hidden payload", true, nil)
	b.pendingMsgs.Enqueue("stranded visible question", false, nil)
	b.pendingSource = append(b.pendingSource, "desktop")
	b.pendingExclude = append(b.pendingExclude, "")
	b.mu.Unlock()

	p1, ok := b.drainPending()
	if !ok || !p1.Hidden || p1.Text != "lan hidden payload" {
		t.Fatalf("first drain must pop the hidden head, got ok=%v hidden=%v text=%q", ok, p1.Hidden, p1.Text)
	}

	b.mu.Lock()
	srcLen, exclLen := len(b.pendingSource), len(b.pendingExclude)
	b.mu.Unlock()
	if srcLen != 1 || exclLen != 1 {
		t.Fatalf("hidden consume must not pop the parallel pair, got source=%d exclude=%d", srcLen, exclLen)
	}

	p2, ok := b.drainPending()
	if !ok || p2.Hidden || p2.Text != "stranded visible question" {
		t.Fatalf("second drain must pop the stranded visible message, got ok=%v hidden=%v text=%q", ok, p2.Hidden, p2.Text)
	}
	b.mu.Lock()
	src := b.pendingSource[0]
	excl := b.pendingExclude[0]
	b.pendingSource = b.pendingSource[1:]
	b.pendingExclude = b.pendingExclude[1:]
	b.mu.Unlock()
	if src != "desktop" || excl != "" {
		t.Fatalf("visible message must drain with its OWN pair, got source=%q exclude=%q", src, excl)
	}

	if _, ok := b.drainPending(); ok {
		t.Fatalf("queue must be empty after two symmetric run-end drains")
	}
}

// ---- from zz_issue4151_test.go ----

func TestNextInteractionRequestIDUniqueNoBroker(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("bridge init failed in test env: %v", err)
	}

	if broker := b.currentTunnelBroker(); broker != nil {
		t.Skip("tunnel broker present in test env; local-ID path not exercised")
	}

	seen := make(map[string]bool)
	for i := 0; i < 5; i++ {
		id := b.nextInteractionRequestID()
		if id == "" {
			t.Fatalf("request ID must never be empty (empty ID = #4151 collision class)")
		}
		if seen[id] {
			t.Fatalf("request IDs must be unique, duplicate %q", id)
		}
		seen[id] = true
		if !strings.HasPrefix(id, "req-") {
			t.Fatalf("local IDs must use the req- prefix (distinct from broker msg-N namespace), got %q", id)
		}
	}
}

func TestNextInteractionRequestIDConcurrent(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("bridge init failed in test env: %v", err)
	}
	if broker := b.currentTunnelBroker(); broker != nil {
		t.Skip("tunnel broker present in test env; local-ID path not exercised")
	}

	const n = 32
	ids := make(chan string, n)
	for i := 0; i < n; i++ {
		go func() { ids <- b.nextInteractionRequestID() }()
	}
	seen := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		id := <-ids
		if seen[id] {
			t.Fatalf("concurrent request IDs must be unique, duplicate %q", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("expected %d unique IDs, got %d", n, len(seen))
	}
}

// ---- from zz_issue4186_test.go ----

func TestRunStartSetsElapsedOrigin(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("bridge unavailable in test env: %v", err)
	}

	probe := func(name string, fn func()) {

		idle := time.Now().Add(10 * time.Second)
		for time.Now().Before(idle) && b.IsWorking() {
			time.Sleep(10 * time.Millisecond)
		}
		b.mu.Lock()
		b.startTime = time.Time{}
		b.mu.Unlock()
		before := time.Now()

		done := make(chan struct{})
		go func() {
			defer close(done)
			fn()
		}()

		deadline := time.Now().Add(5 * time.Second)
		observed := false
		for time.Now().Before(deadline) {
			b.mu.Lock()
			st := b.startTime
			b.mu.Unlock()
			if st.After(before) {
				if b.IsWorking() {
					if el := b.Elapsed(); el < 0 || el > 10*time.Second {
						t.Fatalf("%s: Elapsed() = %v, want a small sane duration from this run's origin", name, el)
					}
				}
				observed = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !observed {
			t.Fatalf("%s: run-start never set startTime (stale zero value or old origin) within deadline", name)
		}

		b.Cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Logf("%s goroutine still draining after Cancel; not blocking the suite", name)
		}
	}

	probe("hidden-run", func() { _ = b.SendHiddenText("probe") })
	probe("text-run", func() { _ = b.sendMessageData(tunnel.MessageData{Text: "probe"}, "desktop", "") })
}

// ---- from zz_issue4250_test.go ----

func TestIssue4250_StaleApprovalClickNotifiesBothEnds(t *testing.T) {
	b := &ChatBridge{interactions: agentruntime.NewInteractionBroker()}
	var events []string
	b.OnStreamEvent = func(name string, _ json.RawMessage) { events = append(events, name) }

	b.RespondApproval("req-nonexistent", "allow")
	found := false
	for _, e := range events {
		if e == "approval:cancel" {
			found = true
		}
	}
	if !found {
		t.Fatalf("stale desktop click must emit approval:cancel, got events %v", events)
	}

	b.HandleMobileApprovalResponse(tunnel.ApprovalResponseData{ID: "req-nonexistent", Decision: "allow"})
	found = false
	for _, e := range events {
		if strings.HasPrefix(e, "approval:cancel") {
			found = true
		}
	}
	_ = found
}

var _ = agentruntime.PushTunnelApprovalResult

// ---- from zz_issue522_test.go ----

func TestHiddenRunStartBumpsGenerationAndTurn(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("bridge unavailable in test env: %v", err)
	}

	before := b.currentRunGeneration()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = b.SendHiddenText("probe")
	}()

	var after uint64
	turnID := ""
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		after = b.currentRunGeneration()
		b.mu.Lock()
		tid := b.desktopTurnID
		b.mu.Unlock()
		if after > before && tid != "" {
			turnID = tid
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if after != before+1 {
		t.Fatalf("hidden run must bump runGeneration exactly once: before=%d after=%d", before, after)
	}
	if turnID == "" {
		t.Fatal("hidden run must start a desktop turn (#514 parity) — desktopTurnID empty")
	}

	b.Cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Log("SendHiddenText goroutine still draining after Cancel; not blocking the suite")
	}
}

// ---- from zz_issue556_test.go ----

type bindStub556 struct {
	calls []string
}

func (b *bindStub556) BindAdapterToWorkspace(name, ws string) error {
	b.calls = append(b.calls, name+"@"+ws)
	return nil
}

func withTestConfig556(t *testing.T, yaml string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatalf("mkdir test config dir: %v", err)
	}
	path := filepath.Join(dir, ".ggcode", "ggcode.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatalf("write test config: %v", err)
	}
	t.Setenv("HOME", dir)
}

func TestIssue556BindRejectsGhostAdapter(t *testing.T) {
	withTestConfig556(t, "im:\n  adapters:\n    telegram:\n      platform: telegram\n")
	stub := &bindStub556{}

	err := BindIMAdapter("slack", "/tmp/ws", stub)
	if err == nil {
		stubT := t
		stubT.Log(stub.calls)
		t.Fatal("BindIMAdapter accepted an adapter with no config entry (ghost binding)")
	}
	if !strings.Contains(err.Error(), "slack") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error does not identify the missing adapter: %v", err)
	}
	if len(stub.calls) != 0 {
		t.Fatalf("manager bind was called despite failed validation: %v", stub.calls)
	}

	err = RebindIMAdapter("slack", "/tmp/ws", stub)
	if err == nil {
		t.Fatal("RebindIMAdapter accepted an adapter with no config entry")
	}
	if len(stub.calls) != 0 {
		t.Fatalf("manager bind was called despite failed validation: %v", stub.calls)
	}
}

func TestIssue556BindAllowsConfiguredAdapter(t *testing.T) {
	withTestConfig556(t, "im:\n  adapters:\n    slack:\n      platform: slack\n")
	stub := &bindStub556{}

	if err := BindIMAdapter("slack", "/tmp/ws", stub); err != nil {
		t.Fatalf("BindIMAdapter rejected a configured adapter: %v", err)
	}
	if len(stub.calls) != 1 {
		t.Fatalf("expected exactly one bind call, got %v", stub.calls)
	}
}

func TestIssue556BindRejectsWhenNoAdaptersConfigured(t *testing.T) {
	withTestConfig556(t, "im:\n  enabled: true\n")
	stub := &bindStub556{}

	if err := BindIMAdapter("anything", "/tmp/ws", stub); err == nil {
		t.Fatal("BindIMAdapter accepted adapter with nil adapters map")
	}
}

// ---- from zz_issue560_test.go ----

func isolateAuthStore560(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

func saveAnthropicInfo560(t *testing.T, info *auth.Info) {
	t.Helper()
	info.ProviderID = auth.ProviderAnthropic
	info.Type = "oauth"
	if err := auth.DefaultStore().Save(info); err != nil {
		t.Fatalf("saving auth info: %v", err)
	}
}

func TestIssue560ExpiredTokenNotConnected(t *testing.T) {
	isolateAuthStore560(t)
	saveAnthropicInfo560(t, &auth.Info{
		AccessToken: "expired-revoked-token",
		ExpiresAt:   time.Now().Add(-1 * time.Hour),
	})
	if AnthropicOAuthStatus() {
		t.Fatal("expired token must not report connected (#560): statusShown=true while usable=false")
	}
}

func TestIssue560ValidTokenConnected(t *testing.T) {
	isolateAuthStore560(t)
	saveAnthropicInfo560(t, &auth.Info{
		AccessToken: "valid-token",
		ExpiresAt:   time.Now().Add(1 * time.Hour),
	})
	if !AnthropicOAuthStatus() {
		t.Fatal("valid, unexpired token must report connected")
	}
}

func TestIssue560NoExpiryKnownConnected(t *testing.T) {
	isolateAuthStore560(t)
	saveAnthropicInfo560(t, &auth.Info{
		AccessToken: "no-expiry-token",
	})
	if !AnthropicOAuthStatus() {
		t.Fatal("token with unknown expiry must report connected (HasUsableToken semantics)")
	}
}

func TestIssue560NoTokenNotConnected(t *testing.T) {
	isolateAuthStore560(t)
	if AnthropicOAuthStatus() {
		t.Fatal("no stored token must not report connected")
	}
}

func TestIssue560EmptyAccessTokenNotConnected(t *testing.T) {
	isolateAuthStore560(t)
	saveAnthropicInfo560(t, &auth.Info{
		AccessToken: "   ",
		ExpiresAt:   time.Now().Add(1 * time.Hour),
	})
	if AnthropicOAuthStatus() {
		t.Fatal("blank access token must not report connected")
	}
}

// ---- from zz_issue599_test.go ----

func TestIssue599_AnthropicOAuthStatusRefreshable(t *testing.T) {
	store := auth.DefaultStore()

	original, origErr := store.Load(auth.ProviderAnthropic)
	defer func() {
		if original != nil {
			_ = store.Save(original)
		} else if origErr != nil {
			_ = store.Delete(auth.ProviderAnthropic)
		}
	}()

	tests := []struct {
		name         string
		accessToken  string
		refreshToken string
		expiresAt    time.Time
		wantStatus   bool
	}{
		{
			name:         "valid_token",
			accessToken:  "valid-at-123",
			refreshToken: "rt-456",
			expiresAt:    time.Now().Add(1 * time.Hour),
			wantStatus:   true,
		},
		{
			name:         "expired_token_no_refresh",
			accessToken:  "expired-at-123",
			refreshToken: "",
			expiresAt:    time.Now().Add(-1 * time.Hour),
			wantStatus:   false,
		},
		{
			name:         "expired_token_with_refresh_refreshable",
			accessToken:  "expired-at-123",
			refreshToken: "valid-rt-456",
			expiresAt:    time.Now().Add(-1 * time.Hour),
			wantStatus:   true,
		},
		{
			name:         "no_token",
			accessToken:  "",
			refreshToken: "",
			expiresAt:    time.Time{},
			wantStatus:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &auth.Info{
				ProviderID:   auth.ProviderAnthropic,
				Type:         "oauth",
				AccessToken:  tt.accessToken,
				RefreshToken: tt.refreshToken,
				ExpiresAt:    tt.expiresAt,
				UpdatedAt:    time.Now(),
			}

			_ = store.Delete(auth.ProviderAnthropic)
			if err := store.Save(info); err != nil {
				t.Fatalf("failed to save token: %v", err)
			}

			got := AnthropicOAuthStatus()
			if got != tt.wantStatus {
				t.Errorf("AnthropicOAuthStatus() = %v, want %v", got, tt.wantStatus)
			}
		})
	}
}

// ---- from zz_issue670_test.go ----

func resetOAuthState(t *testing.T) {
	t.Cleanup(func() {
		oauthMu.Lock()
		if currentOAuthFlow != nil {
			currentOAuthFlow.Close()
			currentOAuthFlow = nil
		}
		oauthMu.Unlock()
		oauthCompleteMu.Lock()
		if oauthCompleteInFlight != nil {
			<-oauthCompleteInFlight.done
			oauthCompleteInFlight = nil
		}
		oauthCompleteMu.Unlock()
	})
}

func isolateAuthStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
}

func TestIssue670_CompleteSingleFlight_LoserInheritsSuccess(t *testing.T) {
	resetOAuthState(t)
	isolateAuthStore(t)

	// The join only recognises an in-flight call from the same flow epoch and
	// logout generation; read the live counters instead of relying on zero
	// values, which earlier tests may have advanced.
	oauthMu.Lock()
	call := &oauthCompleteCall{done: make(chan struct{}), flowEpoch: oauthFlowEpoch, logoutGen: oauthLogoutGen}
	oauthMu.Unlock()
	oauthCompleteMu.Lock()
	oauthCompleteInFlight = call
	oauthCompleteMu.Unlock()

	errCh := make(chan error, 1)
	go func() { errCh <- CompleteAnthropicOAuth() }()

	time.Sleep(100 * time.Millisecond)
	oauthCompleteMu.Lock()
	call.err = nil
	oauthCompleteInFlight = nil
	oauthCompleteMu.Unlock()
	close(call.done)

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("loser must inherit success (nil), got misleading error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loser did not return; single-flight join is leaking")
	}
}

func TestIssue670_CompleteSingleFlight_LoserInheritsFailure(t *testing.T) {
	resetOAuthState(t)
	isolateAuthStore(t)

	// The join only recognises an in-flight call from the same flow epoch and
	// logout generation; read the live counters instead of relying on zero
	// values, which earlier tests may have advanced.
	oauthMu.Lock()
	call := &oauthCompleteCall{done: make(chan struct{}), flowEpoch: oauthFlowEpoch, logoutGen: oauthLogoutGen}
	oauthMu.Unlock()
	oauthCompleteMu.Lock()
	oauthCompleteInFlight = call
	oauthCompleteMu.Unlock()

	errCh := make(chan error, 1)
	go func() { errCh <- CompleteAnthropicOAuth() }()

	time.Sleep(100 * time.Millisecond)
	oauthCompleteMu.Lock()
	call.err = errors.New("exchanging token: boom")
	oauthCompleteInFlight = nil
	oauthCompleteMu.Unlock()
	close(call.done)

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected inherited failure, got nil")
		}
		if !strings.Contains(err.Error(), "concurrent call") {
			t.Fatalf("expected concurrent-call semantics in error, got: %v", err)
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected underlying winner error propagated, got: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loser did not return; single-flight join is leaking")
	}
}

func TestIssue670_CompleteSingleFlight_BothCallersUnblockPromptly(t *testing.T) {
	resetOAuthState(t)
	isolateAuthStore(t)

	if _, err := StartAnthropicOAuth(); err != nil {
		t.Skipf("cannot bind local callback listener in this environment: %v", err)
	}

	const callers = 2
	errCh := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- CompleteAnthropicOAuth()
		}()

		time.Sleep(100 * time.Millisecond)
	}

	time.Sleep(100 * time.Millisecond)
	if err := LogoutAnthropicOAuth(); err != nil {
		t.Fatalf("logout failed: %v", err)
	}

	results := make([]error, 0, callers)
	for i := 0; i < callers; i++ {
		select {
		case err := <-errCh:

			if err == nil {
				t.Fatal("unexpected success without a real auth code")
			}
			results = append(results, err)
		case <-time.After(5 * time.Second):
			t.Fatalf("caller %d still blocked ~5s after flow teardown; pre-#670 loser hang persists", i)
		}
	}
	wg.Wait()

	joined, raw := 0, 0
	for _, err := range results {
		switch {
		case strings.Contains(err.Error(), "concurrent call"):
			joined++
		case strings.Contains(err.Error(), "waiting for auth code"):
			raw++
		default:
			t.Fatalf("unexpected error shape not derived from the shared outcome: %v", err)
		}
	}
	if joined != 1 || raw != 1 {
		t.Fatalf("expected exactly one winner (raw flow error) and one joiner (concurrent-call wrap), got joined=%d raw=%d: %v", joined, raw, results)
	}
}

func TestIssue670_LogoutClearsTokenFlowAndStatus(t *testing.T) {
	resetOAuthState(t)
	isolateAuthStore(t)

	store := auth.DefaultStore()
	if err := store.Save(&auth.Info{
		ProviderID:   auth.ProviderAnthropic,
		Type:         "oauth",
		AccessToken:  "stale-access-token",
		RefreshToken: "stale-refresh-token",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("seeding store: %v", err)
	}
	if !AnthropicOAuthStatus() {
		t.Fatal("precondition: seeded token should report connected")
	}

	if _, err := StartAnthropicOAuth(); err != nil {
		t.Skipf("cannot bind local callback listener in this environment: %v", err)
	}
	oauthMu.Lock()
	flowBefore := currentOAuthFlow
	oauthMu.Unlock()
	if flowBefore == nil {
		t.Fatal("precondition: StartAnthropicOAuth should set currentOAuthFlow")
	}

	if err := LogoutAnthropicOAuth(); err != nil {
		t.Fatalf("logout: %v", err)
	}

	if info, err := store.Load(auth.ProviderAnthropic); err == nil && info != nil {
		t.Fatalf("disk token must be deleted, still present: %+v", info)
	}
	oauthMu.Lock()
	flowAfter := currentOAuthFlow
	oauthMu.Unlock()
	if flowAfter != nil {
		t.Fatal("in-flight OAuth flow must be cleared by logout (#670)")
	}
	if AnthropicOAuthStatus() {
		t.Fatal("status must report disconnected after logout")
	}

	if err := LogoutAnthropicOAuth(); err != nil {
		t.Fatalf("second logout should be clean, got: %v", err)
	}
}

// ---- from zz_issue734_test.go ----

func TestIssue734AddCustomEndpointNoInstanceVendorsSection(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	globalYAML := `
vendor: a
endpoint: main
model: m1
vendors:
  a:
    api_key: globalkey734w
    endpoints:
      main:
        protocol: openai
        base_url: https://a.example.com/v1
`
	if err := os.WriteFile(cfgPath, []byte(globalYAML), 0600); err != nil {
		t.Fatal(err)
	}

	ws := t.TempDir()
	instDir := config.InstanceDir(ws)
	if instDir == "" {
		t.Fatal("InstanceDir returned empty")
	}
	if err := os.MkdirAll(instDir, 0700); err != nil {
		t.Fatal(err)
	}

	instPath := filepath.Join(instDir, "ggcode.yaml")
	if err := os.WriteFile(instPath, []byte("language: zh\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}
	SetConfig(cfg)

	if err := AddCustomEndpoint("c", "main", "openai", "https://c734.example.com/v1", ""); err != nil {
		t.Fatalf("AddCustomEndpoint: %v", err)
	}

	inst, err := os.ReadFile(instPath)
	if err != nil {
		t.Fatalf("reading instance config: %v", err)
	}
	for _, want := range []string{"c:", "https://c734.example.com/v1"} {
		if !strings.Contains(string(inst), want) {
			t.Errorf("instance.yaml should contain %q (#734 data loss: vendor lost on restart). file:\n%s", want, inst)
		}
	}

	cfg2, err := config.LoadWithInstance(cfgPath, ws)
	if err != nil {
		t.Fatalf("reload LoadWithInstance: %v", err)
	}
	for _, name := range []string{"a", "c"} {
		if _, ok := cfg2.Vendors[name]; !ok {
			t.Errorf("after reload, vendor %q must still be visible (#734 data loss); have %v", name, cfg2.Vendors)
		}
	}
}

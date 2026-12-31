// session regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// ---- from issue302_307_test.go ----

func TestAppendPersistMessage_DeletedSessionRefused(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	ses := &session.Session{ID: "deleted-ses"}
	b, err2 := NewChatBridge()
	if err2 != nil {
		t.Fatalf("NewChatBridge: %v", err2)
	}
	b.MarkSessionDeleted(ses.ID)

	b.appendPersistMessage(store, ses, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "late"}}})

	if _, statErr := os.Stat(filepath.Join(dir, ses.ID+".jsonl")); statErr == nil {
		t.Fatalf("deleted session was resurrected on disk by late persist")
	}
}

func TestMarkSessionDeleted_Idempotent(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	b.MarkSessionDeleted("")
	b.MarkSessionDeleted("x")
	b.MarkSessionDeleted("x")
	b.mu.Lock()
	n := len(b.deletedSessions)
	b.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected 1 tombstone, got %d", n)
	}
}

func TestClearCurrentSession_NilsRunSes(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	b.mu.Lock()
	b.runSes = &session.Session{ID: "run-ses"}
	b.mu.Unlock()
	b.ClearCurrentSession()
	b.mu.Lock()
	dead := b.runSes == nil
	b.mu.Unlock()
	if !dead {
		t.Fatalf("ClearCurrentSession left runSes set")
	}
}

func TestFormatMessagesAsMarkdown_TruncationRuneBoundary(t *testing.T) {
	mk := func(fill int, tail string) SessionMessage {
		return SessionMessage{
			Role:    "tool",
			Content: strings.Repeat("a", fill) + tail + strings.Repeat("b", 10),
		}
	}

	for _, fill := range []int{1997, 1998, 1999, 1996} {
		out := formatMessagesAsMarkdown([]SessionMessage{mk(fill, "\u6c49")}, "t")
		if !utf8.ValidString(out) {
			t.Errorf("3-byte layout fill=%d produced invalid UTF-8 output", fill)
		}
	}

	for _, fill := range []int{1996, 1997, 1998, 1999} {
		out := formatMessagesAsMarkdown([]SessionMessage{mk(fill, "\U0001f600")}, "t")
		if !utf8.ValidString(out) {
			t.Errorf("4-byte layout fill=%d produced invalid UTF-8 output", fill)
		}
	}
}

// ---- from zz_issue2741_test.go ----

const issue2741Session = `{"type":"meta","session_id":"%s","title":"%s","created_at":"%s","updated_at":"%s"}` + "\n" +
	`{"type":"message","session_id":"%s","timestamp":"%s","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}` + "\n"

func issue2741WriteSession(t *testing.T, dir, id, title string) {
	t.Helper()
	now := time.Now().Format(time.RFC3339Nano)
	body := fmt.Sprintf(issue2741Session, id, title, now, now, id, now)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

type blockingLoadStore struct {
	session.Store
	entered chan struct{}
	release chan struct{}
}

func (s *blockingLoadStore) Load(id string) (*session.Session, error) {
	s.entered <- struct{}{}
	<-s.release
	return s.Store.Load(id)
}

func issue2741CurrentSessionID(b *ChatBridge) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.currentSes == nil {
		return ""
	}
	return b.currentSes.ID
}

func TestIssue2741_LoadSessionRefusesWhenRunStartsDuringIO(t *testing.T) {
	// #5750: family fixture - late-writer-tolerant HOME teardown instead of
	// t.TempDir's single RemoveAll shot (CI-single-shot race, see #5483).
	tmp := issue5750TempHome(t)
	dir := filepath.Join(tmp, ".ggcode", "sessions")
	issue2741WriteSession(t, dir, "sess2741a", "Session A")
	issue2741WriteSession(t, dir, "sess2741b", "Session B")

	bridge, err := NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	SetChatBridge(bridge)
	t.Cleanup(func() { SetChatBridge(nil); bridge.Close() })
	if err := bridge.LoadSession("sess2741a"); err != nil {
		t.Fatalf("setup: LoadSession(A): %v", err)
	}

	bridge.mu.Lock()
	realStore := bridge.sessionStore
	blk := &blockingLoadStore{
		Store:   realStore,
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	bridge.sessionStore = blk
	bridge.mu.Unlock()

	errCh := make(chan error, 1)
	go func() { errCh <- bridge.LoadSession("sess2741b") }()

	select {
	case <-blk.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("LoadSession never reached the store IO window")
	}

	_, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	bridge.mu.Lock()
	bridge.cancel = runCancel
	bridge.cancelled = false
	bridge.runGeneration++
	bridge.activeRunGen = bridge.runGeneration
	genAfterRunStart := bridge.runGeneration
	bridge.mu.Unlock()

	close(blk.release)

	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "agent is running") {
			t.Fatalf("LoadSession(B) during run = %v, want busy refusal", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("LoadSession(B) did not return after the gate opened")
	}

	if got := issue2741CurrentSessionID(bridge); got != "sess2741a" {
		t.Fatalf("load installed despite in-flight run: currentSes=%q, want sess2741a", got)
	}

	bridge.mu.Lock()
	stillBusy := bridge.cancel != nil
	genNow := bridge.runGeneration
	bridge.mu.Unlock()
	if !stillBusy {
		t.Fatal("in-flight run's cancel was disturbed by the refused load")
	}
	if genNow != genAfterRunStart {
		t.Fatalf("refuse path bumped runGeneration: %d -> %d (in-flight run must stay current)", genAfterRunStart, genNow)
	}

	lock, err := session.TryAcquireSessionLock(dir, "sess2741b")
	if err != nil || lock == nil || !lock.Acquired() {
		t.Fatalf("session B lock still held after refusal: lock=%v err=%v", lock, err)
	}
	lock.Release()
}

func TestIssue2741_LoadSessionBumpsGenerationOnInstall(t *testing.T) {
	// #5750: the CI-single-shot TempDir teardown race hit exactly this test
	// (run 43854925211 attempt 1) - grace-window teardown instead of
	// per-instance re-triage; see zz_issue5750_test.go.
	tmp := issue5750TempHome(t)
	dir := filepath.Join(tmp, ".ggcode", "sessions")
	issue2741WriteSession(t, dir, "sess2741c", "Session C")

	bridge, err := NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	SetChatBridge(bridge)
	t.Cleanup(func() { SetChatBridge(nil); bridge.Close() })

	bridge.mu.Lock()
	genBefore := bridge.runGeneration
	bridge.mu.Unlock()

	if err := bridge.LoadSession("sess2741c"); err != nil {
		t.Fatalf("LoadSession(C): %v", err)
	}

	bridge.mu.Lock()
	genAfter := bridge.runGeneration
	bridge.mu.Unlock()
	// #5483: the exact before+1 assertion raced with unrelated bridge
	// activity (background event pump bumps) in the window between the
	// genBefore read and LoadSession - CI reruns showed exactly this
	// shape. The pin's target (#2741) is that LoadSession BUMPS the
	// generation on the install path; extra bumps from unrelated activity
	// do not invalidate it.
	if genAfter < genBefore+1 {
		t.Fatalf("install path runGeneration = %d, want at least before+1 (%d)", genAfter, genBefore+1)
	}
	if got := issue2741CurrentSessionID(bridge); got != "sess2741c" {
		t.Fatalf("currentSes = %q, want sess2741c", got)
	}
}

// ---- from zz_issue2742_test.go ----

func issue2742Bridge(events []metrics.MetricEvent) (*ChatBridge, *[]string) {
	var emitted []string
	b := &ChatBridge{
		usageTurnIndex:       1,
		lastMetricDigestTurn: 0,
		metricEvents:         events,
		OnStreamEvent: func(name string, raw json.RawMessage) {
			if name == "system" {
				var m map[string]string
				_ = json.Unmarshal(raw, &m)
				emitted = append(emitted, m["text"])
			}
		},
	}
	return b, &emitted
}

func issue2742LLMEvent(turn int) metrics.MetricEvent {
	return metrics.MetricEvent{
		Timestamp:    time.Now(),
		TurnIndex:    turn,
		Type:         "llm",
		Duration:     10 * time.Millisecond,
		InputTokens:  100,
		OutputTokens: 20,
	}
}

func TestIssue2742_DigestStillReachesLiveHistoryAndFrontend(t *testing.T) {
	b, emitted := issue2742Bridge([]metrics.MetricEvent{issue2742LLMEvent(1)})
	b.emitTurnDigest()

	if len(b.liveHistory) != 1 {
		t.Fatalf("liveHistory got %d entries, want 1 (digest must persist in-memory)", len(b.liveHistory))
	}
	if b.liveHistory[0].Role != "system" || b.liveHistory[0].Content == "" {
		t.Fatalf("liveHistory[0] = %+v, want non-empty system digest", b.liveHistory[0])
	}
	if len(*emitted) != 1 {
		t.Fatalf("frontend system events = %d, want 1", len(*emitted))
	}
	if !strings.Contains((*emitted)[0], b.liveHistory[0].Content) {
		t.Fatalf("frontend event text %q does not match liveHistory digest %q", (*emitted)[0], b.liveHistory[0].Content)
	}
}

func TestIssue2742_SameTurnDigestDeduped(t *testing.T) {
	b, emitted := issue2742Bridge([]metrics.MetricEvent{issue2742LLMEvent(1)})
	b.emitTurnDigest()
	b.emitTurnDigest()

	if len(b.liveHistory) != 1 || len(*emitted) != 1 {
		t.Fatalf("dedup failed: liveHistory=%d emitted=%d, want 1/1", len(b.liveHistory), len(*emitted))
	}
	if b.lastMetricDigestTurn != 1 {
		t.Fatalf("lastMetricDigestTurn = %d, want 1", b.lastMetricDigestTurn)
	}
}

func TestIssue2742_DigestDoesNotTouchSessionMessages(t *testing.T) {
	b, _ := issue2742Bridge([]metrics.MetricEvent{issue2742LLMEvent(1)})
	b.currentSes = &session.Session{Messages: []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hi")}},
	}}
	before := len(b.currentSes.Messages)
	b.emitTurnDigest()
	if len(b.currentSes.Messages) != before {
		t.Fatalf("currentSes.Messages grew %d -> %d; digest must not stage into session messages", before, len(b.currentSes.Messages))
	}
}

func TestIssue2742_RestoredStateSuppressesReEmit(t *testing.T) {
	b, emitted := issue2742Bridge([]metrics.MetricEvent{issue2742LLMEvent(1)})
	b.lastMetricDigestTurn = 1
	b.emitTurnDigest()
	if len(b.liveHistory) != 0 || len(*emitted) != 0 {
		t.Fatalf("restored state should suppress re-emit: liveHistory=%d emitted=%d", len(b.liveHistory), len(*emitted))
	}
}

// ---- from zz_issue3295_test.go ----

func newIssue3295Bridge() *ChatBridge {
	return &ChatBridge{
		currentSes: &session.Session{
			ID:       "t",
			Vendor:   "zai",
			Endpoint: "https://parent",
			Model:    "glm-5",
		},
		usageTurnIndex: 3,
	}
}

func TestIssue3295SubAgentModelNotOverwritten(t *testing.T) {
	b := newIssue3295Bridge()
	b.recordMetric(metrics.MetricEvent{Type: "llm", Model: "glm-4.5-air", InputTokens: 100})
	if len(b.metricEvents) != 1 {
		t.Fatalf("metricEvents = %d, want 1", len(b.metricEvents))
	}
	if got := b.metricEvents[0].Model; got != "glm-4.5-air" {
		t.Fatalf("sub-agent event Model = %q, want its own attribution (was parent overwrite)", got)
	}
	if got := b.metricEvents[0].Vendor; got != "" {
		t.Fatalf("vendor on pre-stamped event = %q, want empty (never blanket-filled with parent identity)", got)
	}
}

func TestIssue3295UnstampedEventInheritsSessionModel(t *testing.T) {
	b := newIssue3295Bridge()
	b.recordMetric(metrics.MetricEvent{Type: "llm", InputTokens: 50})
	if got := b.metricEvents[0].Model; got != "glm-5" {
		t.Fatalf("unstamped event Model = %q, want session model glm-5", got)
	}
	if got := b.metricEvents[0].Endpoint; got != "https://parent" {
		t.Fatalf("unstamped event Endpoint = %q, want session endpoint", got)
	}
	if got := b.metricEvents[0].TurnIndex; got != 3 {
		t.Fatalf("TurnIndex = %d, want bridge usageTurnIndex", got)
	}
}

// ---- from zz_issue4123_test.go ----

func TestSessionSelectionMatches(t *testing.T) {
	official := &config.ResolvedEndpoint{VendorID: "anthropic", EndpointID: "primary", Model: "claude-4"}
	gateway := &config.ResolvedEndpoint{VendorID: "openrouter", EndpointID: "gw", Model: "claude-4"}

	cases := []struct {
		name        string
		resolved    *config.ResolvedEndpoint
		sesVendor   string
		sesEndpoint string
		sesModel    string
		want        bool
	}{
		{"nil resolved never matches", nil, "anthropic", "primary", "claude-4", false},
		{"full triple match", official, "anthropic", "primary", "claude-4", true},
		{"same model different vendor (#4123 core)", official, "openrouter", "gw", "claude-4", false},
		{"same model different endpoint", official, "anthropic", "other", "claude-4", false},
		{"different model same vendor", official, "anthropic", "primary", "claude-5", false},
		{"gateway resolved matches gateway session", gateway, "openrouter", "gw", "claude-4", true},
		{"legacy empty vendor+endpoint falls back to model name", official, "", "", "claude-4", true},
		{"legacy empty pair still requires model match", official, "", "", "claude-5", false},
		{"vendor-only provenance compares vendor and model", official, "anthropic", "", "claude-4", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sessionSelectionMatches(tc.resolved, tc.sesVendor, tc.sesEndpoint, tc.sesModel)
			if got != tc.want {
				t.Fatalf("sessionSelectionMatches(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// ---- from zz_issue4251_test.go ----

// TestPersistUserMessageRemoval_GuardsSkipDiskWrite folds the two #4251 pins
// (nil persist session, deleted session) into one table. Both guards return
// before the JSONL append, so with a real store on disk the session file must
// stay byte-identical; the live-session row is the positive control proving the
// harness would see a write. Mutation: dropping either guard -> RED.
func TestPersistUserMessageRemoval_GuardsSkipDiskWrite(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(b *ChatBridge, ses *session.Session)
		wantWrite bool
	}{
		// issue 4251: nil persist session must not panic and must not write.
		{name: "NilPersistSession", setup: func(b *ChatBridge, _ *session.Session) {
			b.mu.Lock()
			b.persistSession = nil
			b.mu.Unlock()
		}},
		// issue 4251: a tombstoned session must not be resurrected by the removal persist.
		{name: "DeletedSessionGuardStillWorks", setup: func(b *ChatBridge, ses *session.Session) {
			b.MarkSessionDeleted(ses.ID)
		}},
		{name: "LiveSessionAppendsRemovalRecord", setup: func(*ChatBridge, *session.Session) {}, wantWrite: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := session.NewJSONLStore(dir)
			if err != nil {
				t.Fatalf("NewJSONLStore: %v", err)
			}
			ses := &session.Session{ID: "ses4251"}
			path := filepath.Join(dir, ses.ID+".jsonl")
			seed := `{"type":"meta","session_id":"ses4251"}` + "\n"
			if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
				t.Fatal(err)
			}
			b := &ChatBridge{sessionStore: store, persistSession: ses}
			tc.setup(b, ses)

			b.persistUserMessageRemoval()

			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("session file vanished: %v", err)
			}
			if wrote := string(got) != seed; wrote != tc.wantWrite {
				t.Fatalf("%s: file changed=%v, want %v (content: %q)", tc.name, wrote, tc.wantWrite, got)
			}
			if tc.wantWrite && !strings.Contains(string(got), `"message_remove"`) {
				t.Fatalf("%s: expected a message_remove record, got %q", tc.name, got)
			}
		})
	}
}

// ---- from zz_issue4619_test.go ----

func newIssue4619Bridge() *ChatBridge {
	return &ChatBridge{
		currentSes: &session.Session{
			ID:       "t4619",
			Vendor:   "zai",
			Endpoint: "https://parent",
			Model:    "glm-5",
		},
		usageTurnIndex: 1,
	}
}

func hostBucketKey() string {
	return session.EndpointStatsKey("zai", "https://parent")
}

func TestIssue4619SubAgentUsageNotBilledToHostEndpoint(t *testing.T) {
	b := newIssue4619Bridge()

	b.recordMetric(metrics.MetricEvent{Type: "llm", Model: "glm-4.5-air", InputTokens: 100})

	if len(b.metricEvents) != 1 || b.metricEvents[0].Model != "glm-4.5-air" {
		t.Fatalf("metricEvents = %+v, want the sub-agent event with its own model", b.metricEvents)
	}
	if got := len(b.currentSes.EndpointMetrics); got != 0 {
		t.Fatalf("sub-agent usage landed in %d endpoint bucket(s); want 0 (must never inflate the host endpoint)", got)
	}
}

func TestIssue4619HostEventLandsInSessionBucket(t *testing.T) {
	b := newIssue4619Bridge()

	b.recordMetric(metrics.MetricEvent{Type: "llm", InputTokens: 50})
	bucket := b.currentSes.EndpointMetrics[hostBucketKey()]
	if len(bucket) != 1 {
		t.Fatalf("host bucket entries = %d, want 1 (attribution of host events is unchanged)", len(bucket))
	}
	if bucket[0].Vendor != "zai" || bucket[0].Endpoint != "https://parent" {
		t.Fatalf("host event attributed to (%q, %q), want session identity", bucket[0].Vendor, bucket[0].Endpoint)
	}
}

func TestIssue4619SelfAttributedEventLandsInOwnBucket(t *testing.T) {
	b := newIssue4619Bridge()

	b.recordMetric(metrics.MetricEvent{Type: "llm", Model: "glm-4.5-air", Vendor: "openai", Endpoint: "https://sub", InputTokens: 7})
	ownKey := session.EndpointStatsKey("openai", "https://sub")
	if got := len(b.currentSes.EndpointMetrics[ownKey]); got != 1 {
		t.Fatalf("self-attributed bucket entries = %d, want 1", got)
	}
	if got := len(b.currentSes.EndpointMetrics[hostBucketKey()]); got != 0 {
		t.Fatalf("self-attributed event also landed in host bucket (%d entries), want 0", got)
	}
}

// ---- from zz_issue4973_test.go ----

const issue4973YAML = `vendor: alpha
endpoint: main
model: modelB
vendors:
  alpha:
    endpoints:
      main:
        protocol: anthropic
        base_url: https://a.example.com
        defaultModel: modelB
  gamma:
    endpoints:
      alt:
        protocol: anthropic
        base_url: https://c.example.com
        defaultModel: modelD
`

// TestIssue4973ProviderSwitchRevertsAfterSync guards the end-to-end path:
// settings save -> UpdateConfig -> ticker reload -> resolved stays on the new
// selection (no revert to the old provider).
func TestIssue4973ProviderSwitchRevertsAfterSync(t *testing.T) {
	if os.Getenv("GGCODE_TEST_SLOW") == "" {
		t.Skip("set GGCODE_TEST_SLOW=1 to run the 2s-ticker reproduction")
	}
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "ggcode.yaml")
	if err := os.WriteFile(mainPath, []byte(issue4973YAML), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}

	cfg, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	SetConfig(cfg)

	if err := UpdateConfig(map[string]interface{}{
		"vendor":   "gamma",
		"endpoint": "alt",
		"model":    "modelD",
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	res1, err := GetResolvedEndpoint()
	if err != nil {
		t.Fatalf("GetResolvedEndpoint #1: %v", err)
	}
	if res1.VendorID != "gamma" || res1.Model != "modelD" {
		t.Fatalf("immediate resolve should be gamma/alt/modelD, got %s/%s/%s", res1.VendorID, res1.EndpointID, res1.Model)
	}

	time.Sleep(3 * time.Second)

	res2, err := GetResolvedEndpoint()
	if err != nil {
		t.Fatalf("GetResolvedEndpoint #2: %v", err)
	}
	if res2.VendorID != "gamma" || res2.Model != "modelD" {
		t.Fatalf("REVERTED (#4973): expected gamma/alt/modelD after ticker, got %s/%s/%s", res2.VendorID, res2.EndpointID, res2.Model)
	}
}

// TestIssue4973BridgeStaleSnapshotRevertsSession reproduces the actual root
// cause: the ChatBridge holds a one-time snapshot of globalCfg; once the
// configFileSync ticker swaps globalCfg for a freshly loaded object, the
// bridge's stale snapshot made OnConfigProviderChanged resolve the OLD
// provider and write it back into the live session (the UI "reverts" to A/B
// right after saving C/D). The refreshConfigSnapshot re-sync fixes it.
func TestIssue4973BridgeStaleSnapshotRevertsSession(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "ggcode.yaml")
	if err := os.WriteFile(mainPath, []byte(issue4973YAML), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}

	cfgOld, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	SetConfig(cfgOld)

	// Bridge captured at startup: snapshot == cfgOld (alpha/main/modelB).
	b := &ChatBridge{cfg: cfgOld}
	ses := &session.Session{Vendor: "alpha", Endpoint: "main", Model: "modelB"}
	b.mu.Lock()
	b.currentSes = ses
	b.mu.Unlock()
	defer SetChatBridge(nil)
	SetChatBridge(b)

	// Simulate an external file change: ticker reloads from disk and replaces
	// globalCfg with a fresh object (same on-disk values, new pointer).
	cfgFresh, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("Load fresh: %v", err)
	}
	SetConfig(cfgFresh)
	if GetGlobalConfig() == cfgOld {
		t.Fatal("test setup: fresh pointer should differ from old snapshot")
	}

	// User saves C/D in settings: UpdateConfig mutates globalCfg (fresh)...
	if err := UpdateConfig(map[string]interface{}{
		"vendor":   "gamma",
		"endpoint": "alt",
		"model":    "modelD",
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	// ...and the app then notifies the bridge.
	b.OnConfigProviderChanged()

	// Without the fix the session was rewritten with the STALE selection.
	b.mu.Lock()
	gotVendor, gotEndpoint, gotModel := ses.Vendor, ses.Endpoint, ses.Model
	b.mu.Unlock()
	if gotVendor != "gamma" || gotEndpoint != "alt" || gotModel != "modelD" {
		t.Fatalf("session reverted to stale selection (#4973): got %s/%s/%s, want gamma/alt/modelD", gotVendor, gotEndpoint, gotModel)
	}
}

// TestIssue4973ModelKeptOnProviderSwitch covers the follow-up report: after
// switching vendor kimi->zai with model glm-5.3 selected in the dropdown, the
// resolved model must be glm-5.3 even when the zai endpoint carries a stale
// SelectedModel (k3-256k from an earlier session).
func TestIssue4973ModelKeptOnProviderSwitch(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "ggcode.yaml")
	yaml := `vendor: kimi
endpoint: main
model: k3-256k
vendors:
  kimi:
    endpoints:
      main:
        protocol: anthropic
        base_url: https://kimi.example.com
        defaultModel: k3-256k
  zai:
    endpoints:
      cn:
        protocol: openai
        base_url: https://api.z.ai/api/coding/paas/v4
        defaultModel: k3-256k
        selectedModel: k3-256k
`
	if err := os.WriteFile(mainPath, []byte(yaml), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	SetConfig(cfg)

	if err := UpdateConfig(map[string]interface{}{
		"vendor":   "zai",
		"endpoint": "cn",
		"model":    "glm-5.3",
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	res, err := GetResolvedEndpoint()
	if err != nil {
		t.Fatalf("GetResolvedEndpoint: %v", err)
	}
	t.Logf("resolved after switch: vendor=%s endpoint=%s model=%s", res.VendorID, res.EndpointID, res.Model)
	if res.VendorID != "zai" {
		t.Fatalf("vendor should be zai, got %s", res.VendorID)
	}
	if res.Model != "glm-5.3" {
		t.Fatalf("model should be glm-5.3 (explicit selection beats endpoint SelectedModel), got %s", res.Model)
	}
}

// TestIssue4973EmptyModelResetsToEndpointDefault covers the reported follow-up:
// the frontend can save a vendor/endpoint switch with model:"" (dropdown left
// on the placeholder). cfg.Model must reset to the new endpoint's selection
// instead of keeping the previous vendor's model string.
func TestIssue4973EmptyModelResetsToEndpointDefault(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "ggcode.yaml")
	yaml := `vendor: kimi
endpoint: main
model: k3-256k
vendors:
  kimi:
    endpoints:
      main:
        protocol: anthropic
        base_url: https://kimi.example.com
        defaultModel: k3-256k
  zai:
    endpoints:
      cn:
        protocol: openai
        base_url: https://api.z.ai/api/coding/paas/v4
        default_model: glm-5.3
        selected_model: glm-5.3
`
	if err := os.WriteFile(mainPath, []byte(yaml), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	SetConfig(cfg)

	// Frontend saved with model:"" (placeholder still selected).
	if err := UpdateConfig(map[string]interface{}{
		"vendor":   "zai",
		"endpoint": "cn",
		"model":    "",
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	res, err := GetResolvedEndpoint()
	if err != nil {
		t.Fatalf("GetResolvedEndpoint: %v", err)
	}
	t.Logf("resolved: vendor=%s endpoint=%s model=%s", res.VendorID, res.EndpointID, res.Model)
	if res.Model != "glm-5.3" {
		t.Fatalf("empty model on vendor switch must reset to endpoint selection glm-5.3, got %s (stale k3-256k leak = #4973)", res.Model)
	}
}

// TestIssue4973SwitchModelPersistsToConfig covers the follow-up: switching the
// model from the main chat view must persist to the config file, not just the
// in-memory cfg and the session metadata. Before the fix a restart resolved
// the stale on-disk model for new sessions.
func TestIssue4973SwitchModelPersistsToConfig(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "ggcode.yaml")
	yaml := `vendor: zai
endpoint: cn
model: glm-5.3
vendors:
  zai:
    api_key: test-key
    endpoints:
      cn:
        protocol: openai
        base_url: https://api.z.ai/api/coding/paas/v4
        default_model: glm-5.3
        models:
          - glm-5.3
          - glm-5.3-flash
`
	if err := os.WriteFile(mainPath, []byte(yaml), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	SetConfig(cfg)

	b := &ChatBridge{cfg: cfg}
	defer SetChatBridge(nil)
	SetChatBridge(b)

	if err := b.SwitchModel("glm-5.3-flash"); err != nil {
		t.Fatalf("SwitchModel: %v", err)
	}

	// In-memory selection switched.
	if b.cfg.Model != "glm-5.3-flash" {
		t.Fatalf("cfg.Model = %q, want glm-5.3-flash", b.cfg.Model)
	}
	// And it must survive on disk (fresh load sees the switched model).
	fresh, err := config.Load(mainPath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if fresh.Model != "glm-5.3-flash" {
		t.Fatalf("on-disk model = %q, want glm-5.3-flash (switch must persist to config, not just session)", fresh.Model)
	}
}

// ---- from zz_issue550_test.go ----

func TestIssue550_ClearCurrentSessionRefusedWhileBusy(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("NewChatBridge unavailable in test env: %v", err)
	}
	cancelled := false
	b.mu.Lock()
	b.cancel = func() { cancelled = true }
	b.finished = false
	b.mu.Unlock()

	before := b.currentRunGeneration()
	if err := b.ClearCurrentSession(); err == nil {
		t.Fatal("E1: ClearCurrentSession must refuse while a run is active")
	}
	if b.currentRunGeneration() != before {
		t.Fatal("E1: refused clear must not bump the generation")
	}

	b.Cancel()
	if !cancelled {
		t.Fatal("E1: Cancel must invoke the installed cancel func")
	}
	if err := b.ClearCurrentSession(); err != nil {
		t.Fatalf("E1: clear after cancel should succeed, got: %v", err)
	}
}

func TestIssue550_AppendLiveErrorGatedByGeneration(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("NewChatBridge unavailable in test env: %v", err)
	}
	gen := b.currentRunGeneration()
	b.appendLiveErrorIfCurrent(gen, "boom")
	b.mu.Lock()
	n1 := len(b.liveHistory)
	b.runGeneration++
	b.mu.Unlock()
	b.appendLiveErrorIfCurrent(gen, "stale leak")
	b.mu.Lock()
	n2 := len(b.liveHistory)
	b.mu.Unlock()
	if n1 != 1 {
		t.Fatalf("E1: current-generation error must be recorded, n1=%d", n1)
	}
	if n2 != 1 {
		t.Fatalf("E1: stale-generation error must be dropped, n2=%d", n2)
	}
}

func TestIssue550_FinishRunRunDoneSuppressedWhenSuperseded(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("NewChatBridge unavailable in test env: %v", err)
	}
	var events []string
	b.OnStreamEvent = func(eventType string, _ json.RawMessage) {
		events = append(events, eventType)
	}

	b.mu.Lock()
	b.runGeneration++
	b.activeRunGen = b.runGeneration
	b.finished = false
	b.mu.Unlock()
	b.mu.Lock()
	b.runGeneration++
	b.mu.Unlock()

	b.finishRun(nil)
	for _, e := range events {
		if e == "run_done" {
			t.Fatal("E1: superseded run must not emit run_done")
		}
	}

	b.mu.Lock()
	b.runGeneration++
	b.activeRunGen = b.runGeneration
	b.finished = false
	b.mu.Unlock()
	b.finishRun(nil)
	found := false
	for _, e := range events {
		if e == "run_done" {
			found = true
		}
	}
	if !found {
		t.Fatal("E1: current run must still emit run_done")
	}
}

func TestIssue550_StartNewSessionCancelsActiveRun(t *testing.T) {
	b, err := NewChatBridge()
	if err != nil {
		t.Skipf("NewChatBridge unavailable in test env: %v", err)
	}
	cancelled := false
	b.mu.Lock()
	b.cancel = func() { cancelled = true }
	b.finished = false
	b.mu.Unlock()

	_, _ = b.StartNewSession()
	if !cancelled {
		t.Fatal("E1: StartNewSession must cancel an active run before clearing")
	}
}

// ---- from zz_issue628_test.go ----

func TestIssue628_RenameSyncsLiveBridgeTitle(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	dir := filepath.Join(tmp, ".ggcode", "sessions")
	id := "sess628rename"
	path := filepath.Join(dir, id+".jsonl")

	now := time.Now()
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", `{"type":"meta","session_id":"`+id+`","title":"Old title","created_at":"`+now.Format(time.RFC3339Nano)+`","updated_at":"`+now.Format(time.RFC3339Nano)+`"}`)
	fmt.Fprintf(&b, "%s\n", `{"type":"message","session_id":"`+id+`","timestamp":"`+now.Format(time.RFC3339Nano)+`","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	bridge, err := NewChatBridge()
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	SetChatBridge(bridge)
	t.Cleanup(func() { SetChatBridge(nil); bridge.Close() })
	if err := bridge.LoadSession(id); err != nil {
		t.Fatalf("LoadSession: %v", err)
	}

	currentTitle := func() string {
		bridge.mu.Lock()
		defer bridge.mu.Unlock()
		if bridge.currentSes == nil {
			return ""
		}
		return bridge.currentSes.Title
	}
	if got := currentTitle(); got != "Old title" {
		t.Fatalf("setup: current title = %q, want %q", got, "Old title")
	}

	if err := RenameSession(id, "New title"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}

	if got := currentTitle(); got != "New title" {
		t.Fatalf("currentSes.Title not synced: got %q, want %q", got, "New title")
	}

	bridge.mu.Lock()
	ses := bridge.currentSes
	store := bridge.sessionStore
	bridge.mu.Unlock()
	if ses == nil || store == nil {
		t.Fatal("setup: bridge lost current session or store")
	}
	if err := store.AppendMetaToDisk(ses); err != nil {
		t.Fatalf("AppendMetaToDisk: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	lastMeta := ""
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, `"type":"meta"`) {
			lastMeta = line
		}
	}
	if !strings.Contains(lastMeta, `"title":"New title"`) {
		t.Fatalf("meta write-back resurrected old title. Last meta record: %s", lastMeta)
	}
}

func TestIssue628_RenameOtherSessionLeavesCurrentAlone(t *testing.T) {
	bridge := &ChatBridge{currentSes: &session.Session{ID: "current-id", Title: "Original"}}

	bridge.syncRenamedTitle("some-other-id", "irrelevant")

	bridge.mu.Lock()
	ses := bridge.currentSes
	bridge.mu.Unlock()
	if ses == nil || ses.Title != "Original" {
		t.Fatalf("non-matching rename leaked into current session title: %+v", ses)
	}

	bridge.syncRenamedTitle("current-id", "Updated")
	bridge.mu.Lock()
	title := bridge.currentSes.Title
	bridge.mu.Unlock()
	if title != "Updated" {
		t.Fatalf("matching rename did not sync: %q", title)
	}
}

// concurrent regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/util"
)

// ---- from issue968_signal_slack_test.go ----

func TestSignalNoteToSelfNotDropped(t *testing.T) {
	adapterCfg := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "signal",
		Extra: map[string]interface{}{
			"account": "+1234567890",
		},
	}
	a, err := newSignalAdapter("test", config.IMConfig{}, adapterCfg, nil)
	if err != nil {
		t.Fatalf("newSignalAdapter: %v", err)
	}

	envelope := map[string]any{
		"syncMessage": map[string]any{
			"sentMessage": map[string]any{
				"destinationNumber": "+1234567890",
				"message":           "remember the milk",
				"timestamp":         float64(1718000000000),
			},
		},
	}
	a.processEnvelope(context.Background(), envelope)

	if got, _ := envelope["sourceNumber"].(string); got != "+1234567890" {
		t.Errorf("sourceNumber = %q, want %q (sender extraction would fail)", got, "+1234567890")
	}
	if got, _ := envelope["sourceName"].(string); got != "Me" {
		t.Errorf("sourceName = %q, want %q", got, "Me")
	}

	a.mu.RLock()
	_, marked := a.seen[1718000000000]
	a.mu.RUnlock()
	if !marked {
		t.Error("note-to-self message was dropped before dedup marking (sender extraction failed)")
	}
}

func TestSignalNoteToSelfEchoSuppressionStillWorks(t *testing.T) {
	adapterCfg := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "signal",
		Extra: map[string]interface{}{
			"account": "+1234567890",
		},
	}
	a, _ := newSignalAdapter("test", config.IMConfig{}, adapterCfg, nil)

	const ts = int64(1718000000999)
	a.addSentTimestamp(ts)
	envelope := map[string]any{
		"syncMessage": map[string]any{
			"sentMessage": map[string]any{
				"destinationNumber": "+1234567890",
				"message":           "echo of our own send",
				"timestamp":         float64(ts),
			},
		},
	}
	a.processEnvelope(context.Background(), envelope)

	a.mu.RLock()
	_, marked := a.seen[ts]
	a.mu.RUnlock()
	if marked {
		t.Error("echo-suppressed self-send should not be marked as inbound")
	}
}

func TestSignalGroupSyncSelfBypassAllowedUsers(t *testing.T) {
	adapterCfg := config.IMAdapterConfig{
		Enabled:  true,
		Platform: "signal",
		Extra: map[string]interface{}{
			"account":         "+1234567890",
			"allowed_users":   "+9999999999",
			"group_allowlist": "*",
		},
	}
	a, _ := newSignalAdapter("test", config.IMConfig{}, adapterCfg, nil)

	const ts = int64(1718000001234)
	envelope := map[string]any{
		"syncMessage": map[string]any{
			"sentMessage": map[string]any{
				"groupInfo": map[string]any{"groupId": "group-abc"},
				"message":   "synced from my phone",
				"timestamp": float64(ts),
			},
		},
	}
	a.processEnvelope(context.Background(), envelope)

	a.mu.RLock()
	_, marked := a.seen[ts]
	a.mu.RUnlock()
	if !marked {
		t.Error("group sync from own account was dropped by allowed_users filter")
	}
}

func TestSlackAckForEnvelopeWithoutResponsePayload(t *testing.T) {

	if _, ok := slackAckForEnvelope(""); ok {
		t.Error("empty envelope_id should not produce an ack")
	}

	ack, ok := slackAckForEnvelope("16d5332e-XXXX")
	if !ok {
		t.Fatal("envelope with accepts_response_payload=false must be acked")
	}
	var decoded map[string]any
	if err := json.Unmarshal(ack, &decoded); err != nil {
		t.Fatalf("ack frame is not valid JSON: %v", err)
	}
	if got, _ := decoded["envelope_id"].(string); got != "16d5332e-XXXX" {
		t.Errorf("ack envelope_id = %q, want %q", got, "16d5332e-XXXX")
	}
}

func TestSlackMarkSeenDedup(t *testing.T) {
	a := &slackAdapter{name: "test", seen: make(map[string]time.Time)}

	if !a.markSeenDedup("C111", "1718000000.000100") {
		t.Error("first delivery must be processed")
	}
	if a.markSeenDedup("C111", "1718000000.000100") {
		t.Error("duplicate (channel, ts) must be dropped")
	}
	if a.markSeenDedup("C111", "1718000000.000100") {
		t.Error("third delivery of the same (channel, ts) must be dropped")
	}

	if !a.markSeenDedup("C222", "1718000000.000100") {
		t.Error("same ts in another channel must be processed")
	}

	if !a.markSeenDedup("C111", "1718000000.000200") {
		t.Error("new ts in same channel must be processed")
	}

	if !a.markSeenDedup("", "1718000000.000300") {
		t.Error("empty channel should pass through (no dedup key)")
	}
	if !a.markSeenDedup("C111", "") {
		t.Error("empty ts should pass through (no dedup key)")
	}

	a.mu.RLock()
	n := len(a.seen)
	a.mu.RUnlock()
	if n != 3 {
		t.Errorf("seen table size = %d, want 3 (empty ids are not keyed)", n)
	}
}

func TestSlackMarkSeenDedup_Concurrent(t *testing.T) {
	a := &slackAdapter{name: "test", seen: make(map[string]time.Time)}
	const workers = 16
	first := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if a.markSeenDedup("C333", "1718000000.555500") {
				first <- struct{}{}
			}
		}()
	}
	wg.Wait()
	close(first)
	wins := 0
	for range first {
		wins++
	}
	if wins != 1 {
		t.Errorf("exactly one goroutine should win the race, got %d", wins)
	}
	a.mu.RLock()
	n := len(a.seen)
	a.mu.RUnlock()
	if n != 1 {
		t.Errorf("seen table size = %d, want exactly 1 entry for concurrent same-key deliveries", n)
	}
}

// ---- from zz_issue1565_test.go ----

func TestIssue1565PacePrivMsgSpacesConcurrentSends(t *testing.T) {
	a := &twitchAdapter{nick: "bot"}
	a.lastPrivMsgAt = time.Now().Add(-time.Minute)
	var wg sync.WaitGroup
	got := make([]time.Time, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := a.pacePrivMsg(context.Background()); err != nil {
				t.Errorf("pace: %v", err)
			}
			got[i] = time.Now()
		}(i)
	}
	wg.Wait()
	first, second := got[0], got[1]
	if second.Before(first) {
		first, second = second, first
	}
	if gap := second.Sub(first); gap < 1200*time.Millisecond {
		t.Fatalf("concurrent acquisitions must be spaced ~1500ms, got %v", gap)
	}
}

func TestIssue1565ExitPlanDetailFallback(t *testing.T) {
	tr := &ToolResultInfo{
		ToolName: "exit_plan_mode",
		Detail:   "Plan: refactor the adapter layer",
	}
	if got := formatToolResultText(tr); got != "Plan: refactor the adapter layer" {
		t.Fatalf("plan notification must surface Detail directly, got %q", got)
	}

	tr2 := &ToolResultInfo{
		ToolName: "exit_plan_mode",
		Args:     `{"plan":"from-args"}`,
		Detail:   "display text",
	}
	if got := formatToolResultText(tr2); got != "from-args" {
		t.Fatalf("Args plan must win, got %q", got)
	}
}

// ---- from zz_issue2744_test.go ----

func TestIssue2744CallbackQueryDeduplicatedOnRedelivery(t *testing.T) {
	var answers int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/botT/answerCallbackQuery" {
			atomic.AddInt32(&answers, 1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a := &tgAdapter{
		name:       "probe",
		httpClient: util.NewInsecureAwareClient(5 * time.Second),
		botToken:   "T",
		apiBase:    srv.URL,
		seen:       make(map[int]time.Time),
	}
	upd := map[string]any{
		"update_id":      1001,
		"callback_query": map[string]any{"id": "cb1"},
	}

	a.handleUpdate(context.Background(), upd)
	a.mu.RLock()
	_, recorded := a.seen[1001]
	a.mu.RUnlock()
	if !recorded {
		t.Fatalf("callback_query update was not recorded by seenUpdate dedup")
	}

	a.handleUpdate(context.Background(), upd)
	time.Sleep(300 * time.Millisecond)
	if got := atomic.LoadInt32(&answers); got != 1 {
		t.Fatalf("redelivered callback re-executed handler: answerCallbackQuery called %d times, want 1", got)
	}
}

func TestIssue2744PublishStateConcurrentBotUsername(t *testing.T) {

	mgr := &Manager{
		currentBindings: make(map[string]*ChannelBinding),
		adapters:        make(map[string]AdapterState),
	}
	a := &tgAdapter{
		name:    "probe",
		manager: mgr,
		seen:    make(map[int]time.Time),
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			a.mu.Lock()
			a.botUsername = fmt.Sprintf("bot%d", i)
			a.mu.Unlock()
		}
	}()

	for i := 0; i < 500; i++ {
		a.publishState(true, "connected", "")
	}
	wg.Wait()

	a.publishState(true, "connected", "")

	mgr.mu.RLock()
	st, ok := mgr.adapters["probe"]
	mgr.mu.RUnlock()
	if !ok || st.ContactURI != "https://t.me/bot499" {
		t.Fatalf("publishState did not record final state: %+v (ok=%v)", st, ok)
	}
}

// ---- from zz_issue954_test.go ----

func TestIMEmitterConcurrentEmitAndTyping(t *testing.T) {
	mgr := NewManager()
	sink := &namedCaptureSink{name: "telegram"}
	mgr.RegisterSink(sink)
	mgr.currentBindings["telegram"] = &ChannelBinding{Adapter: "telegram", ChannelID: "ch1"}
	e := NewIMEmitter(mgr, "en", t.TempDir())

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				e.EmitText("hello concurrent")
				e.EmitStatus("working")
				e.EmitUserTextExcept("echo", "telegram")
				e.TriggerTyping()
			}
		}()
	}
	wg.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(sink.events()) >= 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no events drained by emitter dispatcher after concurrent emits")
}

func TestIMEmitterCloseDrainsAndIsIdempotent(t *testing.T) {
	mgr := NewManager()
	sink := &namedCaptureSink{name: "telegram"}
	mgr.RegisterSink(sink)
	mgr.currentBindings["telegram"] = &ChannelBinding{Adapter: "telegram", ChannelID: "ch1"}
	e := NewIMEmitter(mgr, "en", t.TempDir())

	e.EmitText("before close")
	e.Close()
	e.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(sink.events()) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if evs := sink.events(); len(evs) < 1 {
		t.Fatalf("buffered event not drained before dispatcher exit; got %d events", len(evs))
	}

	e.EmitText("after close")
	e.TriggerTyping()
}

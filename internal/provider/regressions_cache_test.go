// cache regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/topcheer/ggcode/internal/config"
)

// ---- from issue1287_test.go ----

func TestIssue1287_GLM4ExactOnly(t *testing.T) {
	if got := LookupKnownModelContextWindow("glm-4"); got != 128_000 {
		t.Fatalf("bare glm-4 must keep its own window, got %d", got)
	}
	for _, victim := range []string{"glm-4.5", "glm-4.5-air", "glm-4.6", "glm-4.7", "glm-5"} {
		if got := LookupKnownModelContextWindow(victim); got != 0 {
			t.Fatalf("#1287: %s hijacked into legacy glm-4 window %d - must fall through to probe (0)", victim, got)
		}
	}

	if got := LookupKnownModelContextWindow("glm-4-plus"); got != 128_000 {
		t.Fatalf("glm-4-plus lost its entry: %d", got)
	}
	if got := LookupKnownModelContextWindow("glm-4-long"); got != 1_000_000 {
		t.Fatalf("glm-4-long lost its entry: %d", got)
	}
}

func TestIssue1287_QwenCoderProbed(t *testing.T) {

	if got := LookupKnownModelContextWindow("qwen3-coder-plus"); got != 0 {
		t.Fatalf("#1287: qwen3-coder-plus adopted %d - must be probed, not pinned to the 131K family entry", got)
	}

	if got := LookupKnownModelContextWindow("qwen3-235b-a22b"); got != 131_072 {
		t.Fatalf("qwen3-235b-a22b must keep the family window, got %d", got)
	}
}

func TestIssue1287_DeepSeekExactOnly(t *testing.T) {
	for _, bare := range []string{"deepseek-chat", "deepseek-v3"} {
		if got := LookupKnownModelContextWindow(bare); got != 64_000 {
			t.Fatalf("bare %s must keep its window, got %d", bare, got)
		}
	}
	for _, victim := range []string{"deepseek-chat-v3.2", "deepseek-v3.2"} {
		if got := LookupKnownModelContextWindow(victim); got != 0 {
			t.Fatalf("#1287: %s hijacked into the 64K legacy window %d - must fall through to probe", victim, got)
		}
	}

	if got := LookupKnownModelContextWindow("deepseek-r1-0528"); got != 64_000 {
		t.Fatalf("deepseek-r1-0528 lost its family window: %d", got)
	}
}

func TestIssue1287_GPT4ExactMigration(t *testing.T) {

	if got := LookupKnownModelContextWindow("gpt-4"); got != 8_192 {
		t.Fatalf("bare gpt-4 exact window changed: %d", got)
	}
	if got := LookupKnownModelContextWindow("gpt-4o-2024-08-06"); got != 128_000 {
		t.Fatalf("gpt-4o dated variant must keep prefix match: %d", got)
	}
}

func TestIssue1287_ProbeCachePoisonPurged(t *testing.T) {

	for _, poisoned := range []string{"qwen3-coder-plus", "deepseek-chat-v3.2", "glm-4.6", "gpt-4-32k"} {
		if !lookupKnownRetiredFamilyHijack(poisoned) {
			t.Fatalf("%s must be treated as a retired-family hijack victim", poisoned)
		}
	}
	for _, keep := range []string{"qwen3-235b-a22b", "glm-4-plus", "gpt-4o", "deepseek-r1", "claude-sonnet-4", "mystery-model"} {
		if lookupKnownRetiredFamilyHijack(keep) {
			t.Fatalf("%s must NOT be dropped (table-covered or unrelated)", keep)
		}
	}

	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	_ = dir
	v2JSON := `{
  "version": 2,
  "entries": {
    "zhipu|https://api.z.ai|glm-4.6": 128000,
    "zhipu|https://api.z.ai|glm-4-plus": 128000,
    "alibaba|https://x|qwen3-coder-plus": 131072,
    "alibaba|https://x|qwen3-235b-a22b": 131072,
    "deepseek|https://x|deepseek-chat-v3.2": 64000,
    "openai|https://x|gpt-4o": 128000
  }
}`
	path := filepath.Join(config.ConfigDir(), "state", "context_windows.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(v2JSON), 0o644); err != nil {
		t.Fatal(err)
	}
	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	if got := LookupProbeCache("zhipu|https://api.z.ai|glm-4.6"); got != 0 {
		t.Fatalf("poisoned glm-4.6 entry survived v3 migration: %d", got)
	}
	if got := LookupProbeCache("alibaba|https://x|qwen3-coder-plus"); got != 0 {
		t.Fatalf("poisoned qwen3-coder-plus entry survived: %d", got)
	}
	if got := LookupProbeCache("deepseek|https://x|deepseek-chat-v3.2"); got != 0 {
		t.Fatalf("poisoned deepseek-chat-v3.2 entry survived: %d", got)
	}
	for _, keepKey := range []string{
		"zhipu|https://api.z.ai|glm-4-plus",
		"alibaba|https://x|qwen3-235b-a22b",
		"openai|https://x|gpt-4o",
	} {
		if got := LookupProbeCache(keepKey); got == 0 {
			t.Fatalf("legitimate entry %s was wrongly dropped by migration", keepKey)
		}
	}
}

// ---- from zz_issue1168_test.go ----

func zz1168RunStream(t *testing.T, sse string) (input, output, cacheWrite, cacheRead int) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sse)
	}))
	defer server.Close()

	p := NewAnthropicProviderWithBaseURL("test-key", "test-model", 9999, server.URL)
	ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream returned error: %v", err)
	}

	var done *StreamEvent
	timeout := time.After(30 * time.Second)
loop:
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				break loop
			}
			if ev.Type == StreamEventError {
				t.Fatalf("unexpected stream error: %v", ev.Error)
			}
			if ev.Type == StreamEventDone {
				done = &ev
			}
		case <-timeout:
			t.Fatal("stream did not finish within 30s")
		}
	}
	if done == nil {
		t.Fatal("no Done event on stream")
	}
	if done.Usage == nil {
		t.Fatal("Done event has nil Usage")
	}
	return done.Usage.InputTokens, done.Usage.OutputTokens, done.Usage.CacheWrite, done.Usage.CacheRead
}

func TestZZIssue1168_DuplicateMessageStartDoesNotZeroCache(t *testing.T) {
	sse := "" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":100,\"output_tokens\":1,\"cache_creation_input_tokens\":10,\"cache_read_input_tokens\":20}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"cache_creation_input_tokens\":0,\"cache_read_input_tokens\":0}}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	_, _, cacheWrite, cacheRead := zz1168RunStream(t, sse)
	if cacheWrite != 10 {
		t.Fatalf("CacheWrite = %d, want 10 (duplicate message_start with zeroed usage must not clobber)", cacheWrite)
	}
	if cacheRead != 20 {
		t.Fatalf("CacheRead = %d, want 20 (duplicate message_start with zeroed usage must not clobber)", cacheRead)
	}
}

func TestZZIssue1168_OutOfOrderDeltaBeforeMessageStart(t *testing.T) {
	sse := "" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{},\"usage\":{\"input_tokens\":99,\"output_tokens\":2,\"cache_creation_input_tokens\":7,\"cache_read_input_tokens\":9}}\n\n" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"cache_creation_input_tokens\":0,\"cache_read_input_tokens\":0}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	_, _, cacheWrite, cacheRead := zz1168RunStream(t, sse)
	if cacheWrite != 7 {
		t.Fatalf("CacheWrite = %d, want 7 (out-of-order zeroed message_start must not clobber)", cacheWrite)
	}
	if cacheRead != 9 {
		t.Fatalf("CacheRead = %d, want 9 (out-of-order zeroed message_start must not clobber)", cacheRead)
	}
}

func TestZZIssue1168_NonZeroMessageStartStillUpdates(t *testing.T) {
	sse := "" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":100,\"output_tokens\":1,\"cache_creation_input_tokens\":10,\"cache_read_input_tokens\":20}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":110,\"output_tokens\":1,\"cache_creation_input_tokens\":30,\"cache_read_input_tokens\":40}}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	input, _, cacheWrite, cacheRead := zz1168RunStream(t, sse)
	if cacheWrite != 30 {
		t.Fatalf("CacheWrite = %d, want 30 (non-zero message_start must still update)", cacheWrite)
	}
	if cacheRead != 40 {
		t.Fatalf("CacheRead = %d, want 40 (non-zero message_start must still update)", cacheRead)
	}
	if input != 100 {
		t.Fatalf("InputTokens = %d, want 100 (#722 guard keeps first non-zero input)", input)
	}
}

// ---- from zz_issue1198_test.go ----

func TestIssue1198_Sub128KCachePersists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(config.ConfigDir(), "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	cacheJSON := `{
  "version": 2,
  "entries": {
    "vendor|url|tiny-model": 8192,
    "vendor|url|normal-model": 200000
  }
}`
	cachePath := filepath.Join(dir, "context_windows.json")
	if err := os.WriteFile(cachePath, []byte(cacheJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	tinyModel := LookupProbeCache("vendor|url|tiny-model")
	if tinyModel != 8192 {
		t.Errorf("sub-128K entry was dropped: got %d, want 8192", tinyModel)
	}

	normalModel := LookupProbeCache("vendor|url|normal-model")
	if normalModel != 200_000 {
		t.Errorf("normal entry incorrect: got %d, want 200000", normalModel)
	}
}

func TestIssue1198_LegacyCacheMigration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(config.ConfigDir(), "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	legacyJSON := `{
  "vendor|url|legacy64k": 64000,
  "vendor|url|legacy100k": 100000,
  "vendor|url|claude": 200000
}`
	cachePath := filepath.Join(dir, "context_windows.json")
	if err := os.WriteFile(cachePath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	legacy64k := LookupProbeCache("vendor|url|legacy64k")
	if legacy64k != 0 {
		t.Errorf("legacy 64K entry survived migration: got %d, want 0", legacy64k)
	}

	legacy100k := LookupProbeCache("vendor|url|legacy100k")
	if legacy100k != 0 {
		t.Errorf("legacy 100K entry survived migration: got %d, want 0", legacy100k)
	}

	claude := LookupProbeCache("vendor|url|claude")
	if claude != 200_000 {
		t.Errorf("claude entry incorrect after migration: got %d, want 200000", claude)
	}

	data, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	dataStr := string(data)
	if !containsJSONString(dataStr, "version") {
		t.Error("cache file was not upgraded to include version field")
	}
	if !containsJSONString(dataStr, fmt.Sprintf(`"version": %d`, probeCacheVersion)) {
		t.Error("cache file version is not current after migration")
	}
}

func TestIssue1198_CacheVersionDowngrade(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(config.ConfigDir(), "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	v1JSON := `{
  "version": 1,
  "entries": {
    "vendor|url|old64k": 64000,
    "vendor|url|good-model": 200000
  }
}`
	cachePath := filepath.Join(dir, "context_windows.json")
	if err := os.WriteFile(cachePath, []byte(v1JSON), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	old64k := LookupProbeCache("vendor|url|old64k")
	if old64k != 0 {
		t.Errorf("v1 sub-128K entry survived migration: got %d, want 0", old64k)
	}

	goodModel := LookupProbeCache("vendor|url|good-model")
	if goodModel != 200_000 {
		t.Errorf("good model entry incorrect after migration: got %d, want 200000", goodModel)
	}

	data, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	dataStr := string(data)
	if !containsJSONString(dataStr, fmt.Sprintf(`"version": %d`, probeCacheVersion)) {
		t.Error("cache version was not updated by migration")
	}
}

func TestIssue1198_InferSub128KThenSurviveReload(t *testing.T) {
	resetProbeCacheForTest(t)

	err := errors.New("maximum context length is 8192 tokens")
	var setMax int
	probeKey := "vendor|url|tiny-model"

	result := InferContextWindowFromError(
		err,
		10_000,
		200_000,
		probeKey,
		func(n int) { setMax = n },
	)

	if result != 8192 {
		t.Errorf("expected 8192, got %d", result)
	}
	if setMax != 8192 {
		t.Errorf("setMax called with %d, want 8192", setMax)
	}

	cached := LookupProbeCache(probeKey)
	if cached != 8192 {
		t.Errorf("cache = %d, want 8192", cached)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	reloaded := LookupProbeCache(probeKey)
	if reloaded != 8192 {
		t.Errorf("after reload, cache = %d, want 8192", reloaded)
	}
}

func containsJSONString(s, substr string) bool {
	return len(s) > 0 && len(substr) > 0 && indexOfSubstring(s, substr) >= 0
}

func indexOfSubstring(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// ---- from zz_issue3066_test.go ----

func TestIssue3066_CloneWithModelKeepsSamplingOverride(t *testing.T) {
	p := &AnthropicProvider{}
	p.SetSamplingOverride(&SamplingOverride{MaxTokens: 1234, StopSequences: []string{"END"}, Temperature: 0.7})

	clone, ok := p.CloneWithModel("claude-other").(*AnthropicProvider)
	if !ok {
		t.Fatal("clone is not *AnthropicProvider")
	}
	ov := clone.SamplingOverride()
	if ov == nil {
		t.Fatal("clone dropped samplingOverride (V1): nil after clone")
	}
	if ov.MaxTokens != 1234 || len(ov.StopSequences) != 1 || ov.StopSequences[0] != "END" || ov.Temperature != 0.7 {
		t.Fatalf("clone samplingOverride corrupted: %+v", ov)
	}

	if pov := p.SamplingOverride(); pov == nil || pov.MaxTokens != 1234 {
		t.Fatal("clone leaked back into parent override")
	}
}

func TestIssue3066_FilesCacheEntryExpires(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	data, _ := base64.StdEncoding.DecodeString(testTinyPNG)
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])

	u.mu.Lock()
	u.cache[key] = filesCacheEntry{fileID: "file_stale", uploadedAt: time.Now().Add(-filesCacheTTL - time.Minute)}
	u.mu.Unlock()

	if id, ok := u.resolve(context.Background(), "image/png", data); ok {
		t.Fatalf("expired cache entry served: file_id %q (V2)", id)
	}
	u.mu.Lock()
	n := len(u.cache)
	u.mu.Unlock()
	if n != 0 {
		t.Fatalf("expired entry not evicted: cache size %d (V2)", n)
	}

	u.mu.Lock()
	u.cache[key] = filesCacheEntry{fileID: "file_fresh", uploadedAt: time.Now()}
	u.mu.Unlock()
	if id, ok := u.resolve(context.Background(), "image/png", data); !ok || id != "file_fresh" {
		t.Fatalf("fresh cache entry missed: (%q, %v)", id, ok)
	}
}

func TestIssue3066_NoteFailure413PerHashNotEndpoint(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	u.noteFailure("k1", &anthropic.Error{StatusCode: 413})

	u.mu.Lock()
	broken := u.endpointBroken
	failedN := len(u.failed)
	u.mu.Unlock()
	if broken {
		t.Fatal("413 marked endpoint broken for provider lifetime (V3)")
	}
	if failedN != 1 {
		t.Fatalf("413 not recorded as per-hash transient: failed=%d (V3)", failedN)
	}

	other := []byte("zz-other-content-bytes")
	if _, ok := u.resolve(context.Background(), "image/png", other); ok {
		t.Fatal("unexpected upload success without network")
	}
	u.mu.Lock()
	broken = u.endpointBroken
	u.mu.Unlock()
	if broken {
		t.Fatal("resolve path treated 413-poisoned uploader as endpoint-dead (V3)")
	}
}

func TestIssue3066_NoteFailure404Permanent(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	u.noteFailure("k1", &anthropic.Error{StatusCode: 404})
	u.mu.Lock()
	broken := u.endpointBroken
	u.mu.Unlock()
	if !broken {
		t.Fatal("404 (no /v1/files route) must stay permanent (V3)")
	}
}

func TestIssue3066_NoteFailure400AfterSuccessTransient(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	u.mu.Lock()
	u.uploads = 1
	u.mu.Unlock()
	u.noteFailure("k2", &anthropic.Error{StatusCode: 400})
	u.mu.Lock()
	broken := u.endpointBroken
	failedN := len(u.failed)
	u.mu.Unlock()
	if broken {
		t.Fatal("content-level 400 after a success disabled the endpoint (V3)")
	}
	if failedN != 1 {
		t.Fatalf("content-level 400 not per-hash: failed=%d (V3)", failedN)
	}
}

func TestIssue3066_OnRejectedHoldsInvariant(t *testing.T) {
	c := &adaptiveCap{key: "zz-issue3066", lo: 4096}
	c.cur.Store(4096)
	c.OnRejected(0)
	if got := c.cur.Load(); got < c.lo {
		t.Fatalf("invariant broken: cur=%d < lo=%d (V4)", got, c.lo)
	}

	c2 := &adaptiveCap{key: "zz-issue3066b", lo: 100}
	c2.cur.Store(10000)
	c2.OnRejected(4096)
	if got := c2.cur.Load(); got != 4096 {
		t.Fatalf("parsed-limit path regressed: cur=%d, want 4096", got)
	}
}

// ---- from zz_issue4230_test.go ----

func TestIssue4230_PayloadContentOrderFidelity(t *testing.T) {
	payload := &responsesPayload{
		Output: []json.RawMessage{
			json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Let me check that."}]}`),
			json.RawMessage(`{"type":"function_call","call_id":"call_1","name":"grep","arguments":"{\"pattern\":\"x\"}"}`),
		},
	}
	resp := chatResponseFromPayload(payload)
	if len(resp.Message.Content) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(resp.Message.Content))
	}
	if resp.Message.Content[0].Type != "text" {
		t.Fatalf("block 0 must be text (generation order), got %s", resp.Message.Content[0].Type)
	}
	if resp.Message.Content[1].Type != "tool_use" {
		t.Fatalf("block 1 must be tool_use, got %s", resp.Message.Content[1].Type)
	}
}

func TestIssue4230_UsageCacheReadDecoded(t *testing.T) {
	payload := &responsesPayload{}
	if err := json.Unmarshal([]byte(`{"usage":{"input_tokens":100,"output_tokens":5,"input_tokens_details":{"cached_tokens":80}}}`), &payload); err != nil {
		t.Fatal(err)
	}
	resp := chatResponseFromPayload(payload)
	if resp.Usage.CacheRead != 80 {
		t.Fatalf("CacheRead must decode input_tokens_details.cached_tokens, got %d", resp.Usage.CacheRead)
	}
}

// ---- from zz_issue4665_test.go ----

func issue4665CountingServer(hits *atomic.Int32, models string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(models))
	}))
}

func issue4665Port(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	return u.Port()
}

func TestIssue4665DifferentPortSameHostDoesNotShare(t *testing.T) {
	resetModelDiscoveryCacheForTests(t)
	var hitsA, hitsB atomic.Int32
	srvA := issue4665CountingServer(&hitsA, `{"data":[{"id":"ollama-model"}]}`)
	defer srvA.Close()
	srvB := issue4665CountingServer(&hitsB, `{"data":[{"id":"lmstudio-model"}]}`)
	defer srvB.Close()

	_, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		VendorID: "custom", EndpointID: "oa", Protocol: "openai",
		BaseURL: srvA.URL + "/v1", APIKey: "k",
	})
	if err != nil {
		t.Fatalf("discover A: %v", err)
	}
	b, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		VendorID: "custom", EndpointID: "lm", Protocol: "openai",
		BaseURL: srvB.URL + "/v1", APIKey: "k",
	})
	if err != nil {
		t.Fatalf("discover B: %v", err)
	}

	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("hits A=%d B=%d, want 1/1 (different ports must not share cache)", hitsA.Load(), hitsB.Load())
	}
	if len(b) != 1 || b[0] != "lmstudio-model" {
		t.Fatalf("endpoint B got %v, want its own [lmstudio-model] (not A's list)", b)
	}
}

func TestIssue4665DifferentPathSameHostPortDoesNotShare(t *testing.T) {
	resetModelDiscoveryCacheForTests(t)
	var hitsA, hitsB atomic.Int32
	srvA := issue4665CountingServer(&hitsA, `{"data":[{"id":"upstream-a-model"}]}`)
	defer srvA.Close()
	srvB := issue4665CountingServer(&hitsB, `{"data":[{"id":"upstream-b-model"}]}`)
	defer srvB.Close()

	_, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		VendorID: "custom", EndpointID: "oa", Protocol: "openai",
		BaseURL: "http://127.0.0.1:" + issue4665Port(t, srvA) + "/oa", APIKey: "k",
	})
	if err != nil {
		t.Fatalf("discover /oa: %v", err)
	}
	b, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		VendorID: "custom", EndpointID: "gw", Protocol: "openai",
		BaseURL: "http://127.0.0.1:" + issue4665Port(t, srvB) + "/gw", APIKey: "k",
	})
	if err != nil {
		t.Fatalf("discover /gw: %v", err)
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("hits A=%d B=%d, want 1/1 (different paths must not share cache)", hitsA.Load(), hitsB.Load())
	}
	if len(b) != 1 || b[0] != "upstream-b-model" {
		t.Fatalf("path-split endpoint got %v, want its own [upstream-b-model]", b)
	}
}

func TestIssue4665SameHostPortPathSharesAcrossProtocols(t *testing.T) {
	resetModelDiscoveryCacheForTests(t)
	var hits atomic.Int32
	srv := issue4665CountingServer(&hits, `{"data":[{"id":"oneapi-shared"}]}`)
	defer srv.Close()

	first, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		VendorID: "custom", EndpointID: "openai", Protocol: "openai",
		BaseURL: srv.URL + "/v1", APIKey: "k",
	})
	if err != nil {
		t.Fatalf("discover openai: %v", err)
	}
	second, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		VendorID: "custom", EndpointID: "anthropic", Protocol: "anthropic",
		BaseURL: srv.URL + "/v1", APIKey: "k",
	})
	if err != nil {
		t.Fatalf("discover anthropic: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1 (oneapi form: same host:port+path shares across protocols)", hits.Load())
	}
	if len(second) != 1 || second[0] != "oneapi-shared" {
		t.Fatalf("shared registry read = %v", second)
	}
	_ = first
}

func TestIssue4665CacheKeyComponents(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		same bool
	}{
		{"same url", "https://gw.io/v1", "https://gw.io/v1", true},
		{"trailing slash", "https://gw.io/v1/", "https://gw.io/v1", true},
		{"case-insensitive host", "https://GW.io/v1", "https://gw.io/v1", true},
		{"different path", "https://gw.io/oa", "https://gw.io/gw", false},
		{"different port", "https://gw.io:8080/v1", "https://gw.io:9090/v1", false},
		{"explicit vs default port", "https://gw.io:443/v1", "https://gw.io/v1", true},
		{"path case-sensitive", "https://gw.io/OA", "https://gw.io/oa", false},
	}
	for _, c := range cases {
		ka := modelDiscoveryCacheKey(&config.ResolvedEndpoint{VendorID: "custom", BaseURL: c.a})
		kb := modelDiscoveryCacheKey(&config.ResolvedEndpoint{VendorID: "custom", BaseURL: c.b})
		if (ka == kb) != c.same {
			t.Errorf("%s: keys %q vs %q, same=%v want %v", c.name, ka, kb, ka == kb, c.same)
		}
	}
}

// ---- from zz_issue_effort_cache_flap_test.go ----

func TestEstablishedCarrierSurvivesTransientDeviation(t *testing.T) {
	p := newCarrierProvider()
	p.beginEffortTracking()
	p.beginEffortTracking()

	p.SetReasoningEffort("low")
	p.beginEffortTracking()
	params := p.buildParams(context.Background(), nil, nil)
	if params.OutputConfig.Effort != anthropic.OutputConfigEffortHigh {
		t.Fatalf("transient deviation flipped the carrier: %q, want high", params.OutputConfig.Effort)
	}
}

func TestAdaptiveBypassLatchesFirstEffort(t *testing.T) {
	p := &AnthropicProvider{maxTokens: 64000, thinkingMode: "adaptive"}
	p.effortCarrier.Store(true)

	seen := []string{}
	for _, level := range []string{"low", "high", "low", "medium", "high"} {
		p.SetReasoningEffort(level)
		p.beginEffortTracking()
		params := p.buildParams(context.Background(), nil, nil)
		seen = append(seen, string(params.OutputConfig.Effort))
	}
	for i, got := range seen {
		if got != "low" {
			t.Fatalf("wire effort flapped: %v (round %d = %q, want constant low)", seen, i, got)
		}
	}
}

func TestAdaptiveLatchYieldsToEstablishedCarrier(t *testing.T) {
	p := &AnthropicProvider{maxTokens: 64000, thinkingMode: "adaptive"}
	p.effortCarrier.Store(true)
	p.SetReasoningEffort("low")
	p.beginEffortTracking()
	p.buildParams(context.Background(), nil, nil)

	p.SetReasoningEffort("high")
	p.beginEffortTracking()
	p.beginEffortTracking()
	params := p.buildParams(context.Background(), nil, nil)
	if params.OutputConfig.Effort != anthropic.OutputConfigEffortHigh {
		t.Fatalf("established carrier must beat the latch: %q, want high", params.OutputConfig.Effort)
	}
}

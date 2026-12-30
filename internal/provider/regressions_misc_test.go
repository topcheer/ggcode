// misc regression pins, consolidated from the per-issue test files named in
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
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	openai "github.com/sashabaranov/go-openai"
	"github.com/topcheer/ggcode/internal/config"
)

// ---- from issue1286_test.go ----

func TestIssue1286_AllZeroUsageKeepsAccumulated(t *testing.T) {
	cur := &TokenUsage{InputTokens: 100, OutputTokens: 50, PromptTokensTotal: 100, CacheRead: 7}
	got := applyOpenAIUsage(cur, openai.Usage{})
	if got != cur {
		t.Fatal("all-zero usage must return the accumulated usage unchanged")
	}
	if got.InputTokens != 100 || got.OutputTokens != 50 || got.CacheRead != 7 {
		t.Fatalf("accumulated fields clobbered: %+v", got)
	}
}

func TestIssue1286_AllZeroOnNilStaysNil(t *testing.T) {

	if got := applyOpenAIUsage(nil, openai.Usage{PromptTokens: 0, CompletionTokens: 0}); got != nil {
		t.Fatalf("all-zero-only stream must keep usage nil, got %+v", got)
	}
}

func TestIssue1286_ZeroFieldsDoNotClobberPartialValues(t *testing.T) {

	cur := applyOpenAIUsage(nil, openai.Usage{PromptTokens: 120})
	if cur == nil || cur.InputTokens != 120 || cur.OutputTokens != 0 {
		t.Fatalf("first chunk: %+v", cur)
	}
	cur = applyOpenAIUsage(cur, openai.Usage{CompletionTokens: 80})
	if cur.InputTokens != 120 || cur.OutputTokens != 80 {
		t.Fatalf("field-wise merge failed: %+v", cur)
	}

	cur = applyOpenAIUsage(cur, openai.Usage{CompletionTokens: 90})
	if cur.InputTokens != 120 || cur.OutputTokens != 90 {
		t.Fatalf("zero field clobbered accumulated value: %+v", cur)
	}
}

func TestIssue1286_RealUsageStillOverwrites(t *testing.T) {
	cur := &TokenUsage{InputTokens: 1, OutputTokens: 1, PromptTokensTotal: 1}
	got := applyOpenAIUsage(cur, openai.Usage{PromptTokens: 200, CompletionTokens: 100})
	if got.InputTokens != 200 || got.OutputTokens != 100 || got.PromptTokensTotal != 200 {
		t.Fatalf("non-zero usage must update accumulated values: %+v", got)
	}
}

// ---- from issue1288_test.go ----

func TestIssue1288_GeminiPaginationFollowed(t *testing.T) {
	resetModelDiscoveryCacheForTests(t)
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.URL.Query().Get("pageSize"); got != "1000" {
			t.Errorf("pageSize must be requested as 1000, got %q", got)
		}
		switch r.URL.Query().Get("pageToken") {
		case "":
			w.Write([]byte(`{"models":[{"name":"models/gemini-a"},{"name":"models/gemini-b"}],"nextPageToken":"tok-2"}`))
		case "tok-2":
			w.Write([]byte(`{"models":[{"name":"models/gemini-c"}],"nextPageToken":"tok-3"}`))
		case "tok-3":
			w.Write([]byte(`{"models":[{"name":"models/imagen-x"}],"nextPageToken":""}`))
		default:
			t.Errorf("unexpected pageToken %q", r.URL.Query().Get("pageToken"))
		}
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		EndpointID:   "gem",
		EndpointName: "Gemini",
		Protocol:     "gemini",
		BaseURL:      server.URL,
		APIKey:       "g-key",
	})
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 4 {
		t.Fatalf("#1288: pagination not followed - want 4 models across 3 pages, got %d: %v", len(models), models)
	}
	if calls != 3 {
		t.Fatalf("expected 3 page requests, got %d", calls)
	}
	seen := map[string]bool{}
	for _, m := range models {
		seen[m] = true
	}
	for _, want := range []string{"gemini-a", "gemini-b", "gemini-c", "imagen-x"} {
		if !seen[want] {
			t.Fatalf("missing %s in %v", want, models)
		}
	}
}

func TestIssue1288_GeminiRepeatedTokenTerminates(t *testing.T) {

	resetModelDiscoveryCacheForTests(t)
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(`{"models":[{"name":"models/gemini-a"}],"nextPageToken":"same-forever"}`))
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), &config.ResolvedEndpoint{
		EndpointID:   "gem2",
		EndpointName: "Gemini2",
		Protocol:     "gemini",
		BaseURL:      server.URL,
		APIKey:       "g-key",
	})
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("want deduplicated single model, got %v", models)
	}
	if calls != 2 {
		t.Fatalf("repeated-token circuit breaker failed: %d requests", calls)
	}
}

// ---- from zz_issue2115_test.go ----

type statusErr struct {
	code int
	msg  string
}

func (e statusErr) Error() string   { return e.msg }
func (e statusErr) StatusCode() int { return e.code }

func TestIsThinkingErrorTrueCases(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"direct not-supported", errors.New("[400] this model does not support thinking")},
		{"not enabled", errors.New("[400] thinking is not enabled for this model")},
		{"budget too small", errors.New("[400] budget_tokens must be at least 1024")},
		{"budget field error", errors.New("budget_tokens: field required")},
		{"gateway stringified", errors.New("claude-3-5-haiku does not support extended thinking")},
		{"no status, anchored", errors.New("thinking is not supported on this model")},
		{"typed 400", statusErr{400, "unexpected: thinking parameter"}},
	} {
		if !isThinkingError(tc.err) {
			t.Errorf("%s: expected true, got false", tc.name)
		}
	}
}

func TestIsThinkingErrorFalseCases(t *testing.T) {

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"upstream 5xx streaming thinking blocks", errors.New("upstream error while streaming thinking blocks (500)")},
		{"model name contains thinking", errors.New("[500] claude-3-7-thinking internal server error")},
		{"quota mentions budget_tokens plan", errors.New("429 quota exceeded for budget_tokens plan")},
		{"no anchor at all", errors.New("connection reset by peer")},
		{"typed 500 with anchor", statusErr{500, "does not support thinking"}},
		{"typed 429 with anchor word only", statusErr{429, "thinking quota exceeded"}},
		{"nil", nil},
	} {
		if isThinkingError(tc.err) {
			t.Errorf("%s: expected false, got true (thinking would be silently stripped)", tc.name)
		}
	}
}

var _ = fmt.Sprintf

// ---- from zz_issue2568_test.go ----

func backdateFailed(t *testing.T, u *fileUploader, key string, d time.Duration) {
	t.Helper()
	u.mu.Lock()
	u.failed[key] = time.Now().Add(-d)
	u.mu.Unlock()
}

func failedAge(t *testing.T, u *fileUploader, key string) time.Duration {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	ts, ok := u.failed[key]
	if !ok {
		t.Fatalf("expected failed entry for %s", key)
	}
	return time.Since(ts)
}

func TestIssue2568_ExpiredTransientFailureRetries(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	data, _ := base64.StdEncoding.DecodeString(testTinyPNG)
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])

	if _, ok := u.resolve(context.Background(), "image/png", data); ok {
		t.Fatal("expected first resolve to fail (no network)")
	}

	backdateFailed(t, u, key, filesRetryTTL+time.Minute)

	if _, ok := u.resolve(context.Background(), "image/png", data); ok {
		t.Fatal("expected retried resolve to fail again (no network)")
	}

	if age := failedAge(t, u, key); age > time.Second {
		t.Fatalf("failed entry age = %v after retry, want fresh (upload re-attempted)", age)
	}
}

func TestIssue2568_FreshTransientFailureShortCircuits(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	data, _ := base64.StdEncoding.DecodeString(testTinyPNG)
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])

	if _, ok := u.resolve(context.Background(), "image/png", data); ok {
		t.Fatal("expected first resolve to fail (no network)")
	}

	backdateFailed(t, u, key, 30*time.Second)

	if _, ok := u.resolve(context.Background(), "image/png", data); ok {
		t.Fatal("expected short-circuit")
	}
	if age := failedAge(t, u, key); age < 25*time.Second {
		t.Fatalf("failed entry age = %v, want unchanged (~30s): entry was rewritten despite TTL short-circuit", age)
	}
}

func TestIssue2568_Permanent4xxStillBreaksEndpoint(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	u.noteFailure("k1", &anthropic.Error{StatusCode: 404})

	u.mu.Lock()
	broken := u.endpointBroken
	n := len(u.failed)
	u.mu.Unlock()
	if !broken {
		t.Fatal("expected endpointBroken=true for permanent 4xx")
	}
	if n != 0 {
		t.Fatalf("failed entries = %d, want 0 (permanent path must not poison per-hash map)", n)
	}

	if _, ok := u.resolve(context.Background(), "image/png", []byte("irrelevant")); ok {
		t.Fatal("resolve must be disabled once endpoint is broken")
	}
}

func TestIssue2568_Transient429IsPerHash(t *testing.T) {
	u := newFileUploader(&anthropic.Client{}, "")
	u.noteFailure("k2", &anthropic.Error{StatusCode: 429})

	u.mu.Lock()
	broken := u.endpointBroken
	n := len(u.failed)
	u.mu.Unlock()
	if broken {
		t.Fatal("429 is transient: must not set endpointBroken")
	}
	if n != 1 {
		t.Fatalf("failed entries = %d, want 1", n)
	}
}

// ---- from zz_issue2576_test.go ----

func TestIssue2576_CopilotBranchAppliesCallPolicy(t *testing.T) {
	resolved := &config.ResolvedEndpoint{
		VendorID:       "github-copilot",
		EndpointID:     "main",
		Protocol:       "copilot",
		BaseURL:        "https://api.githubcopilot.com",
		APIKey:         "ghu-test",
		Model:          "gpt-5",
		MaxTokens:      1024,
		RequestTimeout: 45 * time.Second,
		MaxRetries:     2,
	}
	p, err := NewProvider(resolved)
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	cp, ok := p.(*CopilotProvider)
	if !ok {
		t.Fatalf("NewProvider() returned %T, want *CopilotProvider", p)
	}
	if got := cp.policy.requestTimeout; got != 45*time.Second {
		t.Errorf("#2576: policy.requestTimeout = %v, want 45s", got)
	}
	if got := cp.policy.maxRetries; got != 2 {
		t.Errorf("#2576: policy.maxRetries = %d, want 2", got)
	}

	resolved.RequestTimeout, resolved.MaxRetries = 0, 0
	p2, err := NewProvider(resolved)
	if err != nil {
		t.Fatalf("NewProvider() (unset) error = %v", err)
	}
	cp2, _ := p2.(*CopilotProvider)
	if cp2.policy.requestTimeout != 0 || cp2.policy.maxRetries != 0 {
		t.Errorf("unset policy leaked: %+v", cp2.policy)
	}
	if got := cp2.policy.attempts(); got != providerRetryAttempts {
		t.Errorf("attempts() = %d, want provider default %d", got, providerRetryAttempts)
	}
}

// ---- from zz_issue3073_test.go ----

func TestSetServerToolsEmptyDisables(t *testing.T) {
	p := &OpenAIResponsesProvider{}

	p.SetServerTools([]ServerToolConfig{{Type: "web_search"}})
	if len(p.serverTools) != 1 {
		t.Fatalf("expected 1 stored tool after web_search, got %d", len(p.serverTools))
	}

	p.SetServerTools(nil)
	if len(p.serverTools) != 0 {
		t.Fatalf("SetServerTools(nil) must clear stored tools, still %d", len(p.serverTools))
	}
	p.SetServerTools([]ServerToolConfig{{Type: "web_search"}})
	p.SetServerTools([]ServerToolConfig{})
	if len(p.serverTools) != 0 {
		t.Fatalf("SetServerTools([]) must clear stored tools, still %d", len(p.serverTools))
	}

	p.SetServerTools([]ServerToolConfig{{Type: "code_interpreter"}})
	p.SetServerTools([]ServerToolConfig{{Type: "definitely_not_a_tool"}})
	if len(p.serverTools) != 1 || p.serverTools[0].Type != "code_interpreter" {
		t.Fatalf("unrecognized-only set must keep previous tools (fail closed), got %v", p.serverTools)
	}

	p.SetServerTools([]ServerToolConfig{{Type: "file_search", VectorStoreIDs: []string{"vs_1"}}, {Type: "nope"}})
	if len(p.serverTools) != 1 || p.serverTools[0].Type != "file_search" {
		t.Fatalf("mixed set must keep only recognized tools, got %v", p.serverTools)
	}
}

// ---- from zz_issue3938_test.go ----

func TestIssue3938_ProjectionRoundTripsFiveFields(t *testing.T) {
	cf := -3.0
	in := StreamEvent{
		Type: StreamEventDone,
		Tool: ToolCallDelta{
			ID:               "call_1",
			Name:             "web_search",
			ServerTool:       true,
			ThoughtSignature: []byte("sig-1610"),
			Caller:           json.RawMessage(`{"ptc":1}`),
		},
		Confidence: &cf,
		Block: ContentBlock{
			Type: "server_tool_use",
			Raw:  json.RawMessage(`{"web_search_tool_result":{"results":[]}}`),
		},
	}
	te := fromStreamEvent(in)

	b, err := json.Marshal(te)
	if err != nil {
		t.Fatal(err)
	}
	var back tapeEvent
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	out := back.toStreamEvent()

	if out.Confidence == nil || *out.Confidence != cf {
		t.Fatalf("Confidence lost: %+v", out.Confidence)
	}
	if !out.Tool.ServerTool {
		t.Fatalf("Tool.ServerTool lost: %v", out.Tool.ServerTool)
	}
	if string(out.Tool.ThoughtSignature) != "sig-1610" {
		t.Fatalf("Tool.ThoughtSignature lost: %q", out.Tool.ThoughtSignature)
	}
	if string(out.Tool.Caller) != `{"ptc":1}` {
		t.Fatalf("Tool.Caller lost: %q", out.Tool.Caller)
	}
	if out.Block.Type != "server_tool_use" || len(out.Block.Raw) == 0 {
		t.Fatalf("Block lost/zero-filled: %+v", out.Block)
	}
}

func TestIssue3938_OldTapeShapeStillReplays(t *testing.T) {
	legacy := `{"t":4,"tx":"hi","ti":"t1","tm":"read_file","ta":"{}"}`
	var te tapeEvent
	if err := json.Unmarshal([]byte(legacy), &te); err != nil {
		t.Fatal(err)
	}
	ev := te.toStreamEvent()
	if ev.Text != "hi" || ev.Tool.Name != "read_file" || ev.Confidence != nil || ev.Block.Type != "" {
		t.Fatalf("legacy tape replay diverged: %+v", ev)
	}
}

// ---- from zz_issue4244_test.go ----

func TestIssue4244_SortedEmitOrder(t *testing.T) {
	acc := map[int]*ToolCallDelta{
		7: {ID: "c7", Name: "git_commit"},
		0: {ID: "c0", Name: "git_add"},
		3: {ID: "c3", Name: "mkdir"},
		1: {ID: "c1", Name: "write_file"},
	}
	want := []int{0, 1, 3, 7}
	for i := 0; i < 50; i++ {
		got := slices.Sorted(maps.Keys(acc))
		if !slices.Equal(got, want) {
			t.Fatalf("emit order must be the sorted key set %v, got %v", want, got)
		}
	}
}

// ---- from zz_issue4276_round2_test.go ----

func mustNormalize4276R2(t *testing.T, in string) map[string]any {
	t.Helper()
	out := normalizeMoonshotSchema(json.RawMessage(in))
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("normalized schema not valid JSON: %v\noutput: %s", err, out)
	}
	return doc
}

func assertNoRefs4276R2(t *testing.T, doc map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(doc)
	if strings.Contains(string(raw), "$ref") {
		t.Fatalf("normalized schema still contains $ref: %s", raw)
	}
	if strings.Contains(string(raw), "$defs") {
		t.Fatalf("normalized schema still contains $defs: %s", raw)
	}
}

func Test4276R2_DefsSelfReferenceCycleCut(t *testing.T) {
	in := `{"$defs":{"XXX":{"properties":{"next":{"$ref":"#/$defs/XXX"}},"required":["next"],"type":"object"}},"properties":{"node":{"$ref":"#/$defs/XXX"}},"type":"object"}`
	doc := mustNormalize4276R2(t, in)
	assertNoRefs4276R2(t, doc)

	node := doc["properties"].(map[string]any)["node"].(map[string]any)
	cur := node
	for hops := 0; hops < 10; hops++ {
		props, _ := cur["properties"].(map[string]any)
		next, _ := props["next"].(map[string]any)
		if next == nil {
			break
		}
		cur = next
		if hops == 9 {
			t.Fatalf("chain did not terminate within 10 hops: %v", node)
		}
	}
	if cur["type"] != "object" || cur["additionalProperties"] != true {
		t.Fatalf("chain must terminate in permissive object, got: %v", cur)
	}
	if props, _ := cur["properties"].(map[string]any); len(props) != 0 {
		t.Fatalf("terminal node must be free-form (no properties), got: %v", cur)
	}

	once, _ := json.Marshal(doc)
	twice := normalizeMoonshotSchema(once)
	if string(once) != string(twice) {
		t.Fatalf("not idempotent:\nonce:  %s\ntwice: %s", once, twice)
	}
}

func Test4276R2_MutualRefCycleCut(t *testing.T) {
	in := `{"type":"object","properties":{"root":{"$ref":"#/$defs/A"}},"required":["root"],"$defs":{"A":{"type":"object","properties":{"b":{"$ref":"#/$defs/B"}},"required":["b"]},"B":{"type":"object","properties":{"a":{"$ref":"#/$defs/A"}},"required":["a"]}}}`
	doc := mustNormalize4276R2(t, in)
	assertNoRefs4276R2(t, doc)
}

func Test4276R2_ArraySelfReferenceCycleCut(t *testing.T) {
	in := `{"type":"array","items":{"type":"object","properties":{"elements":{"$ref":"#"}},"required":["elements"]},"minItems":1}`
	doc := mustNormalize4276R2(t, in)
	assertNoRefs4276R2(t, doc)
}

func Test4276R2_UnresolvableRefFallsBack(t *testing.T) {
	in := `{"type":"object","properties":{"a":{"type":"string"},"b":{"$ref":"#/properties/a/type"}}}`
	doc := mustNormalize4276R2(t, in)
	assertNoRefs4276R2(t, doc)
	b := doc["properties"].(map[string]any)["b"].(map[string]any)
	if b["type"] != "object" || b["additionalProperties"] != true {
		t.Fatalf("unresolvable ref must cut to permissive object, got: %v", b)
	}

	in2 := `{"type":"object","properties":{"x":{"$ref":"https://example.com/x.json","description":"keep me"}}}`
	doc2 := mustNormalize4276R2(t, in2)
	x := doc2["properties"].(map[string]any)["x"].(map[string]any)
	if x["description"] != "keep me" {
		t.Fatalf("ref sibling keywords must survive, got: %v", x)
	}
}

func Test4276R2_LegitRefInlined(t *testing.T) {
	in := `{"type":"object","properties":{"sym":{"$ref":"#/$defs/Sym"}},"required":["sym"],"$defs":{"Sym":{"type":"string","minLength":1}}}`
	doc := mustNormalize4276R2(t, in)
	assertNoRefs4276R2(t, doc)
	sym := doc["properties"].(map[string]any)["sym"].(map[string]any)
	if sym["type"] != "string" || sym["minLength"].(float64) != 1 {
		t.Fatalf("legit ref body must be inlined, got: %v", sym)
	}
}

func Test4276R2_DeepChainCut(t *testing.T) {
	in := `{"type":"object","properties":{"p":{"$ref":"#/$defs/L1"}},"$defs":{"L1":{"properties":{"n":{"$ref":"#/$defs/L2"}}},"L2":{"properties":{"n":{"$ref":"#/$defs/L3"}}},"L3":{"properties":{"n":{"$ref":"#/$defs/L4"}}},"L4":{"properties":{"n":{"$ref":"#/$defs/L5"}}},"L5":{"type":"object"}}}`
	doc := mustNormalize4276R2(t, in)
	assertNoRefs4276R2(t, doc)

	raw, _ := json.Marshal(doc)
	if !strings.Contains(string(raw), "additionalProperties") {
		t.Fatalf("depth-cut node must carry the permissive fallback: %s", raw)
	}
}

func Test4276R2_RefFreeUnchanged(t *testing.T) {
	in := `{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`
	out := string(normalizeMoonshotSchema(json.RawMessage(in)))
	if out != in {
		t.Fatalf("ref-free closed schema must be unchanged, got: %s", out)
	}
}

func Test4276R3_SizeGuardDegradesOversizedSchema(t *testing.T) {

	props := make([]string, 260)
	sub := make([]string, 8)
	for j := range sub {
		sub[j] = fmt.Sprintf(`"s%d":{"type":"string","description":"this is padding to push the serialized schema size well beyond the wire cap for moonshot validators"}`, j)
	}
	for i := range props {
		props[i] = fmt.Sprintf(`"p%03d":{"type":"object","properties":{%s}}`, i, strings.Join(sub, ","))
	}
	in := `{"type":"object","properties":{` + strings.Join(props, ",") + `}}`
	if !json.Valid([]byte(in)) {
		t.Fatalf("test fixture must be valid JSON")
	}
	if len(in) <= moonshotMaxSchemaBytes {
		t.Fatalf("fixture must exceed the cap, got %d bytes", len(in))
	}
	out := normalizeMoonshotSchema(json.RawMessage(in))
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("degraded schema not valid JSON: %v", err)
	}
	if doc["type"] != "object" || doc["additionalProperties"] != true {
		t.Fatalf("oversized schema must degrade to free-form object, got: %s", out)
	}
	if _, has := doc["properties"]; has {
		t.Fatal("degraded schema must not carry properties")
	}
	if raw, _ := json.Marshal(doc); len(raw) > 100 {
		t.Fatalf("degraded schema must be tiny, got %d bytes", len(raw))
	}
}

func Test4276R3_SizeGuardKeepsUnderCap(t *testing.T) {
	props := make([]string, 150)
	for i := range props {
		props[i] = fmt.Sprintf(`"p%03d":{"$ref":"#/$defs/S"}`, i)
	}
	in := `{"type":"object","properties":{` + strings.Join(props, ",") + `},"$defs":{"S":{"type":"object","properties":{"x":{"type":"string"},"y":{"type":"string"},"z":{"type":"string"}}}}}`
	out := normalizeMoonshotSchema(json.RawMessage(in))
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("normalized schema not valid JSON: %v", err)
	}
	if _, has := doc["properties"]; !has {
		t.Fatalf("under-cap schema must keep properties, got: %s", out)
	}
	if len(out) > moonshotMaxSchemaBytes {
		t.Fatalf("under-cap schema must stay under the cap, got %d bytes", len(out))
	}
}

// ---- from zz_issue4276_test.go ----

func TestIssue4276_GateDualAxis(t *testing.T) {
	cases := []struct {
		baseURL, model string
		want           bool
		why            string
	}{
		{"https://api.moonshot.cn/v1", "kimi-k2-0711-preview", true, "URL axis: moonshot.cn"},
		{"https://api.moonshot.ai/v1", "whatever-model", true, "URL axis: moonshot.ai"},
		{"https://api.kimi.com/v1", "anything", true, "URL axis: kimi.com platform"},
		{"https://api.302.ai/v1", "kimi-k2.5", true, "model axis via gateway"},
		{"https://openrouter.ai/api/v1", "moonshotai/kimi-k2.5", true, "model axis: openrouter id"},
		{"https://api.openai.com/v1", "gpt-5.2", false, "openai endpoint, openai model"},
		{"https://api.302.ai/v1", "claude-opus-4-6", false, "gateway URL, non-moonshot model"},
		{"", "", false, "empty"},
	}
	for _, c := range cases {
		if got := moonshotSchemaGateActive(c.baseURL, c.model); got != c.want {
			t.Errorf("gate(%q, %q) = %v, want %v (%s)", c.baseURL, c.model, got, c.want, c.why)
		}
	}
}

func TestIssue4276_GateCaseInsensitive(t *testing.T) {
	if !moonshotSchemaGateActive("https://API.MOONSHOT.CN/v1", "x") {
		t.Fatal("URL axis must be case-insensitive")
	}
	if !moonshotSchemaGateActive("", "Kimi-K2.5") {
		t.Fatal("model axis must be case-insensitive")
	}
}

func TestIssue4276_NormalizeStepsFreeFormObject(t *testing.T) {
	in := json.RawMessage(`{
		"type":"object",
		"properties":{
			"action":{"type":"string"},
			"steps":{
				"type":"array",
				"items":{
					"type":"object",
					"properties":{
						"tool":{"type":"string"},
						"args":{"type":"object"}
					},
					"required":["tool"]
				}
			}
		},
		"required":["action"]
	}`)
	out := normalizeMoonshotSchema(in)
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("normalized schema not valid JSON: %v", err)
	}
	steps := doc["properties"].(map[string]any)["steps"].(map[string]any)
	items := steps["items"].(map[string]any)
	args := items["properties"].(map[string]any)["args"].(map[string]any)
	ap, ok := args["additionalProperties"]
	if !ok || ap != true {
		t.Fatalf("steps.items.properties.args must gain additionalProperties:true after normalization, got %v (ok=%v)", ap, ok)
	}

	if _, hasProps := args["properties"]; hasProps {
		t.Fatal("normalization must not invent properties")
	}
}

func TestIssue4276_NormalizeNeverNarrows(t *testing.T) {

	in := json.RawMessage(`{
		"type":"object",
		"properties":{
			"fixed":{"type":"object","properties":{"a":{"type":"string"}},"additionalProperties":false},
			"free":{"type":"object"}
		}
	}`)
	once := string(normalizeMoonshotSchema(in))
	twice := string(normalizeMoonshotSchema(json.RawMessage(once)))
	if once != twice {
		t.Fatalf("normalization not idempotent:\nfirst:  %s\nsecond: %s", once, twice)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(once), &doc); err != nil {
		t.Fatal(err)
	}
	props := doc["properties"].(map[string]any)
	fixed := props["fixed"].(map[string]any)
	if fixed["additionalProperties"] != false {
		t.Fatalf("explicit additionalProperties:false must be preserved, got %v", fixed["additionalProperties"])
	}
	free := props["free"].(map[string]any)
	if free["additionalProperties"] != true {
		t.Fatalf("free-form object must gain additionalProperties:true, got %v", free["additionalProperties"])
	}
}

func TestIssue4276_NormalizeHandlesAnyOfAndInvalidJSON(t *testing.T) {

	in := json.RawMessage(`{"anyOf":[{"type":"object"},{"type":"string"}]}`)
	out := string(normalizeMoonshotSchema(in))
	want := `"additionalProperties":true`
	if !containsASCII(out, want) {
		t.Fatalf("anyOf free-form branch must be normalized, got %s", out)
	}

	if got := string(normalizeMoonshotSchema(json.RawMessage(`{invalid`))); got != `{invalid` {
		t.Fatalf("invalid JSON must pass through, got %s", got)
	}
}

func TestIssue4276_ConvertToolsGateWiring(t *testing.T) {
	freeForm := json.RawMessage(`{"type":"object","properties":{"steps":{"type":"array","items":{"type":"object","properties":{"tool":{"type":"string"},"args":{"type":"object"}},"required":["tool"]}}},"required":[]}`)
	tools := []ToolDefinition{{Name: "define_tool", Description: "d", Parameters: freeForm}}

	ms := (&OpenAIProvider{baseURL: "https://api.moonshot.cn/v1", model: "kimi-k2-0711-preview"}).convertTools(tools)
	if len(ms) != 1 || ms[0].Function == nil {
		t.Fatal("expected one converted tool")
	}
	msParams, merr := json.Marshal(ms[0].Function.Parameters)
	if merr != nil {
		t.Fatal(merr)
	}
	var doc map[string]any
	if err := json.Unmarshal(msParams, &doc); err != nil {
		t.Fatal(err)
	}
	args := doc["properties"].(map[string]any)["steps"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["args"].(map[string]any)
	if args["additionalProperties"] != true {
		t.Fatalf("moonshot request must normalize steps[].args, got %v", args)
	}

	other := (&OpenAIProvider{baseURL: "https://api.openai.com/v1", model: "gpt-5.2"}).convertTools(tools)
	if len(other) != 1 || other[0].Function == nil {
		t.Fatal("expected one converted tool")
	}
	otherParams, oerr := json.Marshal(other[0].Function.Parameters)
	if oerr != nil {
		t.Fatal(oerr)
	}
	if string(otherParams) != string(freeForm) {
		t.Fatalf("non-moonshot request must emit original schema byte-for-byte, got %s", otherParams)
	}
}

// ---- from zz_issue4535_test.go ----

func TestIssue4535_ToolCallDeltaNoIndex(t *testing.T) {
	const chunkPrefix = `{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":`
	const chunkSuffix = `,"finish_reason":null}]}`
	const finishChunk = `{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`

	cases := []struct {
		name        string
		deltas      []string
		description string
		wantCalls   []ToolCallDelta
	}{
		{
			name: "single delta without index but with id still lands in its own slot (regression, #4471)",
			deltas: []string{
				`{"role":"assistant","tool_calls":[{"id":"call_a","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}}]}`,
			},
			description: "single-call delta without index must keep resolving to its own slot",
			wantCalls: []ToolCallDelta{
				{ID: "call_a", Name: "get_weather", Arguments: []byte(`{"city":"SF"}`)},
			},
		},
		{
			name: "multi delta without index but with ids resolves each call (new, #4535)",
			deltas: []string{
				`{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"fn_one","arguments":"{\"a\":"}},{"id":"call_2","type":"function","function":{"name":"fn_two","arguments":"{}"}}]}`,
				`{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"arguments":"1}"}}]}`,
			},
			description: "batched parallel calls without index must not be dropped when each carries an id",
			wantCalls: []ToolCallDelta{
				{ID: "call_1", Name: "fn_one", Arguments: []byte(`{"a":1}`)},
				{ID: "call_2", Name: "fn_two", Arguments: []byte(`{}`)},
			},
		},
		{
			name: "multi delta without index and without id stays dropped",
			deltas: []string{
				`{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"fn_one","arguments":"{}"}},{"type":"function","function":{"name":"fn_two","arguments":"{}"}}]}`,
			},
			description: "a batched call with neither index nor id is unattributable and must be dropped",
			wantCalls:   nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, d := range tc.deltas {
					fmt.Fprintf(w, "data: %s%s%s\n\n", chunkPrefix, d, chunkSuffix)
				}
				fmt.Fprintf(w, "data: %s\n\n", finishChunk)
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 9999, server.URL+"/v1")
			ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
			if err != nil {
				t.Fatalf("ChatStream returned error: %v", err)
			}

			var got []ToolCallDelta
			var sawDone bool
			timeout := time.After(30 * time.Second)
		loop:
			for {
				select {
				case ev, ok := <-ch:
					if !ok {
						break loop
					}
					switch ev.Type {
					case StreamEventToolCallDone:
						got = append(got, ev.Tool)
					case StreamEventError:
						t.Fatalf("unexpected stream error: %v", ev.Error)
					case StreamEventDone:
						sawDone = true
					}
				case <-timeout:
					t.Fatalf("%s: stream did not finish within 30s", tc.description)
				}
			}
			if !sawDone {
				t.Fatalf("%s: no Done event", tc.description)
			}
			if len(got) != len(tc.wantCalls) {
				t.Fatalf("%s: got %d tool calls, want %d (got=%+v)", tc.description, len(got), len(tc.wantCalls), got)
			}
			for i, want := range tc.wantCalls {
				if got[i].ID != want.ID {
					t.Errorf("%s: call[%d].ID = %q, want %q", tc.description, i, got[i].ID, want.ID)
				}
				if got[i].Name != want.Name {
					t.Errorf("%s: call[%d].Name = %q, want %q", tc.description, i, got[i].Name, want.Name)
				}
				if string(got[i].Arguments) != string(want.Arguments) {
					t.Errorf("%s: call[%d].Arguments = %q, want %q", tc.description, i, string(got[i].Arguments), string(want.Arguments))
				}
			}
		})
	}
}

// ---- from zz_issue4563_test.go ----

func TestIssue4563_CompletionOnlyChunkMaterializes(t *testing.T) {
	got := applyOpenAIUsage(nil, openai.Usage{CompletionTokens: 42})
	if got == nil {
		t.Fatal("#4563 precondition: completion-only chunk must materialize usage (non-nil)")
	}
	if got.OutputTokens != 42 || got.InputTokens != 0 {
		t.Fatalf("materialized usage = %+v, want Output=42 Input=0", got)
	}

	if applyOpenAIUsage(nil, openai.Usage{}) != nil {
		t.Fatal("#1286 regression: all-zero chunk must not materialize")
	}
}

func TestIssue4563_BackfillPredicates(t *testing.T) {
	cases := []struct {
		name        string
		usage       *TokenUsage
		outputChars int
		wantOutput  bool
		wantInput   bool
	}{
		{"nil usage stays on estimation path", nil, 100, false, false},
		{"complete usage untouched", &TokenUsage{InputTokens: 10, OutputTokens: 20}, 100, false, false},
		{"prompt-only usage output backfilled", &TokenUsage{InputTokens: 500, OutputTokens: 0}, 400, true, false},
		{"completion-only usage input backfilled", &TokenUsage{InputTokens: 0, OutputTokens: 40}, 400, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOutput := tc.usage != nil && tc.usage.OutputTokens == 0 && tc.outputChars > 0
			if gotOutput != tc.wantOutput {
				t.Errorf("output backfill = %v, want %v", gotOutput, tc.wantOutput)
			}
			gotInput := tc.usage != nil && tc.usage.InputTokens == 0
			if gotInput != tc.wantInput {
				t.Errorf("input backfill = %v, want %v", gotInput, tc.wantInput)
			}
		})
	}
}

// ---- from zz_issue4664_test.go ----

func TestIssue4664_NonStreamingCompletionOnlyBackfillsInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		io.WriteString(w, `{"id":"r1","object":"chat.completion","choices":[{"index":0,`+
			`"message":{"role":"assistant","content":"summary text"},`+
			`"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":0,"completion_tokens":42,"total_tokens":42}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProviderWithBaseURL("sk-test", "gpt-test", 1024, srv.URL)
	resp, err := p.Chat(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("summarize this conversation which is long enough to count tokens")}},
	}, nil)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Usage.InputTokens == 0 {
		t.Fatal("completion-only usage must backfill InputTokens via CountTokens (#4664), got 0")
	}
	if resp.Usage.OutputTokens != 42 {
		t.Errorf("OutputTokens = %d, want 42 (relay-provided, must pass through)", resp.Usage.OutputTokens)
	}
	if resp.Usage.PromptTokensTotal == 0 {
		t.Fatal("PromptTokensTotal must be backfilled alongside InputTokens")
	}
}

func TestIssue4664_ToolCallOnlyResponseEstimationCountsTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		io.WriteString(w, `{"id":"r2","object":"chat.completion","choices":[{"index":0,`+
			`"message":{"role":"assistant","content":"",`+
			`"tool_calls":[{"id":"c1","type":"function","function":{`+
			`"name":"search_code","arguments":"{\"query\":\"worker pool deadlock\",\"scope\":\"internal/\"}"}}]},`+
			`"finish_reason":"tool_calls"}]}`)
	}))
	defer srv.Close()

	p := NewOpenAIProviderWithBaseURL("sk-test", "gpt-test", 1024, srv.URL)
	resp, err := p.Chat(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("find the deadlock")}},
	}, nil)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Usage.OutputTokens == 0 {
		t.Fatal("tool-call-only response must estimate OutputTokens from tool name+arguments (#4664)")
	}
}

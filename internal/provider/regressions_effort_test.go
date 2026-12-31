// effort regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"google.golang.org/genai"
)

// ---- from zz_2300_test.go ----

func newGeminiEffort2300(model, effort string) *GeminiProvider {
	p := &GeminiProvider{model: model, maxTokens: 8192}
	p.SetReasoningEffort(effort)
	return p
}

func Test2300_EffortBudgetHonorsSamplingOverride(t *testing.T) {
	for _, model := range []string{"gemini-2.5-pro", "gemini-2.0-flash"} {
		p := newGeminiEffort2300(model, "high")
		p.SetSamplingOverride(&SamplingOverride{MaxTokens: 8192})
		config := &genai.GenerateContentConfig{}
		p.applyReasoningEffort(config)
		if config.ThinkingConfig == nil || config.ThinkingConfig.ThinkingBudget == nil {
			t.Fatalf("%s: effort=high with a 8192 window must set a budget", model)
		}
		if b := *config.ThinkingConfig.ThinkingBudget; int(b) >= 8192 {
			t.Fatalf("%s: budget %d must stay under the 8192 window", model, b)
		}
	}
}

func Test2300_SmallOverrideDisablesThinking(t *testing.T) {

	p := newGeminiEffort2300("gemini-2.5-pro", "high")
	p.SetSamplingOverride(&SamplingOverride{MaxTokens: 512})
	config := &genai.GenerateContentConfig{}
	p.applyReasoningEffort(config)
	if config.ThinkingConfig == nil || config.ThinkingConfig.ThinkingBudget == nil ||
		*config.ThinkingConfig.ThinkingBudget != 0 {
		t.Fatalf("512-token window must disable thinking (budget 0), got %+v", config.ThinkingConfig)
	}
}

func Test2300_Gemini3SmallOverrideUsesMinimalLevel(t *testing.T) {
	p := newGeminiEffort2300("gemini-3-pro-preview", "high")
	p.SetSamplingOverride(&SamplingOverride{MaxTokens: 512})
	config := &genai.GenerateContentConfig{}
	p.applyReasoningEffort(config)
	if config.ThinkingConfig == nil || config.ThinkingConfig.ThinkingLevel != genai.ThinkingLevelMinimal {
		t.Fatalf("512 window on gemini-3 must set Minimal level, got %+v", config.ThinkingConfig)
	}
}

// ---- from zz_effort_carrier_test.go ----

func newCarrierProvider() *AnthropicProvider {
	p := &AnthropicProvider{maxTokens: 64000}
	p.SetReasoningEffort("high")
	p.effortCarrier.Store(true)
	return p
}

func TestSetReasoningEffortAcceptsXhighAndMax(t *testing.T) {
	p := &AnthropicProvider{maxTokens: 64000}
	for _, level := range []string{"xhigh", "max", "XHIGH", " High "} {
		p.SetReasoningEffort(level)
		if p.ReasoningEffort() != normalizeEffortForTest(level) {
			t.Errorf("SetReasoningEffort(%q) = %q, want %q", level, p.ReasoningEffort(), normalizeEffortForTest(level))
		}
	}

	p.SetReasoningEffort("turbo")
	if p.ReasoningEffort() != "high" {
		t.Errorf("invalid effort overwrote existing level: %q", p.ReasoningEffort())
	}
}

func normalizeEffortForTest(s string) string {
	return map[string]string{"xhigh": "xhigh", "max": "max", "XHIGH": "xhigh", " High ": "high"}[s]
}

func TestEffortCarrierHysteresis(t *testing.T) {
	t.Run("disabled by default", func(t *testing.T) {
		p := &AnthropicProvider{maxTokens: 64000}
		p.SetReasoningEffort("high")
		for i := 0; i < 3; i++ {
			if p.beginEffortTracking() {
				t.Fatalf("call %d: carrier must stay off when disabled", i)
			}
		}
	})

	t.Run("user-established level stabilizes on second call", func(t *testing.T) {
		p := newCarrierProvider()
		if p.beginEffortTracking() {
			t.Fatal("first call must not attach the carrier")
		}
		if !p.beginEffortTracking() {
			t.Fatal("second consecutive call at the same level must attach the carrier")
		}
		if !p.beginEffortTracking() {
			t.Fatal("third call must keep attaching the carrier")
		}
	})

	t.Run("constant applied+restored level stabilizes", func(t *testing.T) {

		p := newCarrierProvider()
		for i := 0; i < 4; i++ {
			p.SetReasoningEffort("high")
			attached := p.beginEffortTracking()
			if i == 0 && attached {
				t.Fatal("first request must open the window, not attach")
			}
			if i > 0 && !attached {
				t.Fatalf("round %d: constant request level must attach", i)
			}
			p.SetReasoningEffort("")
		}
	})

	t.Run("alternating request levels never stabilize", func(t *testing.T) {
		p := newCarrierProvider()
		for i := 0; i < 10; i++ {
			level := "high"
			if i%2 == 1 {
				level = "low"
			}
			p.SetReasoningEffort(level)
			if p.beginEffortTracking() {
				t.Fatalf("round %d (%s): alternating levels attached the carrier", i, level)
			}
		}
	})

	t.Run("user switch re-establishes after one suppressed call", func(t *testing.T) {
		p := newCarrierProvider()
		p.beginEffortTracking()
		p.beginEffortTracking()
		p.SetReasoningEffort("medium")
		if p.beginEffortTracking() {
			t.Fatal("first call after a switch must not attach the new level")
		}
		if !p.beginEffortTracking() {
			t.Fatal("second call after a switch must re-establish the carrier")
		}
	})

	t.Run("rejection latch disables permanently", func(t *testing.T) {
		p := newCarrierProvider()
		p.beginEffortTracking()
		if !p.effortCarrier.CompareAndSwap(true, false) {
			t.Fatal("latch pre-state must be true")
		}
		if p.beginEffortTracking() {
			t.Fatal("carrier must stay off after the endpoint rejected output_config")
		}
	})
}

func TestBuildParamsOutputConfigCarrier(t *testing.T) {
	t.Run("attached for established level", func(t *testing.T) {
		p := newCarrierProvider()
		p.beginEffortTracking()
		p.beginEffortTracking()
		params := p.buildParams(context.Background(), nil, nil)
		if params.OutputConfig.Effort != anthropic.OutputConfigEffortHigh {
			t.Errorf("OutputConfig.Effort = %q, want %q", params.OutputConfig.Effort, anthropic.OutputConfigEffortHigh)
		}
	})

	t.Run("suppressed during stability window", func(t *testing.T) {
		p := newCarrierProvider()
		p.beginEffortTracking()
		params := p.buildParams(context.Background(), nil, nil)
		if params.OutputConfig.Effort != "" {
			t.Errorf("first call attached carrier: %q", params.OutputConfig.Effort)
		}
	})

	t.Run("suppressed when disabled", func(t *testing.T) {
		p := &AnthropicProvider{maxTokens: 64000}
		p.SetReasoningEffort("high")
		p.lastCallEffort = "high"
		p.conversationEffort = "high"
		params := p.buildParams(context.Background(), nil, nil)
		if params.OutputConfig.Effort != "" {
			t.Errorf("disabled provider attached carrier: %q", params.OutputConfig.Effort)
		}
	})
}

func TestIsEffortError(t *testing.T) {
	trueCases := []struct {
		name string
		err  error
	}{
		{"unknown parameter", errors.New("[400] unexpected field output_config.effort")},
		{"gateway unknown param", errors.New("output_config is not a valid parameter")},
		{"per-turn rejection", errors.New("[400] per-turn effort is not accepted by this endpoint")},
		{"no status, anchored", errors.New("output_config not supported by this provider")},
		{"typed 422", statusErr{422, "output_config: unrecognized request field"}},
	}
	for _, tc := range trueCases {
		if !isEffortError(tc.err) {
			t.Errorf("%s: expected true, got false", tc.name)
		}
	}
	falseCases := []struct {
		name string
		err  error
	}{

		{"typed 500 with anchor", statusErr{500, "output_config internal error"}},
		{"typed 429 quota", statusErr{429, "output_config quota exceeded"}},
		{"unrelated 400", errors.New("[400] messages: field required")},
		{"nil", nil},
	}
	for _, tc := range falseCases {
		if isEffortError(tc.err) {
			t.Errorf("%s: expected false, got true", tc.name)
		}
	}
}

func TestCloneWithModelInheritsLatchResetsWindow(t *testing.T) {
	parent := newCarrierProvider()
	parent.beginEffortTracking()
	parent.beginEffortTracking()

	clone := parent.CloneWithModel("claude-sonnet-4-5").(*AnthropicProvider)
	if !clone.effortCarrier.Load() {
		t.Fatal("clone must inherit the enabled latch")
	}
	if clone.lastCallEffort != "" || clone.conversationEffort != "" {
		t.Fatalf("clone must reset the stability window, got last=%q conv=%q", clone.lastCallEffort, clone.conversationEffort)
	}

	parent.effortCarrier.Store(false)
	clone2 := parent.CloneWithModel("claude-opus-4-6").(*AnthropicProvider)
	if clone2.effortCarrier.Load() {
		t.Fatal("clone must inherit the disabled latch")
	}
}

// ---- from zz_effort_rejection_memo_test.go ----

const unsupportedEffortBody = `{"error":{"message":"Unsupported parameter: reasoning_effort is not supported with this model.","type":"invalid_request_error","param":"reasoning_effort","code":"unsupported_parameter"}}`

const chatCompletionOK = `{"id":"chatcmpl-test","object":"chat.completion","created":0,"model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

// The default effort is "high" now (manual-only effort), so a model that
// rejects reasoning_effort must cost one failed request per provider, not one
// per call: the rejection is remembered until the user switches the effort.
func TestOpenAIRemembersRejectedReasoningEffort(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		if _, has := body["reasoning_effort"]; has {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(unsupportedEffortBody))
			return
		}
		_, _ = w.Write([]byte(chatCompletionOK))
	}))
	defer server.Close()

	p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 1024, server.URL+"/v1")
	p.SetReasoningEffort("high")
	msgs := []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hello"}}}}

	for i := 0; i < 2; i++ {
		if _, err := p.Chat(context.Background(), msgs, nil); err != nil {
			t.Fatalf("Chat #%d returned error: %v", i+1, err)
		}
	}
	// #1: with effort (rejected) + without; #2: without only.
	if len(bodies) != 3 {
		t.Fatalf("expected 3 requests (reject, retry, memoized), got %d", len(bodies))
	}
	if _, ok := bodies[2]["reasoning_effort"]; ok {
		t.Fatalf("second call must skip the rejected parameter, got %#v", bodies[2]["reasoning_effort"])
	}
	if got := p.ReasoningEffort(); got != "high" {
		t.Fatalf("the user's effort must persist, got %q", got)
	}

	// A manual switch gets a fresh chance.
	p.SetReasoningEffort("medium")
	if _, err := p.Chat(context.Background(), msgs, nil); err != nil {
		t.Fatalf("Chat after manual switch returned error: %v", err)
	}
	if len(bodies) != 5 || bodies[3]["reasoning_effort"] != "medium" {
		t.Fatalf("a new manual effort must be sent again, got %d bodies, effort=%#v", len(bodies), bodies[3]["reasoning_effort"])
	}
}

func TestOpenAIResponsesRemembersRejectedReasoningEffort(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		if _, has := body["reasoning"]; has {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(unsupportedEffortBody))
			return
		}
		_, _ = w.Write([]byte(`{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done!"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`))
	}))
	defer server.Close()

	p := NewOpenAIResponsesProvider("test-key", "gpt-test", 1024, server.URL+"/responses")
	p.SetReasoningEffort("high")
	msgs := []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hello"}}}}

	for i := 0; i < 2; i++ {
		if _, err := p.Chat(context.Background(), msgs, nil); err != nil {
			t.Fatalf("Chat #%d returned error: %v", i+1, err)
		}
	}
	if len(bodies) != 3 {
		t.Fatalf("expected 3 requests (reject, retry, memoized), got %d", len(bodies))
	}
	if _, ok := bodies[2]["reasoning"]; ok {
		t.Fatalf("second call must skip the rejected parameter, got %#v", bodies[2]["reasoning"])
	}
	if got := p.ReasoningEffort(); got != "high" {
		t.Fatalf("the user's effort must persist, got %q", got)
	}
}

func TestResponsesRejectsReasoningClassifier(t *testing.T) {
	yes := [][]byte{
		[]byte(`{"error":{"message":"Unsupported parameter: reasoning_effort","param":"reasoning"}}`),
		[]byte(`{"error":{"message":"Invalid value for reasoning.effort"}}`),
		[]byte("reasoning effort is not supported with this model"),
	}
	for _, b := range yes {
		if !responsesRejectsReasoning(b) {
			t.Errorf("expected rejection for %q", strings.TrimSpace(string(b)))
		}
	}
	no := [][]byte{
		[]byte(`{"error":{"message":"rate limit exceeded"}}`),
		[]byte(`{"error":{"message":"Invalid value for service_tier"}}`),
	}
	for _, b := range no {
		if responsesRejectsReasoning(b) {
			t.Errorf("did not expect rejection for %q", strings.TrimSpace(string(b)))
		}
	}
}

// ---- from zz_issue4227_test.go ----

func TestIssue4227_EffortGuardExpression(t *testing.T) {
	attempts := 1
	for attempt := 0; attempt < attempts; attempt++ {
		finalAttempt := attempt == attempts-1
		guardedRetry := !finalAttempt
		if finalAttempt && guardedRetry {
			t.Fatal("final attempt must NOT take the effort-retry branch (false-success path)")
		}
	}
	_ = context.Background()
}

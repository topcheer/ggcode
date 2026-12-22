package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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

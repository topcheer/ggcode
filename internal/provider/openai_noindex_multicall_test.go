//go:build goolm

package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// An OpenAI-compatible gateway that omits `index` on streamed tool_calls and
// emits one tool_call per delta used to have every continuation chunk
// (arguments only, no id) merged into slot 0: with two parallel calls,
// call_A ended up with {"path":"a"}{"path":"b"} and call_B with no arguments.
func TestChatStreamNoIndexParallelToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_A","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_B","type":"function","function":{"name":"write_file","arguments":""}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":\"b\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`[DONE]`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			fl.Flush()
		}
	}))
	defer srv.Close()

	p := NewOpenAIProviderWithBaseURL("k", "test-model", 100, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := p.ChatStream(ctx, []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	got := map[string]string{}
	var streamErr error
	for ev := range ch {
		switch ev.Type {
		case StreamEventToolCallDone:
			got[ev.Tool.ID] = string(ev.Tool.Arguments)
		case StreamEventError:
			streamErr = ev.Error
		}
	}
	if streamErr != nil {
		t.Fatalf("stream error: %v", streamErr)
	}
	if got["call_A"] != `{"path":"a"}` {
		t.Errorf("call_A arguments = %s, want {\"path\":\"a\"}", got["call_A"])
	}
	if got["call_B"] != `{"path":"b"}` {
		t.Errorf("call_B arguments = %s, want {\"path\":\"b\"} (continuation chunk must extend the most recent call)", got["call_B"])
	}
}

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// effortWire remembers the last JSON body a provider sent, so a test can
// assert what actually went on the wire without leaving the loopback.
type effortWire struct {
	mu   sync.Mutex
	last map[string]any
}

func (w *effortWire) record(t *testing.T, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decode request body: %v", err)
		return
	}
	w.mu.Lock()
	w.last = body
	w.mu.Unlock()
}

func (w *effortWire) body() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// effortTarget is what the pin needs from a provider: the request path and
// the effort setter/getter (ReasoningEffortProvider is not part of Provider).
type effortTarget interface {
	Provider
	ReasoningEffortProvider
}

// newEffortServer wires a provider to a loopback server that records every
// request body and answers with reply.
func newEffortServer(t *testing.T, reply string, newProvider func(t *testing.T, baseURL string) effortTarget) (effortTarget, *effortWire) {
	t.Helper()
	wire := &effortWire{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire.record(t, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(server.Close)
	return newProvider(t, server.URL), wire
}

// sentEffort reports the reasoning effort a captured request body carries, as
// the wire spells it: the level name for the OpenAI chat and Responses
// protocols, the thinking budget for the budget-shaped providers. ok is false
// when the parameter was not sent at all (the zero-value / cleared case).
type sentEffort func(body map[string]any) (effort string, ok bool)

func nestedBody(body map[string]any, keys ...string) (map[string]any, bool) {
	for _, key := range keys {
		next, ok := body[key].(map[string]any)
		if !ok {
			return nil, false
		}
		body = next
	}
	return body, true
}

func wireString(body map[string]any, key string) (string, bool) {
	v, ok := body[key].(string)
	return v, ok
}

func wireNumber(body map[string]any, key string) (string, bool) {
	v, ok := body[key].(float64)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d", int(v)), true
}

// TestReasoningEffortConcurrentSetAndApply pins D9-2: SetReasoningEffort runs
// on the caller's goroutine (/effort under agent.mu, IM and desktop callers)
// while Chat/ChatStream read the effort on the request goroutine. The provider
// owns the protection, so the request path must stay race-free against a
// concurrent writer, and the effort set before a call must be the one the
// request body carries. Run under -race: a plain field read is a DATA RACE.
func TestReasoningEffortConcurrentSetAndApply(t *testing.T) {
	msgs := []Message{{Role: "user", Content: []ContentBlock{TextBlock("hello")}}}
	targets := []struct {
		name        string
		reply       string
		newProvider func(t *testing.T, baseURL string) effortTarget
		setup       func(t *testing.T, p effortTarget)
		sent        sentEffort
		wantHigh    string
	}{
		{
			name:  "openai",
			reply: chatCompletionOK,
			newProvider: func(_ *testing.T, baseURL string) effortTarget {
				return NewOpenAIProviderWithBaseURL("test-key", "test-model", 8192, baseURL+"/v1")
			},
			sent: func(body map[string]any) (string, bool) {
				return wireString(body, "reasoning_effort")
			},
			wantHigh: "high",
		},
		{
			name:  "openai-responses",
			reply: `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`,
			newProvider: func(_ *testing.T, baseURL string) effortTarget {
				return NewOpenAIResponsesProvider("test-key", "gpt-test", 512, baseURL)
			},
			sent: func(body map[string]any) (string, bool) {
				reasoning, ok := nestedBody(body, "reasoning")
				if !ok {
					return "", false
				}
				return wireString(reasoning, "effort")
			},
			wantHigh: "high",
		},
		{
			name:  "anthropic",
			reply: `{"id":"msg_1","type":"message","role":"assistant","model":"test-model","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`,
			newProvider: func(_ *testing.T, baseURL string) effortTarget {
				return NewAnthropicProviderWithBaseURL("test-key", "test-model", 9999, baseURL)
			},
			// beginEffortTracking reads the effort only when the carrier is on
			// (no production setter reaches it yet); the beta-header read needs
			// tools on the request, which the loop below sends.
			setup: func(t *testing.T, p effortTarget) {
				ap, ok := p.(*AnthropicProvider)
				if !ok {
					t.Fatalf("anthropic target is %T, want *AnthropicProvider", p)
				}
				ap.effortCarrier.Store(true)
			},
			sent: func(body map[string]any) (string, bool) {
				thinking, ok := nestedBody(body, "thinking")
				if !ok {
					return "", false
				}
				return wireNumber(thinking, "budget_tokens")
			},
			// "test-model" is not an adaptive-thinking model, so a manual
			// effort becomes a budget: high = maxTokens/2 = 9999/2.
			wantHigh: "4999",
		},
		{
			name:  "gemini",
			reply: `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
			newProvider: func(t *testing.T, baseURL string) effortTarget {
				p, err := NewProvider(&config.ResolvedEndpoint{
					Protocol:  "gemini",
					BaseURL:   baseURL,
					APIKey:    "dummy",
					Model:     "gemini-2.5-flash",
					MaxTokens: 8192,
				})
				if err != nil {
					t.Fatalf("gemini provider: %v", err)
				}
				target, ok := p.(effortTarget)
				if !ok {
					t.Fatalf("gemini provider %T does not expose the effort setter", p)
				}
				return target
			},
			sent: func(body map[string]any) (string, bool) {
				thinking, ok := nestedBody(body, "generationConfig", "thinkingConfig")
				if !ok {
					return "", false
				}
				return wireNumber(thinking, "thinkingBudget")
			},
			// gemini-2.5 takes a budget: high = 3/4 of the 8192 window.
			wantHigh: "6144",
		},
	}

	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			p, wire := newEffortServer(t, tc.reply, tc.newProvider)
			if tc.setup != nil {
				tc.setup(t, p)
			}
			tools := []ToolDefinition{{Name: "grep", Description: "search", Parameters: json.RawMessage(`{"type":"object"}`)}}

			// The writer: what /effort, IM and desktop do while a run is
			// building its request. It must never be the reason the request
			// path races.
			stop := make(chan struct{})
			var writer sync.WaitGroup
			writer.Add(1)
			go func() {
				defer writer.Done()
				levels := [...]string{"low", "medium", "high", ""}
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
					}
					p.SetReasoningEffort(levels[i%len(levels)])
				}
			}()

			for i := 0; i < 40; i++ {
				if _, err := p.Chat(context.Background(), msgs, tools); err != nil {
					t.Errorf("Chat #%d: %v", i, err)
					break
				}
				// Every other reader of the effort takes the same snapshot.
				_ = p.ReasoningEffort()
				if c, ok := p.(ClonableWithModel); ok {
					_ = c.CloneWithModel("clone-model")
				}
			}
			close(stop)
			writer.Wait()

			// The effort set before the call is the one the request carries.
			p.SetReasoningEffort("high")
			if _, err := p.Chat(context.Background(), msgs, tools); err != nil {
				t.Fatalf("Chat with the effort set before the call: %v", err)
			}
			if got, ok := tc.sent(wire.body()); !ok || got != tc.wantHigh {
				t.Fatalf("effort set before the call is \"high\", but the request body carries %q (sent=%v), want %q", got, ok, tc.wantHigh)
			}

			// A cleared effort behaves like the zero value: nothing is sent.
			p.SetReasoningEffort("")
			if _, err := p.Chat(context.Background(), msgs, tools); err != nil {
				t.Fatalf("Chat with the effort cleared: %v", err)
			}
			if got, ok := tc.sent(wire.body()); ok {
				t.Fatalf("a cleared effort must send no parameter, but the request body carries %q", got)
			}
		})
	}
}

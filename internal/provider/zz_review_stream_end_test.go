package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A Responses stream that hits EOF without response.completed must still
// report usage: the agent skips its usage update on a nil Usage, so the turn
// was never accounted. The estimate mirrors the chat-completions path
// (CountTokens for the prompt, chars/3 for the output).
func TestResponsesStreamWithoutCompletedEstimatesUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello world\"}\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("k", "gpt-5", 0, srv.URL+"/v1")
	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi there, please answer")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var done *StreamEvent
	for ev := range ch {
		switch ev.Type {
		case StreamEventError:
			t.Fatalf("unexpected error event: %v", ev.Error)
		case StreamEventDone:
			cp := ev
			done = &cp
		}
	}
	if done == nil {
		t.Fatal("stream produced no Done event")
	}
	if done.Usage == nil {
		t.Fatal("Done.Usage = nil for a stream without response.completed, want a token estimate")
	}
	if done.Usage.InputTokens == 0 || done.Usage.OutputTokens == 0 {
		t.Fatalf("Done.Usage = %+v, want non-zero prompt and output estimates", *done.Usage)
	}
	if done.Usage.OutputTokens != estimateTokensFromChars(len("hello world")) {
		t.Errorf("OutputTokens = %d, want %d", done.Usage.OutputTokens, estimateTokensFromChars(len("hello world")))
	}
	if !done.Incomplete {
		t.Error("Done.Incomplete = false, want true: EOF arrived before response.completed")
	}
}

// response.completed with an all-zero usage block gets the same estimate.
func TestResponsesStreamCompletedWithZeroUsageEstimatesUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"abc\"}\n\n")
		io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{}}}\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("k", "gpt-5", 0, srv.URL+"/v1")
	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi there, please answer")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var done *StreamEvent
	for ev := range ch {
		if ev.Type == StreamEventError {
			t.Fatalf("unexpected error event: %v", ev.Error)
		}
		if ev.Type == StreamEventDone {
			cp := ev
			done = &cp
		}
	}
	if done == nil || done.Usage == nil {
		t.Fatalf("done = %+v, want Done with Usage", done)
	}
	if done.Usage.InputTokens == 0 || done.Usage.OutputTokens == 0 {
		t.Fatalf("Done.Usage = %+v, want non-zero estimates for an empty usage block", *done.Usage)
	}
	if done.Incomplete {
		t.Error("Done.Incomplete = true for a stream that delivered response.completed, want false")
	}
}

// go-openai reports both "[DONE]" and a bare EOF as io.EOF, so the only
// terminal marker the reader can see is finish_reason: a stream that ends
// without one is flagged Incomplete instead of looking like a clean end.
func TestOpenAIStreamEOFFlagsIncompleteWithoutFinishReason(t *testing.T) {
	cases := []struct {
		name string
		tail string
		want bool
	}{
		{"finish_reason then DONE", "data: {\"id\":\"c2\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", false},
		{"EOF without finish_reason", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n")
				io.WriteString(w, tc.tail)
			}))
			defer srv.Close()

			p := NewOpenAIProviderWithBaseURL("k", "test-model", 0, srv.URL+"/v1")
			ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{TextBlock("hi")}}}, nil)
			if err != nil {
				t.Fatalf("ChatStream: %v", err)
			}
			var done *StreamEvent
			var text strings.Builder
			for ev := range ch {
				switch ev.Type {
				case StreamEventError:
					t.Fatalf("unexpected error event: %v", ev.Error)
				case StreamEventText:
					text.WriteString(ev.Text)
				case StreamEventDone:
					cp := ev
					done = &cp
				}
			}
			if done == nil {
				t.Fatal("stream produced no Done event")
			}
			if text.String() != "hello" {
				t.Errorf("text = %q, want hello (partial output must still be delivered)", text.String())
			}
			if done.Incomplete != tc.want {
				t.Errorf("Done.Incomplete = %v, want %v", done.Incomplete, tc.want)
			}
		})
	}
}

// The Anthropic SDK ends the stream the same way for "message_stop seen" and
// "connection dropped": Next() false with Err() nil. Only the event itself
// tells them apart, so the reader tracks it and flags the Done event.
func TestAnthropicStreamEOFFlagsIncompleteWithoutMessageStop(t *testing.T) {
	head := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n"
	cases := []struct {
		name string
		tail string
		want bool
	}{
		{"message_stop", "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", false},
		{"EOF without message_stop", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, head+tc.tail)
			}))
			defer srv.Close()

			p := NewAnthropicProviderWithBaseURL("k", "claude-test", 0, srv.URL)
			ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{TextBlock("hi")}}}, nil)
			if err != nil {
				t.Fatalf("ChatStream: %v", err)
			}
			var done *StreamEvent
			var text strings.Builder
			for ev := range ch {
				switch ev.Type {
				case StreamEventError:
					t.Fatalf("unexpected error event: %v", ev.Error)
				case StreamEventText:
					text.WriteString(ev.Text)
				case StreamEventDone:
					cp := ev
					done = &cp
				}
			}
			if done == nil {
				t.Fatal("stream produced no Done event")
			}
			if text.String() != "hello" {
				t.Errorf("text = %q, want hello (partial output must still be delivered)", text.String())
			}
			if done.Incomplete != tc.want {
				t.Errorf("Done.Incomplete = %v, want %v", done.Incomplete, tc.want)
			}
		})
	}
}

// The Anthropic reader used bare `ch <-` sends: with the 64-slot buffer full
// and the consumer gone, the goroutine parked forever. Sends are ctx-aware
// now, so cancelling the consumer must reap the reader without draining.
func TestAnthropicStreamReaderExitsWhenConsumerCancels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for i := 0; ; i++ {
			// message_start first so the SDK decodes a well-formed stream, then
			// an unbounded run of text deltas until the client hangs up.
			ev := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n"
			if i == 0 {
				ev = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
					"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"
			}
			if _, err := io.WriteString(w, ev); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer srv.Close()

	const readerMarker = "(*AnthropicProvider).ChatStream.func"
	p := NewAnthropicProviderWithBaseURL("k", "claude-test", 0, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := p.ChatStream(ctx, []Message{{Role: "user", Content: []ContentBlock{TextBlock("hi")}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("stream closed before producing any event")
		}
		_ = ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event within 5s")
	}
	// Give the reader time to fill the 64-slot buffer and park on a send.
	if !waitForGoroutineState(t, readerMarker, true, 5*time.Second) {
		t.Fatalf("reader goroutine %q not running before cancel", readerMarker)
	}
	time.Sleep(200 * time.Millisecond)
	cancel()
	// Deliberately do not drain ch: a bare send would never return.
	if !waitForGoroutineState(t, readerMarker, false, 5*time.Second) {
		t.Fatal("anthropic stream reader still alive 5s after the consumer cancelled (goroutine leak)")
	}
}

func waitForGoroutineState(t *testing.T, marker string, wantPresent bool, timeout time.Duration) bool {
	t.Helper()
	buf := make([]byte, 1<<20)
	deadline := time.Now().Add(timeout)
	for {
		n := runtime.Stack(buf, true)
		present := strings.Contains(string(buf[:n]), marker)
		if present == wantPresent {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A completed stream still reports usage; sanity check for the Incomplete wiring.
func TestStreamEventIncompleteRoundTripsThroughTape(t *testing.T) {
	ev := StreamEvent{Type: StreamEventDone, Usage: &TokenUsage{InputTokens: 1}, Truncated: true, Incomplete: true}
	te := fromStreamEvent(ev)
	if !te.Incomplete {
		t.Fatal("tape event dropped Incomplete")
	}
	back := te.toStreamEvent()
	if !back.Incomplete || !back.Truncated || back.Usage == nil || back.Usage.InputTokens != 1 {
		t.Fatalf("round trip = %+v, want Incomplete+Truncated+Usage preserved", back)
	}
}

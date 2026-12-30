// stream regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue4146_test.go ----

type slowStreamFake struct {
	events       []StreamEvent
	producerDone chan struct{}
}

func newSlowStreamFake(n int) *slowStreamFake {
	events := make([]StreamEvent, n)
	for i := range events {
		events[i] = StreamEvent{Type: StreamEventText, Text: fmt.Sprintf("chunk-%d", i)}
	}
	return &slowStreamFake{events: events, producerDone: make(chan struct{})}
}

func (s *slowStreamFake) Name() string { return "slowfake" }

func (s *slowStreamFake) CountTokens(ctx context.Context, messages []Message) (int, error) {
	return 1, nil
}

func (s *slowStreamFake) Chat(ctx context.Context, messages []Message, tools []ToolDefinition) (*ChatResponse, error) {
	return &ChatResponse{Message: Message{Role: "assistant", Content: []ContentBlock{{Type: "text", Text: "chat"}}}, StopReason: "end_turn"}, nil
}

func (s *slowStreamFake) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	src := make(chan StreamEvent)
	go func() {
		defer close(src)
		for _, ev := range s.events {
			select {
			case src <- ev:
			case <-time.After(10 * time.Second):
				return
			}
		}
		close(s.producerDone)
	}()
	return src, nil
}

func TestTapeRecordStreamAbandonDrainsAndAligns(t *testing.T) {
	dir := t.TempDir()
	tape := filepath.Join(dir, "traj.llmtape.jsonl")
	fake := newSlowStreamFake(4)

	t.Setenv("GGCODE_LLM_TAPE", "record:"+tape)
	rp := WrapLLMTapeFromEnv(fake)

	ctx, cancel := context.WithCancel(context.Background())
	stream, err := rp.ChatStream(ctx, []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}

	<-stream
	cancel()

	select {
	case <-fake.producerDone:
	case <-time.After(8 * time.Second):
		t.Fatal("inner producer never finished: record goroutine leaked on abandoned consumer (src not drained)")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if ok := tapeHasStreamEntry(t, tape); ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("tape never gained a stream entry after abandon: replay alignment broken")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func tapeHasStreamEntry(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var probe struct {
			Kind   string      `json:"kind"`
			Events interface{} `json:"ev"`
		}
		if json.Unmarshal([]byte(line), &probe) != nil {
			continue
		}
		if probe.Kind == "stream" && probe.Events != nil {
			return true
		}
	}
	return false
}

func TestFaultInjectStreamAbandonDrains(t *testing.T) {
	fake := newSlowStreamFake(4)

	t.Setenv(llmFaultEnv, "omit-content@1")
	w := WrapLLMFaultFromEnv(fake)
	fp, ok := w.(*FaultProvider)
	if !ok {
		t.Fatalf("expected *FaultProvider, got %T", w)
	}

	ctx, cancel := context.WithCancel(context.Background())
	stream, err := fp.ChatStream(ctx, []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}

	<-stream
	cancel()

	select {
	case <-fake.producerDone:
	case <-time.After(8 * time.Second):
		t.Fatal("inner producer never finished: fault-inject goroutine leaked on abandoned consumer (src not drained)")
	}
}

// ---- from zz_issue4266_test.go ----

func TestReadResponsesStream_SendHonorsCtx_Issue4266(t *testing.T) {
	p := &OpenAIResponsesProvider{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := make(chan StreamEvent, 1)
	ch <- StreamEvent{Type: StreamEventText, Text: "fill"}
	cancel()

	sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"y\"}\n\n"
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(sse)), Header: http.Header{}}

	done := make(chan struct{})
	var retryable bool
	var lastErr error
	go func() {
		retryable, lastErr = p.readResponsesStream(ctx, resp, ch, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("readResponsesStream hung on a bare send with full buffer + cancelled ctx (goroutine leak, #4266 regression)")
	}
	if retryable {
		t.Fatal("must not report retryable after ctx cancellation")
	}
	if lastErr != context.Canceled {
		t.Fatalf("lastErr = %v, want context.Canceled", lastErr)
	}
}

// ---- from zz_issue5193_test.go ----

// #5193: ChatStream reset semantics must match Chat's err==nil reset -
// a stream that opens cleanly and closes cleanly (even with zero output
// events) resets consecutiveFail. Only a DELIVERED error event keeps the
// counter. Scenario from the issue: 2 soft failures + 1 clean-empty
// stream used to leave count=2, so the next soft failure prematurely
// failed over a recovered primary.

func issue5193TwoSoftFailures(t *testing.T, fp *FallbackProvider) {
	t.Helper()
	for i := 0; i < 2; i++ {
		if _, err := fp.Chat(context.Background(), nil, nil); err == nil {
			t.Fatalf("seed chat %d: expected soft failure", i)
		}
	}
	if fp.HasFailedOver() {
		t.Fatal("seed must not fail over (2 < threshold)")
	}
}

func TestIssue5193_ErrorStreamKeepsCounter(t *testing.T) {
	ch := make(chan StreamEvent, 2)
	ch <- StreamEvent{Type: StreamEventError, Error: errors.New("stream boom")}
	close(ch)
	fp := issue5193Provider(func() <-chan StreamEvent { return ch })

	issue5193TwoSoftFailures(t, fp)

	stream, err := fp.ChatStream(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range stream {
	}

	_, _ = fp.Chat(context.Background(), nil, nil)
	if !fp.HasFailedOver() {
		t.Fatal("delivered error event must keep the fail counter")
	}
}

func TestIssue5193_OutputStreamStillResets(t *testing.T) {
	ch := make(chan StreamEvent, 1)
	ch <- StreamEvent{Type: StreamEventText, Text: "hello"}
	close(ch)
	fp := issue5193Provider(func() <-chan StreamEvent { return ch })

	issue5193TwoSoftFailures(t, fp)

	stream, err := fp.ChatStream(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range stream {
	}

	_, _ = fp.Chat(context.Background(), nil, nil)
	if fp.HasFailedOver() {
		t.Fatal("clean stream with output must still reset (regression guard)")
	}
}

func issue5193Provider(emptyOrEvents func() <-chan StreamEvent) *FallbackProvider {
	primary := &streamProducerProvider{
		mockProvider: mockProvider{name: "primary", chatErr: errors.New("soft transient")},
		streamFn: func(ctx context.Context) (<-chan StreamEvent, error) {
			return emptyOrEvents(), nil
		},
	}
	fallback := &mockProvider{name: "fallback"}
	return NewCascadeProvider([]Provider{primary, fallback}, "primary -> fallback")
}

func TestIssue5193_EmptyStreamResetsCounter(t *testing.T) {
	ch := make(chan StreamEvent)
	close(ch)
	fp := issue5193Provider(func() <-chan StreamEvent { return ch })

	issue5193TwoSoftFailures(t, fp)

	stream, err := fp.ChatStream(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range stream {
	}

	_, _ = fp.Chat(context.Background(), nil, nil)
	if fp.HasFailedOver() {
		t.Fatal("clean-empty stream must reset consecutiveFail (premature failover)")
	}
}

// ---- from zz_issue5197_test.go ----

// Issue #5197: when request_timeout > 0, the ChatStream retry loop must rebuild
// the per-attempt timeout context after cancelAttempt(). The broken condition
// (`attempt == 0 || requestTimeout <= 0`) skipped the rebuild on retries, so
// attempt 1+ ran on an already-canceled ctx and died with "context canceled"
// instead of a real request. The regression pin: first hit returns a retryable
// 503, second hit succeeds; with a positive requestTimeout the stream must
// still reach the server twice and complete without a context-canceled error.

func TestIssue5197OpenAIStreamRetryRebuildsTimeoutContext(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"message":"overloaded","type":"server_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[{\"finish_reason\":\"stop\",\"delta\":{}}]}\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIProviderWithBaseURL("sk-test", "test-model", 1024, srv.URL+"/v1")
	p.setCallPolicy(callPolicy{maxRetries: 2, requestTimeout: 10 * time.Second})

	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var text strings.Builder
	var done, gotErr bool
	for ev := range ch {
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventDone:
			done = true
		case StreamEventError:
			gotErr = true
			t.Errorf("unexpected error event: %v", ev.Error)
		}
	}
	if gotErr {
		t.Fatal("stream errored (see error event above)")
	}
	if !done {
		t.Fatal("no Done event")
	}
	if text.String() != "ok" {
		t.Errorf("text = %q, want ok", text.String())
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("server hits = %d, want 2 (retry must run on a fresh timeout ctx, not a canceled one)", got)
	}
}

func TestIssue5197AnthropicStreamRetryRebuildsTimeoutContext(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
		io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n")
		io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n")
		io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	p := NewAnthropicProviderWithBaseURL("test-key", "claude-sonnet-4-5", 1024, srv.URL)
	p.setCallPolicy(callPolicy{maxRetries: 2, requestTimeout: 10 * time.Second})

	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var text strings.Builder
	var done, gotErr bool
	for ev := range ch {
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventDone:
			done = true
		case StreamEventError:
			gotErr = true
			t.Errorf("unexpected error event: %v", ev.Error)
		}
	}
	if gotErr {
		t.Fatal("stream errored (see error event above)")
	}
	if !done {
		t.Fatal("no Done event")
	}
	if text.String() != "ok" {
		t.Errorf("text = %q, want ok", text.String())
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("server hits = %d, want 2 (retry must run on a fresh timeout ctx, not a canceled one)", got)
	}
}

func TestIssue5197OpenAIResponsesStreamRetryRebuildsTimeoutContext(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"message":"overloaded","type":"server_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
		io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("sk-test", "gpt-5-codex", 1024, srv.URL+"/v1")
	p.setCallPolicy(callPolicy{maxRetries: 2, requestTimeout: 10 * time.Second})

	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var text strings.Builder
	var done, gotErr bool
	for ev := range ch {
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventDone:
			done = true
		case StreamEventError:
			gotErr = true
			t.Errorf("unexpected error event: %v", ev.Error)
		}
	}
	if gotErr {
		t.Fatal("stream errored (see error event above)")
	}
	if !done {
		t.Fatal("no Done event")
	}
	if text.String() != "ok" {
		t.Errorf("text = %q, want ok", text.String())
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("server hits = %d, want 2 (retry must run on a fresh timeout ctx, not a canceled one)", got)
	}
}

// ---- from zz_issue561_test.go ----

func TestIssue561A_ChatSendsMaxTokensFromAdaptiveCap(t *testing.T) {
	var gotMaxTokens any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotMaxTokens = body["max_tokens"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer server.Close()

	p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 12345, server.URL+"/v1")

	p.SetAdaptiveCap(&adaptiveCap{key: "issue561-test-a", userHint: 4096})
	p.cap.cur.Store(4096)

	if _, err := p.Chat(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if gotMaxTokens == nil {
		t.Fatalf("BUG A: request body has no max_tokens — adaptive cap is write-only")
	}
	if mt, ok := gotMaxTokens.(float64); !ok || int(mt) != 4096 {
		t.Fatalf("BUG A: expected max_tokens=4096 (cap.Get()), got %#v", gotMaxTokens)
	}
}

func TestIssue561A_ChatStreamSendsMaxTokensFromAdaptiveCap(t *testing.T) {
	var gotMaxTokens any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotMaxTokens = body["max_tokens"]
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 12345, server.URL+"/v1")
	p.SetAdaptiveCap(&adaptiveCap{key: "issue561-test-a2", userHint: 2048})
	p.cap.cur.Store(2048)

	ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream returned error: %v", err)
	}
	for range ch {
	}
	if gotMaxTokens == nil {
		t.Fatalf("BUG A: stream request body has no max_tokens")
	}
	if mt, ok := gotMaxTokens.(float64); !ok || int(mt) != 2048 {
		t.Fatalf("BUG A(stream): expected max_tokens=2048, got %#v", gotMaxTokens)
	}
}

func TestIssue561A_ChatSendsMaxTokensWithoutCap(t *testing.T) {
	var gotMaxTokens any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotMaxTokens = body["max_tokens"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer server.Close()

	p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 999, server.URL+"/v1")
	if _, err := p.Chat(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if mt, ok := gotMaxTokens.(float64); !ok || int(mt) != 999 {
		t.Fatalf("BUG A: without cap, expected max_tokens=999 (configured), got %#v", gotMaxTokens)
	}
}

func TestIssue561F_Status401WithPeriodIsNotRetryable(t *testing.T) {
	if isRetryable(fmt.Errorf("request failed with status 401.")) {
		t.Fatalf("BUG F: 'status 401.' (period-terminated) must be non-retryable")
	}
}

func TestIssue561F_StatusTerminatorAnchors(t *testing.T) {
	cases := []struct {
		msg  string
		code string
		want bool
	}{
		{"request failed with status 401.", "401", true},
		{"request failed with status 403)", "403", true},
		{"error (status 404;", "404", true},
		{"failed with status 500:", "500", true},
		{"failed with status 429, retry later", "429", true},
		{"requested 40123 tokens", "401", false},
		{"id=4019x", "401", false},
	}
	for _, c := range cases {
		if got := containsHTTPStatus(c.msg, c.code); got != c.want {
			t.Errorf("containsHTTPStatus(%q, %q) = %v, want %v", c.msg, c.code, got, c.want)
		}
	}
}

func TestIssue561E_StreamRoutesChoiceByIndex(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")

		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[{\"index\":1,\"delta\":{\"role\":\"assistant\",\"content\":\"hello from index 1\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[{\"index\":1,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":4,\"total_tokens\":7}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 128, server.URL+"/v1")
	ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream returned error: %v", err)
	}
	var text strings.Builder
	var sawDone bool
	for ev := range ch {
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventError:
			t.Fatalf("stream error: %v", ev.Error)
		case StreamEventDone:
			sawDone = true
		}
	}
	if !sawDone {
		t.Fatalf("stream never completed")
	}
	if got := text.String(); !strings.Contains(got, "hello from index 1") {
		t.Fatalf("BUG E: delta at choice index 1 was dropped, got text %q", got)
	}
}

func TestIssue561G_HTTPClientTimeoutPreserved(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer server.Close()

	cfg := openai.DefaultConfig("test-key")
	cfg.BaseURL = server.URL + "/v1"

	cfg.HTTPClient = &http.Client{
		Timeout:   1 * time.Nanosecond,
		Transport: http.DefaultTransport,
	}
	p := NewOpenAIProviderWithConfig(cfg, "test-key", "test-model", 128, "issue561-g")

	origSleep := retrySleep
	defer func() { retrySleep = origSleep }()
	var sleeps int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retrySleep = func(sctx context.Context, d time.Duration) error {
		if atomic.AddInt32(&sleeps, 1) >= 3 {
			cancel()
			return sctx.Err()
		}
		return nil
	}

	done := make(chan error, 1)
	go func() {
		_, err := p.Chat(ctx, []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("BUG G: caller HTTPClient.Timeout was dropped — request succeeded despite 1ns timeout")
		}
		if atomic.LoadInt32(&sleeps) < 3 {
			t.Fatalf("BUG G: loop ended after %d backoffs; expected >=3 failed attempts proving the 1ns timeout still fires", sleeps)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("BUG G/#4729: in-place retry did not honor caller-context cancellation")
	}
}

func TestIssue561C_GeminiStreamUsageFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"a sufficiently long streamed reply\"}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[]},\"finishReason\":\"STOP\"}]}\n\n")
	}))
	defer server.Close()

	prov, err := NewGeminiProviderWithBaseURL("dummy", "gemini-2.5-flash", 128, server.URL)
	if err != nil {
		t.Fatalf("gemini provider: %v", err)
	}
	ch, err := prov.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hello world from the user prompt")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream returned error: %v", err)
	}
	var usage *TokenUsage
	for ev := range ch {
		if ev.Type == StreamEventError {
			t.Fatalf("stream error: %v", ev.Error)
		}
		if ev.Type == StreamEventDone {
			usage = ev.Usage
		}
	}
	if usage == nil {
		t.Fatalf("stream never emitted Done")
	}
	if usage.InputTokens <= 0 {
		t.Fatalf("BUG C: usage.InputTokens is %d (all-zero usage without fallback)", usage.InputTokens)
	}
	if usage.OutputTokens <= 0 {
		t.Fatalf("BUG C: usage.OutputTokens is %d (char-estimate fallback missing)", usage.OutputTokens)
	}
}

var _ = config.ResolvedEndpoint{}

// ---- from zz_issue577_test.go ----

func TestIssue577G_CombinedOverflowNotTreatedAsCapRejection(t *testing.T) {
	errs := []error{

		errors.New("your messages resulted in 40123 tokens; max_tokens 8192 exceeds the limit"),
		errors.New("prompt tokens exceeds maximum allowed tokens: input is too long; reduce max_tokens"),
		errors.New("prompt is too long and max_tokens too large for this request"),
		errors.New("request too large: input tokens exceeded; max_tokens must be smaller"),
	}
	for _, err := range errs {
		if !IsContextOverflowError(err) {
			t.Fatalf("precondition: IsContextOverflowError(%v) = false, want true (authority list)", err)
		}
		rejected, limit := maxTokensRejection(err)
		if rejected {
			t.Errorf("BUG G: maxTokensRejection(%v) = true (parsed=%d), want false — input overflow must not clamp the output cap", err, limit)
		}
	}

	rejected, limit := maxTokensRejection(errors.New("max_tokens is too large, must be at most 4096"))
	if !rejected || limit != 4096 {
		t.Errorf("control: maxTokensRejection(genuine) = %v,%d; want true,4096", rejected, limit)
	}
}

func TestIssue577G_CapNotClampedByOverflowMessage(t *testing.T) {

	c := &adaptiveCap{key: "issue577-g", userHint: 8192}
	c.cur.Store(8192)
	err := errors.New("your messages resulted in 40123 tokens; max_tokens 8192 exceeds the limit")
	if rejected, parsed := maxTokensRejection(err); rejected {
		c.OnRejected(parsed)
	}
	if got := c.Get(); got != 8192 {
		t.Errorf("BUG G: cap = %d after overflow error, want 8192 (unchanged)", got)
	}
}

func hijackAbortSSE(w http.ResponseWriter, events ...string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		panic("server does not support hijacking")
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	fmt.Fprint(buf, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
	for _, ev := range events {
		payload := "data: " + ev + "\n\n"
		fmt.Fprintf(buf, "%x\r\n%s\r\n", len(payload), payload)
	}
	buf.Flush()

}

func TestIssue577B_OpenAIStreamTruncatedResetPerAttempt(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {

			hijackAbortSSE(w, `{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 999, server.URL+"/v1")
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
			if ev.Type == StreamEventDone {
				done = &ev
			}
		case <-timeout:
			t.Fatal("BUG B: stream did not finish within 30s (retry loop hung)")
		}
	}
	if done == nil {
		t.Fatal("BUG B: no Done event on stream")
	}
	if attempts.Load() < 2 {
		t.Fatalf("expected >=2 server attempts, got %d — retry scenario not exercised", attempts.Load())
	}
	if done.Truncated {
		t.Error("BUG B: Done.Truncated = true after a fully-complete attempt 2 — stale flag from truncated attempt 1 leaked across retries, causing needless continue-prompts")
	}
}

func TestIssue577C_AnthropicStreamTruncatedResetPerAttempt(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {

			hijackAbortSSE(w,
				`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":0}}}`,
				`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":3}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n")
		fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer server.Close()

	p := NewAnthropicProviderWithBaseURL("test-key", "test-model", 999, server.URL)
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
			if ev.Type == StreamEventDone {
				done = &ev
			}
		case <-timeout:
			t.Fatal("BUG C: stream did not finish within 30s (retry loop hung)")
		}
	}
	if done == nil {
		t.Fatal("BUG C: no Done event on stream")
	}
	if attempts.Load() < 2 {
		t.Fatalf("expected >=2 server attempts, got %d — retry scenario not exercised", attempts.Load())
	}
	if done.Truncated {
		t.Error("BUG C: Done.Truncated = true after a fully-complete attempt 2 — stale flag from max_tokens attempt 1 leaked across retries")
	}
}

func TestIssue577A_TokenCountInQuotaMessageNotMisreadAs401(t *testing.T) {

	got := FriendlyError(errors.New("quota exceeded: 40123 tokens remaining until reset"))
	if strings.Contains(got, "config set api_key") || strings.Contains(got, "(401)") {
		t.Errorf("BUG A: FriendlyError(…40123 tokens remaining…) = %q — misread digit coincidence as 401 auth failure", got)
	}

	got = FriendlyError(errors.New("status code: 401, message: invalid api key"))
	if !strings.Contains(got, "(401)") {
		t.Errorf("control: anchored 401 no longer recognized: %q", got)
	}
}

type scriptedProvider struct {
	name    string
	streams [][]StreamEvent
	calls   atomic.Int32
}

func TestIssue577E_HTTPTimeoutClassifiedAsNetworkFailure(t *testing.T) {

	httpTimeout := &url.Error{
		Op:  "Post",
		URL: "https://api.example.com/v1/chat/completions",
		Err: context.DeadlineExceeded,
	}
	if got := ClassifyLLMError(httpTimeout); got != FailureNetwork {
		t.Errorf("BUG E: ClassifyLLMError(url.Error→DeadlineExceeded) = %v, want FailureNetwork — pure-timeout endpoints never reached FailoverTriggerRepeated", got)
	}

	if got := ClassifyLLMError(context.DeadlineExceeded); got != FailureNone {
		t.Errorf("ClassifyLLMError(bare DeadlineExceeded) = %v, want FailureNone (#528)", got)
	}
	wrapped := fmt.Errorf("stream request failed: %w", context.DeadlineExceeded)
	if got := ClassifyLLMError(wrapped); got != FailureNone {
		t.Errorf("ClassifyLLMError(fmt-wrapped DeadlineExceeded) = %v, want FailureNone (#528)", got)
	}
}

func TestIssue577F_MergeSystemPreservesNonTextBlocks(t *testing.T) {
	img := ContentBlock{Type: "image", ImageMIME: "image/png", ImageData: "aGk="}
	msgs := []Message{
		{Role: "system", Content: []ContentBlock{{Type: "text", Text: "sys1"}, img}},
		{Role: "system", Content: []ContentBlock{{Type: "text", Text: "sys2"}}},
		{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
	}
	result := MergeSystemMessages(msgs)
	if len(result) != 2 {
		t.Fatalf("expected 2 messages (merged system + user), got %d", len(result))
	}
	blocks := result[0].Content
	if len(blocks) != 3 {
		t.Fatalf("BUG F: expected 3 blocks (sys1, image, sys2), got %d: %+v", len(blocks), blocks)
	}
	if blocks[0].Text != "sys1" || blocks[1].Type != "image" || blocks[1].ImageData != "aGk=" || blocks[2].Text != "sys2" {
		t.Errorf("BUG F: unexpected merged blocks: %+v — image block from the first system message was dropped", blocks)
	}
}

func TestIssue577F_ImageOnlyFirstSystemStillMerges(t *testing.T) {
	img := ContentBlock{Type: "image", ImageMIME: "image/png", ImageData: "aGk="}
	msgs := []Message{
		{Role: "system", Content: []ContentBlock{img}},
		{Role: "system", Content: []ContentBlock{{Type: "text", Text: "later"}}},
		{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
	}
	result := MergeSystemMessages(msgs)
	if len(result) != 2 {
		t.Fatalf("expected merged output (2 messages), got %d — image-only first system fell back to unmerged input", len(result))
	}
	blocks := result[0].Content
	if len(blocks) != 2 || blocks[0].Type != "image" || blocks[1].Text != "later" {
		t.Errorf("BUG F: unexpected merged blocks: %+v", blocks)
	}
}

// ---- from zz_review_stream_end_test.go ----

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

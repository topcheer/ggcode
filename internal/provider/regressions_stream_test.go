// stream regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue1163_1164_test.go ----

type zz116xProvider struct {
	name        string
	syncErr     error
	asyncErr    error
	text        string
	streamCalls int32
}

func (p *zz116xProvider) Name() string { return p.name }
func (p *zz116xProvider) CountTokens(ctx context.Context, messages []Message) (int, error) {
	return len(messages) * 10, nil
}
func (p *zz116xProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition) (*ChatResponse, error) {
	if p.syncErr != nil {
		return nil, p.syncErr
	}
	return &ChatResponse{Message: Message{Role: "assistant"}}, nil
}
func (p *zz116xProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	p.streamCalls++
	if p.syncErr != nil {
		return nil, p.syncErr
	}
	ch := make(chan StreamEvent, 8)
	if p.asyncErr != nil {
		ch <- StreamEvent{Type: StreamEventError, Error: p.asyncErr}
	} else if p.text != "" {
		ch <- StreamEvent{Type: StreamEventText, Text: p.text}
	}
	ch <- StreamEvent{Type: StreamEventDone}
	close(ch)
	return ch, nil
}

var (
	errQuotaA = errors.New("insufficient_quota: quota exceeded on primary A")
	errQuotaB = errors.New("insufficient_quota: quota exceeded on B")
	errAuthB  = errors.New("401 Unauthorized: invalid_api_key on B")
)

func TestIssue1164_SyncFailoverRetryStreamIsWatched(t *testing.T) {
	a := &zz116xProvider{name: "a", syncErr: errQuotaA}
	b := &zz116xProvider{name: "b", asyncErr: errQuotaB}
	c := &zz116xProvider{name: "c", text: "from-c"}
	fp := NewCascadeProvider([]Provider{a, b, c}, "a->b->c")

	out, err := fp.ChatStream(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("unexpected sync error: %v", err)
	}

	gotText := ""
	var gotErrors []error
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range out {
			switch ev.Type {
			case StreamEventError:
				if ev.Error != nil {
					gotErrors = append(gotErrors, ev.Error)
				}
			case StreamEventText:
				gotText += ev.Text
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out consuming stream")
	}

	if len(gotErrors) != 0 {
		t.Fatalf("expected chained failover to hide b's async error, got %v", gotErrors)
	}
	if gotText != "from-c" {
		t.Fatalf("expected output from c, got %q", gotText)
	}
	if !fp.HasFailedOver() {
		t.Fatal("expected failover to be recorded")
	}
	if c.streamCalls == 0 {
		t.Fatal("expected c to receive the retried request (chained failover)")
	}
}

// ---- from zz_issue2573_test.go ----

var _ callPolicySetter = (*OpenAIResponsesProvider)(nil)

func TestIssue2573ChatRetriesTransientFailures(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, "upstream overloaded")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"r1","status":"completed","output":[]}`)
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("sk-test", "gpt-5-codex", 1024, srv.URL+"/v1")
	p.setCallPolicy(callPolicy{maxRetries: 3})

	resp, err := p.Chat(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp == nil {
		t.Fatal("resp is nil")
	}
	if got := hits.Load(); got != 3 {
		t.Errorf("server hits = %d, want 3 (two 503s retried, third succeeds)", got)
	}
}

func TestIssue2573ChatDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"r1","status":"completed","output":[]}`)
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("sk-test", "gpt-5-codex", 1024, srv.URL+"/v1")
	p.setCallPolicy(callPolicy{requestTimeout: 250 * time.Millisecond})

	start := time.Now()
	_, err := p.Chat(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected deadline error, got nil")
	}
	if !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Errorf("err = %v, want context deadline exceeded", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("elapsed = %v, deadline clearly not honored", elapsed)
	}
}

func TestIssue2573RegistryWiresPolicyExplicitProtocol(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"r1","status":"completed","output":[]}`)
	}))
	defer srv.Close()

	prov, err := NewProvider(&config.ResolvedEndpoint{
		Protocol:       "openai-responses",
		APIKey:         "sk-test",
		Model:          "gpt-5-codex",
		MaxTokens:      1024,
		BaseURL:        srv.URL + "/v1",
		RequestTimeout: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	if _, ok := prov.(*OpenAIResponsesProvider); !ok {
		t.Fatalf("provider type = %T, want *OpenAIResponsesProvider", prov)
	}

	start := time.Now()
	_, err = prov.Chat(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("err = %v, want context deadline exceeded (policy was dropped by registry?)", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("elapsed = %v, request_timeout not honored", elapsed)
	}
}

func TestIssue2573RegistryWiresPolicyURLSniffFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"r1","status":"completed","output":[]}`)
	}))
	defer srv.Close()

	prov, err := NewProvider(&config.ResolvedEndpoint{
		Protocol:       "openai",
		APIKey:         "sk-test",
		Model:          "gpt-5-codex",
		MaxTokens:      1024,
		BaseURL:        srv.URL + "/v1/responses",
		RequestTimeout: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	rp, ok := prov.(*OpenAIResponsesProvider)
	if !ok {
		t.Fatalf("provider type = %T, want *OpenAIResponsesProvider (URL sniff failed?)", prov)
	}
	_ = rp

	start := time.Now()
	_, err = prov.Chat(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("err = %v, want context deadline exceeded (policy was dropped by URL-sniff branch?)", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("elapsed = %v, request_timeout not honored", elapsed)
	}
}

func TestIssue2573StreamDeadlineCoversFullStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { _ = recover() }()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hel\"}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("sk-test", "gpt-5-codex", 1024, srv.URL+"/v1")

	p.setCallPolicy(callPolicy{requestTimeout: 5 * time.Second})

	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	start := time.Now()
	var text strings.Builder
	var gotErr error
	first := true
	for ev := range ch {
		if first {
			start = time.Now()
			first = false
		}
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventError:
			gotErr = ev.Error
		}
	}
	elapsed := time.Since(start)
	if text.String() != "hel" {
		t.Errorf("text = %q, want hel (pre-deadline delta must be delivered)", text.String())
	}
	if gotErr == nil || !(strings.Contains(gotErr.Error(), "context deadline exceeded") || strings.Contains(gotErr.Error(), "broken pipe") || strings.Contains(gotErr.Error(), "unexpected EOF")) {
		t.Errorf("err = %v, want deadline-class terminal error", gotErr)
	}
	if elapsed > 10*time.Second {
		t.Errorf("elapsed = %v, stream deadline not honored", elapsed)
	}
}

func TestIssue2573StreamRetriesTransportFailureBeforeEmission(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {

			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "2048")
			io.WriteString(w, ": keepalive\n\n")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
		io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("sk-test", "gpt-5-codex", 1024, srv.URL+"/v1")
	p.setCallPolicy(callPolicy{maxRetries: 2})

	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var text strings.Builder
	var done bool
	var gotErr error
	for ev := range ch {
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventDone:
			done = true
		case StreamEventError:
			gotErr = ev.Error
		}
	}
	if gotErr != nil {
		t.Fatalf("unexpected error event: %v", gotErr)
	}
	if !done {
		t.Fatal("no Done event")
	}
	if text.String() != "ok" {
		t.Errorf("text = %q, want ok (only retry-attempt content)", text.String())
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("server hits = %d, want 2 (first transport failure retried)", got)
	}
}

func TestIssue2573StreamDoesNotRetryAfterEmission(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "4096")
			io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"par\"}\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{}}\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIResponsesProvider("sk-test", "gpt-5-codex", 1024, srv.URL+"/v1")
	p.setCallPolicy(callPolicy{maxRetries: 3})

	ch, err := p.ChatStream(context.Background(), []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hi")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var text strings.Builder
	var gotErr error
	for ev := range ch {
		switch ev.Type {
		case StreamEventText:
			text.WriteString(ev.Text)
		case StreamEventError:
			gotErr = ev.Error
		}
	}
	if text.String() != "par" {
		t.Errorf("text = %q, want par (no duplicated replay)", text.String())
	}
	if gotErr == nil {
		t.Fatal("expected stream error after mid-stream failure, got none")
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("server hits = %d, want 1 (post-emission failure must be fatal, not retried)", got)
	}
}

// ---- from zz_issue3071_test.go ----

func TestIssue3071_FoldPreservesConsecutiveGuidanceUsers(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("do the thing")}},
		{Role: "assistant", Content: []ContentBlock{ToolUseBlock("call_1", "run_command", json.RawMessage(`{"command":"ls"}`))}},
		{Role: "user", Content: []ContentBlock{TextBlock("guidance one: focus on tests")}},
		{Role: "user", Content: []ContentBlock{TextBlock("guidance two: also check docs")}},
		{Role: "user", Content: []ContentBlock{TextBlock("guidance three: run vet afterwards")}},
		{Role: "assistant", Content: []ContentBlock{TextBlock("ok, proceeding")}},
	}

	got := foldInjectedUserMessages(messages, func(blocks []ContentBlock, prefix string) []ContentBlock {
		return blocks
	})

	if len(got) != len(messages) {
		t.Fatalf("message count changed: got %d, want %d", len(got), len(messages))
	}
	for i, m := range got {
		if m.Role != messages[i].Role {
			t.Errorf("message %d role changed: %q", i, m.Role)
		}
	}
	for _, want := range []string{"guidance one", "guidance two", "guidance three"} {
		found := false
		for _, m := range got {
			for _, b := range m.Content {
				if strings.Contains(b.Text, want) {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("guidance message %q dropped by fold (V2)", want)
		}
	}
}

func TestIssue3071_ChatStreamProducerExitsAfterConsumerCancel(t *testing.T) {
	const totalEvents = 200

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for i := 0; i < totalEvents; i++ {
			fmt.Fprintf(w, "data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"chunk%d\"},\"finish_reason\":null}]}\n\n", i)
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(2 * time.Millisecond)
		}
	}))
	defer server.Close()

	prov, err := NewProvider(&config.ResolvedEndpoint{
		Protocol:  "openai",
		BaseURL:   server.URL,
		APIKey:    "dummy",
		Model:     "gpt-test",
		MaxTokens: 128,
	})
	if err != nil {
		t.Fatalf("expected OpenAI provider, got error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := prov.ChatStream(ctx, []Message{
		{Role: "user", Content: []ContentBlock{TextBlock("hello")}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream error: %v", err)
	}

	<-ch
	<-ch
	cancel()

	deadline := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("producer goroutine leaked: channel not closed within 10s of consumer cancel (V1)")
		}
	}
}

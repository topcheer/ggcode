// fallback regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/genai"
)

// ---- from issue_1244_test.go ----

type asyncBrokenStreamProvider struct {
	name  string
	calls atomic.Int32
}

func (p *asyncBrokenStreamProvider) Name() string { return p.name }
func (p *asyncBrokenStreamProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition) (*ChatResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *asyncBrokenStreamProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	p.calls.Add(1)
	ch := make(chan StreamEvent, 1)
	ch <- StreamEvent{Type: StreamEventError, Error: errors.New("insufficient_quota: quota exceeded (async #" + p.name + ")")}
	close(ch)
	return ch, nil
}
func (p *asyncBrokenStreamProvider) CountTokens(ctx context.Context, messages []Message) (int, error) {
	return 0, nil
}

type okStreamProvider struct {
	name  string
	calls atomic.Int32
}

func (p *okStreamProvider) Name() string { return p.name }
func (p *okStreamProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition) (*ChatResponse, error) {
	return &ChatResponse{Message: Message{Role: "assistant"}}, nil
}
func (p *okStreamProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	p.calls.Add(1)
	ch := make(chan StreamEvent, 2)
	ch <- StreamEvent{Type: StreamEventText, Text: "hello from " + p.name}
	close(ch)
	return ch, nil
}
func (p *okStreamProvider) CountTokens(ctx context.Context, messages []Message) (int, error) {
	return 0, nil
}

func collectStream1244(t *testing.T, stream <-chan StreamEvent) (texts []string, lastErr error, systemNotices int) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-stream:
			if !ok {
				return texts, lastErr, systemNotices
			}
			switch ev.Type {
			case StreamEventText:
				texts = append(texts, ev.Text)
			case StreamEventError:
				lastErr = ev.Error
			case StreamEventSystem:
				systemNotices++
			}
		case <-deadline:
			t.Fatal("stream did not terminate within 5s (infinite failover recursion?)")
			return
		}
	}
}

func TestFallback_AsyncDoubleFailureChainsToThirdProvider(t *testing.T) {
	a := &asyncBrokenStreamProvider{name: "A"}
	b := &asyncBrokenStreamProvider{name: "B"}
	c := &okStreamProvider{name: "C"}
	fp := NewCascadeProvider([]Provider{a, b, c}, "A -> B -> C")

	stream, err := fp.ChatStream(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("ChatStream sync start must succeed (async failure comes later), got: %v", err)
	}
	texts, lastErr, notices := collectStream1244(t, stream)
	if lastErr != nil {
		t.Fatalf("chain must recover to C, but consumer saw error: %v", lastErr)
	}
	if len(texts) != 1 || texts[0] != "hello from C" {
		t.Fatalf("expected C's text, got %v", texts)
	}
	if c.calls.Load() != 1 {
		t.Fatalf("C must be attempted exactly once, got %d", c.calls.Load())
	}
	if notices != 2 {
		t.Fatalf("expected 2 failover system notices (A->B, B->C), got %d", notices)
	}
}

func TestFallback_FullyBrokenAsyncChainTerminates(t *testing.T) {
	a := &asyncBrokenStreamProvider{name: "A"}
	b := &asyncBrokenStreamProvider{name: "B"}
	fp := NewCascadeProvider([]Provider{a, b}, "A -> B")

	stream, err := fp.ChatStream(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("ChatStream sync start: %v", err)
	}
	texts, lastErr, _ := collectStream1244(t, stream)
	if lastErr == nil {
		t.Fatalf("fully-broken chain must surface the error, got texts %v", texts)
	}

	if a.calls.Load() != 2 || b.calls.Load() != 1 {
		t.Fatalf("expected A=2 (initial + wrap retry), B=1 (budget = one revolution); got A=%d, B=%d", a.calls.Load(), b.calls.Load())
	}
}

// ---- from zz_issue2282_test.go ----

func TestIssue2282GeminiConsumesOverrideMaxTokens(t *testing.T) {
	g := &GeminiProvider{temperature: 0.7}
	so := SamplingOverrideSetter(g)
	so.SetSamplingOverride(&SamplingOverride{MaxTokens: 777})
	defer so.SetSamplingOverride(nil)

	if got := g.effectiveMaxTokens(); got != 777 {
		t.Errorf("override budget must win, got %d", got)
	}
	cfg := &genai.GenerateContentConfig{}
	g.applySamplingConfig(cfg)
	if cfg.MaxOutputTokens != 777 {
		t.Errorf("MaxOutputTokens must reach the config, got %d", cfg.MaxOutputTokens)
	}
}

func TestIssue2282GeminiFallbackChain(t *testing.T) {
	g := &GeminiProvider{}
	if got := g.effectiveMaxTokens(); got != 0 {
		t.Errorf("no override/cap/config: zero must hold, got %d", got)
	}

	cfg := &genai.GenerateContentConfig{}
	g.applySamplingConfig(cfg)
	if cfg.MaxOutputTokens != 0 {
		t.Errorf("zero budget must not be written, got %d", cfg.MaxOutputTokens)
	}
}

// ---- from zz_issue5119_test.go ----

// TestIssue5119GLM5ContextWindows pins the glm-5.x entries added to
// knownModelContextWindows (#5119: sub-agents on glm-5.x models previously
// missed the table and fell back to the 128k default, compacting immediately).
//
// Values mirror the canonical vendor-scoped table in
// internal/config/context_window.go (base-name entries).
func TestIssue5119GLM5ContextWindows(t *testing.T) {
	cases := []struct {
		model  string
		window int
	}{
		{"glm-5.3", 1_048_576},
		{"glm-5.3-flash", 1_000_000},
		{"glm-5.3-flashx", 1_000_000},
		{"glm-5.3-highspeed", 1_000_000},
		{"glm-5.2", 1_048_576},
		{"glm-5.2-fast", 1_000_000},
		{"glm-5.1", 204_800},
		{"glm-5-turbo", 200_000},
		{"glm-5-free", 204_800},
		{"glm-5v-turbo", 200_000},
		{"glm-4.5-flash", 131_072},
		{"glm-4.5v", 64_000},
		{"glm-4.6v", 128_000},
		{"glm-4.7-flash", 200_000},
		{"glm-4.7-flashx", 200_000},
		{"glm-4.7-free", 204_800},
	}
	for _, tc := range cases {
		if got := LookupKnownModelContextWindow(tc.model); got != tc.window {
			t.Errorf("LookupKnownModelContextWindow(%q) = %d, want %d", tc.model, got, tc.window)
		}
	}
}

// TestIssue5119RetiredFamilyStillProbes reconciles #5119 with the #1287
// contract: bare glm-4.5, glm-4.5-air, glm-4.6, glm-4.7 and glm-5 keep NO
// static entry (must stay on the live-probe path) even though their window
// values are known - see TestIssue1287_GLM4ExactOnly.
func TestIssue5119RetiredFamilyStillProbes(t *testing.T) {
	for _, victim := range []string{"glm-4.5", "glm-4.5-air", "glm-4.6", "glm-4.7", "glm-5"} {
		if got := LookupKnownModelContextWindow(victim); got != 0 {
			t.Errorf("#1287 contract broken: %s got static window %d, want 0 (probe path)", victim, got)
		}
	}
}

// TestIssue5119UnknownModelFallbackUnchanged asserts an unknown model still
// returns 0 so initialContextWindow keeps its defaultContextWindow fallback.
func TestIssue5119UnknownModelFallbackUnchanged(t *testing.T) {
	for _, m := range []string{"", "totally-unknown-model", "zzz"} {
		if got := LookupKnownModelContextWindow(m); got != 0 {
			t.Errorf("LookupKnownModelContextWindow(%q) = %d, want 0 (fallback path)", m, got)
		}
	}
}

// TestIssue5119PrefixOrderGuards pins the order-sensitive prefix matching:
// a more specific variant must not be captured by its general prefix entry,
// and pre-existing glm-4 entries must keep their original behavior.
func TestIssue5119PrefixOrderGuards(t *testing.T) {
	if got := LookupKnownModelContextWindow("glm-5.3-flash"); got == 1_048_576 {
		t.Errorf("glm-5.3-flash incorrectly captured by glm-5.3 entry (got %d)", got)
	}
	if got := LookupKnownModelContextWindow("glm-5.2"); got == 204_800 {
		t.Errorf("glm-5.2 incorrectly captured by a glm-5 family entry (got %d)", got)
	}
	if got := LookupKnownModelContextWindow("GLM-5.3"); got != 1_048_576 {
		t.Errorf("case-insensitive lookup broke: got %d, want 1048576", got)
	}
	// Pre-existing glm-4 behavior must be unchanged.
	if got := LookupKnownModelContextWindow("glm-4-plus"); got != 128_000 {
		t.Errorf("glm-4-plus = %d, want 128000 (regression)", got)
	}
	if got := LookupKnownModelContextWindow("glm-4"); got != 128_000 {
		t.Errorf("glm-4 exact = %d, want 128000 (regression)", got)
	}
	if got := LookupKnownModelContextWindow("glm-4-long"); got != 1_000_000 {
		t.Errorf("glm-4-long = %d, want 1000000 (regression)", got)
	}
}

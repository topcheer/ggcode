package tool

// Adopted from the PR #6300 review probes (JollyFinch's mutation M6) as a
// permanent pin. Proves the "exactly once per provider Chat" semantics on the
// two multi-call paths the shipped pin (TestLLMCallForwardsChatUsage) does not
// exercise: full schema exhaustion (3 attempts) and the image-input candidate
// fallback loop. Pure addition (no production change): with llm_call's
// emitUsage turned into a no-op all three tests go RED ("sink got []").

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

type review6300Reply struct {
	resp *provider.ChatResponse
	err  error
}

// review6300Provider answers each Chat with the next scripted reply; past the
// script every call errors (so an unexpected extra Chat fails loudly).
type review6300Provider struct {
	script []review6300Reply
	chats  int
}

func (p *review6300Provider) Name() string { return "review-6300" }

func (p *review6300Provider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return nil, errors.New("review6300Provider: ChatStream is not wired")
}

func (p *review6300Provider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func (p *review6300Provider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	i := p.chats
	p.chats++
	if i >= len(p.script) {
		return nil, errors.New("review6300Provider: script exhausted (unexpected extra Chat)")
	}
	return p.script[i].resp, p.script[i].err
}

func review6300Text(text string, u provider.TokenUsage) *provider.ChatResponse {
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock(text)}},
		Usage:   u,
	}
}

var review6300Schema = json.RawMessage("{\"type\":\"object\",\"required\":[\"title\"]}")

// Three schema-invalid answers -> three provider calls -> three sink entries,
// one per call, in call order (distinct usage per call makes order provable).
func TestReview6300M6_SchemaExhaustionForwardsEachOfThreeAttempts(t *testing.T) {
	u1 := provider.TokenUsage{InputTokens: 10, OutputTokens: 1}
	u2 := provider.TokenUsage{InputTokens: 20, OutputTokens: 2}
	u3 := provider.TokenUsage{InputTokens: 30, OutputTokens: 3}
	p := &review6300Provider{script: []review6300Reply{
		{resp: review6300Text("bad one", u1)},
		{resp: review6300Text("bad two", u2)},
		{resp: review6300Text("bad three", u3)},
	}}
	col := &usageCollector{}
	lt := LLMCallTool{Provider: p, OnUsage: col.cb}
	in := "{\"prompt\":\"extract\",\"schema\":" + string(review6300Schema) + "}"
	res, err := lt.Execute(context.Background(), json.RawMessage(in))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected a schema failure result, got: %s", res.Content)
	}
	if p.chats != 3 {
		t.Fatalf("provider Chat calls = %d, want 3", p.chats)
	}
	want := []provider.TokenUsage{u1, u2, u3}
	if !reflect.DeepEqual(col.got, want) {
		t.Fatalf("sink got %d entries %v, want exactly one per call: %v", len(col.got), col.got, want)
	}
	t.Logf("M6 schema exhaustion: chats=%d sink=%v", p.chats, col.got)
}

func review6300PNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.Black)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "probe.png")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func review6300ImageInput(t *testing.T, withSchema bool) string {
	t.Helper()
	imgJSON, _ := json.Marshal([]string{review6300PNG(t)})
	in := "{\"prompt\":\"describe\",\"image_paths\":" + string(imgJSON) + ",\"model\":\"m-a\""
	if withSchema {
		in += ",\"schema\":" + string(review6300Schema)
	}
	return in + "}"
}

// Image-input fallback: candidate 1 rejects (Chat error -> no response, so no
// usage exists to forward), candidate 2 answers -> exactly ONE entry for TWO
// provider calls. An errored call produced no response in this tool's model,
// and the forward sits after the error return.
func TestReview6300M6_ImageFallbackErroredCandidateForwardsNothing(t *testing.T) {
	u2 := provider.TokenUsage{InputTokens: 200, OutputTokens: 2}
	p := &review6300Provider{script: []review6300Reply{
		{err: errors.New("model m-a rejected the image input")},
		{resp: review6300Text("seen", u2)},
	}}
	col := &usageCollector{}
	lt := LLMCallTool{Provider: p, OnUsage: col.cb, AvailableModels: func() []string { return []string{"m-a", "m-b"} }}
	res, err := lt.Execute(context.Background(), json.RawMessage(review6300ImageInput(t, false)))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected fallback success, got: %s", res.Content)
	}
	if p.chats != 2 {
		t.Fatalf("provider Chat calls = %d, want 2 (m-a errored, m-b answered)", p.chats)
	}
	if !reflect.DeepEqual(col.got, []provider.TokenUsage{u2}) {
		t.Fatalf("sink got %v, want exactly [200/2] (one per answered call)", col.got)
	}
	t.Logf("M6 image fallback (errored candidate): chats=%d sink=%v", p.chats, col.got)
}

// Image-input fallback with a schema re-ask on the serving candidate: m-a
// errors, m-b answers invalid then valid -> two answered calls -> TWO entries
// for THREE provider calls.
func TestReview6300M6_ImageFallbackWithReaskForwardsEachAnsweredCall(t *testing.T) {
	ua := provider.TokenUsage{InputTokens: 11, OutputTokens: 1}
	ub := provider.TokenUsage{InputTokens: 22, OutputTokens: 2}
	p := &review6300Provider{script: []review6300Reply{
		{err: errors.New("model m-a rejected the image input")},
		{resp: review6300Text("nope", ua)},
		{resp: review6300Text("{\"title\":\"x\"}", ub)},
	}}
	col := &usageCollector{}
	lt := LLMCallTool{Provider: p, OnUsage: col.cb, AvailableModels: func() []string { return []string{"m-a", "m-b"} }}
	res, err := lt.Execute(context.Background(), json.RawMessage(review6300ImageInput(t, true)))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected fallback success, got: %s", res.Content)
	}
	if p.chats != 3 {
		t.Fatalf("provider Chat calls = %d, want 3", p.chats)
	}
	if !reflect.DeepEqual(col.got, []provider.TokenUsage{ua, ub}) {
		t.Fatalf("sink got %v, want [11/1 22/2] (one per answered call, none for the errored one)", col.got)
	}
	t.Logf("M6 image fallback + re-ask: chats=%d sink=%v", p.chats, col.got)
}

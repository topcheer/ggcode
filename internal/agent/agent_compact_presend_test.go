package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// fillToSendBudget appends conversation groups until the token count reaches
// the prompt budget. That is the band between the budget and the
// auto-compact threshold in which the old pre-send hard guard dropped the
// oldest groups on every request. It stops on the first group past the
// budget, so the fixture stays well below the threshold.
func fillToSendBudget(t *testing.T, a *Agent) {
	t.Helper()
	chunk := strings.Repeat("x", 600)
	for i := 0; ; i++ {
		if a.ContextManager().TokenCount() >= a.promptBudget() {
			return
		}
		if i > 100000 {
			t.Fatal("fixture never reached the prompt budget")
		}
		a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.TextBlock("answer " + strconv.Itoa(i) + " " + chunk),
		}})
		a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock("continue " + strconv.Itoa(i) + " " + chunk),
		}})
	}
}

// nearLimitFixture returns an agent whose context sits between the prompt
// budget and the auto-compact threshold, and the mock provider that will
// receive its next request.
func nearLimitFixture(t *testing.T) (*Agent, *mockProvider) {
	t.Helper()
	mp := &mockProvider{chatResp: &provider.ChatResponse{Message: provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{{Type: "text", Text: "ok"}},
	}}}
	a := NewAgent(mp, tool.NewRegistry(), "", 1)
	if a == nil {
		t.Fatal("NewAgent returned nil")
	}
	t.Cleanup(a.Close)
	a.SetContextManager(ctxpkg.NewManager(200000))
	fillToSendBudget(t, a)
	budget := a.promptBudget()
	threshold := a.ContextManager().AutoCompactThreshold()
	tokens := a.ContextManager().TokenCount()
	if budget <= 0 || threshold <= budget {
		t.Fatalf("fixture needs a band between the prompt budget and the threshold: budget=%d threshold=%d", budget, threshold)
	}
	if tokens < budget || tokens >= threshold {
		t.Fatalf("fixture must sit in the band: tokens=%d budget=%d threshold=%d", tokens, budget, threshold)
	}
	t.Logf("fixture: tokens=%d budget=%d threshold=%d", tokens, budget, threshold)
	return a, mp
}

// conversationJSON fingerprints every non-system message, so a dynamic
// system prompt refreshed at run start does not mask (or fake) a change.
func conversationJSON(t *testing.T, msgs []provider.Message) string {
	t.Helper()
	var conv []provider.Message
	for _, msg := range msgs {
		if msg.Role != "system" {
			conv = append(conv, msg)
		}
	}
	raw, err := json.Marshal(conv)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	return string(raw)
}

func conversationLen(msgs []provider.Message) int {
	n := 0
	for _, msg := range msgs {
		if msg.Role != "system" {
			n++
		}
	}
	return n
}

// A request made while the context sits between the prompt budget and the
// auto-compact threshold must go out with the conversation intact. The old
// pre-send hard guard dropped the oldest conversation groups on every such
// request: each drop rewrote the prompt prefix (a full cache miss on the
// next request) and cut the context back below the threshold, so the LLM
// summary never ran.
func TestNearLimitRequestIsSentWithoutLocalTruncation(t *testing.T) {
	a, mp := nearLimitFixture(t)
	before := conversationJSON(t, a.ContextManager().Messages())
	convBefore := conversationLen(a.ContextManager().Messages())
	_, tokensBefore, archiveBefore := liveState(t, a)

	if err := a.RunStream(context.Background(), "go on", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream() error = %v", err)
	}

	if len(mp.capturedMsgs) == 0 {
		t.Fatal("no request reached the provider")
	}
	if got := conversationLen(mp.capturedMsgs[0]); got < convBefore+1 {
		t.Fatalf("the provider received %d conversation messages: the %d already in the context were not all sent", got, convBefore)
	}

	msgs := a.ContextManager().Messages()
	if got := conversationLen(msgs); got < convBefore {
		t.Fatalf("conversation groups were dropped before the request: %d -> %d messages", convBefore, got)
	}
	var conv []provider.Message
	for _, msg := range msgs {
		if msg.Role != "system" {
			conv = append(conv, msg)
		}
	}
	if got := conversationJSON(t, conv[:convBefore]); got != before {
		t.Fatal("messages that were already in the context were rewritten before the request")
	}
	_, tokensAfter, archiveAfter := liveState(t, a)
	if tokensAfter < tokensBefore {
		t.Fatalf("the context shrank during the turn: tokens %d -> %d", tokensBefore, tokensAfter)
	}
	if archiveAfter != archiveBefore {
		t.Fatalf("tool output was archived during the turn: archive %d -> %d", archiveBefore, archiveAfter)
	}
}

// The local group-drop is PTL-only: no token-count threshold starts it, and
// no provider error other than prompt-too-long reaches the reactive path.
func TestLocalTruncationOnlyStartsOnPromptTooLong(t *testing.T) {
	a, _ := nearLimitFixture(t)
	before := conversationJSON(t, a.ContextManager().Messages())
	_, tokensBefore, _ := liveState(t, a)

	for _, err := range []error{nil, errors.New("rate limit exceeded, retry later"), errors.New("connection reset by peer")} {
		if a.tryReactiveCompact(context.Background(), nil, err, nil) {
			t.Fatalf("a non-PTL error (%v) started the reactive compaction path", err)
		}
		if got := conversationJSON(t, a.ContextManager().Messages()); got != before {
			t.Fatalf("a non-PTL error (%v) changed the live context", err)
		}
	}
	if _, tokensAfter, _ := liveState(t, a); tokensAfter != tokensBefore {
		t.Fatalf("a non-PTL error changed the token count: %d -> %d", tokensBefore, tokensAfter)
	}
}

package agent

import (
	"os"
	"strings"
	"testing"
)

func TestIssue3965RateLimitWarningEmitsEvent(t *testing.T) {
	src, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatalf("read agent.go: %v", err)
	}
	streamSrc, err := os.ReadFile("stream_chat.go")
	if err != nil {
		t.Fatalf("read stream_chat.go: %v", err)
	}
	// #5521 PR3: streamChatResponse moved to stream_chat.go; pins scan both.
	text := string(src) + "\n" + string(streamSrc)

	// The provider is snapshotted under a.mu (prov := a.Provider()) at the top
	// of streamChatResponse; the rate-limit branch reads that snapshot.
	anchor := strings.Index(text, "if rl, ok := prov.(provider.RateLimitProvider); ok {")
	if anchor < 0 {
		t.Fatal("rate-limit check block not found")
	}

	endRel := strings.Index(text[anchor:], "a.rlCriticalWarned = false")
	if endRel < 0 {
		t.Fatal("branch end anchor not found")
	}
	branch := text[anchor : anchor+endRel+len("a.rlCriticalWarned = false")]
	if !strings.Contains(branch, "StreamEventSystem") {
		t.Error("rate-limit critical branch emits no StreamEventSystem - user-facing warning silently downgraded to debug.Log (#3965 regression)")
	}

	if !strings.Contains(branch, "!a.rlCriticalWarned") {
		t.Error("rate-limit warning lacks edge-trigger latch - persistent critical quota would emit a system event every turn")
	}

	if !strings.Contains(branch, "a.rlCriticalWarned = false") {
		t.Error("rate-limit warning latch is never re-armed on quota recovery - only the first critical episode per run would be visible")
	}
}

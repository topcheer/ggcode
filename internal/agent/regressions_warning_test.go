// warning regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue1121_1122_test.go ----

const rangeGoroutineCaptureSrc = `package main

func process(items []int) {
	for _, item := range items {
		go func() {
			println(item)
		}()
	}
}
`

const registrySrc1121 = `package main
type Handler struct{ Name string }

var handlers = make(map[string]Handler)

func register(items []Handler) {
	for _, it := range items {
		handlers[it.Name] = it
	}
}
`

func TestIssue1121_PackageLevelRegistryNoWarning(t *testing.T) {
	warnings := checkMapPrealloc("registry.go", "", registrySrc1121)
	if len(warnings) != 0 {
		t.Fatalf("#1121: package-level registry map must not warn, got: %v", warnings)
	}
}

func TestIssue1121_LocalMapStillWarnedInMixedFunc(t *testing.T) {
	code := `package main
type Handler struct{ Name string }
type Item struct{ Key string; H Handler }

var handlers = make(map[string]Handler)

func register(items []Item) map[string]bool {
	seen := make(map[string]bool)
	for _, it := range items {
		handlers[it.Key] = it.H
		seen[it.Key] = true
	}
	return seen
}
`
	warnings := checkMapPrealloc("mixed.go", "", code)
	if len(warnings) != 1 {
		t.Fatalf("#1121: expected exactly 1 warning for local 'seen', got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], `"seen"`) {
		t.Fatalf("#1121: expected the warning to name the local 'seen', got: %s", warnings[0])
	}
}

// ---- from zz_issue3965_test.go ----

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

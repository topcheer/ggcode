// single regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"os"
	"regexp"
	"testing"
	"time"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue4986_single_source_test.go ----

// TestIssue4986SupportedPlatformsMatchesSwitchFace locks SupportedPlatforms()
// to the startConfiguredAdapter switch case face (single source of truth):
// adding a platform case without registering it in SupportedPlatforms (or
// vice versa) fails this probe.
func TestIssue4986SupportedPlatformsMatchesSwitchFace(t *testing.T) {
	src, err := os.ReadFile("adapters.go")
	if err != nil {
		t.Fatalf("read adapters.go: %v", err)
	}
	cases := regexp.MustCompile(`(?m)^\tcase (Platform[A-Za-z]+):`).FindAllStringSubmatch(string(src), -1)
	if len(cases) == 0 {
		t.Fatal("no platform cases found - probe regex drift?")
	}
	got := SupportedPlatforms()
	if len(cases) != len(got) {
		t.Fatalf("switch face has %d cases but SupportedPlatforms() lists %d", len(cases), len(got))
	}
	seen := map[string]bool{}
	for _, p := range got {
		seen[p] = true
	}
	if len(seen) != len(got) {
		t.Fatalf("SupportedPlatforms() has duplicates: %v", got)
	}
}

// TestIssue4986SupportedPlatformsCoversIssuePlatforms asserts every platform
// named by issue #4986 is present.
func TestIssue4986SupportedPlatformsCoversIssuePlatforms(t *testing.T) {
	must := []string{"wecom", "matrix", "signal", "irc", "wechat", "whatsapp", "mattermost", "nostr"}
	seen := map[string]bool{}
	for _, p := range SupportedPlatforms() {
		seen[p] = true
	}
	for _, p := range must {
		if !seen[p] {
			t.Errorf("platform %q missing from SupportedPlatforms()", p)
		}
	}
}

// ---- from zz_issue655_test.go ----

func newIssue655Bridge() *DaemonBridge {
	return &DaemonBridge{
		emitter: &IMEmitter{},
	}
}

func TestIssue655SingleRegistrationChoice(t *testing.T) {
	b := newIssue655Bridge()

	b.mu.Lock()
	b.interactiveMsgIDs = map[string]string{"test": "m1"}
	b.mu.Unlock()

	req := toolpkg.AskUserRequest{
		Title: "pick",
		Questions: []toolpkg.AskUserQuestion{{
			ID:      "q1",
			Title:   "Which?",
			Kind:    toolpkg.AskUserKindSingle,
			Choices: []toolpkg.AskUserChoice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
		}},
	}

	type res struct {
		resp toolpkg.AskUserResponse
		err  error
	}
	done := make(chan res, 1)
	go func() {
		r, e := b.HandleAskUser(context.Background(), req)
		done <- res{r, e}
	}()

	var pending *pendingAskUser
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		pending = b.pendingAsk
		b.mu.Unlock()
		if pending != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pending == nil {
		t.Fatal("pendingAsk never registered")
	}

	b.mu.Lock()
	pending.msgIDs = map[string]string{"test": "m1"}
	b.mu.Unlock()

	b.handleInteractiveCallback(InteractiveCallback{
		Adapter:   "test",
		MessageID: "m1",
		Values:    []string{"a"},
	})

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("HandleAskUser returned error: %v", r.err)
		}
		if r.resp.AnsweredCount != 1 || len(r.resp.Answers) != 1 || !r.resp.Answers[0].Answered {
			t.Fatalf("answer was dropped — HandleAskUser completed without the early reply (#655): %+v", r.resp)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HandleAskUser did not return — early answer resolved the overwritten first channel and was dropped (#655)")
	}
}

func TestIssue655AnswerDoesNotClearNextRegistration(t *testing.T) {
	b := newIssue655Bridge()

	first := &pendingAskUser{
		request:  toolpkg.AskUserRequest{},
		response: make(chan toolpkg.AskUserResponse, 1),
		msgIDs:   map[string]string{"test": "m2"},
	}
	b.mu.Lock()
	b.pendingAsk = first
	b.interactiveMsgIDs = map[string]string{"test": "m2"}
	b.mu.Unlock()

	b.handleInteractiveCallback(InteractiveCallback{Adapter: "test", MessageID: "m2", Values: []string{"x"}})
	select {
	case <-first.response:
	default:
		t.Fatal("answer was not delivered to the first pending channel")
	}
	b.mu.Lock()
	cur := b.pendingAsk
	b.mu.Unlock()
	if cur != nil {
		t.Fatal("answered registration was not cleared")
	}

	next := &pendingAskUser{
		request:  toolpkg.AskUserRequest{},
		response: make(chan toolpkg.AskUserResponse, 1),
	}
	b.mu.Lock()
	b.pendingAsk = next
	b.interactiveMsgIDs = map[string]string{"test": "m3"}
	b.mu.Unlock()

	b.handleInteractiveCallback(InteractiveCallback{Adapter: "test", MessageID: "m2", Values: []string{"x"}})
	select {
	case <-next.response:
		t.Fatal("stale callback for the answered question leaked into the next registration")
	default:
	}
	b.mu.Lock()
	cur = b.pendingAsk
	b.mu.Unlock()
	if cur != next {
		t.Fatal("answering the previous question wiped the NEXT question's registration — answers will be misrouted/dropped (#655)")
	}
}

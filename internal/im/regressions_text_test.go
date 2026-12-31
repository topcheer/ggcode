// text regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"testing"
	"time"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue2134_test.go ----

func TestStaleCardRejectedByTextOnlySuccessor(t *testing.T) {
	req := toolpkg.AskUserRequest{Title: "Q2 (text-only)"}
	ch2 := make(chan toolpkg.AskUserResponse, 1)
	b := &DaemonBridge{
		pendingAsk: &pendingAskUser{
			request:  req,
			response: ch2,
		},

		interactiveMsgIDs: map[string]string{"tg": "tg_msg_1"},
	}

	b.handleInteractiveCallback(InteractiveCallback{
		Adapter:   "tg",
		MessageID: "tg_msg_1",
		Values:    []string{"yes"},
	})

	select {
	case r := <-ch2:
		t.Fatalf("stale card submitted as the text-only successor's answer: %+v", r)
	case <-time.After(100 * time.Millisecond):

	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pendingAsk == nil {
		t.Fatal("dropping a stale card must not clear the pending question")
	}
}

func TestStaleCardRejectedBySuccessorButtons(t *testing.T) {
	req := toolpkg.AskUserRequest{Title: "Q2"}
	ch2 := make(chan toolpkg.AskUserResponse, 1)
	b := &DaemonBridge{
		pendingAsk: &pendingAskUser{
			request:  req,
			response: ch2,
			msgIDs:   map[string]string{"tg": "tg_msg_2"},
		},
		interactiveMsgIDs: map[string]string{"tg": "tg_msg_2"},
	}
	b.handleInteractiveCallback(InteractiveCallback{
		Adapter:   "tg",
		MessageID: "tg_msg_1",
		Values:    []string{"yes"},
	})
	select {
	case r := <-ch2:
		t.Fatalf("stale card submitted as successor answer: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCallbackConsumeKeepsLastEmitted(t *testing.T) {
	b, ch := newCallbackTestBridge(map[string]string{"tg": "tg_msg_1"}, false)
	b.handleInteractiveCallback(InteractiveCallback{
		Adapter:   "tg",
		MessageID: "tg_msg_1",
		Values:    []string{"yes"},
	})
	select {
	case <-ch:
	default:
		t.Fatal("original card should have been accepted")
	}
	b.mu.Lock()
	ids := b.interactiveMsgIDs
	pendingGone := b.pendingAsk == nil
	b.mu.Unlock()
	if !pendingGone {
		t.Fatal("pending should be consumed")
	}
	if ids == nil {
		t.Fatal("consume must keep the last-emitted map (stale rejection depends on it)")
	}

	req2 := toolpkg.AskUserRequest{Title: "Q2"}
	ch2 := make(chan toolpkg.AskUserResponse, 1)
	b.mu.Lock()
	b.pendingAsk = &pendingAskUser{request: req2, response: ch2}
	b.mu.Unlock()
	b.handleInteractiveCallback(InteractiveCallback{
		Adapter:   "tg",
		MessageID: "tg_msg_1",
		Values:    []string{"yes"},
	})
	select {
	case r := <-ch2:
		t.Fatalf("re-tapped consumed card answered the successor: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
}

var _ = context.Background

// ---- from zz_issue2309_test.go ----

func TestIssue2309MultiLangPrefersNonEmpty(t *testing.T) {
	a := &feishuAdapter{}
	content := `{"post":{"en_us":{"content":[]},"zh_cn":{"content":[` +
		`[{"text":"你好"},{"text":"世界"}]]}}}`
	got := a.parseMessageContent(content)
	if got != "你好世界" {
		t.Fatalf("zh_cn text must be extracted regardless of map order, got %q", got)
	}
}

func TestIssue2309ZhPreferredOverEn(t *testing.T) {
	a := &feishuAdapter{}
	content := `{"post":{"en_us":{"content":[[{"text":"hello"}]]},` +
		`"zh_cn":{"content":[[{"text":"你好"}]]}}}`
	got := a.parseMessageContent(content)
	if got != "你好" {
		t.Fatalf("zh_cn must win when both present, got %q", got)
	}
}

func TestIssue2309BareSingleLangStillWorks(t *testing.T) {
	a := &feishuAdapter{}
	content := `{"zh_cn":{"content":[[{"text":"纯文本"}]]}}`
	if got := a.parseMessageContent(content); got != "纯文本" {
		t.Fatalf("bare single-language post must still extract, got %q", got)
	}
}

func TestIssue2309AllEmptyFallsThrough(t *testing.T) {
	a := &feishuAdapter{}
	content := `{"post":{"en_us":{"content":[]},"zh_cn":{"content":[]}}}`
	if got := a.parseMessageContent(content); got != "" {
		t.Fatalf("all-empty post must return empty text, got %q", got)
	}
}

func TestIssue2309PlainText(t *testing.T) {
	a := &feishuAdapter{}
	if got := a.parseMessageContent("hello world"); got != "hello world" {
		t.Fatalf("plain text must pass through, got %q", got)
	}
}

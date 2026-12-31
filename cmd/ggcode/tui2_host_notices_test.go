package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/update"
)

// recapEstimatedTokens is the recap's estimated token figure (a session whose
// provider recorded no usage).
var recapEstimatedTokens = regexp.MustCompile(`· about [0-9.]+[KM]? tokens ·`)

// toolUseJSON is a tool_use block for the recap fixtures.
func toolUseJSON(t *testing.T, name string, args map[string]any) provider.ContentBlock {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolUseBlock("call-"+name, name, raw)
}

func TestOpenTUIResumeRecapDescribesTheSession(t *testing.T) {
	if openTUIResumeRecap(nil) != "" {
		t.Fatal("no session, no recap")
	}
	ses := &session.Session{ID: "abc123", Title: "seat parity", UpdatedAt: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	ses.Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "how does the seat pin sessions?"}}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "Through the store, like the home shell.\nSecond line."}}},
	}
	recap := openTUIResumeRecap(ses)
	for _, want := range []string{`Resumed session "seat parity" · 2 messages`, "last activity 2026-12-31", "last reply: Through the store, like the home shell."} {
		if !strings.Contains(recap, want) {
			t.Errorf("recap lacks %q: %q", want, recap)
		}
	}
	if strings.Contains(recap, "Second line") {
		t.Errorf("only the first reply line belongs in the recap: %q", recap)
	}
	// Without a title the id names the session; without a reply the recap
	// stops after the message count.
	bare := &session.Session{ID: "abc123"}
	if got := openTUIResumeRecap(bare); got != `Resumed session "abc123" · 0 messages.` {
		t.Errorf("bare recap: %q", got)
	}

	// S2#89 remainder - the legacy recap's token figure: the usage the
	// provider recorded on the session when there is one, otherwise an
	// estimate from the payload length that says so.
	withUsage := &session.Session{ID: "abc123", TokenUsage: provider.TokenUsage{InputTokens: 50000, OutputTokens: 3000}}
	if got := sessionTokenSummary(withUsage); got != "53.0K tokens (in 50.0K, out 3.0K)" {
		t.Errorf("recorded usage: %q", got)
	}
	estimated := &session.Session{Messages: []provider.Message{{Role: "user", Content: []provider.ContentBlock{provider.TextBlock(strings.Repeat("a", 4000))}}}}
	if got := sessionTokenSummary(estimated); got != "about 1.0K tokens" {
		t.Errorf("estimated usage: %q", got)
	}
	if got := sessionTokenSummary(bare); got != "" {
		t.Errorf("nothing to count: %q", got)
	}

	// Touched files: the editing tool calls' paths, deduplicated in first-use
	// order and relative to the workspace; reads do not count, and more than
	// five names end in "… and N more".
	ses.Workspace = "/work/repo"
	ses.Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("please edit")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("c1", "read_file", json.RawMessage(`{"file_path":"/work/repo/README.md"}`)),
			// The anchor is a snippet that looks like a path: never a file.
			toolUseJSON(t, "edit_file", map[string]any{"file_path": "/work/repo/internal/a.go", "old_text": "sh.AppendSystemNote(\"x\")"}),
		}},
		{Role: "user", Content: []provider.ContentBlock{provider.ToolResultBlock("c1", "ok", false)}},
		{Role: "assistant", Content: []provider.ContentBlock{
			toolUseJSON(t, "write_file", map[string]any{"file_path": "/work/repo/internal/a.go"}),
			// batch_replace's real shape: files is a list of paths.
			toolUseJSON(t, "batch_replace", map[string]any{"files": []string{"/work/repo/internal/b.go"}, "pattern": "y"}),
			toolUseJSON(t, "apply_patch", map[string]any{"path": "/elsewhere/c.go"}),
			// A write whose result is an error touched nothing.
			provider.ToolUseBlock("call-failed", "write_file", json.RawMessage(`{"file_path":"/work/repo/never-written.go"}`)),
		}},
		{Role: "user", Content: []provider.ContentBlock{provider.ToolResultBlock("call-failed", "permission denied", true)}},
	}
	if got := touchedFiles(ses); strings.Join(got, "|") != "/work/repo/internal/a.go|/work/repo/internal/b.go|/elsewhere/c.go" {
		t.Errorf("touched files = %q", got)
	}
	if got := touchedFilesSummary(touchedFiles(ses), ses.Workspace); got != "3 files touched: internal/a.go, internal/b.go, /elsewhere/c.go" {
		t.Errorf("touched files summary: %q", got)
	}
	recap = openTUIResumeRecap(ses)
	if !recapEstimatedTokens.MatchString(recap) {
		t.Errorf("recap lacks an estimated token figure: %q", recap)
	}
	for _, want := range []string{"3 files touched: internal/a.go, internal/b.go, /elsewhere/c.go", "README.md", "never-written", "AppendSystemNote"} {
		if want != "3 files touched: internal/a.go, internal/b.go, /elsewhere/c.go" {
			if strings.Contains(recap, want) {
				t.Errorf("%q must not count as a touched file: %q", want, recap)
			}
			continue
		}
		if !strings.Contains(recap, want) {
			t.Errorf("recap lacks %q: %q", want, recap)
		}
	}
	if strings.Count(recap, "\n") != 0 {
		t.Errorf("the recap must stay one row: %q", recap)
	}
	many := &session.Session{}
	var blocks []provider.ContentBlock
	for i := 0; i < 8; i++ {
		blocks = append(blocks, toolUseJSON(t, "write_file", map[string]any{"file_path": fmt.Sprintf("/work/repo/f%d.go", i)}))
	}
	many.Messages = []provider.Message{{Role: "assistant", Content: blocks}}
	if got := touchedFilesSummary(touchedFiles(many), "/work/repo"); got != "8 files touched: f0.go, f1.go, f2.go, f3.go, f4.go … and 3 more" {
		t.Errorf("capped summary: %q", got)
	}
}

func TestLastAssistantLineCapsTheLine(t *testing.T) {
	long := strings.Repeat("字", 130)
	msgs := []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: long}}}}
	got := lastAssistantLine(msgs)
	if n := len([]rune(got)); n != 121 || !strings.HasSuffix(got, "…") {
		t.Fatalf("a long reply is capped at 120 runes plus an ellipsis, got %d: %q", n, got)
	}
	if lastAssistantLine(nil) != "" {
		t.Fatal("no messages, no line")
	}
}

func TestOpenTUIUpdateNoticeAndOptOut(t *testing.T) {
	if openTUIUpdateNotice(update.CheckResult{}) != "" {
		t.Fatal("no update, no notice")
	}
	note := openTUIUpdateNotice(update.CheckResult{CurrentVersion: "v1.3.311", LatestVersion: "v1.3.312", HasUpdate: true})
	if !strings.Contains(note, "v1.3.311 -> v1.3.312") || !strings.Contains(note, "/update") {
		t.Fatalf("notice: %q", note)
	}
	for _, tc := range []struct {
		val  string
		skip bool
	}{
		{"", false}, {"0", false}, {"false", false}, {"1", true}, {"yes", true},
	} {
		if got := openTUIUpdateCheckDisabled(func(string) string { return tc.val }); got != tc.skip {
			t.Errorf("GGCODE_NO_UPDATE_CHECK=%q: skip=%v, want %v", tc.val, got, tc.skip)
		}
	}
}

// An approved LAN message arms its receipt only after the prompt reached its
// destination: the Room path arms without a local turn, the local path
// submits first and arms second, and a prompt the shell drops is answered
// Rejected on the spot with nothing armed (arming first left the id armed
// when the submit dropped the prompt; cross-review leftover PR-L2).
func TestLanChatDispatchApprovedArmsTheReceiptAfterSubmit(t *testing.T) {
	msg := lanchat.Message{ID: "m1", FromNick: "alice", Content: "ping"}
	var order []string
	approved := func(m lanchat.Message) { order = append(order, "approved:"+m.ID) }
	dropped := func(m lanchat.Message) { order = append(order, "dropped:"+m.ID) }
	accept := func(text string) string { order = append(order, "submit:"+text); return "" }
	if !lanChatDispatchApproved(msg, nil, approved, dropped, accept) {
		t.Fatal("an accepted prompt reached its destination")
	}
	if len(order) != 2 || !strings.HasPrefix(order[0], "submit:[LAN Chat from alice]: ping") || order[1] != "approved:m1" {
		t.Fatalf("local path order: %v", order)
	}
	order = nil
	if !lanChatDispatchApproved(msg, func(lanchat.Message) bool { return true }, approved, dropped, accept) {
		t.Fatal("a relayed message reached the Room")
	}
	if len(order) != 1 || order[0] != "approved:m1" {
		t.Fatalf("room path must not start a local turn: %v", order)
	}
	order = nil
	busy := func(text string) string {
		order = append(order, "submit:"+text)
		return "Context is being compacted · please resend in a moment"
	}
	if lanChatDispatchApproved(msg, nil, approved, dropped, busy) {
		t.Fatal("a dropped prompt did not reach its destination")
	}
	if len(order) != 2 || !strings.HasPrefix(order[0], "submit:") || order[1] != "dropped:m1" {
		t.Fatalf("a dropped prompt is answered, never armed: %v", order)
	}
	order = nil
	// Without a submit nothing can drop the message: the legacy
	// arm-on-approve contract holds for callers that run the turn themselves.
	if !lanChatDispatchApproved(msg, nil, approved, dropped, nil) || len(order) != 1 || order[0] != "approved:m1" {
		t.Fatalf("no submit: %v", order)
	}
}

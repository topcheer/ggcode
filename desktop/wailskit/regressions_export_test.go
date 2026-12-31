// export regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/security"
)

// ---- from zz_issue2381_test.go ----

func TestMarkdownExportRedactsUserAssistantBodies(t *testing.T) {
	msgs := []SessionMessage{
		{Role: "user", Content: "my key is sk-ant-abcdefghijklmnopqrstuvwxyz1234567890 please check"},
		{Role: "assistant", Content: "ok, noted API_KEY=abcdefghijklmnopqrstuvWXYZ12345"},
	}
	out := formatMessagesAsMarkdown(msgs, "t")
	if strings.Contains(out, "sk-ant-abcdefghijklmnopqrstuvwxyz1234567890") {
		t.Fatal("user body leaked an unredacted API key into the Markdown export")
	}
	if strings.Contains(out, "API_KEY=abcdefghijklmnopqrstuvWXYZ12345") {
		t.Fatal("assistant body leaked an unredacted api_key assignment into the Markdown export")
	}

	if !strings.Contains(out, "sk-a") {
		t.Fatalf("expected masked key prefix in output, got:\n%s", out)
	}
	_ = security.RedactForDisplay
}

func TestMarkdownExportTruncatesLongBodies(t *testing.T) {
	long := strings.Repeat("a", 5000)
	msgs := []SessionMessage{{Role: "user", Content: long}}
	out := formatMessagesAsMarkdown(msgs, "t")
	if strings.Contains(out, strings.Repeat("a", 2500)) {
		t.Fatal("user body beyond the 2000-rune clamp leaked into the export")
	}
	if !strings.Contains(out, "... (truncated)") {
		t.Fatalf("expected truncation marker, got tail:\n%s", out[len(out)-80:])
	}

	cjk := strings.Repeat("密", 1500)
	out2 := formatMessagesAsMarkdown([]SessionMessage{{Role: "assistant", Content: cjk}}, "t")
	if !strings.Contains(out2, "密") {
		t.Fatal("CJK content vanished from the export")
	}
}

// ---- from zz_issue564_test.go ----

func TestIssue564_ExportLoadsFullHistoryNotWindow(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	dir := filepath.Join(tmp, ".ggcode", "sessions")
	id := "sess564export"
	path := filepath.Join(dir, id+".jsonl")

	now := time.Now()
	oldTS := now.Add(-48 * time.Hour)
	recentTS := now.Add(-1 * time.Hour)

	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"meta","session_id":%q,"title":"Long running","created_at":%q,"updated_at":%q}`+"\n",
		id, oldTS.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	fmt.Fprintf(&b, `{"type":"message","session_id":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"text","text":"ancient user plea"}]}}`+"\n",
		id, oldTS.Format(time.RFC3339Nano))
	for i := 0; i < 499; i++ {
		fmt.Fprintf(&b, `{"type":"message","session_id":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"recent %d"}]}}`+"\n",
			id, recentTS.Format(time.RFC3339Nano), i)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	md, err := ExportSessionToMarkdown(id)
	if err != nil {
		t.Fatalf("ExportSessionToMarkdown: %v", err)
	}
	if !strings.Contains(md, "ancient user plea") {
		t.Error("export silently truncated: the >24h-old user message is missing (windowed load leaked into export path)")
	}
	if !strings.Contains(md, "recent 498") {
		t.Error("recent messages missing from export")
	}

	js, err := ExportSessionToJSON(id)
	if err != nil {
		t.Fatalf("ExportSessionToJSON: %v", err)
	}
	if !strings.Contains(js, "ancient user plea") {
		t.Error("JSON export silently truncated: >24h-old user message missing")
	}
}

// ---- from zz_issue629_test.go ----

func TestIssue629_MarkdownExportRedactsToolContent(t *testing.T) {
	msgs := []SessionMessage{
		{
			Role:     "tool",
			ToolName: "read_file",
			Content:  "API_KEY=sk-proj-abcdefghijklmnopqrstuvwxyz123456\npassword: hunter2hunter2hunter2secret99",
		},
		{
			Role:       "tool",
			ToolName:   "config",
			ToolDetail: "set api_key sk-ant-abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ01234567890123456789012345678901234567890",
		},
	}

	md := formatMessagesAsMarkdown(msgs, "test")

	if strings.Contains(md, "sk-proj-abcdefghijklmnopqrstuvwxyz123456") {
		t.Error("markdown export leaked unredacted secret in tool Content")
	}
	if strings.Contains(md, "hunter2hunter2hunter2secret99") {
		t.Error("markdown export leaked assignment-style secret in tool Content")
	}
	if !strings.Contains(md, "sk-pr"+"oj****") && !strings.Contains(md, "*") {
		t.Error("expected masked secret in tool Content output")
	}
	if !strings.Contains(md, "****") {
		t.Error("expected masked tool Content output")
	}

	if strings.Contains(md, "sk-ant-abcdefghijklmnopqrstuvwxyz") {
		t.Error("ToolDetail redaction regressed (#583)")
	}
}

func TestIssue629_MarkdownExportPlainContentUntouched(t *testing.T) {
	msgs := []SessionMessage{
		{Role: "user", Content: "What is 2+2?"},
		{Role: "assistant", Content: "It is 4."},
	}
	md := formatMessagesAsMarkdown(msgs, "plain")
	if !strings.Contains(md, "What is 2+2?") || !strings.Contains(md, "It is 4.") {
		t.Error("plain content should be exported unchanged")
	}
}

// ---- from zz_issue704_test.go ----

func build704Content() string {
	token := "ghp_" + strings.Repeat("A", 40)
	prefix := strings.Repeat("x", 1978) + "="
	return prefix + token + strings.Repeat("y", 200)
}

func TestIssue704_JSONExportRedactsBeforeTruncation(t *testing.T) {
	msgs := []SessionMessage{
		{Role: "tool", Content: build704Content()},
	}
	out, err := formatMessagesAsJSON(msgs, "t")
	if err != nil {
		t.Fatalf("formatMessagesAsJSON: %v", err)
	}
	if strings.Contains(out, strings.Repeat("A", 5)) {
		t.Errorf("plaintext token chars leaked into JSON export Content; want masked before truncation")
	}

	if !strings.Contains(out, "ghp_"+strings.Repeat("*", 8)) {
		t.Errorf("expected masked token (ghp_ + asterisks) before the cut; got unmasked or unmatched token")
	}
}

func TestIssue704_JSONExportToolArgsRedactsBeforeTruncation(t *testing.T) {
	msgs := []SessionMessage{
		{Role: "tool", ToolArgs: build704Content()},
	}
	out, err := formatMessagesAsJSON(msgs, "t")
	if err != nil {
		t.Fatalf("formatMessagesAsJSON: %v", err)
	}
	if strings.Contains(out, strings.Repeat("A", 5)) {
		t.Errorf("plaintext token chars leaked into JSON export ToolArgs; want masked before truncation")
	}
	if !strings.Contains(out, "ghp_"+strings.Repeat("*", 8)) {
		t.Errorf("expected masked token (ghp_ + asterisks) before the cut; got unmasked or unmatched token")
	}
}

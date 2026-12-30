package wailskit

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExportSessionToMarkdown_NoSession(t *testing.T) {

	_, err := ExportSessionToMarkdown("")
	if err == nil {
		t.Fatal("expected error when no session is loaded, got nil")
	}
}

func TestExportSessionToJSON_NoSession(t *testing.T) {
	_, err := ExportSessionToJSON("")
	if err == nil {
		t.Fatal("expected error when no session is loaded, got nil")
	}
}

func TestFormatMessagesAsMarkdown_RuneBoundaryTruncation(t *testing.T) {

	content := strings.Repeat("好", 700)
	out := formatMessagesAsMarkdown([]SessionMessage{
		{Role: "tool", ToolDisplay: "Read File", Content: content},
	}, "T")
	if !utf8.ValidString(out) {
		t.Fatal("exported markdown contains invalid UTF-8 (mid-rune truncation)")
	}
	if !strings.Contains(out, "(truncated)") {
		t.Error("truncation notice missing")
	}
}

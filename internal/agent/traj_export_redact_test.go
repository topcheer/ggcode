package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

const trajTestKey = "sk-proj-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// built by concatenation so the write-time REDACTED-marker guard is not tripped by the source
var trajKeyMarker = "[REDACTED:" + "openai_or_anthropic_key]"

// Training export only redacted the first 256KB of every text; a key past
// that mark (large tool outputs) was written to training-samples.jsonl in clear.
func TestRedactTrainTextCoversContentBeyondScanCap(t *testing.T) {
	padding := strings.Repeat("lorem ipsum dolor sit amet ", (maxRedactScanLen+128*1024)/26+1)
	if len(padding) < maxRedactScanLen+64*1024 {
		t.Fatalf("padding too short: %d", len(padding))
	}
	// key sits ~64KB past the old cap, another one at the very end
	s := padding[:maxRedactScanLen+64*1024] + " token=" + trajTestKey + " " + strings.Repeat("x", 10*1024) + "Authorization: Bearer " + trajTestKey
	out := redactTrainText(s)
	if strings.Contains(out, trajTestKey) {
		t.Fatal("secret beyond the 256KB scan cap was exported unredacted")
	}
	if got := strings.Count(out, trajKeyMarker); got != 2 {
		t.Fatalf("expected 2 redaction markers, got %d", got)
	}
	if !strings.HasPrefix(out, padding[:maxRedactScanLen]) {
		t.Fatal("redaction must keep the leading content intact")
	}
	if !strings.HasSuffix(out, trajKeyMarker) {
		t.Fatal("redaction must cover the tail of the text")
	}
}

func TestRedactTrainTextUnchangedWhenClean(t *testing.T) {
	s := strings.Repeat("plain text ", 40*1024) // > 256KB, no secrets
	if out := redactTrainText(s); out != s {
		t.Fatal("clean text must be returned unchanged")
	}
}

// End-to-end: the exported sample file must not contain the key.
func TestExportSessionTrainingSampleRedactsLargeToolOutput(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("output line\n", maxRedactScanLen/12+1) + " token=" + trajTestKey + "\n"
	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "dump"}}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("t1", "run_command", []byte(`{"command":"env"}`))}},
		{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultNamedBlock("t1", "run_command", big, false),
		}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "token " + strings.Repeat("y", maxRedactScanLen) + " " + trajTestKey}}},
	}
	if _, err := ExportSessionTrainingSample(dir, "research", msgs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".ggcode", trainExportFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), trajTestKey) {
		t.Fatal("training export contains an unredacted secret past the 256KB cap")
	}
	if !strings.Contains(string(data), trajKeyMarker) {
		t.Fatal("training export should carry the redaction marker")
	}
}

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpillBelowMinReturnsEmpty(t *testing.T) {
	o := newOutputOffloader()
	small := strings.Repeat("x", minSpillBytes-1)
	if path := o.spill("run_command", small); path != "" {
		t.Fatalf("content below minSpillBytes must not be spilled, got %q", path)
	}
}

func TestSpillWritesFullContent(t *testing.T) {
	o := newOutputOffloader()

	head := strings.Repeat("head line\n", 2000)
	mid := "UNIQUE_MIDDLE_MARKER needle-42\n" + strings.Repeat("mid\n", 40000)
	tail := strings.Repeat("tail line\n", 2000)
	full := head + mid + tail

	path := o.spill("run_command", full)
	if path == "" {
		t.Fatal("spill must return a path for large content")
	}
	defer os.RemoveAll(filepath.Dir(path))

	if !filepath.IsAbs(path) {
		t.Fatalf("spill path must be absolute, got %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read spilled file: %v", err)
	}
	if !strings.Contains(string(data), "UNIQUE_MIDDLE_MARKER needle-42") {
		t.Fatal("spilled file must contain the middle section dropped by head+tail truncation")
	}
	if len(data) != len(full) {
		t.Fatalf("spilled size mismatch: got %d want %d", len(data), len(full))
	}
}

func TestSpillNoticeContainsPath(t *testing.T) {
	notice := spillNotice("/tmp/spill/x.txt", 100*1024)
	if !strings.Contains(notice, "/tmp/spill/x.txt") {
		t.Fatal("notice must contain the spill path")
	}
	if !strings.Contains(notice, "read_file") {
		t.Fatal("notice must tell the agent how to recover the content")
	}
}

func TestSpillCapsOversizedContent(t *testing.T) {
	o := newOutputOffloader()
	huge := strings.Repeat("y", maxSpillBytes+1024)
	path := o.spill("browser", huge)
	if path == "" {
		t.Fatal("oversized content should still spill (capped)")
	}
	defer os.RemoveAll(filepath.Dir(path))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat spilled file: %v", err)
	}
	if info.Size() > maxSpillBytes+512 {
		t.Fatalf("spilled file exceeds cap: %d bytes", info.Size())
	}
}

func TestSpillPrunesOldestBeyondCap(t *testing.T) {
	o := newOutputOffloader()
	paths := make([]string, 0, maxSpillFiles+3)
	for i := 0; i < maxSpillFiles+3; i++ {
		p := o.spill("grep", strings.Repeat("z", minSpillBytes+1024))
		if p == "" {
			t.Fatalf("spill %d returned empty", i)
		}
		paths = append(paths, p)
	}
	dir := filepath.Dir(paths[0])
	defer os.RemoveAll(dir)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read spill dir: %v", err)
	}
	if len(entries) > maxSpillFiles {
		t.Fatalf("spill dir exceeds cap: %d files", len(entries))
	}

	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
		t.Fatal("oldest spill file must be pruned when cap exceeded")
	}
}

func TestSpillToolNameSanitized(t *testing.T) {
	o := newOutputOffloader()
	path := o.spill("mcp__weird/server__tool!name", strings.Repeat("q", minSpillBytes+512))
	if path == "" {
		t.Fatal("spill must succeed with unusual tool names")
	}
	defer os.RemoveAll(filepath.Dir(path))
	base := filepath.Base(path)
	if strings.ContainsAny(base, " /\\!") {
		t.Fatalf("file name contains unsafe characters: %q", base)
	}
}

// The omitted middle of an oversized tool output never passes the transcript
// redactor (chat_tool_loop only sees head + tail), so the spill file used to
// be a plaintext copy of every secret in the output. It is scanned whole - a
// secret past the transcript's maxRedactScanLen budget is masked as well.
func TestSpillRedactsSecrets(t *testing.T) {
	o := newOutputOffloader()
	const line = "filler line that carries no secret at all\n"
	filler := strings.Repeat(line, maxRedactScanLen/len(line)+16)
	skKey := "sk-proj-" + strings.Repeat("Z", 24)
	ghToken := "ghp_" + strings.Repeat("a", 36)
	content := "OPENAI_KEY=" + skKey + "\n" + filler + "GITHUB_TOKEN=" + ghToken + "\n"

	path := o.spill("run_command", content)
	if path == "" {
		t.Fatal("spill must return a path for large content")
	}
	defer os.RemoveAll(filepath.Dir(path))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read spilled file: %v", err)
	}
	got := string(data)
	for _, leak := range []string{skKey, ghToken} {
		if strings.Contains(got, leak) {
			t.Fatalf("spilled file leaks a secret verbatim: %q", leak)
		}
	}
	for _, want := range []string{redactedMarker("openai_or_an" + "thropic_key"), redactedMarker("github_token"), "OPENAI_KEY=", "GITHUB_TOKEN="} {
		if !strings.Contains(got, want) {
			t.Fatalf("spilled file must carry %s (key names preserved, values masked):\n%s", want, got[:min(len(got), 400)])
		}
	}
	if !strings.Contains(got, "filler line") {
		t.Fatal("spilled file must keep the surrounding content")
	}
}

// Policy parity with the transcript: redaction is for external-content tools
// only, and secret-free content is written byte-identical.
func TestSpillRedactionScopeAndNoop(t *testing.T) {
	o := newOutputOffloader()
	secret := "ghp_" + strings.Repeat("b", 36)
	// Internal write tool: left alone, like redactSecrets does for the transcript.
	p1 := o.spill("edit_file", secret+strings.Repeat("x", minSpillBytes))
	defer os.RemoveAll(filepath.Dir(p1))
	if b, _ := os.ReadFile(p1); !strings.Contains(string(b), secret) {
		t.Fatal("non-external tool output must not be altered by spill redaction")
	}
	// External tool, no secret: byte-identical to the input.
	clean := strings.Repeat("clean line\n", minSpillBytes/11+10)
	p2 := o.spill("run_command", clean)
	if b, _ := os.ReadFile(p2); string(b) != clean {
		t.Fatal("secret-free spill must be written unchanged")
	}
	if redactSecretsForDisk("run_command", "short") != "short" {
		t.Fatal("tiny content must pass through untouched")
	}
}

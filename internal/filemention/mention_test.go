package filemention

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectMention(t *testing.T) {
	tests := []struct {
		name   string
		value  string
		cursor int
		active bool
		prefix string
	}{
		{"file", "fix @main.go", 12, true, "main.go"},
		{"directory", "fix @internal/", 14, true, "internal/"},
		{"no mention", "plain text", 10, false, ""},
		{"email-like is not a mention", "a@b.com", 7, false, ""},
		{"cursor zero", "@main.go", 0, false, ""},
		{"cursor negative", "@main.go", -1, false, ""},
		{"cursor beyond end clamps", "@main.go", 99, true, "main.go"},
		{"space after mention ends it", "@main.go and more", 99, false, ""},
		{"mention in middle of word", "see@main.go", 11, false, ""},
		// Mid-UTF-8 cursor sweep (the former TestDetectMentionNoPanicOnMidUTF8Cursor):
		// every byte offset of a multibyte-prefixed value has a defined answer.
		{"cursor inside first multibyte rune", "修复 @internal/", 1, false, ""},
		{"cursor inside second multibyte rune", "修复 @internal/", 4, false, ""},
		{"cursor on the space before the mention", "修复 @internal/", 6, false, ""},
		{"cursor on the at sign", "修复 @internal/", 7, false, ""},
		{"cursor right after the at sign", "修复 @internal/", 8, true, ""},
		{"cursor inside the prefix", "修复 @internal/", 12, true, "inte"},
		{"cursor beyond a multibyte value clamps", "修复 @internal/", 19, true, "internal/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			active, prefix := DetectMention(tt.value, tt.cursor)
			if active != tt.active || prefix != tt.prefix {
				t.Errorf("DetectMention(%q, %d) = (%v, %q), want (%v, %q)",
					tt.value, tt.cursor, active, prefix, tt.active, tt.prefix)
			}
		})
	}
}

func TestDetectMentionWithMultibytePrefix(t *testing.T) {
	value := "修复 @internal/"
	active, prefix := DetectMention(value, len(value))
	if !active {
		t.Fatal("expected mention to be detected after multibyte prefix")
	}
	if prefix != "internal/" {
		t.Errorf("expected prefix 'internal/', got %q", prefix)
	}
}

func TestParseMentions(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.go"), "package main")
	writeFile(t, filepath.Join(dir, "README.md"), "# Test")
	writeFile(t, filepath.Join(dir, "internal", "util.go"), "package internal")

	tests := []struct {
		name   string
		input  string
		wantN  int
		wantOk bool
	}{
		{"single file", "fix this @main.go", 1, true},
		{"multiple files", "@main.go and @README.md", 2, true},
		{"directory", "look at @internal/", 1, true},
		{"no mentions", "plain text", 0, true},
		{"max 5", "@main.go @README.md @internal/ @main.go @README.md @internal/util.go", 5, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, mentions, err := ParseMentions(tt.input, dir)
			if (err == nil) != tt.wantOk {
				t.Fatalf("ParseMentions error = %v, wantOk %v", err, tt.wantOk)
			}
			if len(mentions) != tt.wantN {
				t.Errorf("got %d mentions, want %d", len(mentions), tt.wantN)
			}
		})
	}
}

func TestParseMentionsFailedRefStaysInMessage(t *testing.T) {
	tmp := t.TempDir()
	good := filepath.Join(tmp, "good.go")
	writeFile(t, good, "package main")

	cleaned, mentions, err := ParseMentions("compare @good.go and @typo.go please", tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(mentions) != 1 || mentions[0].Path != good {
		t.Fatalf("expected exactly the good mention, got %+v", mentions)
	}
	if !strings.Contains(cleaned, "@typo.go") {
		t.Fatalf("failed reference must stay in the message, got: %q", cleaned)
	}
	if strings.Contains(cleaned, "@good.go") {
		t.Fatalf("resolved reference should be stripped, got: %q", cleaned)
	}
}

func TestParseMentionsWorkspaceConfinement(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "safe.txt"), "safe content")

	tests := []struct {
		name  string
		input string
		wantN int
	}{
		{"dotdot", "@../../etc/passwd", 0},
		{"absolute path", "@/etc/passwd", 0},
		{"dotdot variant", "@../secret", 0},
		{"nested dotdot", "@internal/../../etc/passwd", 0},
		{"safe file", "@safe.txt", 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, mentions, err := ParseMentions(tt.input, dir)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(mentions) != tt.wantN {
				t.Errorf("got %d mentions, want %d", len(mentions), tt.wantN)
			}
		})
	}
}

func TestParseMentionsSymlinkEscapeBlocked(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("PRIVATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(ws, "keys")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	if got := CompleteMention("keys/", ws, nil); len(got) != 0 {
		t.Fatalf("symlink escape listed outside files: %v", got)
	}

	_, mentions, err := ParseMentions("read @keys/secret.txt", ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(mentions) != 0 {
		t.Fatalf("symlink escape mention accepted: %+v", mentions)
	}

	good := filepath.Join(ws, "good.txt")
	writeFile(t, good, "ok")
	_, mentions2, err2 := ParseMentions("read @good.txt", ws)
	if err2 != nil || len(mentions2) != 1 || mentions2[0].Path != good {
		t.Fatalf("legitimate mention broken: %+v err=%v", mentions2, err2)
	}
}

func TestCompleteMentionDirectoryNavigation(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.go"), "")
	writeFile(t, filepath.Join(dir, "makefile"), "")
	writeFile(t, filepath.Join(dir, "README.md"), "")
	writeFile(t, filepath.Join(dir, ".hidden"), "")
	writeFile(t, filepath.Join(dir, "internal", "util.go"), "")
	writeFile(t, filepath.Join(dir, "internal", "agent", "agent.go"), "")
	writeFile(t, filepath.Join(dir, "node_modules", "pkg", "index.js"), "")
	writeFile(t, filepath.Join(dir, ".git", "config"), "")

	t.Run("empty prefix lists top level without dotfiles", func(t *testing.T) {
		got := CompleteMention("", dir, nil)
		set := map[string]bool{}
		for _, c := range got {
			set[c] = true
		}
		for _, want := range []string{"main.go", "makefile", "README.md", "internal/"} {
			if !set[want] {
				t.Errorf("expected %q in completions, got: %v", want, got)
			}
		}
		if set[".hidden"] || set[".git/"] {
			t.Errorf("dot entries leaked for empty prefix: %v", got)
		}
	})

	t.Run("trailing slash browses into a directory", func(t *testing.T) {
		got := CompleteMention("internal/", dir, nil)
		if len(got) != 2 || got[0] != "internal/agent/" || got[1] != "internal/util.go" {
			t.Fatalf("nested completion broken: got %v", got)
		}
	})

	t.Run("partial name filters inside directory", func(t *testing.T) {
		got := CompleteMention("internal/a", dir, nil)
		if len(got) != 1 || got[0] != "internal/agent/" {
			t.Fatalf("expected internal/agent/, got %v", got)
		}
	})

	t.Run("dot prefix reveals dot entries", func(t *testing.T) {
		got := CompleteMention(".h", dir, nil)
		if len(got) != 1 || got[0] != ".hidden" {
			t.Fatalf("expected .hidden, got %v", got)
		}
	})

	t.Run("prefix with slash does not fuzzy fallback", func(t *testing.T) {
		got := CompleteMention("internal/zzz", dir, func(string, int) []string {
			t.Error("fuzzy fallback must not run for slashed prefixes")
			return nil
		})
		if len(got) != 0 {
			t.Fatalf("expected no completions, got %v", got)
		}
	})
}

func TestCompleteMentionWorkspaceConfinement(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(filepath.Dir(dir), "leaked-secret.txt"), "")

	for _, prefix := range []string{"../", "../../", "/etc/", ".././"} {
		if got := CompleteMention(prefix, dir, nil); len(got) != 0 {
			t.Errorf("CompleteMention(%q) must return no completions, got %v", prefix, got)
		}
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "keys")); err == nil {
		for _, prefix := range []string{"keys/", "keys/sec"} {
			if got := CompleteMention(prefix, dir, nil); len(got) != 0 {
				t.Errorf("symlink escape via %q returned completions: %v", prefix, got)
			}
		}
	}
}

func TestCompleteMentionFuzzyFallbackOrder(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "other.txt"), "")
	writeFile(t, filepath.Join(dir, "fbrecursive.txt"), "")

	t.Run("fallback wins over recursive search", func(t *testing.T) {
		calls := 0
		fallback := func(query string, maxResults int) []string {
			calls++
			if query != "brs" || maxResults != 30 {
				t.Errorf("fallback called with (%q, %d)", query, maxResults)
			}
			return []string{"fallback.txt"}
		}
		got := CompleteMention("brs", dir, fallback)
		if calls != 1 {
			t.Fatalf("fallback calls = %d, want 1", calls)
		}
		if len(got) != 1 || got[0] != "fallback.txt" {
			t.Fatalf("expected only the fallback result, got %v", got)
		}
	})

	t.Run("recursive search runs when fallback is empty", func(t *testing.T) {
		got := CompleteMention("brs", dir, func(string, int) []string { return nil })
		if len(got) != 1 || got[0] != "fbrecursive.txt" {
			t.Fatalf("expected recursive match fbrecursive.txt, got %v", got)
		}
	})

	t.Run("recursive search runs when fallback is nil", func(t *testing.T) {
		got := CompleteMention("brs", dir, nil)
		if len(got) != 1 || got[0] != "fbrecursive.txt" {
			t.Fatalf("expected recursive match fbrecursive.txt, got %v", got)
		}
	})
}

func TestCompleteMentionCapsCompletions(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < MaxCompletions+50; i++ {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), "")
	}

	got := CompleteMention("", dir, nil)
	if len(got) != MaxCompletions {
		t.Fatalf("expected exactly the %d-completion cap, got %d", MaxCompletions, len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1] >= got[i] {
			t.Fatalf("completions not sorted: %s >= %s", got[i-1], got[i])
		}
	}
	if got[0] != "f000.txt" || got[MaxCompletions-1] != fmt.Sprintf("f%03d.txt", MaxCompletions-1) {
		t.Fatalf("unexpected sorted window: first=%s last=%s", got[0], got[MaxCompletions-1])
	}
}

func TestCompleteCandidates(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "internal", "util.go"), "")
	writeFile(t, filepath.Join(dir, "internal", "agent", "agent.go"), "")
	writeFile(t, filepath.Join(dir, "solo.txt"), "")

	got := CompleteCandidates("internal/", dir, nil)
	if len(got) != 2 {
		t.Fatalf("expected 2 candidates, got %+v", got)
	}
	if got[0].Path != "internal/agent/" || !got[0].IsDir {
		t.Errorf("directory candidate wrong: %+v", got[0])
	}
	if got[1].Path != "internal/util.go" || got[1].IsDir {
		t.Errorf("file candidate wrong: %+v", got[1])
	}

	got = CompleteCandidates("solo", dir, nil)
	if len(got) != 1 || got[0].Path != "solo.txt" || got[0].IsDir {
		t.Fatalf("file-only candidate wrong: %+v", got)
	}

	// Fuzzy results are file paths, so IsDir stays false.
	got = CompleteCandidates("sol", dir, nil)
	if len(got) != 1 || got[0].Path != "solo.txt" || got[0].IsDir {
		t.Fatalf("fuzzy candidate wrong: %+v", got)
	}
}

func TestCompleteMentionNoCompletionsReturnsNil(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "")
	if got := CompleteMention("zzz", dir, nil); got != nil {
		t.Fatalf("expected nil for no matches, got %v", got)
	}
	if got := CompleteCandidates("zzz", dir, nil); got != nil {
		t.Fatalf("expected nil candidates for no matches, got %v", got)
	}
}

func TestExpandMentionsFilesAndDirectories(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "hello.go"), "package main\n\nfunc main() {}")
	writeFile(t, filepath.Join(dir, "cmd", "root.go"), "package cmd")

	out, err := ExpandMentions("review @hello.go and @cmd/", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "package main") {
		t.Error("expanded message should contain file content")
	}
	if !strings.Contains(out, "root.go") {
		t.Error("expanded message should list directory contents")
	}
	if strings.Contains(out, "review  and") {
		t.Error("cleaned message should remove @mention tokens")
	}
	if strings.Contains(out, dir) {
		t.Errorf("expanded message leaked the absolute workspace path: %q", out)
	}
}

func TestExpandMentionsNoMentionsReturnsInput(t *testing.T) {
	dir := t.TempDir()
	const input = "plain text without mentions"
	out, err := ExpandMentions(input, dir)
	if err != nil {
		t.Fatal(err)
	}
	if out != input {
		t.Fatalf("expected input unchanged, got %q", out)
	}
}

func TestExpandMentionsOversizeSkipped(t *testing.T) {
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(huge, make([]byte, MaxFileSize+1), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := ExpandMentions("@huge.txt", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "skipped: file exceeds") {
		t.Fatalf("oversized file not skipped: %q", out)
	}
	if idx := strings.Index(out, "@huge.txt"); idx >= 0 && !strings.Contains(out[idx:], "skipped") {
		t.Fatal("oversized file content leaked into the expansion")
	}
}

func TestExpandMentionsExactLimitInlined(t *testing.T) {
	dir := t.TempDir()
	exact := filepath.Join(dir, "exact.txt")
	if err := os.WriteFile(exact, make([]byte, MaxFileSize), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := ExpandMentions("@exact.txt", dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "skipped") {
		t.Fatalf("file at the exact limit must be inlined, got %q", out)
	}
	if !strings.Contains(out, "@exact.txt:") {
		t.Fatalf("exact-size file missing from expansion: %q", out)
	}
}

// TestExpandMentionsBinaryFilePreserved documents the legacy behavior this
// package must keep: mention expansion has a size limit but no binary
// detector, so a small binary file is inlined byte-for-byte. Callers that
// need binary skipping layer it on top (tui2 T4.4).
func TestExpandMentionsBinaryFilePreserved(t *testing.T) {
	dir := t.TempDir()
	content := "BIN\x00DATA\xff\xfeEND"
	writeFile(t, filepath.Join(dir, "blob.bin"), content)
	out, err := ExpandMentions("@blob.bin", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, content) {
		t.Fatalf("binary content not preserved verbatim: %q", out)
	}
	if strings.Contains(out, "skipped") {
		t.Fatalf("binary file unexpectedly skipped: %q", out)
	}
}

func TestExpandMentionsDirectoryListingCapped(t *testing.T) {
	parent := t.TempDir()
	big := filepath.Join(parent, "bigdir")
	if err := os.MkdirAll(big, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxDirEntries+50; i++ {
		writeFile(t, filepath.Join(big, fmt.Sprintf("e%04d.txt", i)), "x")
	}

	out, err := ExpandMentions("@bigdir", parent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@bigdir/ (directory):") {
		t.Fatalf("directory header missing: %q", out[:200])
	}
	if !strings.Contains(out, fmt.Sprintf("... listing capped at %d entries", MaxDirEntries)) {
		t.Fatal("truncation notice missing")
	}
	lines := strings.Split(out, "\n")
	entryLines := 0
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "e") && strings.HasSuffix(l, ".txt") {
			entryLines++
		}
	}
	if entryLines != MaxDirEntries {
		t.Fatalf("expected exactly %d listed entries, got %d", MaxDirEntries, entryLines)
	}

	small := filepath.Join(parent, "small")
	writeFile(t, filepath.Join(small, "only.txt"), "x")
	out, err = ExpandMentions("@small", parent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "only.txt") {
		t.Fatalf("small directory listing broken: %q", out)
	}
	if strings.Contains(out, "listing capped") {
		t.Fatal("unexpected truncation notice on small directory")
	}
}

func TestExpandMentionsPathEscaping(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "inside.txt"), "inside")
	outside := filepath.Join(filepath.Dir(dir), "outside-secret.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Traversal and absolute tokens never resolve, so nothing outside the
	// workspace is inlined and the token stays in the message.
	for _, token := range []string{"@../outside-secret.txt", "@/etc/passwd", "@sub/../../outside-secret.txt"} {
		out, err := ExpandMentions("read "+token, dir)
		if err != nil {
			t.Fatalf("%s: %v", token, err)
		}
		if strings.Contains(out, "OUTSIDE") {
			t.Errorf("%s leaked outside content: %q", token, out)
		}
		if !strings.Contains(out, token) {
			t.Errorf("%s should stay in the message when unresolvable: %q", token, out)
		}
	}

	// A symlink that escapes the workspace is rejected too.
	if err := os.Symlink(filepath.Dir(dir), filepath.Join(dir, "escape")); err == nil {
		out, err := ExpandMentions("read @escape/outside-secret.txt", dir)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "OUTSIDE") {
			t.Errorf("symlink escape leaked outside content: %q", out)
		}
	}

	// Successful mentions use workspace-relative display paths.
	out, err := ExpandMentions("read @inside.txt", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@inside.txt:") {
		t.Fatalf("relative display path missing: %q", out)
	}
	if strings.Contains(out, dir) {
		t.Fatalf("absolute path leaked into expansion: %q", out)
	}
}

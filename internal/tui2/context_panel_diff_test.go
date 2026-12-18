package tui2

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseGitDiffFilesSectionsAndCounts(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/added.txt b/added.txt",
		"new file mode 100644",
		"--- /dev/null",
		"+++ b/added.txt",
		"@@ -0,0 +1,2 @@",
		"+hello",
		"+world",
		"diff --git a/old.go b/new.go",
		"rename from old.go",
		"rename to new.go",
		"--- a/old.go",
		"+++ b/new.go",
		"@@ -1,2 +1,2 @@",
		" package main",
		"-old",
		"+new",
		"diff --git a/gone.txt b/gone.txt",
		"deleted file mode 100644",
		"--- a/gone.txt",
		"+++ /dev/null",
		"@@ -1,1 +0,0 @@",
		"-bye",
	}, "\n") + "\n"

	files := parseGitDiffFiles(diff)
	if len(files) != 3 {
		t.Fatalf("parsed %d files, want 3: %+v", len(files), files)
	}
	if files[0].Path != "added.txt" || files[0].Status != "A" || files[0].Additions != 2 || files[0].Deletions != 0 {
		t.Fatalf("added section = %+v", files[0])
	}
	if !strings.Contains(files[0].Text, "+hello\n+world\n") {
		t.Fatalf("added section text = %q", files[0].Text)
	}
	if files[1].Path != "new.go" || files[1].Status != "R" || files[1].Additions != 1 || files[1].Deletions != 1 {
		t.Fatalf("renamed section = %+v", files[1])
	}
	if files[2].Path != "gone.txt" || files[2].Status != "D" || files[2].Additions != 0 || files[2].Deletions != 1 {
		t.Fatalf("deleted section = %+v", files[2])
	}
}

// TestParseGitDiffFilesLargeDiffIsFast pins the linear-time fix: the old
// implementation concatenated each line onto cur.Text, making a large working
// tree diff O(n²) and freezing the UI thread for seconds.
func TestParseGitDiffFilesLargeDiffIsFast(t *testing.T) {
	const fileCount = 5000
	var b strings.Builder
	for i := 0; i < fileCount; i++ {
		fmt.Fprintf(&b, "diff --git a/pkg/file%04d.go b/pkg/file%04d.go\n", i, i)
		b.WriteString("index 1111111..2222222 100644\n")
		fmt.Fprintf(&b, "--- a/pkg/file%04d.go\n", i)
		fmt.Fprintf(&b, "+++ b/pkg/file%04d.go\n", i)
		b.WriteString("@@ -1,2 +1,2 @@\n")
		b.WriteString(" package pkg\n")
		b.WriteString("-old\n")
		b.WriteString("+new\n")
	}
	text := b.String()

	start := time.Now()
	files := parseGitDiffFiles(text)
	elapsed := time.Since(start)

	if len(files) != fileCount {
		t.Fatalf("parsed %d files, want %d", len(files), fileCount)
	}
	if files[0].Path != "pkg/file0000.go" || files[fileCount-1].Path != "pkg/file4999.go" {
		t.Fatalf("first/last paths = %q / %q", files[0].Path, files[fileCount-1].Path)
	}
	if files[0].Additions != 1 || files[0].Deletions != 1 {
		t.Fatalf("counts = %+v", files[0])
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("parseGitDiffFiles took %v for %d files, want < 500ms", elapsed, fileCount)
	}
}

func BenchmarkParseGitDiffFiles(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&sb, "diff --git a/pkg/file%04d.go b/pkg/file%04d.go\n", i, i)
		fmt.Fprintf(&sb, "--- a/pkg/file%04d.go\n", i)
		fmt.Fprintf(&sb, "+++ b/pkg/file%04d.go\n", i)
		sb.WriteString("@@ -1,2 +1,2 @@\n package pkg\n-old\n+new\n")
	}
	text := sb.String()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		parseGitDiffFiles(text)
	}
}

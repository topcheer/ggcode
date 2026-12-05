package memory

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIssue3699_AnalyzeDoesNotRetainFileText(t *testing.T) {
	dir := t.TempDir()

	var sb strings.Builder
	for i := 0; i < 120_000; i++ {
		name := "run_command"
		if i%2 == 1 {
			name = "grep"
		}
		sb.WriteString(`{"type":"tool","tool_name":"` + name + `","args":"echo filler-filler-filler-filler #`)
		sb.WriteString(strings.Repeat("x", 340))
		sb.WriteString(`"}`)
		sb.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	fileSize := int64(len(sb.String()))
	if fileSize < 40*1024*1024 {
		t.Fatalf("fixture too small to prove streaming: %d bytes", fileSize)
	}

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	pats, err := AnalyzeToolFlows(dir, 5)
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)

	if len(pats) == 0 {
		t.Fatal("fixture must yield at least one pattern (self-loops excluded; add a second tool)")
	}

	delta := int64(after.HeapInuse) - int64(before.HeapInuse)
	if delta > 8*1024*1024 {
		t.Fatalf("AnalyzeToolFlows retained %d bytes on the heap for a %d-byte file - not streaming", delta, fileSize)
	}
}

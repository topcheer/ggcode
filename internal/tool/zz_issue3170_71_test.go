package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssue3170_RGContentDefaultCapE2E(t *testing.T) {

	rgBin, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("ripgrep not available; rg-side cap exercised via --max-count construction shared with the trim logic")
	}
	prev := rgPath.Load()
	rgBinCopy := rgBin
	rgPath.Store(&rgBinCopy)
	t.Cleanup(func() {
		if p, ok := prev.(*string); ok {
			rgPath.Store(p)
		}
	})
	dir := t.TempDir()
	for i := 1; i <= 260; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.go", i)), []byte("package p\nTODO probe\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tool := Grep{}
	res, err := tool.Execute(context.Background(), json.RawMessage(
		fmt.Sprintf(`{"pattern":"TODO probe","path":%q,"output_mode":"content"}`, dir)))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Count(res.Content, "TODO probe")

	if got != 250 {
		t.Errorf("rg content mode with omitted head_limit: %d entries, want default cap %d", got, 250)
	}
}

func TestIssue3171_DepthThenLexTotalOrder(t *testing.T) {
	paths := []string{"a/b.go", "z.go", "b.go", "a/b/c.go", "m/x.go"}
	sortPathsDepthThenLex(paths)
	want := []string{"b.go", "z.go", "a/b.go", "m/x.go", "a/b/c.go"}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("order[%d] = %s, want %s (full: %v)", i, paths[i], want[i], paths)
		}
	}
}

func TestIssue3171_FallbackFilesOrderMatchesRG(t *testing.T) {
	files := map[string]bool{
		"a/b.go": true, "b.go": true, "z.go": true, "a/b/c.go": true,
	}
	res := formatFilesWithMatches(files, grepArgs{OutputMode: "files_with_matches"})
	var got []string
	for _, ln := range strings.Split(res.Content, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "(") || strings.Contains(ln, "file(s) matched") {
			continue
		}
		got = append(got, ln)
	}
	want := []string{"b.go", "z.go", "a/b.go", "a/b/c.go"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if !strings.HasSuffix(got[i], want[i]) {
			t.Fatalf("entry[%d] = %q does not end with %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

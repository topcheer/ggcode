//go:build !windows

package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

func mkFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
}

// The Go fallback (no ripgrep) used to hang forever on a FIFO inside the
// searched tree: isBinaryFile opened every walked entry, and opening a FIFO
// for reading blocks until a writer appears. Non-regular entries are now
// skipped before anything opens them.
func TestGrepGoFallbackSkipsFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mkFIFO(t, filepath.Join(dir, "pipe"))
	mkFIFO(t, filepath.Join(dir, "sub", "pipe"))

	args := grepArgs{Pattern: "needle", Path: dir, OutputMode: "content"}
	re := regexp.MustCompile("needle")
	done := make(chan Result, 1)
	go func() {
		res, _ := Grep{}.goSearch(context.Background(), args, re)
		done <- res
	}()
	select {
	case res := <-done:
		if res.IsError || !strings.Contains(res.Content, "a.txt:1: needle") {
			t.Errorf("fallback search lost the match next to the FIFOs: %q", res.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("goSearch hung on a FIFO inside the search tree")
	}
}

func TestSearchFilesFallbackSkipsFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mkFIFO(t, filepath.Join(dir, "pipe"))

	// Not a git work tree, so gitGrepSearch declines and parallelSearch runs.
	done := make(chan Result, 1)
	go func() {
		res, _ := SearchFiles{}.Execute(context.Background(), json.RawMessage(`{"pattern":"needle","directory":`+jsonString(dir)+`}`))
		done <- res
	}()
	select {
	case res := <-done:
		if res.IsError || !strings.Contains(res.Content, "a.txt:1: needle") {
			t.Errorf("fallback search lost the match next to the FIFO: %q", res.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("search_files hung on a FIFO inside the search tree")
	}
}

func TestIsBinaryFileReturnsPromptlyOnFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	mkFIFO(t, fifo)
	done := make(chan bool, 1)
	go func() { done <- isBinaryFile(fifo) }()
	select {
	case binary := <-done:
		if !binary {
			t.Error("a FIFO must be treated as binary (skipped), not searched")
		}
	case <-time.After(time.Second):
		t.Fatal("isBinaryFile blocks on a FIFO")
	}

	regular := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(regular, []byte("text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if isBinaryFile(regular) {
		t.Error("regular text file reported as binary")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(regular, link); err == nil {
		if isBinaryFile(link) {
			t.Error("symlink to a text file reported as binary")
		}
	}
}

func TestIsRegularSearchEntry(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(regular, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "pipe")
	mkFIFO(t, fifo)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(regular, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	linkToFIFO := filepath.Join(dir, "linkfifo")
	_ = os.Symlink(fifo, linkToFIFO)

	entries := map[string]bool{}
	if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entries[path] = isRegularSearchEntry(path, d)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{regular, link} {
		if !entries[p] {
			t.Errorf("%s: want searchable", p)
		}
	}
	for _, p := range []string{dir, fifo, linkToFIFO} {
		if entries[p] {
			t.Errorf("%s: want skipped (not a regular file)", p)
		}
	}
}

// The fallback readers are capped at maxFileSize bytes (the same whole-file
// cap read_file applies), so an oversized or growing file cannot be read
// without bound.
func TestGoFallbackSearchReadsAreCapped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")
	data := make([]byte, maxFileSize+64)
	for i := range data {
		data[i] = 'x'
	}
	copy(data[maxFileSize+32:], []byte("needle\n"))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("needle")
	if grepFileHasMatch(path, re) {
		t.Error("grep read past the maxFileSize cap")
	}
	if matches := searchFile(path, dir, re); len(matches) != 0 {
		t.Errorf("search_files read past the maxFileSize cap: %v", matches)
	}

	// A match inside the cap is still found.
	early := filepath.Join(dir, "early.txt")
	if err := os.WriteFile(early, []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !grepFileHasMatch(early, re) {
		t.Error("grep lost a match inside the cap")
	}
}

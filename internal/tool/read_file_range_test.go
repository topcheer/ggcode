package tool

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLongLineFile builds a file whose second line is longLine bytes long,
// padded with filler lines past minBytes, and returns its path, the filler
// line count and the total line count.
func writeLongLineFile(t *testing.T, longLine, minBytes int) (path string, fillerLines, totalLines int) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, "big.txt")
	var sb strings.Builder
	sb.WriteString("first\n")
	sb.WriteString(strings.Repeat("x", longLine))
	sb.WriteString("\n")
	filler := strings.Repeat("y", 1024) + "\n"
	for sb.Len() < minBytes {
		sb.WriteString(filler)
		fillerLines++
	}
	sb.WriteString("last\n")
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, fillerLines, fillerLines + 3
}

// A >10MB file is read through the streaming range path; a line longer than
// the old bufio.Scanner token limit (1MB) used to fail the whole read with
// "token too long". It is now cut with an explicit marker instead.
func TestReadFileRangeStreamingTruncatesHugeLine(t *testing.T) {
	path, _, _ := writeLongLineFile(t, 2*1024*1024, 0)

	text, err := readFileRangeStreaming(path, 1, 3, readFileRangeOptions{})
	if err != nil {
		t.Fatalf("range read failed on a long line: %v", err)
	}
	if !strings.Contains(text, "     1\tfirst\n") {
		t.Errorf("first line missing:\n%s", text)
	}
	marker := fmt.Sprintf("[line truncated: %d bytes omitted]", 1024*1024)
	if !strings.Contains(text, marker) {
		t.Errorf("truncation marker %q missing", marker)
	}
	if n := strings.Count(text, strings.Repeat("x", 1024)); n != 1024 {
		t.Errorf("kept %d KB of the long line, want 1024 KB", n)
	}
	if !strings.Contains(text, "     3\tlast\n") {
		t.Errorf("line after the long one missing (line numbering broke):\n%.200q", text)
	}
}

// End to end through the tool: a 12MB file with a 2MB line is readable with
// offset/limit (marker present, no error), and the no-range answer still
// refuses with the 10MB limit and an accurate line count.
func TestReadFileLongLineInOversizedFile(t *testing.T) {
	path, _, total := writeLongLineFile(t, 2*1024*1024, 12*1024*1024)

	rf := ReadFile{}
	res, err := rf.Execute(context.Background(), json.RawMessage(`{"path":`+jsonString(path)+`,"offset":1,"limit":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("range read of a 12MB file with a 2MB line failed: %q", res.Content)
	}
	if !strings.Contains(res.Content, "[line truncated: 1048576 bytes omitted]") {
		t.Errorf("marker missing from range read:\n%.200q", res.Content)
	}

	res, err = rf.Execute(context.Background(), json.RawMessage(`{"path":`+jsonString(path)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("whole-file read of a 12MB file should be refused, got %d bytes", len(res.Content))
	}
	want := fmt.Sprintf("file too large (12 MB, ~%d lines)", total)
	if !strings.Contains(res.Content, want) {
		t.Errorf("size hint %q missing (the long line broke the line count): %q", want, res.Content)
	}
}

func TestReadBoundedLine(t *testing.T) {
	type want struct {
		line    string
		omitted int64
		eof     bool
	}
	cases := []struct {
		name  string
		input string
		max   int
		want  want
	}{
		{name: "plain", input: "abc\nrest", max: 16, want: want{line: "abc"}},
		{name: "crlf", input: "abc\r\nrest", max: 16, want: want{line: "abc"}},
		{name: "empty line", input: "\nrest", max: 16, want: want{line: ""}},
		{name: "eof without newline", input: "abc", max: 16, want: want{line: "abc", eof: true}},
		{name: "empty input", input: "", max: 16, want: want{eof: true}},
		{name: "long line cut and drained", input: "abcdefghij\nnext\n", max: 4, want: want{line: "abcd", omitted: 6}},
		{name: "cut inside a rune", input: "abé\nnext\n", max: 3, want: want{line: "ab", omitted: 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, omitted, err := readBoundedLine(bufio.NewReader(strings.NewReader(tc.input)), tc.max)
			if line != tc.want.line || omitted != tc.want.omitted || (err == io.EOF) != tc.want.eof {
				t.Fatalf("got (%q, %d, %v), want (%q, %d, eof=%v)", line, omitted, err, tc.want.line, tc.want.omitted, tc.want.eof)
			}
		})
	}
}

func TestCountFileLinesCountsHugeLine(t *testing.T) {
	path, _, total := writeLongLineFile(t, 3*1024*1024, 0)
	if total != 3 {
		t.Fatalf("fixture: total=%d", total)
	}
	if n := countFileLines(path); n != 3 {
		t.Errorf("countFileLines=%d, want 3 (a >1MB line must still count as one line)", n)
	}
	if n := countFileLines(filepath.Join(t.TempDir(), "missing")); n != 0 {
		t.Errorf("countFileLines(missing)=%d, want 0", n)
	}
}

func TestCountFileLinesEdgeShapes(t *testing.T) {
	for input, want := range map[string]int{"": 0, "a": 1, "a\n": 1, "a\nb": 2, "a\n\n": 2, "\n": 1} {
		path := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(path, []byte(input), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := countFileLines(path); got != want {
			t.Errorf("countFileLines(%q)=%d, want %d", input, got, want)
		}
	}
}

package agent

import (
	"fmt"
	"strings"
	"testing"
)

func TestTruncateHeadTail_LineSnapping(t *testing.T) {
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = strings.Repeat("x", 100)
	}
	content := strings.Join(lines, "\n")

	result := truncateHeadTail(content, 10000)

	if !strings.HasPrefix(result, strings.Repeat("x", 100)) {
		t.Errorf("head should start with full line content")
	}
	if !strings.Contains(result, "truncated") {
		t.Errorf("should contain truncation marker")
	}
}

func TestTruncateHeadTail_SmallInput(t *testing.T) {
	content := "small"
	result := truncateHeadTail(content, 10000)
	if result != content {
		t.Errorf("small input should not be truncated")
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		input int
		want  string
	}{
		{500, "500B"},
		{1024, "1.0KB"},
		{1536, "1.5KB"},
		{1024 * 1024, "1.0MB"},
		{1024*1024 + 512*1024, "1.5MB"},
	}
	for _, tt := range tests {
		got := formatBytes(tt.input)
		if got != tt.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestExtractCriticalLines_Basic(t *testing.T) {
	content := strings.Join([]string{
		"Running tests...",
		"test_a ... ok",
		"test_b ... ok",
		"FAIL: test_c - expected 42 got 41",
		"test_d ... ok",
		"panic: runtime error: index out of range",
		"goroutine 1 [running]:",
		"error: undefined variable foo",
	}, "\n")

	critical := extractCriticalLines(content)
	if len(critical) < 3 {
		t.Errorf("expected at least 3 critical lines, got %d: %v", len(critical), critical)
	}

	found := make(map[string]bool)
	for _, c := range critical {
		found[c] = true
	}
	if !found["FAIL: test_c - expected 42 got 41"] {
		t.Errorf("expected FAIL line in critical lines: %v", critical)
	}
	if !found["panic: runtime error: index out of range"] {
		t.Errorf("expected panic line in critical lines: %v", critical)
	}
	if !found["error: undefined variable foo"] {
		t.Errorf("expected error line in critical lines: %v", critical)
	}
}

func TestExtractCriticalLines_Deduplication(t *testing.T) {
	content := strings.Repeat("error: same problem here\n", 10)
	critical := extractCriticalLines(content)
	if len(critical) != 1 {
		t.Errorf("expected 1 deduplicated line, got %d: %v", len(critical), critical)
	}
}

func TestExtractCriticalLines_Empty(t *testing.T) {
	content := strings.Repeat("just normal output\n", 100)
	critical := extractCriticalLines(content)
	if len(critical) != 0 {
		t.Errorf("expected 0 critical lines for normal content, got %d", len(critical))
	}
}

func TestExtractCriticalLines_MaxLines(t *testing.T) {
	var lines []string
	for i := 0; i < 50; i++ {
		lines = append(lines, fmt.Sprintf("error: problem number %d", i))
	}
	critical := extractCriticalLines(strings.Join(lines, "\n"))
	if len(critical) > maxCriticalLines {
		t.Errorf("expected at most %d critical lines, got %d", maxCriticalLines, len(critical))
	}
}

func TestTruncateHeadTail_PreservesCriticalLines(t *testing.T) {

	head := strings.Repeat("normal build line\n", 400)
	middle := "FAIL: test_critical - expected success got failure\n" +
		"error: undefined reference to 'calculate'\n" +
		"panic: segment violation at 0x1234\n"
	tail := strings.Repeat("normal tail line\n", 400)
	content := head + middle + tail

	result := truncateHeadTail(content, 8000)

	if !strings.Contains(result, "FAIL: test_critical") {
		t.Errorf("truncated output should preserve FAIL line from middle")
	}
	if !strings.Contains(result, "undefined reference") {
		t.Errorf("truncated output should preserve error line from middle")
	}
	if !strings.Contains(result, "panic:") {
		t.Errorf("truncated output should preserve panic line from middle")
	}

	if !strings.Contains(result, "truncated") {
		t.Errorf("should contain truncation marker")
	}
}

func TestTruncateHeadTail_NoHighlightsForRepetitiveContent(t *testing.T) {

	content := strings.Repeat("x", 50000)
	result := truncateHeadTail(content, 10000)
	if strings.Contains(result, "key lines") {
		t.Errorf("should not contain highlight section for non-critical content")
	}
}

func TestFormatHighlights_Basic(t *testing.T) {
	lines := []string{"error: foo", "FAIL: bar", "panic: baz"}
	result := formatHighlights(lines, 1000)
	if !strings.Contains(result, "error: foo") {
		t.Errorf("should contain first line")
	}
	if !strings.Contains(result, "FAIL: bar") {
		t.Errorf("should contain second line")
	}
	if !strings.Contains(result, "3 key lines") {
		t.Errorf("should contain count in header")
	}
}

func TestFormatHighlights_BudgetLimit(t *testing.T) {
	lines := []string{"error: line 1", "error: line 2", "error: line 3", "error: line 4"}
	result := formatHighlights(lines, 40)
	if !strings.Contains(result, "more") {
		t.Errorf("should indicate truncated highlights when budget exceeded")
	}
}

func TestFormatHighlights_Empty(t *testing.T) {
	result := formatHighlights(nil, 1000)
	if result != "" {
		t.Errorf("empty input should return empty string, got %q", result)
	}
}

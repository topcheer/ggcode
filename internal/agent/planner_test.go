package agent

import (
	"testing"
)

func TestCountFileReferences(t *testing.T) {

	if count := countFileReferences("hello world"); count != 0 {
		t.Errorf("countFileReferences('hello world') = %d, want 0", count)
	}

	if count := countFileReferences("edit main.go"); count < 1 {
		t.Errorf("countFileReferences('edit main.go') = %d, want >= 1", count)
	}

	count := countFileReferences("edit main.go, utils.go, and handler.go")
	if count < 3 {
		t.Errorf("countFileReferences with 3 files = %d, want >= 3", count)
	}

	count = countFileReferences("update internal/agent/ and internal/config/")
	if count < 1 {
		t.Errorf("countFileReferences with paths = %d, want >= 1", count)
	}
}

func TestCountFileReferences_ExcludesURLs(t *testing.T) {

	count := countFileReferences("check https://example.com/path/to/page and also http://test.org/another/path")
	if count > 0 {
		t.Errorf("URLs counted as files: %d", count)
	}
}

func TestStripURLs(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"no urls here", "no urls here"},
		{"see https://example.com/a/b end", "see  end"},
		{"http://a.com/x https://b.org/y", " "},
		{"ftp://files.example.com/pub/x.txt next", " next"},
		{"ssh://git@host/repo.git tail", " tail"},
		{"ssh://host/repo", ""},
		{"keep a/b/c paths", "keep a/b/c paths"},
	}
	for _, c := range cases {
		if got := stripURLs(c.in); got != c.want {
			t.Errorf("stripURLs(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHasMultiSegmentPath(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"internal/agent/planner.go", true},
		{"internal/agent/", true},
		{"main.go", false},
		{"src/main.go", false},
		{"https://example.com/a/b", false},
		{"", false},
	}
	for _, c := range cases {
		if got := hasMultiSegmentPath(c.in); got != c.want {
			t.Errorf("hasMultiSegmentPath(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestIsFilenameByte(t *testing.T) {
	valid := "/_-.a0z9"
	for i := 0; i < len(valid); i++ {
		if !isFilenameByte(valid[i]) {
			t.Errorf("isFilenameByte(%q) = false, want true", valid[i])
		}
	}
	invalid := "ABC X+~"
	for i := 0; i < len(invalid); i++ {
		if isFilenameByte(invalid[i]) {
			t.Errorf("isFilenameByte(%q) = true, want false", invalid[i])
		}
	}
}

func TestCollectExtensionRefs_Boundaries(t *testing.T) {
	cases := []struct {
		name string
		in   string
		ext  string
		want []string
	}{
		{
			name: "plain filename",
			in:   "edit main.c now",
			ext:  ".c",
			want: []string{"main.c"},
		},
		{
			name: "domain not a filename (example.com)",
			in:   "visit example.com today",
			ext:  ".c",
			want: nil,
		},
		{
			name: "word-internal ext is not a file (foo.cbar)",
			in:   "use foo.cbar here",
			ext:  ".c",
			want: nil,
		},
		{
			name: "ext preceded by separator is not a file",
			in:   "edit .c file",
			ext:  ".c",
			want: nil,
		},
		{
			name: "path-prefixed filename",
			in:   "fix internal/util/handler.go",
			ext:  ".go",
			want: []string{"internal/util/handler.go"},
		},
		{
			name: "trailing x consumes tsx",
			in:   "rename component.tsx",
			ext:  ".ts",
			want: []string{"component.tsx"},
		},
		{
			name: "trailing slash directory ref kept",
			in:   "scan main.go/ all",
			ext:  ".go",
			want: []string{"main.go"},
		},
	}
	for _, c := range cases {
		seen := make(map[string]bool)
		collectExtensionRefs(c.in, c.ext, seen)
		if len(seen) != len(c.want) {
			t.Errorf("%s: seen = %v, want %v", c.name, seen, c.want)
			continue
		}
		for _, w := range c.want {
			if !seen[w] {
				t.Errorf("%s: missing %q in seen %v", c.name, w, seen)
			}
		}
	}
}

func TestCountKeywordMatches(t *testing.T) {

	if c := countKeywordMatches("hello world", []string{"foo", "bar"}); c != 0 {
		t.Errorf("expected 0, got %d", c)
	}

	if c := countKeywordMatches("create something", []string{"create", "delete"}); c != 1 {
		t.Errorf("expected 1, got %d", c)
	}

	if c := countKeywordMatches("create and delete and create again", []string{"create", "delete"}); c != 2 {
		t.Errorf("expected 2, got %d", c)
	}
}

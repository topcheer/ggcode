package tool

import (
	"strings"
	"testing"
)

func TestIssue2146_ExtractAttrMatchNestedSameName(t *testing.T) {
	long := "<span>" + strings.Repeat("x", 150) + "</span>"
	html := `<body><div role="main"><nav>menu</nav>` + long + `<section>` + long + `</section></div></body>`
	got := extractAttrMatch(html, "role", "main")
	if got == "" {
		t.Fatal("extractAttrMatch must capture the main container")
	}
	if !strings.Contains(got, "section") {
		t.Fatal("capture truncated at the first child closing tag")
	}
}

func zz2146min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestIssue2146_ExtractByIDDoesNotTruncateAtFirstChild(t *testing.T) {
	long := "<p>" + strings.Repeat("word ", 60) + "</p>"
	html := `<html><body><div id="content"><h1>Short title</h1>` + long + `<p>tail paragraph with plenty of words to survive the length floor check</p></div></body></html>`
	got := extractByID(html, "content")
	if got == "" {
		t.Fatal("extractByID must capture the whole container, not fail on the short first child")
	}
	if !strings.Contains(got, "tail paragraph") {
		t.Fatalf("capture truncated before the container end: %q", got[:zz2146min(120, len(got))])
	}
	if !strings.Contains(got, "Short title") {
		t.Fatal("capture must include the first child")
	}
}

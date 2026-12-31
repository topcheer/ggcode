// case regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package markdown

import (
	"testing"
)

// ---- from zz_1644_case7_test.go ----

func Test1644Case7_TabClosingSequenceStrips(t *testing.T) {
	cases := map[string]string{
		"## heading\t#":   "## heading",
		"## heading #":    "## heading",
		"## heading\t###": "## heading",
		"## C#":           "## C#",
		"### ###":         "### ###",
		"## plain":        "## plain",
	}
	for in, want := range cases {
		got, ok := normalizeHeading(in)
		if !ok {
			t.Errorf("normalizeHeading(%q) not a heading", in)
			continue
		}
		if got != want {
			t.Errorf("normalizeHeading(%q) = %q, want %q", in, got, want)
		}
	}
}

package daemon

import (
	"strings"
	"testing"
)

// #6195: the follow display decodes old_text / new_text only; the arguments
// it is handed may still carry the camelCase / Anthropic aliases, and an
// aliased edit showed +0 -0 where the canonical one shows the real counts.
func TestFormatEditBodyReadsEditKeyAliases(t *testing.T) {
	const canonical = `{"file_path":"/x/a.go","old_text":"a\nb","new_text":"c"}`
	want := formatEditBody(LangEn, canonical, false)
	if !strings.Contains(want, "-1") || !strings.Contains(want, "+0") {
		t.Fatalf("canonical formatEditBody = %q, want the +0 -1 counts", want)
	}
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\nb","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a\nb","new_string":"c"}`,
	} {
		if got := formatEditBody(LangEn, args, false); got != want {
			t.Errorf("formatEditBody(%s) = %q, want the canonical counts %q", args, got, want)
		}
	}
	edits := formatEditBody(LangEn, `{"file_path":"/x/a.go","edits":[{"oldText":"a\nb\nc","newText":"d"}]}`, false)
	if !strings.Contains(edits, "-2") || !strings.Contains(edits, "+0") {
		t.Errorf("camelCase edits[] formatEditBody = %q, want the +0 -2 counts", edits)
	}
}

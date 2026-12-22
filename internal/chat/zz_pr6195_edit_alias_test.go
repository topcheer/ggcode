package chat

import (
	"strings"
	"testing"
)

// #6195: the tool row's edit-diff body decodes old_text / new_text only; the
// raw arguments it keeps may still carry the camelCase / Anthropic aliases,
// and an aliased edit rendered as +0 -0.
func TestRenderEditDiffReadsEditKeyAliases(t *testing.T) {
	item := func(rawArgs string) *BaseToolItem {
		b := NewBaseToolItem("id-6195", "edit_file", StatusSuccess, "a.go", DefaultStyles())
		b.rawArgs = rawArgs
		b.fileBodyMode = "editdiff"
		return b
	}
	const canonical = `{"file_path":"/x/a.go","old_text":"a\nb","new_text":"c"}`
	want := item(canonical).renderEditDiff()
	if !strings.Contains(want, "-2") || !strings.Contains(want, "+1") {
		t.Fatalf("canonical renderEditDiff = %q, want the +1 -2 counts", want)
	}
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\nb","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a\nb","new_string":"c"}`,
	} {
		if got := item(args).renderEditDiff(); got != want {
			t.Errorf("renderEditDiff(%s) = %q, want %q", args, got, want)
		}
	}
	multi := item(`{"files":[{"path":"/x/a.go","edits":[{"oldText":"a\nb","newText":"c"}]}]}`).renderEditDiff()
	if !strings.Contains(multi, "-2") || !strings.Contains(multi, "+1") {
		t.Errorf("camelCase multi_file_edit renderEditDiff = %q, want the +1 -2 counts", multi)
	}
}

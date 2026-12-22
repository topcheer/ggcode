package im

import "testing"

// #6195: the IM formatters decode old_text / new_text only, while the
// arguments they are handed may still carry the camelCase / Anthropic aliases:
// every stream event carries the raw arguments (admission rewrites only the
// copy the gate executes, the transcript tool_use keeps the bytes as sent).
// Aliased payloads must count and label exactly like canonical ones; before,
// an aliased edit showed +0 -0 and was labelled Create.
func TestEditKeyAliasesInIMFormatters(t *testing.T) {
	const canonical = `{"file_path":"/x/a.go","old_text":"a\nb","new_text":"c"}`
	added, removed := countEditLines(canonical)
	if added != 1 || removed != 2 {
		t.Fatalf("canonical countEditLines = +%d -%d, want +1 -2", added, removed)
	}
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\nb","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a\nb","new_string":"c"}`,
		`{"file_path":"/x/a.go","edits":[{"oldText":"a\nb","newText":"c"}]}`,
	} {
		if a, r := countEditLines(args); a != added || r != removed {
			t.Errorf("countEditLines(%s) = +%d -%d, want +%d -%d", args, a, r, added, removed)
		}
	}

	want := DescribeTool(ToolLangEn, "edit_file", canonical)
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a","new_string":"c"}`,
	} {
		if got := DescribeTool(ToolLangEn, "edit_file", args); got != want {
			t.Errorf("DescribeTool(%s) = %+v, want the canonical presentation %+v (Edit, not Create)", args, got, want)
		}
	}
	if got := DescribeTool(ToolLangEn, "edit_file", `{"file_path":"/x/a.go","new_text":"c"}`); got == want {
		t.Errorf("an edit_file without any old text must still present as a create, got %+v", got)
	}
}

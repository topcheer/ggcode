package acp

import (
	"encoding/json"
	"testing"
)

// #6195: the ACP tool-call diff derives from the call's arguments, which may
// still carry the camelCase / Anthropic aliases (the streamed call's do); an
// aliased edit produced no diff entries at all.
func TestEditDiffArgsReadEditKeyAliases(t *testing.T) {
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\n","newText":"b\n"}`,
		`{"file_path":"/x/a.go","old_string":"a\n","new_string":"b\n"}`,
	} {
		path, pairs := editDiffArgs("edit_file", json.RawMessage(args))
		if path != "/x/a.go" || len(pairs) != 1 || pairs[0].oldText != "a\n" || pairs[0].newText != "b\n" {
			t.Errorf("editDiffArgs(%s) = %q %+v, want one a\\n -> b\\n pair for /x/a.go", args, path, pairs)
		}
	}
	entries := editDiffEntries("multi_edit_file", json.RawMessage(`{"file_path":"/x/a.go","edits":[{"oldText":"a\n","newText":"b\n"},{"old_string":"c\n","new_string":"d\n"}]}`))
	if len(entries) != 2 || entries[0].Type != "diff" || entries[0].Path != "/x/a.go" || entries[0].OldText != "a\n" || entries[1].OldText != "c\n" || entries[1].NewText != "d\n" {
		t.Errorf("aliased multi_edit_file diff entries = %+v, want two diff entries for /x/a.go", entries)
	}
}

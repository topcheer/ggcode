package tui2

import (
	"strings"
	"testing"
)

// An edit row's argument fields hide the tolerated alias keys exactly like the
// canonical ones: the transcript keeps the raw arguments of a call (admission
// rewrites only the copy the gate executes), so an edit made with
// oldText/newText would otherwise list those fields beside the diff.
func TestEditRowHidesAliasArgKeys(t *testing.T) {
	sh := toolRowTestShell()
	for _, args := range []string{
		`{"file_path":"/w/demo.go","oldText":"old line\n","newText":"new line\n"}`,
		`{"file_path":"/w/demo.go","old_string":"old line\n","new_string":"new line\n"}`,
	} {
		e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "edit_file", Args: args, Result: "ok"}}
		var argFields []string
		var diff string
		for _, item := range sh.toolBodyItems(e) {
			if item.kind == toolBodyDiff {
				diff = item.text
				continue
			}
			if item.kind != toolBodyMeta {
				argFields = append(argFields, item.text)
			}
		}
		joined := strings.Join(argFields, "\n")
		if diff == "" || !strings.Contains(diff, "+ new line") {
			t.Fatalf("args %s: the row lost its diff:\n%s", args, diff)
		}
		for _, unwanted := range []string{"oldText", "newText", "old_string", "new_string", "old line"} {
			if strings.Contains(joined, unwanted) {
				t.Fatalf("args %s: the argument fields still show %q:\n%s", args, unwanted, joined)
			}
		}
	}
}

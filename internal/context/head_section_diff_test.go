package context

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func headMsg(text string) provider.Message {
	return provider.Message{
		Role: "system",
		Content: []provider.ContentBlock{
			{Type: "text", Text: text},
		},
	}
}

func TestFirstChangedHeadSection(t *testing.T) {
	cases := []struct {
		name, oldText, newText, want string
	}{
		{
			name:    "identical",
			oldText: "base\n\n## A\nsame\n\n## B\nsame",
			newText: "base\n\n## A\nsame\n\n## B\nsame",
			want:    "(none)",
		},
		{
			name:    "first differing section wins",
			oldText: "base\n\n## A\nold\n\n## B\nsame",
			newText: "base\n\n## A\nnew\n\n## B\nchanged too",
			want:    "## A",
		},
		{
			name:    "preamble change",
			oldText: "old base\n\n## A\nsame",
			newText: "new base\n\n## A\nsame",
			want:    "(preamble)",
		},
		{
			name:    "section replaced",
			oldText: "base\n\n## Modified files\nx\n\n## Skills\ns",
			newText: "base\n\n## Repo state\nx\n\n## Skills\ns",
			want:    "## Modified files -> ## Repo state",
		},
		{
			name:    "section added",
			oldText: "base\n\n## A\nsame",
			newText: "base\n\n## A\nsame\n\n## New\nx",
			want:    "added ## New",
		},
		{
			name:    "section removed",
			oldText: "base\n\n## A\nsame\n\n## Gone\nx",
			newText: "base\n\n## A\nsame",
			want:    "removed ## Gone",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstChangedHeadSection(headMsg(tc.oldText), headMsg(tc.newText)); got != tc.want {
				t.Errorf("firstChangedHeadSection = %q, want %q", got, tc.want)
			}
		})
	}
}

// A header-like line inside a fenced code block is still just a line for
// this purpose: splitting is textual and must not panic on odd shapes.
func TestFirstChangedHeadSectionOddShapes(t *testing.T) {
	if got := firstChangedHeadSection(headMsg(""), headMsg("")); got != "(none)" {
		t.Errorf("two empty heads: got %q", got)
	}
	if got := firstChangedHeadSection(headMsg(""), headMsg("## Only\nx")); got != "(preamble) -> ## Only" {
		t.Errorf("empty old head: got %q", got)
	}
	if got := firstChangedHeadSection(headMsg("## Only\nx"), headMsg("")); got != "## Only -> (preamble)" {
		t.Errorf("empty new head: got %q", got)
	}
}

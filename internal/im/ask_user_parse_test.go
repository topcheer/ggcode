package im

import (
	"reflect"
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

func TestBuildAskUserAnswerPreservesChoiceOrder(t *testing.T) {
	q := toolpkg.AskUserQuestion{
		ID:   "features",
		Kind: toolpkg.AskUserKindMulti,
		Choices: []toolpkg.AskUserChoice{
			{ID: "zeta", Label: "Zeta"},
			{ID: "alpha", Label: "Alpha"},
			{ID: "mid", Label: "Mid"},
		},
	}
	selected := map[string]struct{}{"mid": {}, "zeta": {}, "alpha": {}}
	for i := 0; i < 50; i++ {
		ans := BuildAskUserAnswer(q, selected, "")
		if !reflect.DeepEqual(ans.SelectedChoiceIDs, []string{"zeta", "alpha", "mid"}) {
			t.Fatalf("IDs order = %v, want choice order", ans.SelectedChoiceIDs)
		}
		if !reflect.DeepEqual(ans.SelectedChoices, []string{"Zeta", "Alpha", "Mid"}) {
			t.Fatalf("labels order = %v, want choice order", ans.SelectedChoices)
		}
	}
}

func TestBuildAskUserAnswerAppendsUnknownIDsSorted(t *testing.T) {
	q := toolpkg.AskUserQuestion{ID: "q", Kind: toolpkg.AskUserKindMulti, Choices: []toolpkg.AskUserChoice{{ID: "a", Label: "A"}}}
	ans := BuildAskUserAnswer(q, map[string]struct{}{"z": {}, "b": {}, "a": {}}, "")
	if !reflect.DeepEqual(ans.SelectedChoiceIDs, []string{"a", "b", "z"}) {
		t.Fatalf("IDs = %v", ans.SelectedChoiceIDs)
	}
}

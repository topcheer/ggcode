package agent

import (
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestSpecPersist_TopTransitionsTrims(t *testing.T) {
	model := map[string]map[string]int{}
	for i := 0; i < 40; i++ {
		root := "t" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		model[root] = map[string]int{"next": i + 1}
	}
	trimmed := topTransitions(model, 10)
	if len(trimmed) != 10 {
		t.Fatalf("expected 10 roots after trim, got %d", len(trimmed))
	}

	found := false
	for _, nexts := range trimmed {
		for _, c := range nexts {
			if c == 40 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("highest-count edge must survive trimming")
	}

	small := map[string]map[string]int{"a": {"b": 1}}
	if got := topTransitions(small, 500); len(got) != 1 {
		t.Fatal("small model must pass through untrimmed")
	}
}

var _ = config.ConfigDir

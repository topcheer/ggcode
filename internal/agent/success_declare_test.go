package agent

import (
	"testing"
)

func TestSuccessDeclare_OnlyFirstDeclaration(t *testing.T) {
	s := newSuccessDeclareState()
	s.recordAssistantText("All done!", 0)
	s.recordAssistantText("Task is complete again.", 2)

	if s.declarationIter != 0 {
		t.Errorf("expected first declaration at iter 0, got %d", s.declarationIter)
	}
}

func TestSuccessDeclare_VariousPhrases(t *testing.T) {
	phrases := []string{
		"we're done here",
		"i'm done with the task",
		"the changes are ready",
		"problem is solved",
		"successfully implemented the feature",
		"finished implementing the solution",
	}
	for _, p := range phrases {
		s := newSuccessDeclareState()
		s.recordAssistantText(p, 0)
		if s.declarationIter != 0 {
			t.Errorf("phrase %q should have triggered declaration", p)
		}
	}
}

func TestSuccessDeclare_WrapUpPhrasingNotVetoed(t *testing.T) {
	cases := []string{
		"All done. There are no remaining issues.",
		"Everything is working. Note that I also refactored the helper.",
		"The task is complete. However, see the docs for details.",
		"All done. For reference, a sensible next step for you would be deploying it yourself.",
	}
	for _, text := range cases {
		s := newSuccessDeclareState()
		s.recordAssistantText(text, 0)
		if s.declarationIter != 0 {
			t.Errorf("wrap-up phrasing must not veto declaration %q: declarationIter=%d", text, s.declarationIter)
		}
	}
}

func TestSuccessDeclare_NearbyCaveatStillVetoes(t *testing.T) {
	s := newSuccessDeclareState()
	s.recordAssistantText("All done, but first we need to run the tests.", 0)
	if s.declarationIter != -1 {
		t.Errorf("adjacent hedge must still veto: declarationIter=%d", s.declarationIter)
	}
}

func TestSuccessDeclare_ExpandedPhrases(t *testing.T) {
	cases := []struct {
		text    string
		wantRec bool
	}{
		{"Task complete.", true},
		{"Done!", true},
		{"The fix works.", true},
		{"Please review the wall setup drawing.", false},
	}
	for _, c := range cases {
		s := newSuccessDeclareState()
		s.recordAssistantText(c.text, 0)
		got := s.declarationIter == 0
		if got != c.wantRec {
			t.Errorf("recordAssistantText(%q) recorded=%v, want %v", c.text, got, c.wantRec)
		}
	}
}

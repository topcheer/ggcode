package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCollapseDoubledPromptFoldsExactHalves(t *testing.T) {
	one := "我查了代码和现场数据。\n\n【现场根因】\nB1. relay 误判。\nB3. 守卫拒绝。"
	for _, sep := range []string{"", "\n", "\n\n", " "} {
		in := one + sep + one
		if got := collapseDoubledPrompt(in); got != one {
			t.Errorf("sep %q: fold = %q, want the single copy", sep, got)
		}
	}
	for name, in := range map[string]string{
		"single": one,
		"third":  one + "\n\n" + one + "\n\n" + one,
		"differ": one + "\n\n" + one + " 多一句",
		"spaces": "  ",
		"short":  "aa",
	} {
		if got := collapseDoubledPrompt(in); got != in {
			t.Errorf("%s: fold = %q, want unchanged", name, got)
		}
	}
	// The fold runs inside normalization, so the handler sees one copy.
	q, err := normalizeAskUserQuestion(0, AskUserQuestion{Title: "t", Prompt: one + "\n\n" + one, Kind: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if q.Prompt != one {
		t.Fatalf("normalized prompt = %q, want one copy", q.Prompt)
	}
}

func TestAskUserToolRequiresInteractiveHandler(t *testing.T) {
	tool := NewAskUserTool()

	result, err := tool.Execute(context.Background(), json.RawMessage(`{"questions":[{"title":"Need scope","prompt":"Pick scope","kind":"single","choices":[{"label":"small"}]}]}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected user-visible error when handler is missing")
	}
	if !strings.Contains(result.Content, "interactive TUI") {
		t.Fatalf("unexpected error content: %s", result.Content)
	}
}

func TestAskUserToolDescriptionDiscouragesUnnecessaryQuestions(t *testing.T) {
	tool := NewAskUserTool()
	desc := tool.Description()
	for _, want := range []string{"material clarification", "answer changes what you do next", "no safe best guess"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("ask_user description should mention %q, got %q", want, desc)
		}
	}
	params := string(tool.Parameters())
	if !strings.Contains(params, "only ask material clarifications") {
		t.Fatalf("ask_user schema should discourage unnecessary questions, got %s", params)
	}
}

func TestAskUserToolExecutesWithNormalizedRequest(t *testing.T) {
	tool := NewAskUserTool()
	tool.SetHandler(func(ctx context.Context, req AskUserRequest) (AskUserResponse, error) {
		if len(req.Questions) != 2 {
			t.Fatalf("expected 2 questions, got %d", len(req.Questions))
		}
		if req.Questions[0].ID == "" {
			t.Fatal("expected missing question id to be normalized")
		}
		if req.Questions[0].AllowFreeform {
			t.Log("note: AllowFreeform=true here means the payload set it or used a *_with_freeform alias (#804 default false, #1677-4b alias sets it)")
		}
		return AskUserResponse{
			Status: AskUserStatusSubmitted,
			Answers: []AskUserAnswer{
				{
					ID:                req.Questions[0].ID,
					Title:             req.Questions[0].Title,
					Kind:              req.Questions[0].Kind,
					CompletionStatus:  AskUserCompletionAnswered,
					AnswerMode:        AskUserAnswerModeSelectionOnly,
					Answered:          true,
					SelectedChoiceIDs: []string{"choice_1"},
					SelectedChoices:   []string{"frontend"},
				},
				{
					ID:               req.Questions[1].ID,
					Title:            req.Questions[1].Title,
					Kind:             req.Questions[1].Kind,
					CompletionStatus: AskUserCompletionAnswered,
					AnswerMode:       AskUserAnswerModeFreeformOnly,
					Answered:         true,
					FreeformText:     "Focus on release safety.",
				},
			},
		}, nil
	})

	result, err := tool.Execute(context.Background(), json.RawMessage(`{
		"title":"Clarify rollout",
		"questions":[
			{"title":"Area","prompt":"Which area?","kind":"single","choices":[{"label":"frontend"}]},
			{"id":"notes","title":"Notes","prompt":"Anything else?","kind":"text"}
		]
	}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %s", result.Content)
	}

	var response AskUserResponse
	if err := json.Unmarshal([]byte(result.Content), &response); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if response.Status != AskUserStatusSubmitted {
		t.Fatalf("expected submitted status, got %q", response.Status)
	}
	if response.QuestionCount != 2 {
		t.Fatalf("expected question_count=2, got %d", response.QuestionCount)
	}
	if response.AnsweredCount != 2 {
		t.Fatalf("expected answered_count=2, got %d", response.AnsweredCount)
	}
}

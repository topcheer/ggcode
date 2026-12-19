package tui2

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// A structured answer from the mobile app / browser must land on the matching
// open questionnaire; an answer for another (stale) questionnaire is ignored.
func TestResolveAskUserRemoteAppliesStructuredAnswers(t *testing.T) {
	_, app, sh, stop := startAskShell(t)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := askAsync(ctx, sh, toolpkg.AskUserRequest{
		Title: "Setup",
		Questions: []toolpkg.AskUserQuestion{
			{ID: "db", Title: "Database", Prompt: "Which database?", Kind: toolpkg.AskUserKindSingle, Choices: []toolpkg.AskUserChoice{
				{ID: "pg", Label: "Postgres"}, {ID: "my", Label: "MySQL"},
			}},
			{ID: "name", Title: "Name", Prompt: "Project name?", Kind: toolpkg.AskUserKindText},
		},
	})
	pending := func() bool { return sh.askUser != nil && !sh.askUser.resolved }
	waitForUI(t, app, "questionnaire opens", pending)

	id, req, ok := sh.PendingAskUser()
	if !ok || strings.TrimSpace(id) == "" || len(req.Questions) != 2 {
		t.Fatalf("PendingAskUser = (%q, %d questions, %v), want the open questionnaire with an id", id, len(req.Questions), ok)
	}
	answer := toolpkg.AskUserResponse{
		Status: toolpkg.AskUserStatusSubmitted,
		Answers: []toolpkg.AskUserAnswer{
			{ID: "db", SelectedChoiceIDs: []string{"my"}},
			{ID: "name", FreeformText: "acme"},
		},
	}
	if sh.ResolveAskUserRemote("stale-questionnaire", answer) {
		t.Fatal("an answer for another questionnaire must be ignored")
	}
	if !sh.HasPendingAskUser() {
		t.Fatal("questionnaire closed by a stale id")
	}
	if !sh.ResolveAskUserRemote(id, answer) {
		t.Fatal("matching structured answer was not applied")
	}
	result := waitAsk(t, ch)
	if result.err != nil {
		t.Fatalf("RequestAskUser returned error: %v", result.err)
	}
	if result.resp.Status != toolpkg.AskUserStatusSubmitted || result.resp.AnsweredCount != 2 {
		t.Fatalf("response = %+v, want submitted with 2 answers", result.resp)
	}
	if strings.Join(result.resp.Answers[0].SelectedChoiceIDs, ",") != "my" || result.resp.Answers[1].FreeformText != "acme" {
		t.Fatalf("answers = %+v, want my + acme from the structured remote answer", result.resp.Answers)
	}
	if _, _, ok := sh.PendingAskUser(); ok {
		t.Fatal("questionnaire still pending after the remote answer")
	}
}

// Cancelling the dialog (Esc) must also notify remote surfaces so their
// cards close instead of waiting for an answer that will never come.
func TestAskUserResolvedHookFiresOnCancel(t *testing.T) {
	sim, app, sh, stop := startAskShell(t)
	defer stop()
	var mu sync.Mutex
	var statuses []string
	sh.opts.OnAskUserResolved = func(_ string, _ toolpkg.AskUserRequest, resp toolpkg.AskUserResponse) {
		mu.Lock()
		statuses = append(statuses, resp.Status)
		mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := askAsync(ctx, sh, toolpkg.AskUserRequest{
		Title:     "Cancel me",
		Questions: []toolpkg.AskUserQuestion{{ID: "q", Title: "Q", Prompt: "Yes?", Kind: toolpkg.AskUserKindText}},
	})
	pending := func() bool { return sh.askUser != nil && !sh.askUser.resolved }
	waitForUI(t, app, "questionnaire opens", pending)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	result := waitAsk(t, ch)
	if result.resp.Status != toolpkg.AskUserStatusCancelled {
		t.Fatalf("response status = %q, want cancelled", result.resp.Status)
	}
	waitForUI(t, app, "resolved hook recorded the cancellation", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(statuses) == 1 && statuses[0] == toolpkg.AskUserStatusCancelled
	})
}

type modeSetterBackend struct{ *fakeBackend }

func (m *modeSetterBackend) SetPermissionMode(raw string) (string, error) {
	switch raw {
	case "supervised", "bypass":
		m.info.Mode = raw
		return raw, nil
	}
	return "", errors.New("invalid mode " + raw)
}

// A remote mode switch runs on the UI thread and refreshes the header; an
// unswitchable backend reports an error instead of mutating silently.
func TestSetPermissionModeExternal(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fake := &modeSetterBackend{fakeBackend: &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}}
	sh := New(Options{App: app, SessionName: "mode", Backend: fake})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	if err := sh.SetPermissionModeExternal("plan"); err == nil {
		t.Fatal("plan mode is not directly switchable; want an error")
	}
	if mode := uiEval(t, app, func() string { return fake.Info().Mode }); mode != "supervised" {
		t.Fatalf("mode changed after a rejected switch: %q", mode)
	}
	if err := sh.SetPermissionModeExternal("bypass"); err != nil {
		t.Fatalf("remote mode switch failed: %v", err)
	}
	if mode := uiEval(t, app, func() string { return fake.Info().Mode }); mode != "bypass" {
		t.Fatalf("backend mode = %q, want bypass", mode)
	}
	waitText(t, app, sim, "Mode changed to bypass (from remote)")

	if err := (*Shell)(nil).SetPermissionModeExternal("bypass"); err == nil {
		t.Fatal("a missing shell must report an error, not panic")
	}
}

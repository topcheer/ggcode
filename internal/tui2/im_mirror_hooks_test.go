package tui2

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// These tests pin the shell-side hooks the opentui IM mirror depends on: the
// prompt origin, the turn-error hook, the cron firing hook, and the ask_user
// prompt/answer loop used when a remote channel answers a questionnaire.

func TestOnUserPromptCarriesIMOrigin(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	got := make(chan [2]string, 4)
	backend := &fakeBackend{runFn: func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}}
	sh := New(Options{App: app, SessionName: "origin", Backend: backend,
		OnUserPrompt: func(text, origin string) { got <- [2]string{text, origin} },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.SubmitExternalFrom("qq", "from im")
	sh.SubmitExternal("from elsewhere")
	uiEval(t, app, func() bool { sh.Submit("from keyboard"); return true })

	want := map[string]string{"from im": "qq", "from elsewhere": "", "from keyboard": ""}
	deadline := time.After(3 * time.Second)
	for len(want) > 0 {
		select {
		case pair := <-got:
			if origin, ok := want[pair[0]]; !ok || origin != pair[1] {
				t.Fatalf("OnUserPrompt(%q) origin = %q, want %q", pair[0], pair[1], origin)
			}
			delete(want, pair[0])
		case <-deadline:
			t.Fatalf("timed out waiting for prompts; still missing %v", want)
		}
	}
}

func TestOnTurnErrorFiresOnlyForFailures(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{runErr: errors.New("boom")}
	errs := make(chan error, 2)
	sh := New(Options{App: app, SessionName: "turn-error", Backend: backend,
		OnTurnError: func(err error) { errs <- err },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello")
	waitText(t, app, sim, "boom")
	select {
	case err := <-errs:
		if err == nil || err.Error() != "boom" {
			t.Fatalf("OnTurnError err = %v, want boom", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnTurnError did not fire for a failed turn")
	}

	// A clean turn must not fire the hook.
	backend.mu.Lock()
	backend.runErr = nil
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	backend.mu.Unlock()
	typeAndEnter(sim, "again")
	waitForUI(t, app, "second turn completes", func() bool { return !sh.running && len(sh.entries) > 0 })
	select {
	case err := <-errs:
		t.Fatalf("OnTurnError fired for a successful turn: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestOnCronFiringOnlyWhenTurnStarts(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	started := make(chan string, 2)
	backend := &fakeBackend{runFn: func(ctx context.Context, prompt string, req TurnRequest) error {
		started <- prompt
		if prompt == "block" {
			<-release
		}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}}
	fired := make(chan string, 4)
	sh := New(Options{App: app, SessionName: "cron-hook", Backend: backend,
		OnCronFiring: func(text string) { fired <- text },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.SubmitCron("tick", false)
	select {
	case prompt := <-started:
		if !strings.HasPrefix(prompt, "tick") {
			t.Fatalf("cron prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cron firing did not start a turn")
	}
	select {
	case text := <-fired:
		if !strings.HasPrefix(text, "[cron] firing (") {
			t.Fatalf("OnCronFiring text = %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnCronFiring did not fire")
	}

	// While the agent is busy a non-queued cron is skipped: no hook, no turn.
	uiEval(t, app, func() bool { sh.Submit("block"); return true })
	waitForPrompt(t, started, "block")
	sh.SubmitCron("skipped", false)
	select {
	case text := <-fired:
		t.Fatalf("OnCronFiring fired for a skipped cron: %q", text)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
}

func waitForPrompt(t *testing.T, started <-chan string, want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-started:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for prompt %q", want)
		}
	}
}

func TestAskUserRemoteAnswerFlow(t *testing.T) {
	// startAskShell already runs the app loop; a second startRun would starve
	// the s.ui marshalling the remote-answer path relies on.
	sim, app, sh, stop := startAskShell(t)
	defer stop()
	var mu sync.Mutex
	var questions []int
	var resolved *toolpkg.AskUserResponse
	sh.opts.OnAskUserQuestion = func(_ string, req toolpkg.AskUserRequest, idx int) {
		mu.Lock()
		questions = append(questions, idx)
		mu.Unlock()
	}
	sh.opts.OnAskUserResolved = func(_ string, req toolpkg.AskUserRequest, resp toolpkg.AskUserResponse) {
		mu.Lock()
		resolved = &resp
		mu.Unlock()
	}
	waitText(t, app, sim, "Ask a question")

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
	// waitForUI evaluates the condition on the UI thread, so read the dialog
	// state directly instead of calling HasPendingAskUser (which would post a
	// nested ui callback and starve the loop).
	pending := func() bool { return sh.askUser != nil && !sh.askUser.resolved }
	waitForUI(t, app, "questionnaire opens", pending)

	// A nonsense reply for the active choice question is reported but leaves the
	// questionnaire open on the same question.
	handled, err := sh.ResolveAskUserFromText("??? not a choice ???")
	if !handled || err == nil {
		t.Fatalf("garbage reply handled=%v err=%v, want handled with parse error", handled, err)
	}
	if !sh.HasPendingAskUser() {
		t.Fatal("questionnaire closed after an unparseable answer")
	}

	// The first valid reply answers question 1 and moves to question 2.
	handled, err = sh.ResolveAskUserFromText("1")
	if !handled || err != nil {
		t.Fatalf("first reply handled=%v err=%v, want handled with no error", handled, err)
	}
	if !sh.HasPendingAskUser() {
		t.Fatal("questionnaire closed after a partial answer")
	}

	// Question 2 is free text, so any reply completes the questionnaire.
	handled, err = sh.ResolveAskUserFromText("acme")
	if !handled || err != nil {
		t.Fatalf("final reply handled=%v err=%v, want handled with no error", handled, err)
	}
	result := waitAsk(t, ch)
	if result.err != nil {
		t.Fatalf("RequestAskUser returned error: %v", result.err)
	}
	if result.resp.Status != toolpkg.AskUserStatusSubmitted || result.resp.AnsweredCount != 2 {
		t.Fatalf("response = %+v, want submitted with 2 answers", result.resp)
	}
	if len(result.resp.Answers) != 2 ||
		strings.Join(result.resp.Answers[0].SelectedChoiceIDs, ",") != "pg" ||
		result.resp.Answers[1].FreeformText != "acme" {
		t.Fatalf("answers = %+v, want pg + acme", result.resp.Answers)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(questions) == 0 || questions[0] != 0 {
		t.Fatalf("question notifications = %v, want first notification for question 0", questions)
	}
	sawNext := false
	for _, idx := range questions {
		if idx == 1 {
			sawNext = true
		}
	}
	if !sawNext {
		t.Fatalf("question notifications = %v, want a notification for question 1 after the partial answer", questions)
	}
	if resolved == nil || resolved.AnsweredCount != 2 {
		t.Fatalf("OnAskUserResolved payload = %+v", resolved)
	}
}

func TestResolveAskUserFromTextWithoutPendingDialog(t *testing.T) {
	sim, app, sh, stop := startAskShell(t)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	handled, err := sh.ResolveAskUserFromText("1")
	if handled || err != nil {
		t.Fatalf("handled=%v err=%v, want no pending questionnaire", handled, err)
	}
	if sh.HasPendingAskUser() {
		t.Fatal("HasPendingAskUser true with no dialog")
	}
}

// A cron prompt queued behind a running turn must fire OnCronFiring when the
// queue actually starts it, not only when it is submitted.
func TestOnCronFiringForQueuedCron(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	started := make(chan string, 4)
	backend := &fakeBackend{runFn: func(ctx context.Context, prompt string, req TurnRequest) error {
		started <- prompt
		if prompt == "block" {
			<-release
		}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}}
	fired := make(chan string, 4)
	sh := New(Options{App: app, SessionName: "cron-queued", Backend: backend,
		OnCronFiring: func(text string) { fired <- text },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool { sh.Submit("block"); return true })
	waitForPrompt(t, started, "block")
	sh.SubmitCron("queued-cron", true)
	select {
	case text := <-fired:
		t.Fatalf("OnCronFiring fired while queued: %q", text)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case text := <-fired:
		if !strings.HasPrefix(text, "[cron] firing (") {
			t.Fatalf("queued cron hook text = %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnCronFiring did not fire for a queued cron")
	}
	waitForPrompt(t, started, WithCronDocSyncReminder("queued-cron"))
}

package tui2

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

type askUserResult struct {
	resp toolpkg.AskUserResponse
	err  error
}

func startAskShell(t *testing.T) (tcell.SimulationScreen, *opentui.App, *Shell, func()) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "ask", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	return sim, app, sh, stop
}

func askAsync(ctx context.Context, sh *Shell, req toolpkg.AskUserRequest) <-chan askUserResult {
	ch := make(chan askUserResult, 1)
	go func() {
		resp, err := sh.RequestAskUser(ctx, req)
		ch <- askUserResult{resp: resp, err: err}
	}()
	return ch
}

func waitAsk(t *testing.T, ch <-chan askUserResult) askUserResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ask_user response")
		return askUserResult{}
	}
}

func TestAskUserSingleChoiceKeyboard(t *testing.T) {
	sim, app, sh, _ := startAskShell(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := askAsync(ctx, sh, toolpkg.AskUserRequest{
		Title: "Database setup",
		Questions: []toolpkg.AskUserQuestion{{
			ID:     "db",
			Title:  "Database",
			Prompt: "Which database should we use?",
			Kind:   toolpkg.AskUserKindSingle,
			Choices: []toolpkg.AskUserChoice{
				{ID: "pg", Label: "PostgreSQL"},
				{ID: "sqlite", Label: "SQLite"},
				{ID: "mysql", Label: "MySQL"},
			},
		}},
	})
	text := waitText(t, app, sim, "Which database should we use?")
	for _, want := range []string{"Database setup", "PostgreSQL", "SQLite", "MySQL", "Submit"} {
		if !strings.Contains(text, want) {
			t.Fatalf("questionnaire missing %q:\n%s", want, text)
		}
	}
	sim.InjectKey(tcell.KeyDown, 0, 0) // highlight + select SQLite
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	res := waitAsk(t, ch)
	if res.err != nil {
		t.Fatalf("RequestAskUser error: %v", res.err)
	}
	if res.resp.Status != toolpkg.AskUserStatusSubmitted || res.resp.AnsweredCount != 1 || len(res.resp.Answers) != 1 {
		t.Fatalf("response = %+v", res.resp)
	}
	ans := res.resp.Answers[0]
	if !reflect.DeepEqual(ans.SelectedChoiceIDs, []string{"sqlite"}) || !reflect.DeepEqual(ans.SelectedChoices, []string{"SQLite"}) {
		t.Fatalf("answer = %+v", ans)
	}
	if !ans.Answered || ans.AnswerMode != toolpkg.AskUserAnswerModeSelectionOnly {
		t.Fatalf("answer mode/answered = %+v", ans)
	}
	waitNoText(t, app, sim, "Which database should we use?")
	waitForUI(t, app, "composer focused after questionnaire", func() bool {
		return app.Focused() == sh.composer.Node
	})
}

func TestAskUserMultiTextKeyboardAndMouse(t *testing.T) {
	sim, app, sh, _ := startAskShell(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := askAsync(ctx, sh, toolpkg.AskUserRequest{
		Title: "New project",
		Questions: []toolpkg.AskUserQuestion{
			{
				ID:     "features",
				Title:  "Features",
				Prompt: "Select features to enable",
				Kind:   toolpkg.AskUserKindMulti,
				Choices: []toolpkg.AskUserChoice{
					{ID: "search", Label: "Search"},
					{ID: "themes", Label: "Themes"},
					{ID: "export", Label: "Export"},
					{ID: "sync", Label: "Sync"},
				},
			},
			{
				ID:          "name",
				Title:       "Name",
				Prompt:      "Project name?",
				Kind:        toolpkg.AskUserKindText,
				Placeholder: "my-app",
			},
		},
	})
	text := waitText(t, app, sim, "Select features to enable")
	if !strings.Contains(text, "New project") {
		t.Fatalf("missing questionnaire title:\n%s", text)
	}
	// Space toggles the highlighted first choice; Down moves; Space toggles.
	sim.InjectKey(tcell.KeyRune, ' ', 0)
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyRune, ' ', 0)
	waitForUI(t, app, "keyboard toggles first two choices", func() bool {
		st := sh.askUser
		return st != nil && st.selected[0][0] && st.selected[0][1]
	})
	// Mouse click toggles the third choice row.
	text = waitText(t, app, sim, "Export")
	y := rowContaining(text, "Export")
	if y < 0 {
		t.Fatalf("Export choice row missing:\n%s", text)
	}
	line := strings.Split(text, "\n")[y]
	x := strings.Index(line, "Export")
	clickCell(t, sim, x+2, y)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if uiEval(t, app, func() bool {
			st := sh.askUser
			return st != nil && len(st.selected[0]) == 3
		}) {
			break
		}
		if time.Now().After(deadline) {
			bounds := uiEval(t, app, func() string {
				st := sh.askUser
				var b strings.Builder
				if st != nil {
					for i, r := range st.rows {
						fmt.Fprintf(&b, "row%d=%+v ", i, r.Bounds)
					}
					b.WriteString(fmt.Sprintf("hit=%v", st.dialog.Root.HitTest(x+2, y)))
				}
				return b.String()
			})
			t.Fatalf("mouse click did not toggle Export (x=%d y=%d line=%q); %s\n%s", x+2, y, line, bounds, uiText(t, app, sim))
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Enter advances to the text question.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	text = waitText(t, app, sim, "Project name?")
	if !strings.Contains(text, "my-app") {
		t.Fatalf("placeholder missing on text question:\n%s", text)
	}
	sim.InjectKeyBytes([]byte("demo-app"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	res := waitAsk(t, ch)
	if res.err != nil {
		t.Fatalf("RequestAskUser error: %v", res.err)
	}
	if res.resp.AnsweredCount != 2 || len(res.resp.Answers) != 2 {
		t.Fatalf("response = %+v", res.resp)
	}
	f := res.resp.Answers[0]
	if !reflect.DeepEqual(f.SelectedChoiceIDs, []string{"search", "themes", "export"}) {
		t.Fatalf("multi selected = %v", f.SelectedChoiceIDs)
	}
	n := res.resp.Answers[1]
	if n.FreeformText != "demo-app" || n.AnswerMode != toolpkg.AskUserAnswerModeFreeformOnly || !n.Answered {
		t.Fatalf("text answer = %+v", n)
	}
	waitNoText(t, app, sim, "Project name?")
	waitForUI(t, app, "composer focus after multi questionnaire", func() bool {
		return app.Focused() == sh.composer.Node
	})
}

func TestAskUserMixedFreeformMouseToggleAndCancelPaths(t *testing.T) {
	sim, app, sh, _ := startAskShell(t)
	req := toolpkg.AskUserRequest{
		Title: "Pick a flavor",
		Questions: []toolpkg.AskUserQuestion{{
			ID:            "flavor",
			Title:         "Flavor",
			Prompt:        "Choose a flavor or describe your own",
			Kind:          toolpkg.AskUserKindSingle,
			AllowFreeform: true,
			Placeholder:   "Describe it\u2026",
			Choices: []toolpkg.AskUserChoice{
				{ID: "alpha", Label: "Alpha"},
				{ID: "beta", Label: "Beta"},
			},
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := askAsync(ctx, sh, req)
	waitText(t, app, sim, "Choose a flavor or describe your own")
	// With the freeform field empty, Space selects the highlighted radio choice.
	sim.InjectKey(tcell.KeyRune, ' ', 0)
	waitForUI(t, app, "choice selected via space", func() bool {
		st := sh.askUser
		return st != nil && st.selected[0][0]
	})
	// Typing adds notes (and a space inside the text is a literal space).
	sim.InjectKeyBytes([]byte("with oat milk"))
	waitText(t, app, sim, "with oat milk")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	res := waitAsk(t, ch)
	if res.err != nil {
		t.Fatalf("mixed submit error: %v", res.err)
	}
	ans := res.resp.Answers[0]
	if !reflect.DeepEqual(ans.SelectedChoiceIDs, []string{"alpha"}) || ans.FreeformText != "with oat milk" {
		t.Fatalf("mixed answer = %+v", ans)
	}
	if ans.AnswerMode != toolpkg.AskUserAnswerModeSelectionAndFreeform || !ans.Answered {
		t.Fatalf("mixed answer mode = %+v", ans)
	}

	// Esc cancels.
	ch = askAsync(ctx, sh, req)
	waitText(t, app, sim, "Choose a flavor or describe your own")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	res = waitAsk(t, ch)
	if res.err != nil || res.resp.Status != toolpkg.AskUserStatusCancelled || res.resp.AnsweredCount != 0 {
		t.Fatalf("esc cancel = %+v err=%v", res.resp, res.err)
	}
	waitNoText(t, app, sim, "Choose a flavor or describe your own")

	// Mouse click on Cancel button cancels.
	ch = askAsync(ctx, sh, req)
	text := waitText(t, app, sim, "Choose a flavor or describe your own")
	y := rowContaining(text, "Cancel")
	if y < 0 {
		t.Fatalf("Cancel button missing:\n%s", text)
	}
	line := strings.Split(text, "\n")[y]
	x := strings.Index(line, "Cancel")
	clickCell(t, sim, x+2, y)
	res = waitAsk(t, ch)
	if res.resp.Status != toolpkg.AskUserStatusCancelled {
		t.Fatalf("mouse cancel = %+v err=%v", res.resp, res.err)
	}

	// A click on the backdrop (the dialog root fills the screen; the card is
	// 76x15 in the middle of the 80x25 test screen) is a no-op: the
	// questionnaire stays open and the run is not answered; Esc is the
	// explicit cancel (2026-12-28).
	ch = askAsync(ctx, sh, req)
	waitText(t, app, sim, "Choose a flavor or describe your own")
	for _, pt := range [][2]int{{0, 0}, {40, 0}, {0, 24}, {79, 24}} {
		clickCell(t, sim, pt[0], pt[1])
	}
	time.Sleep(150 * time.Millisecond)
	if uiEval(t, app, func() bool { return sh.askUser == nil }) {
		t.Fatalf("a backdrop click closed the questionnaire:\n%s", uiText(t, app, sim))
	}
	select {
	case r := <-ch:
		t.Fatalf("a backdrop click answered the questionnaire: %+v", r.resp)
	default:
	}
	waitText(t, app, sim, "Choose a flavor or describe your own")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	res = waitAsk(t, ch)
	if res.resp.Status != toolpkg.AskUserStatusCancelled {
		t.Fatalf("esc after backdrop clicks = %+v err=%v", res.resp, res.err)
	}

	// Context cancellation closes the modal and returns ctx.Err().
	cctx, ccancel := context.WithCancel(context.Background())
	ch = askAsync(cctx, sh, req)
	waitText(t, app, sim, "Choose a flavor or describe your own")
	ccancel()
	res = waitAsk(t, ch)
	if !errors.Is(res.err, context.Canceled) {
		t.Fatalf("ctx cancel err = %v", res.err)
	}
	waitNoText(t, app, sim, "Choose a flavor or describe your own")
}

// The header carries the title, so a title that fits must not be repeated
// as a bold body line (owner report 2026-12-31: "ask user 是不是重复渲染了").
func TestAskUserDialogTitleNotDuplicatedWhenItFits(t *testing.T) {
	sim, app, sh, _ := startAskShell(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// ASCII text: the sim screen spaces CJK glyphs, so a CJK needle never matches.
	const title = "Room seat identity: confirm the design"
	askAsync(ctx, sh, toolpkg.AskUserRequest{
		Title: title,
		Questions: []toolpkg.AskUserQuestion{{
			ID: "confirm_design", Title: "Confirm design", Prompt: "Implement this design?",
			Kind:    toolpkg.AskUserKindSingle,
			Choices: []toolpkg.AskUserChoice{{ID: "go", Label: "Implement it (recommended)"}},
		}},
	})
	text := waitText(t, app, sim, "Implement this design?")
	if n := strings.Count(text, title); n != 1 {
		t.Fatalf("title shown %d times, want 1 (header only):\n%s", n, text)
	}
}

// A title too long for the one-row header is still readable: the body
// repeats it in full (wrapped), so the last word must be on screen.
func TestAskUserDialogLongTitleShownInBody(t *testing.T) {
	sim, app, sh, _ := startAskShell(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	title := strings.Repeat("seat ", 20) + "ENDWORD"
	askAsync(ctx, sh, toolpkg.AskUserRequest{
		Title: title,
		Questions: []toolpkg.AskUserQuestion{{
			ID: "q", Title: "Confirm", Prompt: "Implement this design?",
			Kind:    toolpkg.AskUserKindSingle,
			Choices: []toolpkg.AskUserChoice{{ID: "go", Label: "Implement it (recommended)"}},
		}},
	})
	text := waitText(t, app, sim, "ENDWORD")
	if n := strings.Count(text, "ENDWORD"); n != 1 {
		t.Fatalf("ENDWORD shown %d times, want 1:\n%s", n, text)
	}
}

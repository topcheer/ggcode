package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/webui"
	"github.com/topcheer/go-opentui/opentui"
)

// The browser tab answers a questionnaire through the interaction responder;
// a response for another questionnaire is ignored, the matching one is
// applied, and "cancelled" closes the dialog as cancelled.
func TestWebUIResponderAnswersAskUser(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := tui2.New(tui2.Options{App: app, SessionName: "webui-ask", OnSubmit: func(string) {}})
	startTUI2App(t, app)
	responder := newTUI2InteractionResponder(sh)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ask := func() (<-chan toolpkg.AskUserResponse, func() (string, bool)) {
		ch := make(chan toolpkg.AskUserResponse, 1)
		go func() {
			r, err := sh.RequestAskUser(ctx, toolpkg.AskUserRequest{Title: "Setup", Questions: []toolpkg.AskUserQuestion{
				{ID: "db", Title: "Database", Prompt: "Which?", Kind: toolpkg.AskUserKindSingle, Choices: []toolpkg.AskUserChoice{{ID: "pg", Label: "Postgres"}}},
			}})
			if err != nil {
				ch <- toolpkg.AskUserResponse{Status: toolpkg.AskUserStatusCancelled}
				return
			}
			ch <- r
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, _, ok := sh.PendingAskUser(); ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("questionnaire did not open")
			}
			time.Sleep(5 * time.Millisecond)
		}
		return ch, func() (string, bool) {
			id, _, ok := sh.PendingAskUser()
			return id, ok
		}
	}

	ch, pending := ask()
	id, _ := pending()
	responder(webui.InteractionResponse{ID: "stale", Decision: "answered", Answers: []tunnel.AskUserAnswer{{QuestionID: "db", ChoiceIDs: []string{"pg"}}}})
	if _, ok := pending(); !ok {
		t.Fatal("a response for another questionnaire closed this one")
	}
	responder(webui.InteractionResponse{ID: id, Decision: "answered", Answers: []tunnel.AskUserAnswer{{QuestionID: "db", ChoiceIDs: []string{"pg"}}}})
	select {
	case r := <-ch:
		if r.Status != toolpkg.AskUserStatusSubmitted || len(r.Answers) != 1 || strings.Join(r.Answers[0].SelectedChoiceIDs, ",") != "pg" {
			t.Fatalf("response = %+v, want submitted with choice pg", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("answered questionnaire did not resolve")
	}
	if _, ok := pending(); ok {
		t.Fatal("questionnaire still pending after the browser answer")
	}

	ch, pending = ask()
	id, _ = pending()
	responder(webui.InteractionResponse{ID: id, Decision: webui.InteractionDecisionCancelled})
	select {
	case r := <-ch:
		if r.Status != toolpkg.AskUserStatusCancelled {
			t.Fatalf("response status = %q, want cancelled", r.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled questionnaire did not resolve")
	}
}

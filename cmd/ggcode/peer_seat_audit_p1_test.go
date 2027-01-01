package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The legacy TUI rebuilt the agent's prompt after /lang and /style; tui2 only
// saved the config, so the running agent kept the startup language and output
// style forever (tui2 wiring audit P1-1). A seat's hooks must refresh.
func TestSeatHooksRefreshThePromptAfterLangAndStyle(t *testing.T) {
	s, _ := newHooksTestSeat(t)
	calls := 0
	s.refreshSystemPrompt = func() { calls++ }
	var opts tui2.Options
	wireSeatExtraHooks(&opts, s.host, s)
	if err := opts.OnLanguageChange("zh-CN"); err != nil {
		t.Fatalf("/lang: %v", err)
	}
	if err := opts.OnStyleChange("concise"); err != nil {
		t.Fatalf("/style: %v", err)
	}
	if err := opts.OnStyleChange("no-such-style"); err == nil {
		t.Fatal("an unknown style is still refused")
	}
	if calls != 2 {
		t.Fatalf("refresh calls = %d, want 2 (one per saved change)", calls)
	}
	if s.cfg.Language != "zh-CN" || s.cfg.OutputStyle != "concise" {
		t.Fatalf("config not saved: lang=%q style=%q", s.cfg.Language, s.cfg.OutputStyle)
	}
}

// The same for the home shell: a source pin, since the hooks live in the
// runOpenTUI Options literal (the /lsp and /pc pins' style).
func TestRunOpenTUIRefreshesThePromptAfterLangStyleAndSettings(t *testing.T) {
	body := runOpenTUISource(t)
	for _, hook := range []string{"OnLanguageChange: func(", "OnStyleChange: func(", "OnSettingsSave: func("} {
		i := strings.Index(body, hook)
		if i < 0 {
			t.Fatalf("%s missing from runOpenTUI", hook)
		}
		// The refresh must follow the save inside the same closure: the next
		// hook starts within a few hundred chars, the refresh before it.
		rest := body[i:]
		end := len(rest)
		if j := strings.Index(rest[1:], "\n\t\tOn"); j > 0 {
			end = j + 1
		}
		closure := rest[:end]
		if !strings.Contains(closure, "refreshOpenTUIPrompt(deps)") {
			t.Fatalf("%s saves but never refreshes the running prompt:\n%s", hook, closure)
		}
		if strings.Index(closure, "cfg.Save()") > strings.Index(closure, "refreshOpenTUIPrompt(deps)") {
			t.Fatalf("%s refreshes before saving", hook)
		}
	}
}

// A seat's question reaches its own chat as the home's does through the ask
// bridge: approvals were remote-answerable, questions were not (audit P1-2).
func TestSeatAskUserReachesItsOwnChat(t *testing.T) {
	sink := &recordingSink{}
	s := &peerSeat{imMirror: newTUI2IMMirror(sink, "en")}
	req := toolpkg.AskUserRequest{Title: "DB", Questions: []toolpkg.AskUserQuestion{
		{ID: "q1", Title: "Which DB?", Prompt: "Pick one", Choices: []toolpkg.AskUserChoice{{ID: "pg", Label: "Postgres"}}},
	}}
	s.askUserOpened("worker")("sid", req, 0)
	if len(sink.askCards) != 1 {
		t.Fatalf("the seat's chat must receive the question card, got %v", sink.askCards)
	}
	s.askUserResolved("worker")("sid", req, toolpkg.AskUserResponse{Status: toolpkg.AskUserStatusCancelled})
	if len(sink.askTexts) == 0 || !strings.Contains(sink.askTexts[len(sink.askTexts)-1], "DB") {
		t.Fatalf("the seat's chat must hear the resolution, got %v", sink.askTexts)
	}
}

// A seat in a workspace with AGENTS.md is told the file exists, like home and
// the daemon (ApplyProjectMemoryToAgent); before, its prompt carried only the
// generic "check project memory files" line (audit P1-3).
func TestBuiltSeatCarriesProjectMemory(t *testing.T) {
	lh := newLifecycleHost(t)
	if err := os.WriteFile(filepath.Join(lh.ws, "AGENTS.md"), []byte("# rules\n\nRun the tests before committing.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seat := lh.buildSeat(t, "")
	files := seat.ag.ProjectMemoryFiles()
	if len(files) == 0 {
		t.Fatal("a seat built in a workspace with AGENTS.md must carry the project memory file")
	}
	if prompt := seat.ag.SystemPrompt(); !strings.Contains(prompt, "AGENTS.md") {
		t.Fatal("the seat's prompt must name its project memory file")
	}
}

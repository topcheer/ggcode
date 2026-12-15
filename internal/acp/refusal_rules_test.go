package acp

import (
	"testing"

	coreSession "github.com/topcheer/ggcode/internal/session"
)

// An ACP session keeps its refusal rules in its own file: what the agent
// records while the session runs is in the snapshot, and a session loaded
// again offers the same rules to the agent.
func TestACPSessionKeepsItsRefusalRules(t *testing.T) {
	dir := t.TempDir()
	s := NewSession(dir, nil)
	s.SetSaveDir(dir)
	s.AddMessage("user", []ContentBlock{{Type: "text", Text: "hi"}})

	sink := refusalSink{s: s}
	for _, ev := range []coreSession.RefusalEvent{
		{ID: 1, Rule: "don't touch a.go", Targets: []coreSession.RefusalTarget{{Kind: coreSession.RefusalTargetPath, Value: "a.go"}}},
		{ID: 2, Rule: "别执行 deploy.sh"},
		{ID: 1, Removed: true},
	} {
		if err := sink.AppendRefusalEvent(s.ID, ev); err != nil {
			t.Fatal(err)
		}
	}
	files := sink.RefusalStorageFiles(s.ID)
	if len(files) != 1 || files[0] == "" {
		t.Fatalf("the session file must be named for the gate: %+v", files)
	}
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadSession(dir, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	rules, again, err := refusalRuleSource{s: loaded}.SessionRefusalRules(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].ID != 2 || rules[0].Rule != "别执行 deploy.sh" {
		t.Fatalf("the folded rules must be saved and loaded with the session: %+v", rules)
	}
	if err := again.AppendRefusalEvent(s.ID, coreSession.RefusalEvent{ID: 3, Rule: "keep it short"}); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Save(dir); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadSession(dir, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	reloaded.mu.Lock()
	got := append([]coreSession.RefusalRule(nil), reloaded.refusals...)
	reloaded.mu.Unlock()
	if len(got) != 2 || got[1].ID != 3 {
		t.Fatalf("a rule recorded after loading must be stored with the session: %+v", got)
	}
}

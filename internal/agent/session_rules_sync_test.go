package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/session"
)

func savedSession(t *testing.T, store *session.JSONLStore) *session.Session {
	t.Helper()
	ses := session.NewSession("v", "e", "m")
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	return ses
}

// An agent holds the refusal rules of the session it is running in. They are
// loaded when a run starts in a session the agent has not loaded yet - a
// resumed session comes back with its rules, and a switch to another session
// never carries them over.
func TestSessionRulesLoadFromTheSessionAtRunStart(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := savedSession(t, store)
	for _, ev := range []session.RefusalEvent{
		{ID: 1, Rule: "don't touch a.go", Targets: []session.RefusalTarget{{Kind: session.RefusalTargetPath, Value: "a.go"}}},
		{ID: 2, Rule: "别执行 deploy.sh", Targets: []session.RefusalTarget{{Kind: session.RefusalTargetCommand, Value: "deploy.sh"}}},
		{ID: 1, Removed: true},
	} {
		if err := store.AppendRefusalEvent(ses.ID, ev); err != nil {
			t.Fatal(err)
		}
	}

	a := newRulesAgent(t, 0)
	a.SetRefusalRuleSource(session.StoreRefusalSource{Store: store})
	a.SetSessionID(ses.ID)
	if len(a.RefusalRules()) != 0 {
		t.Fatal("rules must be loaded when a run starts, not when the session is named")
	}

	runUserTurn(t, a, "hello", "human")
	rules := a.RefusalRules()
	if len(rules) != 1 || rules[0].ID != 2 || rules[0].Rule != "别执行 deploy.sh" {
		t.Fatalf("the session's folded rules must be loaded: %+v", rules)
	}
	if a.refusalBlock("run_command", `{"command":"./deploy.sh"}`) == "" {
		t.Fatal("a resumed session's rule must be enforced")
	}

	// a rule recorded now lands in the session file, under the next free id
	runUserTurn(t, a, "hello", "human")
	if _, err := a.RememberRefusal("不要动 b.go", []session.RefusalTarget{{Kind: session.RefusalTargetPath, Value: "b.go"}}, "test"); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Refusals) != 2 || loaded.Refusals[1].ID != 3 {
		t.Fatalf("the new rule must be stored with the session: %+v", loaded.Refusals)
	}

	// another session: none of the above follows
	other := savedSession(t, store)
	a.SetSessionID(other.ID)
	runUserTurn(t, a, "hello", "human")
	if len(a.RefusalRules()) != 0 || a.refusalBlock("run_command", `{"command":"./deploy.sh"}`) != "" {
		t.Fatalf("a switch to another session must drop the previous session's rules: %+v", a.RefusalRules())
	}

	// a session that is not stored there holds its rules in memory only
	before := len(storeDirFiles(t, store))
	a.SetSessionID("ghost-session")
	runUserTurn(t, a, "hello", "human")
	if _, err := a.RememberRefusal("keep it short", nil, "test"); err != nil {
		t.Fatal(err)
	}
	runUserTurn(t, a, "hello", "human")
	if len(a.RefusalRules()) != 1 {
		t.Fatalf("a rule given before the session is stored must be kept: %+v", a.RefusalRules())
	}
	if len(storeDirFiles(t, store)) != before {
		t.Fatal("nothing may be written for a session that is not in the store")
	}
}

func storeDirFiles(t *testing.T, store *session.JSONLStore) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(store.SessionFilePath("x"), ".."))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Rules recorded before the agent was told which session it is in belong to
// the session it is then named for, and are written into it.
func TestSessionRulesKeptWhenTheSessionIsNamedLater(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := savedSession(t, store)

	a := newRulesAgent(t, 0)
	a.SetRefusalRuleSource(session.StoreRefusalSource{Store: store})
	runUserTurn(t, a, "hello", "human")
	if _, err := a.RememberRefusal("不要动 b.go", []session.RefusalTarget{{Kind: session.RefusalTargetPath, Value: "b.go"}}, "test"); err != nil {
		t.Fatal(err)
	}

	a.SetSessionID(ses.ID)
	runUserTurn(t, a, "hello", "human")
	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.RefusalRules()) != 1 || len(loaded.Refusals) != 1 || loaded.Refusals[0].Rule != "不要动 b.go" {
		t.Fatalf("the rule must be kept and stored with the session: agent %+v, file %+v", a.RefusalRules(), loaded.Refusals)
	}
}

// Without a source of its own, an agent reads the rules from the process's
// default session store - where every interactive entry point keeps its
// sessions. Nothing is created on disk for it.
func TestSessionRulesDefaultToTheProcessSessionStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	defaultRefusalSources.Lock()
	defaultRefusalSources.byDir = map[string]session.RefusalRuleSource{}
	defaultRefusalSources.Unlock()

	// Not a slimming test: keep the one-time background migration out of the temp HOME.
	store, err := session.NewDefaultStore(session.NoSlimMigration)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(store.SessionFilePath("x"), home) {
		t.Fatalf("the default store must be under the test home: %s", store.SessionFilePath("x"))
	}
	ses := savedSession(t, store)
	if err := store.AppendRefusalEvent(ses.ID, session.RefusalEvent{
		ID: 1, Rule: "不要动 b.go", Targets: []session.RefusalTarget{{Kind: session.RefusalTargetPath, Value: "b.go"}},
	}); err != nil {
		t.Fatal(err)
	}

	a := newRulesAgent(t, 0)
	a.SetSessionID(ses.ID)
	runUserTurn(t, a, "hello", "human")
	if len(a.RefusalRules()) != 1 {
		t.Fatalf("the rule must come from the default session store: %+v", a.RefusalRules())
	}
	runUserTurn(t, a, "hello", "human")
	if _, err := a.RememberRefusal("keep it short", nil, "test"); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(ses.ID)
	if err != nil || len(loaded.Refusals) != 2 {
		t.Fatalf("the new rule must be stored in the default store: %v %+v", err, loaded)
	}
	if config.HomeDir() != home {
		t.Fatal("the test home must be the one in effect")
	}
}

// A delegation call carries the session's rules in its own context, for the
// agent the tool starts. Any other call carries none.
func TestDelegationCarriesTheSessionRulesInItsContext(t *testing.T) {
	a := newRulesAgent(t, 0)
	runUserTurn(t, a, "hello", "human")
	mustRemember(t, a, "don't touch a.go", pathTarget("a.go"))
	a.AttachSessionRefusals("sess-7", a.RefusalRules(), nil)

	for _, name := range []string{"spawn_agent", "use_namedagent", "trial_fork", "skill", "best_of_n", "workflow_run"} {
		ctx := a.withDelegationRules(context.Background(), name)
		rules, files := session.RefusalRuleStateFromContext(ctx)
		if len(rules) != 1 || rules[0].Rule != "don't touch a.go" {
			t.Fatalf("%s: the delegating run's rules must travel with the call, got %+v", name, rules)
		}
		_ = files
	}
	if rules, _ := session.RefusalRuleStateFromContext(a.withDelegationRules(context.Background(), "run_command")); len(rules) != 0 {
		t.Fatal("a call that starts no agent must carry no rules")
	}
	if rules, _ := session.RefusalRuleStateFromContext(context.Background()); len(rules) != 0 {
		t.Fatal("a plain context carries no rules")
	}
}

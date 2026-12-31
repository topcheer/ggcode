// user regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/go-opentui/opentui"
)

// ---- from zz_branch_loaded_hook_test.go ----

// /branch replaces the transcript with the branched session's messages and
// only then runs the host's post-load hook (the share rebind snapshots the
// tail as the new session's History): the hook must see the branched rows,
// never the rows of the session that was left (#6233 review round 2).
func TestBranchSessionLoadsTranscriptBeforeBranchLoadedHook(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	hookRan := 0
	var hookRows []string
	var sh *Shell
	sh = New(Options{
		App: app, SessionName: "Original", Backend: &fakeBackend{},
		Sessions:        []SessionSummary{{ID: "orig", Title: "Original", Detail: "demo · now"}},
		ActiveSessionID: "orig",
		OnSessionBranch: func(dropRounds int, rewind bool) (BranchResult, error) {
			return BranchResult{
				Summary: SessionSummary{ID: "br1", Title: "Branch (-2 turns): Original", Detail: "demo · current"},
				Messages: []Message{
					{Role: "user", Text: "NEWSESSION-B question"},
					{Role: "assistant", Text: "NEWSESSION-B answer"},
				},
			}, nil
		},
		OnSessionBranchLoaded: func() {
			mu.Lock()
			defer mu.Unlock()
			hookRan++
			hookRows = hookRows[:0]
			for _, e := range sh.entries {
				hookRows = append(hookRows, e.Text)
			}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool {
		sh.AppendMessage(Message{Role: "user", Text: "OLDSESSION-A question"})
		sh.AppendMessage(Message{Role: "assistant", Text: "OLDSESSION-A answer"})
		return true
	})
	typeAndEnter(sim, "/branch 2")
	waitForUI(t, app, "branch applied", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return hookRan == 1 && sh.activeSess == "br1"
	})
	mu.Lock()
	rows := append([]string(nil), hookRows...)
	mu.Unlock()
	if len(rows) != 2 || rows[0] != "NEWSESSION-B question" || rows[1] != "NEWSESSION-B answer" {
		t.Fatalf("the post-load hook saw %q, want the branched session's two rows", rows)
	}
	for _, r := range rows {
		if strings.Contains(r, "OLDSESSION-A") {
			t.Fatalf("the post-load hook ran before the transcript reload: %q", rows)
		}
	}
}

// Replacing the transcript wholesale drops the transcript-tail cache: a
// share that reads the tail afterwards never gets the previous transcript's
// rows (mutation: SetMessages keeps the cache -> the old rows come back).
func TestSetMessagesDropsTheTailCache(t *testing.T) {
	sh, app := tailTestShell(t)
	if _, _ = readTail(t, sh); len(sh.TranscriptTail(10, 1<<20)) != 2 {
		t.Fatal("warm-up read failed")
	}
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{
			{Role: "user", Text: "replacement question"},
			{Role: "assistant", Text: "replacement answer"},
		})
		return true
	})
	time.Sleep(2 * TranscriptTailFreshFor)
	blockUILoop(t, app, 1200*time.Millisecond)
	items, _ := readTail(t, sh)
	for _, it := range items {
		if it.Text == "question one" || it.Text == "answer one" {
			t.Fatalf("SetMessages kept the old tail cache: %+v", items)
		}
	}
}

// /regen truncates the transcript from the last user prompt onward: the
// transcript-tail cache goes with it, so a share never seeds the dropped rows
// (#6233 review round 3; mutation: invalidation removed -> the rows come back).
func TestDropEntriesFromLastUserDropsTheTailCache(t *testing.T) {
	sh, app := tailTestShell(t)
	if _, _ = readTail(t, sh); len(sh.TranscriptTail(10, 1<<20)) != 2 {
		t.Fatal("warm-up read failed")
	}
	uiEval(t, app, func() bool {
		sh.dropEntriesFromLastUser()
		return true
	})
	time.Sleep(2 * TranscriptTailFreshFor)
	blockUILoop(t, app, 1200*time.Millisecond)
	items, _ := readTail(t, sh)
	for _, it := range items {
		if it.Text == "question one" || it.Text == "answer one" {
			t.Fatalf("the regen truncation kept the tail cache: %+v", items)
		}
	}
}

// ---- from zz_security_pack_test.go ----

// "Always allow" is a persisted rule, not a session-only override
// (tui2-retirement audit F5): a shell command yields its prefix pattern,
// another tool a per-tool override, and both land in permission_rules.json.
func TestAgentBackendAllowAlwaysPersistsPrefixRule(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	backend := NewAgentBackend(nil, policy)

	if rule := backend.AllowToolAlways("run_command", `{"command":"npm test -run x"}`); rule != "npm test*" {
		t.Fatalf("rule = %q, want npm test*", rule)
	}
	if d, err := policy.Check("run_command", json.RawMessage(`{"command":"npm test -run y"}`)); err != nil || d != permission.Allow {
		t.Fatalf("sibling command decision = %v, %v; want allow without asking", d, err)
	}
	if rule := backend.AllowToolAlways("write_file", `{"path":"a.txt","content":"x"}`); rule != "write_file" {
		t.Fatalf("rule = %q, want write_file", rule)
	}
	if got := policy.GetDecision("write_file"); got != permission.Allow {
		t.Fatalf("decision after always-allow = %v want allow", got)
	}
	loaded := permission.LoadRules(permission.RulesFilePath(config.ConfigDir()))
	if loaded == nil || loaded.ToolOverrides["write_file"] != "allow" {
		t.Fatalf("tool override not persisted: %+v", loaded)
	}
	if !containsString(loaded.CommandAllowPatterns, "npm test*") {
		t.Fatalf("command pattern not persisted: %+v", loaded.CommandAllowPatterns)
	}
	if rule := backend.AllowToolAlways("   ", ""); rule != "" {
		t.Fatalf("blank tool name recorded %q", rule)
	}
}

func TestAlwaysAllowToastNamesTheRule(t *testing.T) {
	var sh *Shell // nil Shell: trUI passes English through
	if got := sh.alwaysAllowToast("run_command", "npm test*"); !strings.Contains(got, "npm test*") || !strings.Contains(got, "saved") {
		t.Fatalf("toast = %q", got)
	}
	if got := sh.alwaysAllowToast("write_file", "write_file"); strings.Contains(got, "*") || !strings.Contains(got, "saved") {
		t.Fatalf("tool-only toast should name the tool and say it is saved: %q", got)
	}
}

// Turn failures go through the friendly, language-aware mapping whose raw
// fallback masks key-shaped secrets (audit S1#69): a key echoed back by a
// gateway never reaches the transcript. The assertion names the fixture's
// own key (audit follow-up 17: it used to look for "sk-abcdef", which the
// fixture never contained) and the friendly line that replaces it.
func TestUserFacingErrorIsFriendlyAndRedacted(t *testing.T) {
	const key = "sk-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	sh := &Shell{language: "zh"}
	got := sh.userFacingError(errors.New("upstream rejected key " + key + " for tenant"))
	if strings.Contains(got, key) || strings.Contains(got, "sk-xxxx") {
		t.Fatalf("api key not masked: %q", got)
	}
	if !strings.Contains(got, "请求失败，请稍后重试") || !strings.Contains(got, "upstream rejected key") {
		t.Fatalf("the friendly zh line with the redacted raw error = %q", got)
	}
	if got := sh.userFacingError(errors.New("context length exceeded")); !strings.Contains(got, "过长") {
		t.Fatalf("zh mapping missing: %q", got)
	}
	en := &Shell{language: "en"}
	if got := en.userFacingError(errors.New("context length exceeded")); !strings.Contains(got, "exceeds model context") {
		t.Fatalf("en mapping missing: %q", got)
	}
	if got := (&Shell{language: "en"}).userFacingError(nil); got != "" {
		t.Fatalf("nil error rendered as %q", got)
	}
}

package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

type ruleSink struct {
	mu     sync.Mutex
	events []session.RefusalEvent
	path   string
}

func (s *ruleSink) AppendRefusalEvent(id string, ev session.RefusalEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

func (s *ruleSink) SessionFilePath(string) string { return s.path }

func (s *ruleSink) recorded() []session.RefusalEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]session.RefusalEvent(nil), s.events...)
}

func mkdirAll(p string) error           { return os.MkdirAll(p, 0o755) }
func symlink(target, link string) error { return os.Symlink(target, link) }
func quote(s string) string             { return strconv.Quote(s) }

// newRulesAgent is an agent whose model answers each run with one plain
// "ok", so a run is one turn and nothing else happens in it.
func newRulesAgent(t *testing.T, _ int) *Agent {
	t.Helper()
	ok := streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{provider.TextBlock("ok")},
	}})
	events := make([][]provider.StreamEvent, 8) // one reply per run a test makes
	for i := range events {
		events[i] = ok
	}
	a := NewAgent(&mockProvider{chatErr: errors.New("strategist unavailable"), streamEvents: events}, tool.NewRegistry(), "", 1)
	a.SetWorkingDir(t.TempDir())
	return a
}

func pathTarget(v string) session.RefusalTarget {
	return session.RefusalTarget{Kind: session.RefusalTargetPath, Value: v}
}

func mustRemember(t *testing.T, a *Agent, rule string, targets ...session.RefusalTarget) session.RefusalRule {
	t.Helper()
	r, err := a.RememberRefusal(rule, targets, "test")
	if err != nil {
		t.Fatalf("RememberRefusal(%q): %v", rule, err)
	}
	return r
}

// The rules reach the model as a tail block that is attached on the first
// turn and again only when the rules change - never as a rewrite of what
// was sent before.
func TestSessionRulesTailAttachesOnlyWhenTheRulesChange(t *testing.T) {
	a := newRulesAgent(t, 0)
	if tail := a.renderVolatileTurnContext("first"); strings.Contains(tail, RefusalRulesTailHeading) {
		t.Fatalf("no rules, yet a rules block was attached:\n%s", tail)
	}
	mustRemember(t, a, "不要修改 package.json", pathTarget("package.json"))

	tail := a.renderVolatileTurnContext("second")
	if !strings.Contains(tail, RefusalRulesTailHeading) || !strings.Contains(tail, "不要修改 package.json") {
		t.Fatalf("a new rule must be announced on the next turn:\n%s", tail)
	}
	first := tail
	if again := a.renderVolatileTurnContext("third"); again != "" {
		t.Fatalf("unchanged rules must not be sent again, got:\n%s", again)
	}
	if !strings.Contains(first, a.renderRefusalRulesTail()) {
		t.Fatal("the rules block must render byte-identical while the rules are unchanged")
	}

	mustRemember(t, a, "never git push --force", session.RefusalTarget{Kind: session.RefusalTargetCommand, Value: "git push --force"})
	tail = a.renderVolatileTurnContext("fourth")
	if !strings.Contains(tail, "never git push --force") || !strings.Contains(tail, "不要修改 package.json") {
		t.Fatalf("a changed set must be announced in full:\n%s", tail)
	}
}

func extractRulesBlock(tail string) string {
	i := strings.Index(tail, RefusalRulesTailHeading)
	if i < 0 {
		return ""
	}
	return tail[i:]
}

// The gate matches the structured targets a rule was recorded with, not the
// wording of the rule: any language, and only what the target names.
func TestSessionRuleGateMatchesStructuredTargets(t *testing.T) {
	a := newRulesAgent(t, 0)
	mustRemember(t, a, "不要修改 package.json", pathTarget("package.json"))
	mustRemember(t, a, "不要动 internal/auth 目录", pathTarget("internal/auth"))
	mustRemember(t, a, "never git push --force", session.RefusalTarget{Kind: session.RefusalTargetCommand, Value: "git push --force"})
	mustRemember(t, a, "不要用 --no-verify", session.RefusalTarget{Kind: session.RefusalTargetFlag, Value: "--no-verify"})
	mustRemember(t, a, "不要往终端里敲东西", session.RefusalTarget{Kind: session.RefusalTargetTool, Value: "write_command_input"})
	mustRemember(t, a, "回答简短一些") // no targets: a reminder, never a block

	const edit = `{"file_path":%q,"old_text":"a","new_text":"b"}`
	for _, c := range []struct{ what, tool, args string }{
		{"the named file", "edit_file", strings.Replace(edit, "%q", `"package.json"`, 1)},
		{"the same file under a directory", "edit_file", strings.Replace(edit, "%q", `"web/app/package.json"`, 1)},
		{"a file inside a refused directory", "write_file", strings.Replace(edit, "%q", `"internal/auth/core.go"`, 1)},
		{"the command, in full", "run_command", `{"command":"git push --force origin main"}`},
		{"the flag on any command", "run_command", `{"command":"git commit --no-verify -m x"}`},
		{"a tool named by a rule, even for a read", "write_command_input", `{"job_id":"cmd-1","input":"ls"}`},
		{"a read verb that writes", "run_command", `{"command":"cat notes.md > package.json"}`},
		{"a call whose arguments cannot be read", "edit_file", `not json, but it names package.json`},
	} {
		if msg := a.refusalBlock(c.tool, c.args); msg == "" {
			t.Errorf("nothing blocked %s", c.what)
		}
	}
	for _, c := range []struct{ what, tool, args string }{
		{"another file", "edit_file", strings.Replace(edit, "%q", `"package-lock.json"`, 1)},
		{"a file that only shares the prefix", "edit_file", strings.Replace(edit, "%q", `"internal/authorize/core.go"`, 1)},
		{"a command with only some of the words", "run_command", `{"command":"git push origin main"}`},
		{"a read of the refused file", "run_command", `{"command":"cat package.json && git log -- package.json"}`},
		{"a read-only tool", "read_file", `{"path":"package.json"}`},
		{"a rule that is only a reminder", "edit_file", strings.Replace(edit, "%q", `"notes.md"`, 1)},
		{"a flag that only shares its prefix", "run_command", `{"command":"tool --no-verify-everything"}`},
	} {
		if msg := a.refusalBlock(c.tool, c.args); msg != "" {
			t.Errorf("%s was blocked by mistake: %s", c.what, firstLineOf(msg))
		}
	}
	msg := a.refusalBlock("edit_file", strings.Replace(edit, "%q", `"package.json"`, 1))
	if !strings.Contains(msg, "不要修改 package.json") || !strings.Contains(msg, "/refusals") {
		t.Fatalf("the block must quote the rule and say how to lift it: %s", msg)
	}
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// A rule lives as long as its session: every change is appended to the
// session's record log, and a session that comes back carries its rules.
func TestSessionRulesPersistWithTheSession(t *testing.T) {
	sink := &ruleSink{}
	a := newRulesAgent(t, 0)
	a.AttachSessionRefusals("sess-1", nil, sink)

	first := mustRemember(t, a, "don't touch a.go", pathTarget("a.go"))
	second := mustRemember(t, a, "keep it short")
	if first.ID != 1 || second.ID != 2 {
		t.Fatalf("rule ids must count up from 1 in a session, got %d and %d", first.ID, second.ID)
	}
	events := sink.recorded()
	if len(events) != 2 || events[0].ID != 1 || events[1].ID != 2 || events[0].Rule != "don't touch a.go" {
		t.Fatalf("each rule must be appended as its own record: %+v", events)
	}

	if ex := a.ForgetRefusal(1); !strings.Contains(ex, "don't touch a.go") {
		t.Fatalf("/refusals forget 1 removed %q", ex)
	}
	events = sink.recorded()
	if len(events) != 3 || !events[2].Removed || events[2].ID != 1 {
		t.Fatalf("a removal must be appended as a record: %+v", events)
	}

	// the session is opened again elsewhere: the folded rules come back and
	// ids continue after the highest one recorded
	b := newRulesAgent(t, 0)
	b.AttachSessionRefusals("sess-1", []session.RefusalRule{{ID: 2, Rule: "keep it short"}}, sink)
	if got := b.RefusalSummary(); !strings.Contains(got, "keep it short") || strings.Contains(got, "a.go") {
		t.Fatalf("restored session lists the wrong rules:\n%s", got)
	}
	if r := mustRemember(t, b, "never delete the lock file"); r.ID != 3 {
		t.Fatalf("ids must continue after the highest recorded one, got %d", r.ID)
	}
}

func TestSessionRuleValidation(t *testing.T) {
	a := newRulesAgent(t, 0)
	if _, err := a.RememberRefusal("   ", nil, "test"); err == nil {
		t.Fatal("a rule needs text")
	}
	if _, err := a.RememberRefusal("x", []session.RefusalTarget{{Kind: "glob", Value: "*"}}, "test"); err == nil {
		t.Fatal("an unknown target kind must be refused")
	}
	if _, err := a.RememberRefusal("x", []session.RefusalTarget{{Kind: session.RefusalTargetPath}}, "test"); err == nil {
		t.Fatal("a target needs a value")
	}
	if _, err := a.RememberRefusal(strings.Repeat("长", refusalRuleMaxRunes+1), nil, "test"); err == nil {
		t.Fatal("an oversized rule must be refused")
	}
	for i := 0; i < refusalRulesMax; i++ {
		mustRemember(t, a, "rule number "+time.Duration(i).String())
	}
	if _, err := a.RememberRefusal("one too many", nil, "test"); err == nil {
		t.Fatal("the session must refuse rules beyond its bound")
	}
}

// A sub-agent holds a read-only copy of the rules of the session that started
// it: they bind it, and it can neither add to them nor lift them.
func TestSessionRulesAreReadOnlyForASubAgent(t *testing.T) {
	parent := newRulesAgent(t, 0)
	r := mustRemember(t, parent, "don't touch a.go", pathTarget("a.go"))

	child := newRulesAgent(t, 0)
	child.InheritRefusalRules(parent)
	if msg := child.refusalBlock("edit_file", `{"file_path":"a.go","old_text":"a","new_text":"b"}`); msg == "" {
		t.Fatal("the parent's rules must bind the sub-agent")
	}
	if !strings.Contains(child.renderVolatileTurnContext("go"), "don't touch a.go") {
		t.Fatal("the sub-agent must be told the rules it inherits on its first turn")
	}
	if _, err := child.RememberRefusal("added by the child", nil, "test"); err == nil {
		t.Fatal("a sub-agent must not add rules")
	}
	if err := child.ForgetRefusalByID(r.ID, "test"); err == nil {
		t.Fatal("a sub-agent must not lift rules")
	}
}

// The session file is where the rules live, so an agent write that would
// reach it is refused - by its real path, however it is spelled, and as a
// whole directory too.
func TestSessionRulesProtectTheSessionFile(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "sessions")
	if err := mkdirAll(storeDir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(storeDir, "sess-9.jsonl")
	if err := os.WriteFile(file, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &ruleSink{path: file}

	a := newRulesAgent(t, 0)
	a.AttachSessionRefusals("sess-9", nil, sink)
	if err := mkdirAll(filepath.Join(dir, "work")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "work", "link.jsonl")
	if err := symlink(file, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	a.SetWorkingDir(filepath.Join(dir, "work"))

	const write = `{"file_path":%q,"old_text":"a","new_text":"b"}`
	for _, c := range []struct{ what, tool, args string }{
		{"the file by absolute path", "write_file", `{"path":` + quote(file) + `,"content":"x"}`},
		{"the file through a symlink", "edit_file", strings.Replace(write, "%q", quote(link), 1)},
		{"the file by a relative spelling", "edit_file", strings.Replace(write, "%q", quote("../sessions/sess-9.jsonl"), 1)},
		{"a shell command that rewrites it", "run_command", `{"command":"echo x > sessions/sess-9.jsonl"}`},
		{"a shell command that removes the store directory", "run_command", `{"command":"rm -rf ` + storeDir + `"}`},
	} {
		if msg := a.refusalBlock(c.tool, c.args); msg == "" {
			t.Errorf("nothing stopped a write to the session file via %s", c.what)
		}
	}
	for _, c := range []struct{ what, tool, args string }{
		{"a read of the file", "run_command", `{"command":"cat ../sessions/sess-9.jsonl"}`},
		{"another session's file", "edit_file", strings.Replace(write, "%q", quote("../sessions/sess-8.jsonl"), 1)},
		{"an unrelated file", "write_file", `{"path":"notes.md","content":"x"}`},
	} {
		if msg := a.refusalBlock(c.tool, c.args); msg != "" {
			t.Errorf("%s was blocked by mistake: %s", c.what, firstLineOf(msg))
		}
	}
}

// Compaction drops the turn that carried the rules; the post-compaction note
// restates them, and a cleared or truncated conversation announces them
// again on its next turn.
func TestSessionRulesSurviveCompactionAndClear(t *testing.T) {
	a := newRulesAgent(t, 0)
	mustRemember(t, a, "don't touch a.go", pathTarget("a.go"))
	if note := a.renderPostCompactNote(); !strings.Contains(note, "don't touch a.go") {
		t.Fatalf("the post-compaction note must restate the rules:\n%s", note)
	}
	a.renderVolatileTurnContext("turn that carries the block")
	a.Clear()
	if tail := a.renderVolatileTurnContext("after /clear"); !strings.Contains(tail, "don't touch a.go") {
		t.Fatalf("a cleared conversation must be told the rules again:\n%q", tail)
	}
}

// What the user sees in /refusals, and the two ways to end a rule by hand.
func TestRefusalSummaryAndManualRemoval(t *testing.T) {
	a := newRulesAgent(t, 0)
	if s := a.RefusalSummary(); !strings.Contains(s, "No refusal rules") {
		t.Fatalf("empty summary: %q", s)
	}
	mustRemember(t, a, "不要修改 package.json", pathTarget("package.json"))
	mustRemember(t, a, "回答简短一些")
	sum := a.RefusalSummary()
	for _, want := range []string{`1.`, "不要修改 package.json", "package.json", `2.`, "回答简短一些", "reminder only", "/refusals forget"} {
		if !strings.Contains(sum, want) {
			t.Fatalf("summary lacks %q:\n%s", want, sum)
		}
	}
	if ex := a.ForgetRefusal(2); !strings.Contains(ex, "回答简短一些") {
		t.Fatalf("forget 2 removed %q", ex)
	}
	if ex := a.ForgetRefusal(5); ex != "" {
		t.Fatalf("forgetting a rule that is not listed returned %q", ex)
	}
	a.ClearRefusals()
	if len(a.RefusalRules()) != 0 {
		t.Fatalf("clear left %d rule(s)", len(a.RefusalRules()))
	}
}

package tui2

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/go-opentui/opentui"
)

// fakeAnswerQueue stands in for the plugin MCP manager's deferred-answer
// queue: it records what the shell asked and answers with a canned result.
type fakeAnswerQueue struct {
	pending    []mcp.PendingAnswer
	answered   []string
	responses  map[string]json.RawMessage
	discarded  []string
	res        *mcp.ResumedAnswer
	err        error
	answerSeen chan struct{}
}

func (q *fakeAnswerQueue) PendingInputAnswers() []mcp.PendingAnswer { return q.pending }

func (q *fakeAnswerQueue) AnswerPendingInput(_ context.Context, id string, responses map[string]json.RawMessage) (*mcp.ResumedAnswer, error) {
	q.answered = append(q.answered, id)
	q.responses = responses
	if ch := q.answerSeen; ch != nil {
		q.answerSeen = nil
		close(ch)
	}
	return q.res, q.err
}

func (q *fakeAnswerQueue) DiscardPendingInput(id string) bool {
	for i, pa := range q.pending {
		if pa.ID == id {
			q.pending = append(q.pending[:i], q.pending[i+1:]...)
			q.discarded = append(q.discarded, id)
			return true
		}
	}
	return false
}

func elicitationRequest(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	return map[string]json.RawMessage{"r1": json.RawMessage(`{"method":"elicitation/create","message":"Which name?","requestedSchema":{"type":"object","properties":{"name":{"type":"string"}}}}`)}
}

// newAdminShell builds a shell on the simulated screen with the admin
// hooks the test passes; slash runs through handleSlashCommand on the UI
// goroutine and the last transcript row is the command's reply.
func newAdminShell(t *testing.T, mutate func(*Options)) (*Shell, *opentui.App) {
	t.Helper()
	sim := newSim(t, 100, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	opts := Options{App: app, SessionName: "admin", Backend: &fakeBackend{}}
	if mutate != nil {
		mutate(&opts)
	}
	sh := New(opts)
	startRun(t, app)
	return sh, app
}

func slashReply(t *testing.T, app *opentui.App, sh *Shell, cmd string) string {
	t.Helper()
	return uiEval(t, app, func() string {
		handled := sh.handleSlashCommand(cmd)
		if !handled {
			return "NOT A SLASH COMMAND"
		}
		if len(sh.entries) == 0 {
			return "" // the reply comes back asynchronously (/mcp answer)
		}
		return sh.entries[len(sh.entries)-1].Text
	})
}

func TestMCPAnswersSlashListsAndDiscards(t *testing.T) {
	queue := &fakeAnswerQueue{pending: []mcp.PendingAnswer{{
		ID: "pa-1", Server: "fs", ToolName: "ask", Method: "tools/call",
		Task:      mcp.Task{StatusMessage: "Which directory should I index?"},
		ExpiresAt: time.Now().Add(90 * time.Second),
	}}}
	sh, app := newAdminShell(t, func(o *Options) { o.MCPAnswers = queue })

	got := slashReply(t, app, sh, "/mcp answers")
	for _, want := range []string{"Pending MCP answers: 1", "pa-1", "server='fs'", "tool=ask", "expires in 1m", "Which directory should I index?", "Answer with: /mcp answer <id> <text>", "Discard with: /mcp discard <id>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("/mcp answers missing %q:\n%s", want, got)
		}
	}
	if got := slashReply(t, app, sh, "/mcp discard pa-9"); !strings.Contains(got, `no pending MCP answer "pa-9"`) {
		t.Fatalf("unknown id reply = %q", got)
	}
	if got := slashReply(t, app, sh, "/mcp discard"); !strings.Contains(got, "usage: /mcp discard <id>") {
		t.Fatalf("discard usage = %q", got)
	}
	if got := slashReply(t, app, sh, "/mcp discard pa-1"); !strings.Contains(got, "Discarded pending MCP answer pa-1.") {
		t.Fatalf("discard reply = %q", got)
	}
	if len(queue.pending) != 0 || len(queue.discarded) != 1 {
		t.Fatalf("queue after discard: pending=%d discarded=%v", len(queue.pending), queue.discarded)
	}
	if got := slashReply(t, app, sh, "/mcp pending"); !strings.Contains(got, "No pending MCP answers.") {
		t.Fatalf("empty listing = %q", got)
	}
	// The listing is translated for a non-English shell.
	sh.languageMu.Lock()
	sh.language = "de"
	sh.languageMu.Unlock()
	if got := slashReply(t, app, sh, "/mcp answers"); !strings.Contains(got, "Keine ausstehenden MCP-Antworten.") {
		t.Fatalf("German empty listing = %q", got)
	}
}

func TestMCPAnswerSlashAnswersAndReportsResult(t *testing.T) {
	queue := &fakeAnswerQueue{
		pending: []mcp.PendingAnswer{{ID: "pa-1", Server: "fs", ToolName: "ask", InputRequests: elicitationRequest(t)}},
		res:     &mcp.ResumedAnswer{Raw: json.RawMessage(`{"ok":true}`)},
	}
	sh, app := newAdminShell(t, func(o *Options) { o.MCPAnswers = queue })
	queue.answerSeen = make(chan struct{})

	// The reply lands asynchronously (the resumed call runs off the UI
	// goroutine); the command itself prints nothing before that.
	if got := slashReply(t, app, sh, "/mcp answer pa-1 Alice"); strings.Contains(got, "MCP answer") {
		t.Fatalf("answer should report asynchronously, got %q", got)
	}
	waitForUI(t, app, "/mcp answer reports the resumed result", func() bool {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if strings.Contains(sh.entries[i].Text, "MCP answer pa-1 resumed and completed:") {
				return true
			}
		}
		return false
	})
	last := sh.entries[len(sh.entries)-1].Text
	if !strings.Contains(last, `{"ok":true}`) {
		t.Fatalf("resumed result row = %q", last)
	}
	if len(queue.answered) != 1 || queue.answered[0] != "pa-1" {
		t.Fatalf("answered = %v, want [pa-1]", queue.answered)
	}
	// The typed text became the elicitation's single-field content.
	var resp mcp.ElicitationResult
	if err := json.Unmarshal(queue.responses["r1"], &resp); err != nil {
		t.Fatalf("response for r1 is not an elicitation result: %v (%s)", err, queue.responses["r1"])
	}
	if resp.Action != mcp.ElicitationActionAccept || !strings.Contains(string(queue.responses["r1"]), "Alice") {
		t.Fatalf("elicitation response = %s, want accept with the typed text", queue.responses["r1"])
	}

	// A server failure becomes an error row.
	queue.pending = []mcp.PendingAnswer{{ID: "pa-2", Server: "fs", InputRequests: elicitationRequest(t)}}
	queue.err = fmt.Errorf("server went away")
	queue.res = nil
	slashReply(t, app, sh, "/mcp answer pa-2 Bob")
	waitForUI(t, app, "/mcp answer reports the failure", func() bool {
		e := sh.entries[len(sh.entries)-1]
		return e.Kind == EntryError && strings.Contains(e.Text, "mcp answer pa-2 failed: server went away")
	})
}

func TestMCPAnswerSlashRejections(t *testing.T) {
	queue := &fakeAnswerQueue{pending: []mcp.PendingAnswer{{ID: "pa-1", Server: "fs", InputRequests: elicitationRequest(t)}}}
	sh, app := newAdminShell(t, func(o *Options) { o.MCPAnswers = queue })

	cases := []struct{ cmd, want string }{
		{"/mcp answer", "usage: /mcp answer <id> <text...>"},
		{"/mcp answer pa-1", "usage: /mcp answer <id> <text...>"},
		{"/mcp answer pa-7 x", `no pending MCP answer "pa-7"; list with /mcp answers`},
		// A bare --json payload with one live entry resolves to that entry (the
		// legacy rule) and then fails the request-key check.
		// --json is only recognised as the first token (the legacy parser):
		// /mcp answer <id> --json '...' is a plain text answer.
		{"/mcp answer --json {\"other\":{}}", "building answer:"},
		{"/mcp answer --json pa-1 '{\"other\":{}}'", "building answer:"},
		{"/mcp answer --json", "usage: /mcp answer <id> <text...> (or /mcp answer --json"},
	}
	for _, c := range cases {
		if got := slashReply(t, app, sh, c.cmd); !strings.Contains(got, c.want) {
			t.Fatalf("%s = %q, want it to contain %q", c.cmd, got, c.want)
		}
	}
	if len(queue.answered) != 0 {
		t.Fatalf("rejected answers must not reach the queue: %v", queue.answered)
	}
	// Two live entries and a bare --json payload: the id must come first.
	queue.pending = append(queue.pending, mcp.PendingAnswer{ID: "pa-2", Server: "fs", InputRequests: elicitationRequest(t)})
	if got := slashReply(t, app, sh, "/mcp answer --json '{\"r1\":{}}'"); !strings.Contains(got, "--json payload without id: 2 pending answers live") {
		t.Fatalf("bare --json with two pending = %q", got)
	}
	// Exactly one live entry resolves automatically (the legacy rule); the
	// resumed call is asynchronous, so the row comes back through s.ui.
	// Shell-style quotes around the payload are tolerated (a JSON object
	// never starts with a quote), so the documented '{...}' form works.
	queue.pending = queue.pending[:1]
	queue.res = &mcp.ResumedAnswer{Raw: json.RawMessage(`"done"`)}
	slashReply(t, app, sh, "/mcp answer --json '{\"r1\":{}}'")
	waitForUI(t, app, "auto-resolved --json answer reports its result", func() bool {
		return strings.Contains(sh.entries[len(sh.entries)-1].Text, "MCP answer pa-1 resumed and completed:")
	})
	if len(queue.answered) != 1 || queue.answered[0] != "pa-1" {
		t.Fatalf("auto-resolved answer = %v, want [pa-1]", queue.answered)
	}
	if string(queue.responses["r1"]) != "{}" {
		t.Fatalf("--json responses = %s, want the payload keyed by request", queue.responses["r1"])
	}

	// Without a queue the subcommands say so and the argument is consumed.
	sh2, app2 := newAdminShell(t, nil)
	for _, cmd := range []string{"/mcp answers", "/mcp answer pa-1 x", "/mcp discard pa-1"} {
		if got := slashReply(t, app2, sh2, cmd); !strings.Contains(got, "MCP answers are unavailable in this session.") {
			t.Fatalf("%s without a queue = %q", cmd, got)
		}
	}
}

// The command's catalog keys sit in every catalog and collided with none of
// the established keys when they registered (see registerUIStrings).
func TestTopicCatalogsRegisterWithoutCollisions(t *testing.T) {
	if len(uiStringCollisions) != 0 {
		t.Fatalf("topic catalogs overwrote existing keys: %v", uiStringCollisions)
	}
	for _, topic := range []map[string]map[string]string{mcpAnswerUIStrings, memoryAdminUIStrings, skillsAdminUIStrings, hooksAdminUIStrings} {
		for lang, keys := range topic {
			if len(keys) == 0 {
				t.Fatalf("%s: empty topic catalog", lang)
			}
			for k := range keys {
				if _, ok := catalogs[lang][k]; !ok {
					t.Fatalf("%s: key %q did not register", lang, k)
				}
			}
		}
	}
	// The shared registrar sees all ten catalogs.
	if len(uiStringCatalogs) != len(catalogs) || len(uiStringLangs) != len(uiStringCatalogs) {
		t.Fatalf("uiStringCatalogs=%d uiStringLangs=%d catalogs=%d", len(uiStringCatalogs), len(uiStringLangs), len(catalogs))
	}
}

// parseMCPAnswerArgs follows the legacy parser: --json is only honoured as
// the first token, an id may follow it, and shell-style quotes around the
// payload are dropped.
func TestParseMCPAnswerArgs(t *testing.T) {
	cases := []struct {
		args         []string
		id, text     string
		rawJSON, err bool
	}{
		{[]string{"pa-1", "some", "text"}, "pa-1", "some text", false, false},
		{[]string{"pa-1"}, "", "", false, true},
		{nil, "", "", false, true},
		{[]string{"--json"}, "", "", false, true},
		{[]string{"--json", "pa-1", "'{\"a\":1}'"}, "pa-1", "{\"a\":1}", true, false},
		{[]string{"--json", "'{\"a\":1}'"}, "", "{\"a\":1}", true, false},
		{[]string{"--json", "{\"a\":1}"}, "", "{\"a\":1}", true, false},
	}
	for _, c := range cases {
		id, text, rawJSON, err := parseMCPAnswerArgs(c.args)
		if id != c.id || text != c.text || rawJSON != c.rawJSON || (err != nil) != c.err {
			t.Errorf("parseMCPAnswerArgs(%q) = (%q, %q, %v, %v), want (%q, %q, %v, err=%v)", c.args, id, text, rawJSON, err, c.id, c.text, c.rawJSON, c.err)
		}
	}
}

func TestFormatPendingExpiry(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"}, {-time.Second, "0s"}, {45 * time.Second, "45s"}, {90 * time.Second, "1m"}, {30 * time.Minute, "30m"},
	}
	for _, c := range cases {
		if got := formatPendingExpiry(c.d); got != c.want {
			t.Errorf("formatPendingExpiry(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

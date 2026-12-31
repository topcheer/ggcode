package tui2

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/safego"
)

// /mcp answers | /mcp answer <id> <text> | /mcp discard <id> (#5699): the
// surface for the Esc-pending-answer queue. Pressing Esc on an MCP server
// question (elicitation / sampling) defers the round into a client-side
// queue instead of failing the tool call; these subcommands list the live
// entries, answer one (resuming the call with the carried requestState) and
// discard stale ones. They mirror the legacy TUI's
// internal/tui/commands_mcp_answers.go (deleted in #6205): the listing
// format, the id resolution rules and the --json escape hatch are the same.

// MCPAnswerQueue is the host's deferred-answer queue. The plugin MCP manager
// satisfies it directly; nil keeps the subcommands on their "unavailable"
// reply (the /mcp panel still opens).
type MCPAnswerQueue interface {
	PendingInputAnswers() []mcp.PendingAnswer
	AnswerPendingInput(ctx context.Context, id string, responses map[string]json.RawMessage) (*mcp.ResumedAnswer, error)
	DiscardPendingInput(id string) bool
}

// mcpAnswerTimeout bounds the resumed call; a server that never answers
// fails the command instead of leaving a goroutine behind.
const mcpAnswerTimeout = 2 * time.Minute

// splitSlashSub splits a slash command's argument into its first word (the
// lower-cased subcommand) and the raw remainder, so a typed answer or command
// keeps its internal spacing.
func splitSlashSub(arg string) (sub, rest string) {
	arg = strings.TrimSpace(arg)
	i := strings.IndexFunc(arg, unicode.IsSpace)
	if i < 0 {
		return strings.ToLower(arg), ""
	}
	return strings.ToLower(arg[:i]), strings.TrimSpace(arg[i:])
}

// handleMCPAnswerSlash runs the /mcp answers|pending|answer|discard|cancel
// subcommands and reports whether arg named one of them; otherwise /mcp opens
// the servers panel as before.
func (s *Shell) handleMCPAnswerSlash(arg string) bool {
	sub, rest := splitSlashSub(arg)
	switch sub {
	case "answers", "pending":
		s.listMCPAnswers()
	case "answer":
		s.answerMCPAnswer(rest)
	case "discard", "cancel":
		s.discardMCPAnswer(rest)
	default:
		return false
	}
	return true
}

func (s *Shell) listMCPAnswers() {
	queue := s.opts.MCPAnswers
	if queue == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("MCP answers are unavailable in this session.")}, true)
		return
	}
	pending := queue.PendingInputAnswers()
	if len(pending) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("No pending MCP answers. (Esc on an MCP server question queues it here.)")}, true)
		return
	}
	now := time.Now()
	var b strings.Builder
	b.WriteString(s.trf("Pending MCP answers: %d", len(pending)))
	b.WriteString("\n")
	for _, pa := range pending {
		tool := pa.ToolName
		if tool == "" {
			tool = pa.Method
		}
		b.WriteString(s.trf("  %s  server='%s' tool=%s expires in %s", pa.ID, pa.Server, tool, formatPendingExpiry(pa.ExpiresIn(now))))
		if msg := strings.TrimSpace(pa.StatusMessage); msg != "" {
			b.WriteString("  — " + compactOneLine(msg, 100))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(s.trUI("Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')"))
	b.WriteString("\n")
	b.WriteString(s.trUI("Discard with: /mcp discard <id>"))
	s.appendEntry(&Entry{Kind: EntrySystem, Text: b.String()}, true)
}

// formatPendingExpiry renders the remaining answerable window the way the
// legacy listing did: whole seconds under a minute, whole minutes above.
func formatPendingExpiry(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

// parseMCPAnswerArgs splits ["--json", "{...}"] or ["pa-1", "some", "text"]
// into (id, text, rawJSON) - the legacy parseMCPAnswerArgs.
func parseMCPAnswerArgs(args []string) (id, text string, rawJSON bool, err error) {
	rest := args
	if len(rest) > 0 && rest[0] == "--json" {
		rawJSON = true
		rest = rest[1:]
	}
	if len(rest) < 1 {
		return "", "", false, errUsageMCPAnswerJSON
	}
	if rawJSON {
		// With --json the whole remaining text is the JSON payload; the id
		// must come first when provided separately.
		if len(rest) >= 2 && !strings.HasPrefix(strings.TrimSpace(rest[0]), "{") {
			return rest[0], unquoteJSON(strings.Join(rest[1:], " ")), true, nil
		}
		return "", unquoteJSON(strings.Join(rest, " ")), true, nil
	}
	id = rest[0]
	if len(rest) < 2 {
		return "", "", false, errUsageMCPAnswer
	}
	return id, strings.Join(rest[1:], " "), false, nil
}

// unquoteJSON strips shell-style quotes around a --json payload. The help
// text shows the payload quoted ('{...}'); a typed quote pair would
// otherwise reach json.Unmarshal and fail. A JSON object never starts with
// a quote, so the trim is unambiguous.
func unquoteJSON(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// sentinel usage errors; the shell renders them through the catalog.
type mcpAnswerUsageError struct{ json bool }

func (e mcpAnswerUsageError) Error() string {
	if e.json {
		return "usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')"
	}
	return "usage: /mcp answer <id> <text...>"
}

var (
	errUsageMCPAnswer     = mcpAnswerUsageError{}
	errUsageMCPAnswerJSON = mcpAnswerUsageError{json: true}
)

func (s *Shell) answerMCPAnswer(rest string) {
	queue := s.opts.MCPAnswers
	if queue == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("MCP answers are unavailable in this session.")}, true)
		return
	}
	id, text, rawJSON, err := parseMCPAnswerArgs(strings.Fields(rest))
	if err != nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI(err.Error())}, true)
		return
	}
	target, inputRequests, reply := s.resolveMCPAnswerTarget(queue, id, rawJSON)
	if reply != "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: reply}, true)
		return
	}
	responses, err := mcp.BuildPendingAnswerResponses(inputRequests, text, rawJSON)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("building answer: %v", err)}, true)
		return
	}

	// The resumed call talks to the server: off the UI goroutine, the result
	// comes back as a transcript row through s.ui (like /mem dump).
	safego.Go("tui2-mcp-answer", func() {
		ctx, cancel := context.WithTimeout(context.Background(), mcpAnswerTimeout)
		defer cancel()
		res, err := queue.AnswerPendingInput(ctx, target, responses)
		s.ui(func() { s.reportMCPAnswer(target, res, err) })
	})
}

// resolveMCPAnswerTarget picks the pending entry the answer is for and
// returns its input requests. With no id (a bare --json payload) a single
// live entry is resolved automatically (the legacy rule); otherwise reply
// carries the translated message to print and the caller stops.
func (s *Shell) resolveMCPAnswerTarget(queue MCPAnswerQueue, id string, rawJSON bool) (target string, inputRequests map[string]json.RawMessage, reply string) {
	pending := queue.PendingInputAnswers()
	if id == "" {
		if !rawJSON {
			return "", nil, s.trUI("missing pending id; list with /mcp answers")
		}
		if len(pending) != 1 {
			return "", nil, s.trf("--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')", len(pending))
		}
		id = pending[0].ID
	}
	for _, pa := range pending {
		if pa.ID == id && pa.InputRequests != nil {
			return id, pa.InputRequests, ""
		}
	}
	return "", nil, s.trf("no pending MCP answer %q; list with /mcp answers", id)
}

func (s *Shell) reportMCPAnswer(target string, res *mcp.ResumedAnswer, err error) {
	if err == nil && res == nil {
		err = fmt.Errorf("mcp[%s]: resumed answer returned no result", target)
	}
	if err != nil {
		debug.Log("tui2", "/mcp answer %s: %v", target, err)
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("mcp answer %s failed: %v", target, err)}, true)
		return
	}
	if res.Requeued != nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).", target, res.Requeued.ID)}, true)
		return
	}
	if res.Result != nil {
		summary := mcp.SummarizeCallToolResult(res.Result, 2000)
		if summary == "" {
			summary = s.trUI("(empty tool result)")
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("MCP answer %s resumed and completed:\n%s", target, summary)}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("MCP answer %s resumed and completed:\n%s", target, string(res.Raw))}, true)
}

func (s *Shell) discardMCPAnswer(rest string) {
	queue := s.opts.MCPAnswers
	if queue == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("MCP answers are unavailable in this session.")}, true)
		return
	}
	id := strings.TrimSpace(rest)
	if id == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("usage: /mcp discard <id>")}, true)
		return
	}
	if !queue.DiscardPendingInput(id) {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("no pending MCP answer %q (it may have expired or been discarded already)", id)}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("Discarded pending MCP answer %s.", id)}, true)
}

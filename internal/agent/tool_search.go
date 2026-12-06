package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

const (
	mcpToolPrefix = "mcp__"

	ToolSearchToolName = "tool_search"

	// Deferred disclosure is on by default since 2026-12-06, when the user
	// reversed the 2026-09-21 opt-in ruling to measure the effect: a 258-tool
	// MCP mount was costing ~118K tokens of schema per request (36% of the
	// window). The size gate and the GGCODE_TOOL_SEARCH=off opt-out stay. The
	// 09-21 cost asymmetry still applies to small mounts - every search is a
	// full LLM round-trip and every activation rewrites the tools array (a
	// prompt-cache miss) - so weigh the default against measured numbers.
	toolSearchEnabledDefault = true

	toolSearchThreshold = 20

	toolSearchMaxResults = 10

	// The server summary lists at most this many tool names per server before
	// "+N more", and caps a server's note at this many runes.
	toolSearchSummaryMaxTools  = 12
	toolSearchSummaryHintRunes = 120
)

type toolSearchState struct {
	mu        sync.Mutex
	enabled   bool
	deferred  map[string]provider.ToolDefinition
	activated map[string]bool
	// serverSummary indexes the deferred servers (tool names and a one-line
	// note). It is fixed at init so the tool_search definition does not change
	// on activation.
	serverSummary string
	// initialized records whether init ran; run setup runs it before every
	// request, but a status query can arrive before the first request.
	initialized bool
}

func newToolSearchState() *toolSearchState {
	return &toolSearchState{
		deferred:  make(map[string]provider.ToolDefinition),
		activated: make(map[string]bool),
	}
}

func (s *toolSearchState) init(defs []provider.ToolDefinition) {
	deferred := make(map[string]provider.ToolDefinition)
	for _, d := range defs {
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			deferred[d.Name] = d
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deferred = deferred
	s.serverSummary = summarizeServers(deferred)
	for name := range s.activated {
		if _, ok := deferred[name]; !ok {
			delete(s.activated, name)
		}
	}

	s.enabled = (toolSearchEnabledDefault || toolSearchEnvEnabled()) &&
		len(deferred) >= toolSearchThreshold && !toolSearchEnvDisabled()
	s.initialized = true
}

func (s *toolSearchState) disable() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = false
}

func markServerDeferred(defs []provider.ToolDefinition) {
	for i := range defs {
		if strings.HasPrefix(defs[i].Name, mcpToolPrefix) {
			defs[i].DeferLoading = true
		}
	}
}

func toolSearchEnvEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GGCODE_TOOL_SEARCH"))) {
	case "1", "on", "true", "yes":
		return true
	}
	return false
}

func toolSearchEnvDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GGCODE_TOOL_SEARCH"))) {
	case "0", "off", "false", "no":
		return true
	}
	return false
}

func (s *toolSearchState) activeDefs(all []provider.ToolDefinition) []provider.ToolDefinition {
	if s == nil || !s.enabled {
		return all
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]provider.ToolDefinition, 0, len(all)+1)
	for _, d := range all {
		if !strings.HasPrefix(d.Name, mcpToolPrefix) {
			out = append(out, d)
		}
	}
	out = append(out, toolSearchDefinition(s.serverSummary))
	activated := make([]string, 0, len(s.activated))
	for name := range s.activated {
		activated = append(activated, name)
	}
	sort.Strings(activated)
	for _, name := range activated {
		out = append(out, s.deferred[name])
	}
	return out
}

func (s *toolSearchState) maybeAutoActivate(name string) bool {
	if s == nil || !s.enabled || !strings.HasPrefix(name, mcpToolPrefix) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activated[name] {
		return false
	}
	if _, ok := s.deferred[name]; !ok {
		return false
	}
	s.activated[name] = true
	return true
}

func (s *toolSearchState) search(query string, limit int) []provider.ToolDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = toolSearchMaxResults
	}
	if limit > toolSearchMaxResults {
		limit = toolSearchMaxResults
	}
	tokens := strings.Fields(strings.ToLower(query))
	type ranked struct {
		name  string
		score int
	}
	matches := make([]ranked, 0, len(s.deferred))
	for name, d := range s.deferred {
		if s.activated[name] {
			continue
		}
		if score, ok := toolSearchMatchScore(tokens, name, d.Description); ok {
			matches = append(matches, ranked{name: name, score: score})
		}
	}
	// Highest score first; the name tiebreak keeps the order deterministic.
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].name < matches[j].name
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]provider.ToolDefinition, 0, len(matches))
	for _, m := range matches {
		out = append(out, s.deferred[m.name])
		s.activated[m.name] = true
	}
	return out
}

// toolSearchMatchScore ranks one deferred tool against the query tokens. A
// token found in the tool name counts 3, one found only in the description
// counts 1: every tool of a server carries that server's notes, so a vendor
// keyword hits all of them and says nothing about which one is wanted. The
// tool matches when a strict majority of the tokens hit somewhere. Blind test
// 2026-12-06 showed why: with all-tokens-required matching, "cloudflare d1
// database list" activated only the two tools whose text happened to contain
// "list" and hid mcp__cf__execute, the only tool able to run the query, and
// the retry "cf d1_list accounts" matched nothing. One stray keyword must not
// hide the right tool, while a query that mostly misses still returns nothing.
// An empty query (browse mode) matches everything at score 0, i.e. by name.
const toolSearchNameHitWeight = 3

func toolSearchMatchScore(tokens []string, name, description string) (score int, ok bool) {
	if len(tokens) == 0 {
		return 0, true
	}
	n, d := strings.ToLower(name), strings.ToLower(description)
	hits := 0
	for _, tok := range tokens {
		switch {
		case strings.Contains(n, tok):
			score += toolSearchNameHitWeight
			hits++
		case strings.Contains(d, tok):
			score++
			hits++
		}
	}
	return score, hits*2 > len(tokens)
}

// ToolSearchStatus reports whether deferred disclosure is active for the next
// request and what it hides. tool_search is a per-agent meta-tool dispatched by
// name (like memory), not a registry entry, so registry-driven listings such as
// /tools do not show it; UIs surface it through this accessor instead.
func (a *Agent) ToolSearchStatus() (enabled bool, deferred, activated int, servers string) {
	s := a.toolSearch
	if s == nil {
		return false, 0, 0, ""
	}
	s.mu.Lock()
	initialized := s.initialized
	s.mu.Unlock()
	// /tools can run before the first request assembles the tool list, and
	// the state only initializes there. Derive it from the registry on demand
	// so the listing is not silently blank at startup: init keeps activations
	// and runs again before every request. A state that was disabled by the
	// server-side handoff is already initialized and is left alone.
	if !initialized && a.tools != nil {
		s.init(a.tools.ToDefinitions())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return false, 0, 0, ""
	}
	return true, len(s.deferred), len(s.activated), s.serverSummary
}

func (s *toolSearchState) executeResult(args json.RawMessage) tool.Result {
	if s == nil || !s.enabled {
		return tool.Result{Content: "tool_search is not active.", IsError: true}
	}
	var params struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &params); err != nil {
			return tool.Result{Content: fmt.Sprintf("invalid tool_search arguments: %v", err), IsError: true}
		}
	}
	if strings.TrimSpace(params.Query) == "" && params.Limit <= 0 {
		return tool.Result{Content: "tool_search requires a non-empty \"query\" (keywords to match against tool names and descriptions). Use limit<=0 only with a browse intent: {\"query\":\"\",\"limit\":10}.", IsError: true}
	}
	// One notes carrier per server in the result text as well.
	matches := tool.DedupeServerNotes(s.search(params.Query, params.Limit))
	if len(matches) == 0 {
		s.mu.Lock()
		total := len(s.deferred) - len(s.activated)
		s.mu.Unlock()
		return tool.Result{Content: fmt.Sprintf("No deferred tools match %q. %d hidden tool(s) remain. Try broader keywords, or different server/tool name fragments (tools are named mcp__<server>__<tool>).", params.Query, total)}
	}
	type matchJSON struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	list := make([]matchJSON, 0, len(matches))
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		list = append(list, matchJSON{Name: m.Name, Description: m.Description, Parameters: m.Parameters})
		names = append(names, m.Name)
	}
	body, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return tool.Result{Content: fmt.Sprintf("tool_search failed to format results: %v", err), IsError: true}
	}
	debug.Log("agent", "tool_search %q activated %d schemas: %v", params.Query, len(matches), names)
	return tool.Result{Content: fmt.Sprintf(
		"Activated %d tool(s). Their full schemas are below and will be included in subsequent requests — call them directly by name:\n\n%s\n\nUse Tool Effectiveness responsibly: prefer the narrowest matching tool; search again if none of these fit.",
		len(matches), body,
	)}
}

// summarizeServers lists every deferred server with its tool count, e.g.
// "cf (7), pen (5)". Counts cover all deferred tools, activated included.
// summarizeServers builds the table of contents the model plans against. A bare
// alias ("cf (7)") gives the model nothing to act on when the conversation never
// names the service, so each entry also carries the server's tool names - the
// vocabulary to search for, or to call by full name with no search at all - and
// the first sentence of the server's usage notes. Fixed once at init, so it
// never rewrites the tools array.
func summarizeServers(deferred map[string]provider.ToolDefinition) string {
	type entry struct {
		names []string
		hint  string
	}
	entries := make(map[string]*entry)
	for name, d := range deferred {
		server := mcpServerName(name)
		e := entries[server]
		if e == nil {
			e = &entry{}
			entries[server] = e
		}
		e.names = append(e.names, strings.TrimPrefix(name, mcpToolPrefix+server+"__"))
		if e.hint == "" {
			if _, notes, ok := strings.Cut(d.Description, tool.ServerNotesMarker); ok {
				e.hint = firstSentence(notes)
			}
		}
	}
	servers := make([]string, 0, len(entries))
	for server := range entries {
		servers = append(servers, server)
	}
	sort.Strings(servers)
	parts := make([]string, len(servers))
	for i, server := range servers {
		e := entries[server]
		// Map iteration order must not leak into the definition.
		sort.Strings(e.names)
		shown := e.names
		more := ""
		if len(shown) > toolSearchSummaryMaxTools {
			more = fmt.Sprintf(" +%d more", len(shown)-toolSearchSummaryMaxTools)
			shown = shown[:toolSearchSummaryMaxTools]
		}
		s := fmt.Sprintf("%s (%d): %s%s", server, len(e.names), strings.Join(shown, ", "), more)
		if e.hint != "" {
			s += " - " + e.hint
		}
		parts[i] = s
	}
	return strings.Join(parts, "; ")
}

// firstSentence reduces a server's usage notes to their opening sentence so the
// summary stays short. The closing period is dropped: entries are separated by
// "; " and the consumers terminate the list.
func firstSentence(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	r := []rune(s)
	if len(r) > toolSearchSummaryHintRunes {
		return string(r[:toolSearchSummaryHintRunes]) + "..."
	}
	return s
}

// mcpServerName returns the server segment of an MCP tool name.
func mcpServerName(toolName string) string {
	rest := toolName[len(mcpToolPrefix):]
	if i := strings.Index(rest, "__"); i >= 0 {
		return rest[:i]
	}
	return rest
}

// activeToolDefinitions returns the tool definitions sent with a request: the
// tool-search active set with MCP server usage notes collapsed to one carrier
// per server (tool.DedupeServerNotes). The token estimator is fed the same
// slice, since it counts description bytes.
func (a *Agent) activeToolDefinitions(all []provider.ToolDefinition) []provider.ToolDefinition {
	return tool.DedupeServerNotes(a.toolSearch.activeDefs(all))
}

func toolSearchDefinition(servers string) provider.ToolDefinition {
	params := `{
  "type": "object",
  "properties": {
    "query": {
      "type": "string",
      "description": "Space-separated keywords matched against MCP tool names and descriptions (a strict majority of the keywords must match; name hits rank first). E.g. 'github pull request' or 'railway deploy'."
    },
    "limit": {
      "type": "integer",
      "description": "Maximum number of tools to activate per search (1-10, default 10)."
    }
  },
  "required": ["query"]
}`
	desc := "Search and activate deferred MCP tool schemas. MCP tools are hidden when the registry is large; keyword search returns full schemas, then call the tool directly by name (e.g. mcp__github__create_issue) with no re-search. Calling an MCP tool you already know by name also works: it is activated automatically. The server list below names every deferred server's tools: when the task touches one of them, pick the tool from that list and call mcp__<server>__<tool> directly, or search by those keywords when you need the full schema first. When a deferred server covers the task, use it before working around it by hand."
	if servers != "" {
		desc += "\nDeferred MCP servers: " + servers + "."
	}
	return provider.ToolDefinition{
		Name:        ToolSearchToolName,
		Description: desc,
		Parameters:  json.RawMessage(params),
	}
}

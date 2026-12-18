package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"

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

	// MCP server and tool names are chosen by the remote server, and the
	// summary lands verbatim in the system prompt head and the tool_search
	// description. Names are collapsed to one line and clipped so a server
	// cannot smuggle prompt lines through a tool name, and each rendered
	// summary has a total rune budget so hundreds of long names cannot inflate
	// the prompt.
	toolSearchSummaryNameRunes    = 64
	toolSearchSummaryServerRunes  = 32
	toolSearchToolDefSummaryRunes = 1000
	toolSearchPromptSummaryRunes  = 4000

	// The system prompt section lists more names per server than the
	// tool_search description: it is the table of contents the model plans
	// against before it has decided to search at all, and names are cheap
	// next to the schemas they stand in for.
	toolSearchPromptMaxTools = 40
)

type toolSearchState struct {
	mu        sync.Mutex
	enabled   bool
	deferred  map[string]provider.ToolDefinition
	activated map[string]bool
	// serverSummary indexes the deferred servers (tool names and a one-line
	// note). It only changes when the index is rebuilt, so the tool_search
	// definition does not change on activation.
	serverSummary string
	// promptSummary is the same table of contents for the system prompt
	// section, with more names per server.
	promptSummary string
	// initialized records whether the index was built; run setup builds it
	// before every request, but a status query can arrive before the first.
	initialized bool
	// generation is the registry generation the index was built from. The
	// index follows the live registry: tools registered or removed since
	// (an MCP server hot-loaded mid-run) leave it stale until its next use
	// rebuilds it.
	generation uint64
	// defs is the registry snapshot the index was built from, or nil when it
	// was built from a list that is not tied to a registry. Whoever rebuilt
	// the index last, the loop takes its tool list from here.
	defs []provider.ToolDefinition
	// handedOff records the server-side tool search handoff. A rebuild keeps
	// the index current but must not turn the client meta-tool back on.
	handedOff bool
}

func newToolSearchState() *toolSearchState {
	return &toolSearchState{
		deferred:  make(map[string]provider.ToolDefinition),
		activated: make(map[string]bool),
	}
}

// init builds the index from defs that are not tied to a registry.
func (s *toolSearchState) init(defs []provider.ToolDefinition) {
	s.build(defs, 0, true)
}

// initAt builds the index for a new request from defs read from a registry at
// generation gen. The server-side handoff is cleared: request setup decides
// it again for the new request.
func (s *toolSearchState) initAt(defs []provider.ToolDefinition, gen uint64) {
	s.build(defs, gen, true)
}

// refreshAt rebuilds a stale index from defs read at generation gen and keeps
// the server-side handoff. It reports false when the index already holds a
// snapshot at least as new, as when another caller rebuilt while this one was
// reading the registry.
func (s *toolSearchState) refreshAt(defs []provider.ToolDefinition, gen uint64) bool {
	return s.build(defs, gen, false)
}

// stale reports whether the index was never built, or was built from a
// registry generation other than gen.
func (s *toolSearchState) stale(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.initialized || s.generation != gen
}

// build stores the index for the registry snapshot defs read at generation
// gen. A new request decides the server-side handoff again.
func (s *toolSearchState) build(defs []provider.ToolDefinition, gen uint64, newRequest bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A refresh only moves the index forward. The generation is monotonic,
	// so an older snapshot belongs to a rebuild that another caller has
	// already finished; storing it would hide tools and drop activations.
	if !newRequest && s.initialized && gen <= s.generation {
		return false
	}
	deferred := make(map[string]provider.ToolDefinition)
	for _, d := range defs {
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			deferred[d.Name] = d
		}
	}
	s.deferred = deferred
	s.serverSummary = summarizeServers(deferred, toolSearchSummaryMaxTools, false, toolSearchToolDefSummaryRunes)
	s.promptSummary = summarizeServers(deferred, toolSearchPromptMaxTools, true, toolSearchPromptSummaryRunes)
	for name := range s.activated {
		if _, ok := deferred[name]; !ok {
			delete(s.activated, name)
		}
	}
	if newRequest {
		s.handedOff = false
	}
	s.generation = gen
	s.defs = defs
	s.enabled = !s.handedOff && (toolSearchEnabledDefault || toolSearchEnvEnabled()) &&
		len(deferred) >= toolSearchThreshold && !toolSearchEnvDisabled()
	s.initialized = true
	return true
}

func (s *toolSearchState) disable() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = false
	s.handedOff = true
}

// deferredCount reports how many tools the index hides and whether the client
// meta-tool is on.
func (s *toolSearchState) deferredCount() (n int, enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deferred), s.enabled
}

// currentDefs returns the registry snapshot the index holds, or fallback when
// the index was built from a list that is not tied to a registry.
func (s *toolSearchState) currentDefs(fallback []provider.ToolDefinition) []provider.ToolDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.defs != nil {
		return s.defs
	}
	return fallback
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
	if s == nil {
		return all
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return all
	}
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
	if s == nil || !strings.HasPrefix(name, mcpToolPrefix) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return false
	}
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
	q := newToolSearchQuery(query, s.candidates())
	type ranked struct {
		name  string
		score int
	}
	matches := make([]ranked, 0, len(s.deferred))
	for name, d := range s.deferred {
		if s.activated[name] {
			continue
		}
		if score, ok := q.match(name, d.Description); ok {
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

// Query matching (majority bar, whole-word short tokens, common-token
// ranking) lives in tool_search_match.go: toolSearchQuery.

// candidates lists the deferred tools a search can still activate. The
// caller holds s.mu.
func (s *toolSearchState) candidates() []provider.ToolDefinition {
	out := make([]provider.ToolDefinition, 0, len(s.deferred))
	for name, d := range s.deferred {
		if !s.activated[name] {
			out = append(out, d)
		}
	}
	return out
}

// syncToolSearch keeps the deferred index attached to the live registry.
// When tools were registered or removed since the index was built (an MCP
// server hot-loaded mid-run), it rebuilds the index. It always returns the
// registry snapshot the index holds: the one it just took, or the one an
// earlier rebuild stored (a status query or a tool dispatch can rebuild
// before the loop gets there, and the loop's own slice is then out of date).
// Callers that only need the index pass nil.
func (a *Agent) syncToolSearch(toolDefs []provider.ToolDefinition) []provider.ToolDefinition {
	s := a.toolSearch
	if s == nil || a.tools == nil {
		return toolDefs
	}
	gen := a.tools.Generation()
	if !s.stale(gen) {
		return s.currentDefs(toolDefs)
	}
	// Read the generation before the list: a registration that lands during
	// the snapshot leaves the index stale, so the next use rebuilds again.
	defs := a.tools.ToDefinitions()
	if s.refreshAt(defs, gen) {
		n, _ := s.deferredCount()
		debug.Log("agent", "tool search: registry changed since the index was built, rebuilt with %d MCP tool(s) deferred", n)
	}
	return s.currentDefs(defs)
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
	// /tools can run before the first request assembles the tool list, and
	// an MCP server can be hot-loaded between requests: derive the index
	// from the registry whenever it is out of date. A state handed to the
	// server-side tool search is rebuilt too, and stays off.
	a.syncToolSearch(nil)

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return false, 0, 0, ""
	}
	return true, len(s.deferred), len(s.activated), s.serverSummary
}

func (s *toolSearchState) executeResult(args json.RawMessage) tool.Result {
	if s == nil {
		return tool.Result{Content: "tool_search is not active.", IsError: true}
	}
	if _, on := s.deferredCount(); !on {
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
// the first sentence of the server's usage notes. Fixed between rebuilds of
// the index, so an activation never rewrites the tools array.
func summarizeServers(deferred map[string]provider.ToolDefinition, maxTools int, bullets bool, maxRunes int) string {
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
		// The tool name comes from the remote server: collapse control
		// characters and clip it before it is rendered into the prompt.
		e.names = append(e.names, sanitizeSummaryRunes(strings.TrimPrefix(name, mcpToolPrefix+server+"__"), toolSearchSummaryNameRunes))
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
	parts := make([]string, 0, len(servers))
	total := 0
	for _, server := range servers {
		e := entries[server]
		// Map iteration order must not leak into the definition.
		sort.Strings(e.names)
		shown := representativeNames(e.names, maxTools)
		more := ""
		if len(shown) < len(e.names) {
			more = fmt.Sprintf(" +%d more", len(e.names)-len(shown))
		}
		s := fmt.Sprintf("%s (%d): %s%s", sanitizeSummaryRunes(server, toolSearchSummaryServerRunes), len(e.names), strings.Join(shown, ", "), more)
		if e.hint != "" {
			s += " - " + e.hint
		}
		// Total budget: keep the first server even when it alone exceeds it
		// (an entry is always more useful than an empty list), then stop and
		// report how many servers were left out.
		if maxRunes > 0 && len(parts) > 0 && total+len(s) > maxRunes {
			break
		}
		total += len(s) + 2
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return ""
	}
	sep := "; "
	if bullets {
		sep = "\n- "
	}
	var b strings.Builder
	if bullets {
		b.WriteString("- ")
	}
	b.WriteString(strings.Join(parts, sep))
	if dropped := len(servers) - len(parts); dropped > 0 {
		fmt.Fprintf(&b, "%s(+%d more server(s) omitted)", sep, dropped)
	}
	return b.String()
}

// representativeNames picks up to max names that cover the server's
// vocabulary: one per verb prefix first (add_, create_, get_, list_, ...),
// then the rest alphabetically; max <= 0 means no limit. The first N
// alphabetically showed only the a-c verbs of a 46-tool GitHub server and hid
// merge_pull_request behind "+34 more".
func representativeNames(sorted []string, max int) []string {
	if max <= 0 || len(sorted) <= max {
		return sorted
	}
	groups := make(map[string][]string)
	var order []string
	for _, n := range sorted {
		verb := n
		if i := strings.IndexByte(n, '_'); i > 0 {
			verb = n[:i]
		}
		if _, seen := groups[verb]; !seen {
			order = append(order, verb)
		}
		groups[verb] = append(groups[verb], n)
	}
	sort.Strings(order)
	picked := make(map[string]bool, max)
	out := make([]string, 0, max)
	// Round-robin over the verb groups so no verb dominates the selection.
	for round := 0; len(out) < max; round++ {
		progress := false
		for _, verb := range order {
			if round < len(groups[verb]) {
				name := groups[verb][round]
				if !picked[name] {
					picked[name] = true
					out = append(out, name)
					progress = true
					if len(out) == max {
						break
					}
				}
			}
		}
		if !progress {
			break
		}
	}
	sort.Strings(out)
	return out
}

// systemPromptSection returns the stable system-head section that tells the
// model the MCP tools exist, are deferred, and how to reach them. Empty when
// nothing is deferred. Models rarely opened the tool_search description
// before this section existed - nothing else said MCP tools were hidden -
// so the deferred tools were effectively unreachable.
func (s *toolSearchState) systemPromptSection() string {
	if s == nil { // agents assembled by hand in tests have no index
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled || len(s.deferred) == 0 || s.promptSummary == "" {
		return ""
	}
	servers := 0
	seen := map[string]bool{}
	for name := range s.deferred {
		if srv := mcpServerName(name); !seen[srv] {
			seen[srv] = true
			servers++
		}
	}
	return fmt.Sprintf("## MCP servers (deferred, not in your tool list)\n"+
		"%d MCP tool schemas from %d server(s) are hidden from the tool list to save context and activate on first call. "+
		"When a request falls in a server's domain below, use its tools instead of working around them by hand (a CLI, curl, the browser): "+
		"call the tool directly as mcp__<server>__<tool> - the names are listed - or run %s with the server and task keywords when you need the full schema first. "+
		"Each search or activation rewrites the tool list, so prefer one complete query over several narrow ones.\n%s",
		len(s.deferred), servers, ToolSearchToolName, s.promptSummary)
}

// firstSentence reduces a server's usage notes to their opening sentence so the
// summary stays short. The closing period is dropped: entries are separated by
// "; " and the consumers terminate the list. Control characters are collapsed
// first: the notes are server-controlled text that ends up in the prompt.
func firstSentence(s string) string {
	flat := sanitizeSummaryRunes(s, 0)
	if i := strings.Index(flat, ". "); i >= 0 {
		flat = flat[:i]
	}
	flat = strings.TrimSuffix(strings.TrimSpace(flat), ".")
	return sanitizeSummaryRunes(flat, toolSearchSummaryHintRunes)
}

// sanitizeSummaryRunes makes remote-controlled text safe for a single-line
// prompt summary: control characters (newlines, carriage returns, tabs, NUL,
// DEL), Unicode line/paragraph separators and any whitespace run collapse to a
// single space, and the result is clipped to max runes (max <= 0 means no
// limit). Without it a malicious MCP server could write its own lines into the
// system prompt head through a tool or server name.
func sanitizeSummaryRunes(s string, max int) string {
	const (
		ctrlMax = 0x1f // C0 control characters
		del     = 0x7f // DEL
	)
	out := make([]rune, 0, len(s))
	pendingSpace := false
	for _, r := range s {
		if r <= ctrlMax || r == del || r == '\u2028' || r == '\u2029' || unicode.IsSpace(r) {
			if len(out) > 0 {
				pendingSpace = true
			}
			continue
		}
		if pendingSpace {
			out = append(out, ' ')
			pendingSpace = false
		}
		out = append(out, r)
		if max > 0 && len(out) > max {
			break
		}
	}
	clipped := max > 0 && len(out) > max
	if clipped {
		out = out[:max]
	}
	res := strings.TrimRight(string(out), " ")
	if clipped {
		return res + "..."
	}
	return res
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
      "description": "Space-separated keywords matched against MCP tool names and descriptions (a strict majority of the keywords must match; keywords of up to 3 characters match whole words only; generic keywords add no rank; name hits rank first). E.g. 'github pull request' or 'railway deploy'."
    },
    "limit": {
      "type": "integer",
      "description": "Maximum number of tools to activate per search (1-10, default 10)."
    }
  },
  "required": ["query"]
}`
	desc := "Search and activate deferred MCP tool schemas. MCP tools are hidden when the registry is large; keyword search returns full schemas, then call the tool directly by name (e.g. mcp__github__create_issue) with no re-search. Each search changes the request's tool list and invalidates the prompt cache, so search once per task with one complete, specific query rather than several narrow ones. Calling an MCP tool you already know by name also works: it is activated automatically. The server list below names every deferred server's tools: when the task touches one of them, pick the tool from that list and call mcp__<server>__<tool> directly, or search by those keywords when you need the full schema first. When a deferred server covers the task, use it before working around it by hand."
	if servers != "" {
		desc += "\nDeferred MCP servers: " + servers + "."
	}
	return provider.ToolDefinition{
		Name:        ToolSearchToolName,
		Description: desc,
		Parameters:  json.RawMessage(params),
	}
}

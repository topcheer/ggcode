package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

type fakeMCPTool struct {
	name string
	desc string
}

func (f *fakeMCPTool) Name() string { return f.name }
func (f *fakeMCPTool) Description() string {
	if f.desc != "" {
		return f.desc
	}
	return "fake MCP tool for integration tests"
}
func (f *fakeMCPTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (f *fakeMCPTool) Execute(_ context.Context, _ json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "ok"}, nil
}

func newToolSearchTestAgent(t *testing.T, nMCP int) (*Agent, *tool.Registry) {
	t.Helper()
	reg := tool.NewRegistry()
	for i := 0; i < nMCP; i++ {
		if err := reg.Register(&fakeMCPTool{name: fmt.Sprintf("mcp__srv__tool_%02d", i)}); err != nil {
			t.Fatalf("register fake tool: %v", err)
		}
	}
	a := NewAgent(&mockProvider{}, reg, "sys", 1)
	if a == nil {
		t.Fatal("NewAgent returned nil")
	}
	a.toolSearch.initAt(reg.ToDefinitions(), reg.Generation())
	return a, reg
}

func TestAgentExecuteToolDispatchesToolSearch(t *testing.T) {

	t.Setenv("GGCODE_TOOL_SEARCH", "on")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)
	if !a.toolSearch.enabled {
		t.Fatal("expected tool search enabled with threshold MCP tools")
	}
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-1", Name: ToolSearchToolName, Arguments: json.RawMessage(`{"query":"tool"}`),
	})
	if res.IsError {
		t.Fatalf("meta-tool dispatch failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "mcp__srv__tool_") {
		t.Fatalf("expected schemas in result, got: %s", res.Content)
	}
	got := a.toolSearch.activeDefs(reg.ToDefinitions())
	nActivated := 0
	for _, d := range got {
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			nActivated++
		}
	}
	if nActivated == 0 {
		t.Fatal("search via agent dispatch activated no schemas")
	}
}

func TestAgentExecuteToolAutoActivatesDeferredMCP(t *testing.T) {
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold+2)
	target := "mcp__srv__tool_07"
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-2", Name: target, Arguments: json.RawMessage(`{}`),
	})
	if res.IsError || res.Content != "ok" {
		t.Fatalf("deferred tool execution failed: %+v", res)
	}
	found := false
	for _, d := range a.toolSearch.activeDefs(reg.ToDefinitions()) {
		if d.Name == target {
			found = true
		}
	}
	if !found {
		t.Fatalf("schema for %s was not auto-activated after by-name call", target)
	}
}

func TestAgentBelowThresholdSendsFullList(t *testing.T) {
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold-1)
	if a.toolSearch.enabled {
		t.Fatal("tool search must stay disabled below threshold")
	}
	defs := a.toolSearch.activeDefs(reg.ToDefinitions())
	if len(defs) != toolSearchThreshold-1 {
		t.Fatalf("expected %d defs, got %d", toolSearchThreshold-1, len(defs))
	}
	for _, d := range defs {
		if d.Name == ToolSearchToolName {
			t.Fatal("meta-tool must be absent when disabled")
		}
	}
}

func toolSearchTestDefs(nMCP int, nCore int) []provider.ToolDefinition {
	defs := make([]provider.ToolDefinition, 0, nMCP+nCore)
	for i := 0; i < nCore; i++ {
		defs = append(defs, provider.ToolDefinition{
			Name:        "core_" + strings.Repeat("x", i+1),
			Description: "built-in core tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		})
	}
	servers := []string{"github", "railway", "slack"}
	for i := 0; i < nMCP; i++ {
		defs = append(defs, provider.ToolDefinition{
			Name:        "mcp__" + servers[i%len(servers)] + "__tool" + strings.Repeat("y", i+1),
			Description: "MCP tool for pull requests and deploys",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
		})
	}
	return defs
}

func TestToolSearchBelowThresholdKeepsFullList(t *testing.T) {
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold-1, 3)
	s.init(defs)
	if s.enabled {
		t.Fatalf("expected disabled below threshold (%d MCP tools)", toolSearchThreshold-1)
	}
	got := s.activeDefs(defs)
	if len(got) != len(defs) {
		t.Fatalf("expected unchanged list, got %d of %d", len(got), len(defs))
	}
}

func TestToolSearchDefersAndActivates(t *testing.T) {

	t.Setenv("GGCODE_TOOL_SEARCH", "on")
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold+5, 3)
	s.init(defs)
	if !s.enabled {
		t.Fatal("expected enabled at/above threshold")
	}
	got := s.activeDefs(defs)

	if want := toolSearchThreshold + 5 - (toolSearchThreshold + 5) + 3 + 1; len(got) != want {
		t.Fatalf("expected %d defs (3 core + meta), got %d", want, len(got))
	}
	found := false
	for _, d := range got {
		if d.Name == ToolSearchToolName {
			found = true
		}
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			t.Fatalf("deferred MCP tool %s leaked into active list", d.Name)
		}
	}
	if !found {
		t.Fatal("tool_search meta-tool missing from active list")
	}

	res := s.executeResult(json.RawMessage(`{"query":"github pull"}`))
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if !strings.Contains(res.Content, "mcp__github__") {
		t.Fatalf("expected github tools in result, got: %s", res.Content)
	}

	got2 := s.activeDefs(defs)
	nActivated := 0
	for _, d := range got2 {
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			nActivated++
		}
	}
	if nActivated == 0 {
		t.Fatal("search did not activate any schema")
	}

	res2 := s.executeResult(json.RawMessage(`{"query":"github pull"}`))
	if res2.IsError {
		t.Fatalf("unexpected error result: %s", res2.Content)
	}
	if !strings.Contains(res2.Content, "No deferred tools match") {
		t.Fatalf("expected no-match on re-search of activated tools, got: %s", res2.Content)
	}
}

func TestToolSearchAutoActivateByName(t *testing.T) {

	t.Setenv("GGCODE_TOOL_SEARCH", "on")
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold, 0)
	s.init(defs)
	real := ""
	for _, d := range defs {
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			real = d.Name
			break
		}
	}
	if real == "" {
		t.Fatal("no MCP fixtures")
	}
	if !s.maybeAutoActivate(real) {
		t.Fatalf("expected activation for %s", real)
	}
	if s.maybeAutoActivate(real) {
		t.Fatal("second activation should be a no-op")
	}
	if s.maybeAutoActivate("mcp__missing__nope") {
		t.Fatal("unknown tool must not activate")
	}
	if s.maybeAutoActivate("core_x") {
		t.Fatal("non-MCP tool must not activate")
	}
}

func TestToolSearchEnvDisabled(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "off")
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold+10, 1)
	s.init(defs)
	if s.enabled {
		t.Fatal("GGCODE_TOOL_SEARCH=off must disable the feature")
	}
}

func TestToolSearchDeterministicOrder(t *testing.T) {
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold+8, 2)
	s.init(defs)
	s.executeResult(json.RawMessage(`{"query":"","limit":5}`))
	a := s.activeDefs(defs)
	b := s.activeDefs(defs)
	if len(a) != len(b) {
		t.Fatalf("unstable list length: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			t.Fatalf("unstable order at %d: %s vs %s", i, a[i].Name, b[i].Name)
		}
	}
}

func TestToolSearchConcurrentActivation(t *testing.T) {
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold+12, 1)
	s.init(defs)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.search("tool", 3)
			s.activeDefs(defs)
			s.maybeAutoActivate("mcp__github__tooly")
		}()
	}
	wg.Wait()
	if got := s.activeDefs(defs); len(got) < 1+1 {
		t.Fatalf("unexpectedly small active list: %d", len(got))
	}
}

func TestToolSearchRequiresQuery(t *testing.T) {
	s := newToolSearchState()
	s.init(toolSearchTestDefs(toolSearchThreshold, 0))
	res := s.executeResult(json.RawMessage(`{}`))
	if !res.IsError {
		t.Fatal("empty arguments must produce an error result")
	}
}

func TestServerToolSearchHandoff(t *testing.T) {

	t.Setenv("GGCODE_TOOL_SEARCH", "on")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)
	if !a.toolSearch.enabled {
		t.Fatal("expected client tool search enabled at threshold")
	}
	a.toolSearch.disable()
	a.serverToolSearch = true
	if a.toolSearch.enabled {
		t.Fatal("disable() must turn off the client meta-tool")
	}
	got := a.toolSearch.activeDefs(reg.ToDefinitions())
	if len(got) != toolSearchThreshold {
		t.Fatalf("disabled client search must return all defs, got %d/%d", len(got), toolSearchThreshold)
	}
	markServerDeferred(got)
	nDeferred := 0
	for _, d := range got {
		if strings.HasPrefix(d.Name, mcpToolPrefix) {
			if !d.DeferLoading {
				t.Fatalf("MCP tool %q must be deferred", d.Name)
			}
			nDeferred++
		} else if d.DeferLoading {
			t.Fatalf("built-in tool %q must never be deferred", d.Name)
		}
	}
	if nDeferred != toolSearchThreshold {
		t.Fatalf("expected %d deferred MCP schemas, got %d", toolSearchThreshold, nDeferred)
	}
}

// Default-on ruling 2026-12-06 (reverses the 2026-09-21 opt-in): a registry at or
// above the threshold defers MCP schemas with no env set. Below the threshold
// and GGCODE_TOOL_SEARCH=off keep the full list (tests above).
func TestToolSearchDefaultOn(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold+5)
	if !a.toolSearch.enabled {
		t.Fatal("deferred disclosure must be on by default at/above the threshold")
	}
	all := reg.ToDefinitions()
	got := a.toolSearch.activeDefs(all)
	if len(got) != 1 {
		t.Fatalf("default path must defer MCP schemas: got %d defs, want just %s", len(got), ToolSearchToolName)
	}
	if got[0].Name != ToolSearchToolName {
		t.Fatalf("expected only %s, got %s", ToolSearchToolName, got[0].Name)
	}
	// The definition advertises what is hidden so the model can search on
	// purpose instead of guessing, and stays stable across activations. The
	// server entry indexes the tool names, capped past the summary limit.
	if !strings.Contains(got[0].Description, "Deferred MCP servers: srv (25): tool_00, tool_01, tool_02") {
		t.Fatalf("tool_search definition must index the deferred server's tools: %q", got[0].Description)
	}
	if !strings.Contains(got[0].Description, " +13 more.") {
		t.Fatalf("tool names past the per-server cap must fold into '+N more': %q", got[0].Description)
	}
	if strings.Contains(got[0].Description, "opt-in") {
		t.Fatalf("stale opt-in wording in default-on description: %q", got[0].Description)
	}
	a.toolSearch.maybeAutoActivate("mcp__srv__tool_03")
	got2 := a.toolSearch.activeDefs(all)
	if got2[0].Description != got[0].Description {
		t.Fatal("tool_search definition must not change on activation (it would rewrite the tools array)")
	}
	if len(got2) != 2 || got2[1].Name != "mcp__srv__tool_03" {
		t.Fatalf("activated tool missing from active list: %+v", got2)
	}
}

// Request assembly collapses the per-tool copy of a server's usage notes to
// one carrier, both on the full list and on a tool-search activated subset.
func TestActiveToolDefinitionsDedupeServerNotes(t *testing.T) {
	const notes = tool.ServerNotesMarker + "Always call list first."
	reg := tool.NewRegistry()
	for i := 0; i < 3; i++ {
		if err := reg.Register(&fakeMCPTool{name: fmt.Sprintf("mcp__srv__tool_%02d", i), desc: "op " + notes}); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	t.Setenv("GGCODE_TOOL_SEARCH", "") // below threshold: full list is sent
	a := NewAgent(&mockProvider{}, reg, "sys", 1)
	all := reg.ToDefinitions()
	full := a.activeToolDefinitions(all)
	if got := strings.Count(strings.Join([]string{full[0].Description, full[1].Description, full[2].Description}, "\n"), notes); got != 1 {
		t.Fatalf("full list must carry the notes once, got %d", got)
	}
	fullBytes := estimateToolDefinitionOverhead(full)
	if fullBytes >= estimateToolDefinitionOverhead(all) {
		t.Fatal("estimator must see the deduplicated definitions (smaller overhead)")
	}

	// With tool search on, a search result and its activated subset carry the
	// notes once per server as well.
	big := tool.NewRegistry()
	for i := 0; i < toolSearchThreshold+2; i++ {
		if err := big.Register(&fakeMCPTool{name: fmt.Sprintf("mcp__srv__tool_%02d", i), desc: "op " + notes}); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	t.Setenv("GGCODE_TOOL_SEARCH", "on")
	b := NewAgent(&mockProvider{}, big, "sys", 1)
	bigAll := big.ToDefinitions()
	b.toolSearch.init(bigAll)
	if !b.toolSearch.enabled {
		t.Fatal("expected tool search enabled")
	}
	res := b.toolSearch.executeResult(json.RawMessage(`{"query":"op","limit":3}`))
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if got := strings.Count(res.Content, "Always call list first."); got != 1 {
		t.Fatalf("search result must carry the notes once per server, got %d: %s", got, res.Content)
	}
	active := b.activeToolDefinitions(bigAll)
	mcp := active[1:] // [0] is tool_search
	if len(mcp) != 3 {
		t.Fatalf("expected 3 activated tools, got %d", len(mcp))
	}
	if got := strings.Count(strings.Join([]string{mcp[0].Description, mcp[1].Description, mcp[2].Description}, "\n"), notes); got != 1 {
		t.Fatalf("activated subset must carry the notes once, got %d", got)
	}

	// A lone activated tool is its server's carrier and keeps the notes.
	loneA := NewAgent(&mockProvider{}, big, "sys", 1)
	loneA.toolSearch.init(bigAll)
	loneA.toolSearch.activated["mcp__srv__tool_01"] = true
	lone := loneA.activeToolDefinitions(bigAll)
	if len(lone) != 2 || lone[1].Name != "mcp__srv__tool_01" || !strings.HasSuffix(lone[1].Description, notes) {
		t.Fatalf("a lone activated tool must keep its notes: %+v", lone)
	}
}

func TestToolSearchSummaryListsAllDeferredServers(t *testing.T) {
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold, 0) // github / railway / slack rotation
	s.init(defs)
	for _, want := range []string{"github (", "railway (", "slack ("} {
		if !strings.Contains(s.serverSummary, want) {
			t.Fatalf("summary %q missing %q", s.serverSummary, want)
		}
	}
	if strings.Count(s.serverSummary, "(") != 3 {
		t.Fatalf("one entry per server, got %q", s.serverSummary)
	}
}

// The server summary is the model's table of contents: tool names give it the
// vocabulary to search for, or to call by name, when the conversation never
// names the service; the opening sentence of the server's notes says what the
// alias stands for. A bare alias ("cf (7)") told it nothing.
func TestToolSearchSummaryIndexesToolNamesAndNote(t *testing.T) {
	const notes = tool.ServerNotesMarker + "The user's deployed Cloudflare resources (Workers, D1, R2, KV, DNS). For what is deployed, look here."
	def := func(name, desc string) provider.ToolDefinition {
		return provider.ToolDefinition{Name: name, Description: desc, Parameters: json.RawMessage(`{"type":"object"}`)}
	}
	defs := toolSearchTestDefs(toolSearchThreshold, 0) // github / railway / slack, no notes
	defs = append(defs,
		def("mcp__cf__execute", "Run JavaScript."+notes),
		def("mcp__cf__docs", "Search the documentation."+notes),
		def("mcp__cf__d1_studio", "Run one read-only statement."+notes),
	)
	s := newToolSearchState()
	s.init(defs)
	want := "cf (3): d1_studio, docs, execute - The user's deployed Cloudflare resources (Workers, D1, R2, KV, DNS)"
	if !strings.Contains(s.serverSummary, want) {
		t.Fatalf("summary missing the indexed entry %q:\n%s", want, s.serverSummary)
	}
	// A server without notes has no trailing note.
	if !strings.Contains(s.serverSummary, "github (7): ") {
		t.Fatalf("summary missing the github entry: %q", s.serverSummary)
	}
	for _, part := range strings.Split(s.serverSummary, "; ") {
		if strings.HasPrefix(part, "github (") && strings.Contains(part, " - ") {
			t.Fatalf("a server without usage notes must not carry a note: %q", part)
		}
	}

	// The index reaches the model through the definition.
	if !strings.Contains(toolSearchDefinition(s.serverSummary).Description, want) {
		t.Fatal("tool_search definition must carry the server index")
	}

	// Deterministic regardless of map iteration order.
	s2 := newToolSearchState()
	s2.init(defs)
	if s2.serverSummary != s.serverSummary {
		t.Fatalf("summary depends on map order:\n%s\n%s", s.serverSummary, s2.serverSummary)
	}

	// Long notes are cut to one bounded sentence.
	if got := firstSentence(strings.Repeat("w", 400) + ". Second sentence."); got != strings.Repeat("w", 120)+"..." {
		t.Fatalf("firstSentence = %q", got)
	}
	if got := firstSentence("First thought. Second thought."); got != "First thought" {
		t.Fatalf("firstSentence = %q", got)
	}
}

// Ranked matching tolerates one stray keyword. Blind test 2026-12-06: the
// query "cloudflare d1 database list" must surface mcp__cf__execute even
// though its text never says "list" - it was the only tool able to run the
// query, and all-tokens-required matching hid it. A tool that hits only half
// of the keywords (docs: 2 of 4) stays below the majority bar.
func TestToolSearchRankedMatchToleratesStrayKeyword(t *testing.T) {
	s := newToolSearchState()
	def := func(name, desc string) provider.ToolDefinition {
		return provider.ToolDefinition{Name: name, Description: desc, Parameters: json.RawMessage(`{"type":"object"}`)}
	}
	defs := append(toolSearchTestDefs(toolSearchThreshold, 0),
		def("mcp__cf__execute", "Run JavaScript against the Cloudflare API. Paths mention accounts and the d1 database."),
		def("mcp__cf__docs", "Search the Cloudflare documentation. Covers d1 and workers."),
		def("mcp__cf__d1_studio", "Run one read-only SQLite statement against a Cloudflare D1 database and list its tables."),
	)
	s.init(defs)

	got := s.search("cloudflare d1 database list", 0)
	want := []string{"mcp__cf__d1_studio", "mcp__cf__execute"}
	if len(got) != len(want) {
		t.Fatalf("got %d results, want %v", len(got), want)
	}
	for i := range want {
		if got[i].Name != want[i] {
			t.Fatalf("result %d = %s, want %s", i, got[i].Name, want[i])
		}
	}

	// The retry from the same blind test: a vendor alias plus a term only one
	// tool's description knows must find that tool instead of nothing.
	s2 := newToolSearchState()
	s2.init(defs)
	got2 := s2.search("cf d1_list accounts", 0)
	if len(got2) != 1 || got2[0].Name != "mcp__cf__execute" {
		t.Fatalf("alias query: want only mcp__cf__execute, got %v", defNames(got2))
	}
}

// A name hit outranks a description hit, and a description-only hit on half
// of the keywords is not a match: every tool of a server carries the notes, so
// a lone keyword must not drag in the whole server.
func TestToolSearchRankingPrefersNameHits(t *testing.T) {
	s := newToolSearchState()
	defs := toolSearchTestDefs(toolSearchThreshold, 0)
	s.init(defs)
	want := 0
	for _, d := range defs {
		if strings.HasPrefix(d.Name, "mcp__github__") {
			want++
		}
	}
	got := s.search("github pull", 0)
	if len(got) != want {
		t.Fatalf("got %d results, want the %d github tools only: %v", len(got), want, defNames(got))
	}
	for _, d := range got {
		if !strings.HasPrefix(d.Name, "mcp__github__") {
			t.Fatalf("description-only match leaked in: %s", d.Name)
		}
	}

	// A query that mostly misses returns nothing rather than noise.
	s2 := newToolSearchState()
	s2.init(defs)
	if hits := s2.search("deploy zebra", 0); len(hits) != 0 {
		t.Fatalf("1 of 2 keywords must not match, got %v", defNames(hits))
	}
}

// tool_search is a per-agent meta-tool, not a registry entry: its definition
// depends on per-run state, so activeDefs exposes it and executeToolInner
// dispatches it by name. Pin that contract - deferred disclosure is on by
// default, and "not registered" must never turn into "not callable".
func TestToolSearchIsCallableWithoutRegistryMembership(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	a, reg := newToolSearchTestAgent(t, toolSearchThreshold)
	if _, ok := reg.Get(ToolSearchToolName); ok {
		t.Fatal("tool_search must not be a registry entry")
	}
	exposed := 0
	for _, d := range a.toolSearch.activeDefs(reg.ToDefinitions()) {
		if d.Name == ToolSearchToolName {
			exposed++
		}
	}
	if exposed != 1 {
		t.Fatalf("tool_search definition exposed %d times, want exactly 1", exposed)
	}

	enabled, deferred, activated, servers := a.ToolSearchStatus()
	if !enabled || deferred != toolSearchThreshold || activated != 0 || servers == "" {
		t.Fatalf("ToolSearchStatus = (%v, %d, %d, %q)", enabled, deferred, activated, servers)
	}
	res := a.executeTool(context.Background(), provider.ToolCallDelta{
		ID: "call-meta", Name: ToolSearchToolName, Arguments: json.RawMessage(`{"query":"srv tool","limit":2}`),
	})
	if res.IsError {
		t.Fatalf("meta-tool dispatch failed: %s", res.Content)
	}
	if _, _, activated, _ = a.ToolSearchStatus(); activated != 2 {
		t.Fatalf("activated = %d, want 2", activated)
	}

	a.toolSearch.disable()
	if enabled, _, _, _ = a.ToolSearchStatus(); enabled {
		t.Fatal("ToolSearchStatus must report off after the server-side handoff")
	}
}

func defNames(defs []provider.ToolDefinition) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

// /tools is the natural way to check the feature, and it can run before the
// first request assembles the tool list. In the real TUI that listing was
// silently blank at startup because the state only initializes at request
// setup; the status query must derive it from the registry on demand.
func TestToolSearchStatusBeforeFirstRequest(t *testing.T) {
	t.Setenv("GGCODE_TOOL_SEARCH", "")
	reg := tool.NewRegistry()
	for i := 0; i < toolSearchThreshold+1; i++ {
		if err := reg.Register(&fakeMCPTool{name: fmt.Sprintf("mcp__srv__tool_%02d", i)}); err != nil {
			t.Fatalf("register fake tool: %v", err)
		}
	}
	a := NewAgent(&mockProvider{}, reg, "sys", 1)
	if a.toolSearch.initialized {
		t.Fatal("fixture must start uninitialized")
	}
	enabled, deferred, activated, servers := a.ToolSearchStatus()
	if !enabled || deferred != toolSearchThreshold+1 || activated != 0 || !strings.Contains(servers, "srv (") {
		t.Fatalf("ToolSearchStatus before first request = (%v, %d, %d, %q)", enabled, deferred, activated, servers)
	}
	// A disabled state (server-side handoff) stays disabled.
	a.toolSearch.disable()
	if enabled, _, _, _ = a.ToolSearchStatus(); enabled {
		t.Fatal("status query must not re-enable a disabled state")
	}
	// Below the gate the query reports off without touching the full list.
	small := tool.NewRegistry()
	if err := small.Register(&fakeMCPTool{name: "mcp__srv__only"}); err != nil {
		t.Fatalf("register fake tool: %v", err)
	}
	b := NewAgent(&mockProvider{}, small, "sys", 1)
	if enabled, deferred, _, _ := b.ToolSearchStatus(); enabled || deferred != 0 {
		t.Fatalf("below the gate: (%v, %d), want off", enabled, deferred)
	}
}

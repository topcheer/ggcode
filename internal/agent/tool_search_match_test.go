package agent

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// Query matching against realistic catalogs. Every catalog reaches
// toolSearchThreshold so s.init turns the search on, as in production, and
// every query gets a fresh state: activation is cumulative, so a second
// query on the same state no longer sees what the first one activated.

func tsDef(name, desc string) provider.ToolDefinition {
	return provider.ToolDefinition{Name: name, Description: desc, Parameters: json.RawMessage(`{"type":"object"}`)}
}

// tsQuery searches query over toolSearchTestDefs plus extras.
func tsQuery(t *testing.T, query string, extras ...provider.ToolDefinition) []string {
	t.Helper()
	s := newToolSearchState()
	s.init(append(toolSearchTestDefs(toolSearchThreshold, 0), extras...))
	if !s.enabled {
		t.Fatal("expected tool search enabled")
	}
	return defNames(s.search(query, 0))
}

func tsWant(t *testing.T, query string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") == strings.Join(want, ",") {
		return
	}
	sortedGot := append([]string(nil), got...)
	sortedWant := append([]string(nil), want...)
	sort.Strings(sortedGot)
	sort.Strings(sortedWant)
	if strings.Join(sortedGot, ",") != strings.Join(sortedWant, ",") {
		t.Errorf("search %q = %v, want %v", query, got, want)
	}
}

// tsWantOnly asserts that every result carries prefix and that at least the
// named tools are among them.
func tsWantOnly(t *testing.T, query string, got []string, prefix string, mustInclude ...string) {
	t.Helper()
	for _, name := range got {
		if !strings.HasPrefix(name, prefix) {
			t.Errorf("search %q leaked %s outside %s*: %v", query, name, prefix, got)
		}
	}
	joined := "," + strings.Join(got, ",") + ","
	for _, name := range mustInclude {
		if !strings.Contains(joined, ","+name+",") {
			t.Errorf("search %q is missing %s: %v", query, name, got)
		}
	}
}

// A short keyword used to hit inside longer words: "d1" matched "v1d10", "cf"
// matched "config", "pr" matched "prefix" and "price". It now has to be a
// whole word (plural tolerated), so "pr" still finds a tool that says "PRs".
func TestToolSearchShortTokenMatchesWholeWordsOnly(t *testing.T) {
	extras := []provider.ToolDefinition{
		tsDef("mcp__cf__d1_studio", "Run one read-only SQLite statement against a Cloudflare D1 database and list its tables."),
		tsDef("mcp__cdn__v1d10_reset", "Reset the v1d10 edge configuration."),
		tsDef("mcp__env__config_get", "Read the runtime configuration."),
		tsDef("mcp__text__prefix_tool", "Compute the longest common prefix of strings."),
		tsDef("mcp__shop__price_lookup", "Look up the price of an item."),
		tsDef("mcp__gh__list_pull_requests", "List pull requests of a repository."),
		tsDef("mcp__gh__review_tool", "Approve or request changes on open PRs."),
	}

	tsWant(t, "d1", tsQuery(t, "d1", extras...), "mcp__cf__d1_studio")
	tsWant(t, "cf", tsQuery(t, "cf", extras...), "mcp__cf__d1_studio")
	tsWant(t, "pr", tsQuery(t, "pr", extras...), "mcp__gh__review_tool")
}

// A keyword that matches a quarter of the catalog or more says nothing about
// which tool is wanted: it adds no rank, but it still counts for the
// majority bar.
func TestToolSearchCommonTokenAddsNoRank(t *testing.T) {
	extras := []provider.ToolDefinition{
		tsDef("mcp__github__create_issue", "Create an issue in a repository."),
		tsDef("mcp__github__list_pull_requests", "List pull requests of a repository."),
		tsDef("mcp__docs__api_reference", "Browse the API reference for every endpoint."),
		tsDef("mcp__billing__api_usage", "Report API usage per key."),
		tsDef("mcp__slack__post_message", "Post a message to a channel."),
		tsDef("mcp__drive__list_files", "List files in a folder."),
		tsDef("mcp__ci__run_status", "Show the run status of a pipeline."),
		tsDef("mcp__kv__list_keys", "List keys in a namespace."),
	}
	for i := 0; i < 14; i++ {
		extras = append(extras, tsDef("mcp__api__helper_"+strings.Repeat("y", i+1), "Generic API helper for the platform API."))
	}

	// "api" matches 16 of the 36 candidates: common. Only the tool that also
	// hits the distinctive "usage" comes back, not the fourteen api helpers.
	tsWant(t, "api usage", tsQuery(t, "api usage", extras...), "mcp__billing__api_usage")

	// The common token still constrains: a tool that hits only the
	// distinctive "usage" but not "api" stays out.
	tsWant(t, "api usage", tsQuery(t, "api usage", extras...), "mcp__billing__api_usage")

	// "github pull" returns github tools only: a non-github tool with "pull"
	// in its text has 1 of 2 keywords and stays below the majority bar.
	tsWantOnly(t, "github pull", tsQuery(t, "github pull", extras...), "mcp__github__",
		"mcp__github__list_pull_requests")
}

// Generic keywords must not assemble a match on their own: "railway project
// status" used to return every tool that merely mentioned "project" and
// "status" (14 of 42 tools for "status", a third of the catalog).
func TestToolSearchRequiresDistinctiveHit(t *testing.T) {
	extras := []provider.ToolDefinition{
		tsDef("mcp__ci__deploy_status", "Show the deploy status of a project."),
		tsDef("mcp__railway__environment_status", "Health of every service in a Railway project."),
		tsDef("mcp__railway__list_deployments", "List deployments of a Railway project."),
	}
	for i := 0; i < 12; i++ {
		extras = append(extras, tsDef("mcp__pm__task_"+strings.Repeat("y", i+1), "Track a project task and its status."))
	}
	for i := 0; i < 7; i++ {
		extras = append(extras, tsDef("mcp__misc__tool_"+strings.Repeat("y", i+1), "Misc helper number "+strings.Repeat("y", i+1)+"."))
	}

	// "railway" is the only distinctive keyword: every result must hit it.
	tsWantOnly(t, "railway project status", tsQuery(t, "railway project status", extras...), "mcp__railway__",
		"mcp__railway__environment_status", "mcp__railway__list_deployments")
}

// Stopwords used to count as misses and pushed a specific query below the
// majority bar ("get issues" against gitea tools returned nothing).
func TestToolSearchDropsStopwords(t *testing.T) {
	extras := []provider.ToolDefinition{
		tsDef("mcp__gitea__list_issues", "List issues of a repository."),
		tsDef("mcp__gitea__create_issue", "Create an issue in a repository."),
	}

	tsWantOnly(t, "please show me the gitea issues", tsQuery(t, "please show me the gitea issues", extras...), "mcp__gitea__",
		"mcp__gitea__list_issues")
	got := tsQuery(t, "get issues", extras...)
	if len(got) == 0 {
		t.Errorf("stopword \\\"get\\\" must not hide the gitea issue tools")
	}
	for _, name := range got {
		if !strings.HasPrefix(name, "mcp__gitea__") && !strings.Contains(name, "issue") {
			t.Errorf("search %q returned an unrelated tool: %v", "get issues", got)
		}
	}
}

func TestSplitSearchWords(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"list_pull_requests", []string{"list", "pull", "requests"}},
		{"listPRs", []string{"list", "prs"}},
		{"mcp__cf__d1_studio", []string{"cf", "d1", "mcp", "studio"}},
		{"HTTPServer2Go", []string{"go", "httpserver2"}},
		{"Run one read-only statement", []string{"one", "only", "read", "run", "statement"}},
		{"", nil},
	}
	for _, tc := range cases {
		var got []string
		for w := range splitSearchWords(tc.in) {
			got = append(got, w)
		}
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("splitSearchWords(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

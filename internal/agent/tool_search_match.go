package agent

import (
	"strings"
	"unicode"

	"github.com/topcheer/ggcode/internal/provider"
)

// Matching rules for tool_search queries.
//
// Blind test 2026-12-06 set the majority bar: with all-tokens-required
// matching, "cloudflare d1 database list" activated only the two tools whose
// text happened to contain "list" and hid mcp__cf__execute, the only tool
// able to run the query, and the retry "cf d1_list accounts" matched nothing.
// One stray keyword must not hide the right tool, while a query that mostly
// misses still returns nothing.
//
// Tool-search noise seen in the field on 2026-12-06 added three rules on top.
// A wrong activation is expensive twice over: every later request carries the
// schema, and a changed tools array invalidates the cached prefix, so the
// next request is a full cache miss.
//
//   - Short tokens (up to toolSearchShortTokenMax) match whole words only.
//     As substrings they hit inside longer words ("pr" in "prefix", "cf" in
//     "config", "d1" in "v1d10") and dragged in unrelated tools.
//   - Common tokens carry no score. A token that matches most of the catalog
//     ("api", "get", "list") says nothing about which tool is wanted and
//     must not outrank a distinctive one. It still counts for the majority
//     bar: dropping "github" from "github pull" would let any tool with a
//     "pull" in its text through.
//   - When the query has a distinctive token, a tool must hit at least one
//     of them: "railway project status" must not return a tool that merely
//     mentions "project" and "status".
//
// Stopwords and single letters are dropped before matching: as misses they
// would push a specific query below the majority bar.

const (
	toolSearchShortTokenMax = 3

	// A token is common when it matches at least this share of the
	// candidates, and only once the catalog is large enough for the share to
	// mean anything. A quarter of the catalog is already no filter: with a
	// 40% bar, "status" (14 of 42 tools) still passed as distinctive and let
	// every project-tracking tool through "railway project status".
	toolSearchCommonNum      = 1
	toolSearchCommonDen      = 4
	toolSearchCommonMinTools = 12

	// toolSearchNameHitWeight: a token found in the tool name counts 3, one
	// found only in the description counts 1. Every tool of a server carries
	// that server's notes, so a vendor keyword hits all of them and says
	// nothing about which one is wanted.
	toolSearchNameHitWeight = 3
)

var toolSearchStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "this": true, "that": true, "these": true, "those": true,
	"it": true, "its": true, "all": true, "any": true, "some": true,
	"and": true, "or": true, "of": true, "in": true, "on": true, "at": true, "by": true,
	"for": true, "with": true, "from": true, "into": true, "to": true,
	"i": true, "me": true, "my": true, "we": true, "us": true, "you": true, "your": true,
	"please": true, "show": true, "can": true, "could": true, "would": true,
	"tool": true, "tools": true, "function": true, "functions": true, "mcp": true, "server": true,
	"find": true, "search": true, "lookup": true, "get": true, "fetch": true, "retrieve": true,
	"use": true, "using": true, "want": true, "need": true,
}

// toolSearchQuery is a preprocessed query: its tokens, which of them are
// common across the catalog, and whether matching is browse mode.
type toolSearchQuery struct {
	tokens []string
	common []bool

	// hasDistinctive is false when every token is common (or the catalog is
	// too small to tell): the distinctive-token requirement is then dropped.
	hasDistinctive bool

	// browse matches everything at score 0, i.e. by name. An empty query
	// browses, as does one made of stopwords only.
	browse bool
}

// newToolSearchQuery preprocesses query against the candidate tools.
func newToolSearchQuery(query string, cands []provider.ToolDefinition) *toolSearchQuery {
	q := &toolSearchQuery{tokens: toolSearchTokens(query)}
	if len(q.tokens) == 0 {
		q.browse = true
		return q
	}
	q.common = make([]bool, len(q.tokens))
	if len(cands) < toolSearchCommonMinTools {
		q.hasDistinctive = true
		return q
	}
	df := make([]int, len(q.tokens))
	for _, d := range cands {
		name, nameWords := strings.ToLower(d.Name), splitSearchWords(d.Name)
		desc, descWords := strings.ToLower(d.Description), splitSearchWords(d.Description)
		for i, tok := range q.tokens {
			if toolSearchTokenHits(tok, name, nameWords) || toolSearchTokenHits(tok, desc, descWords) {
				df[i]++
			}
		}
	}
	for i := range q.tokens {
		q.common[i] = df[i]*toolSearchCommonDen >= len(cands)*toolSearchCommonNum
		if !q.common[i] {
			q.hasDistinctive = true
		}
	}
	return q
}

// match ranks one tool. ok reports whether it matches at all.
func (q *toolSearchQuery) match(name, description string) (score int, ok bool) {
	if q.browse {
		return 0, true
	}
	nameWords, descWords := splitSearchWords(name), splitSearchWords(description)
	lowerName, lowerDesc := strings.ToLower(name), strings.ToLower(description)

	hits, distinctive := 0, false
	for i, tok := range q.tokens {
		if !toolSearchTokenHits(tok, lowerName, nameWords) && !toolSearchTokenHits(tok, lowerDesc, descWords) {
			continue
		}
		hits++
		if q.common[i] {
			continue
		}
		distinctive = true
		if toolSearchTokenHits(tok, lowerName, nameWords) {
			score += toolSearchNameHitWeight
		} else {
			score++
		}
	}
	if hits*2 <= len(q.tokens) {
		return 0, false
	}
	if q.hasDistinctive && !distinctive {
		return 0, false
	}
	return score, true
}

// toolSearchTokens lowercases the query and drops stopwords and single
// letters.
func toolSearchTokens(query string) []string {
	var out []string
	for _, tok := range strings.Fields(strings.ToLower(query)) {
		if toolSearchStopwords[tok] || len([]rune(tok)) < 2 {
			continue
		}
		out = append(out, tok)
	}
	return out
}

// toolSearchTokenHits reports whether a token matches a tool name or
// description. Long tokens match as substrings; short tokens must be a whole
// word, with plural tolerance ("pr" matches "PRs", "dbs" matches "db").
func toolSearchTokenHits(tok, lowerText string, words map[string]struct{}) bool {
	if len(tok) > toolSearchShortTokenMax {
		return strings.Contains(lowerText, tok)
	}
	if _, ok := words[tok]; ok {
		return true
	}
	if _, ok := words[tok+"s"]; ok {
		return true
	}
	if singular := strings.TrimSuffix(tok, "s"); singular != tok {
		_, ok := words[singular]
		return ok
	}
	return false
}

// splitSearchWords cuts a name or description into lowercase words at
// non-alphanumeric characters and lower-to-upper case boundaries
// ("list_pull_requests" -> list, pull, requests; "listPRs" -> list, prs).
func splitSearchWords(s string) map[string]struct{} {
	words := make(map[string]struct{})
	var b strings.Builder
	prev := rune(0)
	flush := func() {
		if b.Len() > 0 {
			words[strings.ToLower(b.String())] = struct{}{}
			b.Reset()
		}
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			prev = r
			continue
		}
		if b.Len() > 0 && unicode.IsUpper(r) && !unicode.IsUpper(prev) {
			flush()
		}
		b.WriteRune(r)
		prev = r
	}
	flush()
	return words
}

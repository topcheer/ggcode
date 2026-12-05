package agent

import (
	"regexp"
	"strings"
)

var searchTools = map[string]bool{
	"grep":         true,
	"glob":         true,
	"search_files": true,
	"code_search":  true,
	"git_log":      true,
	"git_show":     true,
	"git_blame":    true,
	"git_diff":     true,
}

var emptyResultPatterns = []string{
	"no matches found",
	"no files found",
	"no results",
	"no commits found",
	"nothing found",
	"no matching",

	"found 0",

	"no files matched",
	"no differences found.",
	"no output.",
	"no changes",
	"nothing to show",
}

func isEmptyResult(content string) bool {
	if strings.TrimSpace(content) == "" {
		return true
	}

	if len(content) > 500 {
		return false
	}
	lower := strings.ToLower(content)
	for _, pat := range emptyResultPatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

var listNumPrefixRe = regexp.MustCompile(`^\s*\d+\.\s+`)

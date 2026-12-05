package agent

import (
	"regexp"
	"sync"
)

type ambiguityPointState struct {
	mu    sync.Mutex
	fired bool
}

func newAmbiguityPointState() *ambiguityPointState {
	return &ambiguityPointState{}
}

func (s *ambiguityPointState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fired = false
}

type AmbiguitySignal struct {
	Phrase     string
	Category   string
	Suggestion string
}

const (
	ambDupHandling    = "duplicate-handling"
	ambSortOrder      = "sort-ordering"
	ambEdgeCase       = "edge-case-behavior"
	ambErrorMode      = "error-handling"
	ambScopeVague     = "vague-scope"
	ambQuantityVague  = "vague-quantity"
	ambDirectionVague = "vague-direction"
	ambNamingVague    = "vague-naming"
)

var ambiguityPatterns = []struct {
	phrase     string
	category   string
	suggestion string
}{

	{"remove duplicate", ambDupHandling, "whether to keep one copy of each element or remove ALL elements that appear more than once"},
	{"deduplicate", ambDupHandling, "whether to keep first or last occurrence"},
	{"dedup", ambDupHandling, "whether to keep first or last occurrence"},
	{"unique elements", ambDupHandling, "whether to keep one copy of each or only elements that appear exactly once"},

	{"sort the", ambSortOrder, "the sort order (ascending/descending) and stability requirement"},
	{"sort it", ambSortOrder, "the sort order (ascending/descending)"},
	{"order by", ambSortOrder, "ascending or descending, and tie-breaking behavior"},
	{"sorted list", ambSortOrder, "ascending or descending order"},

	{"empty input", ambEdgeCase, "expected behavior for empty input/collection"},
	{"empty list", ambEdgeCase, "expected behavior for an empty list"},
	{"empty array", ambEdgeCase, "expected behavior for an empty array"},
	{"empty string", ambEdgeCase, "expected behavior for an empty string"},
	{"nil case", ambEdgeCase, "whether nil should return error, empty result, or zero value"},
	{"zero value", ambEdgeCase, "whether zero-value means absence or a valid input"},
	{"negative numbers", ambEdgeCase, "whether negative values are valid or should be rejected"},
	{"negative values", ambEdgeCase, "whether negative values are valid or should be rejected"},

	{"error handling", ambErrorMode, "whether to return error, panic, or use default values on failure"},
	{"handle error", ambErrorMode, "whether to retry, return error, or fail fast"},
	{"on failure", ambErrorMode, "whether to retry, rollback, or propagate the error"},
	{"fallback when", ambErrorMode, "what the fallback value/behavior should be"},
	{"fallback if", ambErrorMode, "what the fallback value/behavior should be"},
	{"fallback value", ambErrorMode, "what the fallback value/behavior should be"},
	{"fallback mechanism", ambErrorMode, "what the fallback behavior should be"},
	{"fallback to", ambErrorMode, "what the fallback value/behavior should be"},
	{"add a fallback", ambErrorMode, "what the fallback value/behavior should be"},

	{"all occurrences", ambScopeVague, "whether this includes nested/overlapping matches"},
	{"everything that", ambScopeVague, "the precise set of items to include"},

	{"clean up some", ambScopeVague, "which specific files/patterns to clean"},
	{"clean up the", ambScopeVague, "which specific files/patterns to clean"},
	{"refactor", ambScopeVague, "the scope -- which files, how aggressive, preserving API or not"},
	{"optimize for", ambScopeVague, "the target metric: speed, memory, readability, or binary size"},

	{"some of the", ambQuantityVague, "how many items, and by what criteria"},
	{"a few", ambQuantityVague, "the exact count or selection criteria"},

	{"latest items", ambQuantityVague, "how many of the latest items"},
	{"latest entries", ambQuantityVague, "how many entries and by what cutoff"},
	{"latest results", ambQuantityVague, "how many results and by what cutoff"},

	{"improve the", ambDirectionVague, "improve toward what goal -- performance, readability, security?"},
	{"improve its", ambDirectionVague, "improve toward what goal -- performance, readability, security?"},
	{"enhance", ambDirectionVague, "enhance in what way specifically"},

	{"make it better", ambDirectionVague, "better by what metric"},
	{"make this better", ambDirectionVague, "better by what metric"},
	{"improve it", ambDirectionVague, "improve toward what goal -- performance, readability, security?"},
	{"fix the bug", ambDirectionVague, "which bug and what does 'fixed' mean here -- error gone, test added, or root cause documented?"},
	{"simplify the", ambDirectionVague, "simplify toward what end -- fewer lines, fewer dependencies, clearer logic?"},
	{"simplify it", ambDirectionVague, "simplify toward what end -- fewer lines, fewer dependencies, clearer logic?"},

	{"rename the", ambNamingVague, "the new name convention and whether to update all references"},
	{"rename it", ambNamingVague, "the new name convention and whether to update all references"},
	{"rename to something", ambNamingVague, "the specific target name"},

	{"优化一下", ambDirectionVague, "improve toward what goal -- performance, readability, security?"},
	{"优化这个", ambDirectionVague, "improve toward what goal -- performance, readability, security?"},
	{"去掉重复", ambScopeVague, "which duplicates exactly, and dedupe by what key"},
	{"去重一下", ambScopeVague, "which duplicates exactly, and dedupe by what key"},
	{"帮我去重", ambScopeVague, "which duplicates exactly, and dedupe by what key"},
	{"排个序", ambSortOrder, "ascending or descending, and by which key"},

	{"排序一下", ambSortOrder, "ascending or descending, and by which key"},
	{"帮我排序", ambSortOrder, "ascending or descending, and by which key"},
	{"重命名一下", ambNamingVague, "the new name convention and whether to update all references"},
	{"改个名", ambNamingVague, "the new name convention and whether to update all references"},
	{"最新的几个", ambQuantityVague, "how many of the latest items, and by what cutoff"},
	{"大概几个", ambQuantityVague, "the exact count or selection criteria"},
	{"大概多少", ambQuantityVague, "the exact count or selection criteria"},
	{"随便挑", ambScopeVague, "which specific item or criteria"},
	{"随便选", ambScopeVague, "which specific item or criteria"},
}

var quickTaskPhrases = []string{
	"what is", "what are", "how many", "how does", "how do",
	"help me understand", "explain", "describe",
	"is there", "are there", "where is", "where are",
}

var ambDirectionRe = regexp.MustCompile(`(?i)\b(asc|desc|ascending|descending)\b`)

var ambiguitySuppressors = map[string][]*regexp.Regexp{

	"sort the": {ambDirectionRe},
	"order by": {ambDirectionRe},

	"improve the": {regexp.MustCompile(`\bof\b.*\bby\b`)},

	"rename the": {
		regexp.MustCompile(`\bto\s+["'\x60][^"'\x60]+["'\x60]`),
		regexp.MustCompile(`\bto\s+[^\s.,;!?]*\.[A-Za-z0-9]+\b`),
		regexp.MustCompile(`\bto\s+[A-Z][A-Za-z0-9_-]*\b`),
	},

	"帮我排序":  {regexp.MustCompile(`升序|降序|倒序|正序|从大到小|从小到大`)},
	"重命名一下": {regexp.MustCompile(`改成|改为|重命名为`)},
	"改个名":   {regexp.MustCompile(`改成|改为|重命名为`)},
}

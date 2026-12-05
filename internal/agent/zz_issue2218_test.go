package agent

import "testing"

func TestIssue2218SuffixAmbiguityFlagged(t *testing.T) {
	amb := bareAmbiguousNames([]causalEditStep{
		{filePath: "pkg/api/types.go"}, {filePath: "internal/api/types.go"},
	}, []string{"api/types.go"})
	if !amb["api/types.go"] {
		t.Fatal("dir-suffix reference matching 2 distinct edit paths must be flagged ambiguous")
	}
}

func TestIssue2218BareProbeUnchanged(t *testing.T) {
	amb := bareAmbiguousNames([]causalEditStep{
		{filePath: "packages/a/api.ts"}, {filePath: "packages/b/api.ts"},
	}, []string{"api.ts"})
	if !amb["api.ts"] {
		t.Fatal("bare-name ambiguity regression")
	}
	if amb["packages/b/api.ts"] {
		t.Fatal("dir-carrying refs only match via the suffix anchor, base probe must not fire for them")
	}
}

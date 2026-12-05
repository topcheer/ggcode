package tool

import (
	"testing"
)

func TestAssessSearchResults_TypeClassification(t *testing.T) {
	cases := []struct {
		url      string
		wantType string
	}{
		{"https://github.com/golang/go", "repo"},
		{"https://pkg.go.dev/encoding/json", "package"},
		{"https://stackoverflow.com/q/12345", "QA"},
		{"https://developer.mozilla.org/en-US/docs/Web", "docs"},
		{"https://npmjs.com/package/express", "package"},
		{"https://medium.com/some-blog", "blog"},
		{"https://youtube.com/watch?v=abc", "video"},
		{"https://arxiv.org/abs/2504.12345", "academic"},
	}
	for _, tc := range cases {
		got := classifyResultType(tc.url, domainFromURL(tc.url))
		if got != tc.wantType {
			t.Errorf("classifyResultType(%s) = %q, want %q", tc.url, got, tc.wantType)
		}
	}
}

func TestScoreResult(t *testing.T) {
	queryTerms := []string{"go", "context", "cancel"}

	high := scoreResult(queryTerms, searchResult{
		Title:   "Go context cancel guide",
		Snippet: "Using context.Cancel in Go",
	})

	low := scoreResult(queryTerms, searchResult{
		Title:   "Cat pictures gallery",
		Snippet: "Funny cats and dogs",
	})
	if high <= low {
		t.Errorf("expected high score > low score, got high=%d low=%d", high, low)
	}
	if high < 50 {
		t.Errorf("expected high score >= 50, got %d", high)
	}
	if low > 20 {
		t.Errorf("expected low score <= 20, got %d", low)
	}
}

func TestScoreResult_NoQueryTerms(t *testing.T) {
	score := scoreResult(nil, searchResult{
		Title: "Anything", Snippet: "Whatever",
	})
	if score != 50 {
		t.Errorf("expected neutral score 50 for no query terms, got %d", score)
	}
}

func TestIsSpamDomain(t *testing.T) {
	spam := []string{
		"w3schools.com",
		"www.w3schools.com",
		"sub.w3schools.com",
		"tutorialspoint.com",
		"geeksforgeeks.org",
	}
	for _, d := range spam {
		if !isSpamDomain(d) {
			t.Errorf("expected %s to be spam", d)
		}
	}

	clean := []string{
		"go.dev",
		"github.com",
		"stackoverflow.com",
		"pkg.go.dev",
	}
	for _, d := range clean {
		if isSpamDomain(d) {
			t.Errorf("expected %s to NOT be spam", d)
		}
	}
}

func TestTokenizeQuery(t *testing.T) {
	terms := tokenizeQuery("how to parse JSON in Go")

	want := []string{"parse", "json", "go"}
	if len(terms) != len(want) {
		t.Fatalf("expected %d terms, got %d: %v", len(want), len(terms), terms)
	}
	for i, w := range want {
		if terms[i] != w {
			t.Errorf("term[%d] = %q, want %q", i, terms[i], w)
		}
	}
}

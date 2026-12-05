package agent

import "testing"

func TestIssue2916ZeroErrorsLineEndNotFailure(t *testing.T) {
	cases := []string{

		"ruff check .\nAll checks passed!\nFound 0 errors\n",

		"Found 0 errors  \n",

		"Lint finished: zero errors\n",

		"test result: ok. 5 passed; 0 failed; 0 ignored",
	}
	for _, c := range cases {
		if got, typ := containsFailureIndicator(c); got {
			t.Fatalf("#2916: passing summary classified as failure (%q): %.60s", typ, c)
		}
	}
}

func TestIssue2916NonzeroCountsStillFailures(t *testing.T) {
	cases := []struct {
		content string
		wantTyp string
	}{

		{"test result: FAILED. 3 passed; 10 failed; 0 ignored", "test/build failure"},
		{"Found 100 errors\n", "error in output"},
		{"golangci-lint: 20 errors\n5 warnings", "error in output"},

		{"internal/agent/foo.go:12: undefined: Bar", "error in output"},
	}
	for _, c := range cases {
		got, typ := containsFailureIndicator(c.content)
		if !got {
			t.Fatalf("#2916: real failure not detected: %s", c.content)
		}
		if c.wantTyp != "" && typ != c.wantTyp {
			t.Fatalf("failure type = %q, want %q (content: %s)", typ, c.wantTyp, c.content)
		}
	}
}

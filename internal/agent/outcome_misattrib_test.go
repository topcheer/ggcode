package agent

import (
	"testing"
)

func TestContainsFailureIndicator(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		want     bool
		wantType string
	}{
		{"build error", "main.go:10: undefined: foo", true, "error in output"},
		{"test failure", "FAIL  TestAgent [0.003s]", true, "test/build failure"},
		{"panic", "panic: runtime error: nil pointer", true, "error in output"},
		{"not found", "grep: ./foo: No such file or directory", true, "empty/not-found result"},
		{"no results", "No results found.", true, "empty/not-found result"},
		{"exit code", "exit code 1", true, "failure indicator"},
		{"success output", "All tests passed.", false, ""},
		{"empty", "", false, ""},
		{"short", "ok", false, ""},
		{"compile error", "./main.go:5:3: undefined: bar", true, "error in output"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotType := containsFailureIndicator(tt.content)
			if got != tt.want {
				t.Errorf("containsFailureIndicator(%q) got=%v want=%v", tt.content, got, tt.want)
			}
			if tt.want && gotType != tt.wantType {
				t.Errorf("containsFailureIndicator(%q) type=%q want=%q", tt.content, gotType, tt.wantType)
			}
		})
	}
}

func TestOutcomeMisattribSuccessClaimRegex(t *testing.T) {
	claims := []string{
		"Done",
		"The build works correctly now",
		"All tests are passing",
		"successfully implemented the feature",
		"no issues found",
		"the fix works as expected",
	}
	for _, c := range claims {
		if outcomeSuccessClaimRe.FindString(c) == "" {
			t.Errorf("expected success claim match for %q", c)
		}
	}
}

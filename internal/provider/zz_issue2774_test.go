package provider

import (
	"os"
	"strings"
	"testing"
)

func TestIssue2774RetryPathsKeepFullBetaSet(t *testing.T) {
	src, err := readFileForIssue2774("anthropic.go")
	if err != nil {
		t.Fatalf("read anthropic.go: %v", err)
	}

	if n := strings.Count(src, `WithHeader("anthropic-beta"`); n != 1 {
		t.Fatalf("anthropic.go has %d WithHeader(\"anthropic-beta\") emitters, want exactly 1 (the aggregator) - split emitters overwrite each other per SDK Set semantics (#2774)", n)
	}

	if strings.Contains(src, "callOpts = nil") {
		t.Fatal("callOpts = nil found - retry paths must keep the full beta-header option set (#2774 Bug B)")
	}
}

func readFileForIssue2774(name string) (string, error) {
	data, err := os.ReadFile(name)
	return string(data), err
}

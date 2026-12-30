// header regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"strings"
	"testing"
)

// ---- from zz_issue3133_test.go ----

func TestIssue3133_CombinedHunkHeaderLineNumbers(t *testing.T) {
	diff := "diff --git a/conflict.go b/conflict.go\n" +
		"--- a/conflict.go\n" +
		"+++ b/conflict.go\n" +
		"@@@ -10,5 -8,5 +12,6 @@@\n" +
		" base\n" +
		"+added line with TODO: fix me\n" +
		" ctx\n"
	issues := ScanStagedDiffForIssues(diff)
	var found bool
	for _, is := range issues {
		if strings.Contains(is.Message, "TODO") && is.Line == 13 {
			found = true
		}
	}
	if !found {
		t.Fatalf("combined-hunk issue not reported at new-file line 13: %+v", issues)
	}
}

func TestIssue3133_PlainHunkStillWorks(t *testing.T) {
	diff := "--- a/x.go\n+++ b/x.go\n@@ -3,2 +3,2 @@\n ctx\n+TODO: plain\n"
	issues := ScanStagedDiffForIssues(diff)
	var found bool
	for _, is := range issues {
		if strings.Contains(is.Message, "TODO") && is.Line == 4 {
			found = true
		}
	}
	if !found {
		t.Fatalf("plain-hunk regression: %+v", issues)
	}
}

func TestIssue3133_CombinedHeaderResetsCounter(t *testing.T) {
	diff := "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n+TODO: first\n" +
		"--- a/b.go\n+++ b/b.go\n@@@ -1 +1,2 @@@\n ctx\n+TODO: second\n"
	issues := ScanStagedDiffForIssues(diff)
	var firstOnA, secondOnB bool
	for _, is := range issues {
		if strings.Contains(is.File, "a.go") && is.Line == 1 {
			firstOnA = true
		}
		if strings.Contains(is.File, "b.go") && is.Line == 2 {
			secondOnB = true
		}
	}
	if !firstOnA || !secondOnB {
		t.Fatalf("line misplacement: a.go@1=%v b.go@2=%v issues=%+v", firstOnA, secondOnB, issues)
	}
}

// ---- from zz_issue4047_test.go ----

func TestIssue4047AddedBinaryRegistersInStats(t *testing.T) {
	diff := "diff --git a/new.png b/new.png\n" +
		"new file mode 100644\n" +
		"index 0000000..1234567\n" +
		"Binary files /dev/null and b/new.png differ\n"
	stats := parseDiffStats(diff)
	found := false
	for _, f := range stats.files {
		if f == "new.png" {
			found = true
		}
	}
	if !found {
		t.Fatalf("added binary must be registered in stats.files, got: %v", stats.files)
	}
}

func TestIssue4047BinaryHeaderAllThreeForms(t *testing.T) {
	modify := "Binary files a/x.png and b/x.png differ"
	added := "Binary files /dev/null and b/new.png differ"
	deleted := "Binary files a/old.png and /dev/null differ"

	if m := diffBinaryHeader.FindStringSubmatch(modify); m == nil || len(m) < 5 || m[1] != "x.png" || m[3] != "x.png" {
		t.Fatalf("modify form must match with both sides: %v", m)
	}
	m := diffBinaryHeader.FindStringSubmatch(added)
	if m == nil || len(m) < 5 || m[1] != "" || m[3] != "new.png" {
		t.Fatalf("added form (a-side /dev/null) must match with b-side name: %v", m)
	}
	m = diffBinaryHeader.FindStringSubmatch(deleted)
	if m == nil || len(m) < 5 || m[1] != "old.png" || m[3] != "" {
		t.Fatalf("deleted form (b-side /dev/null) must match with a-side name: %v", m)
	}

	if m := diffBinaryHeader.FindStringSubmatch(`Binary files "a/my file.png" and "b/my file.png" differ`); m == nil || m[2] != "my file.png" || m[4] != "my file.png" {
		t.Fatalf("quoted modify form must capture both sides (#4683-C): %v", m)
	}
	if diffBinaryHeader.MatchString("Binary files a/x.png and b/y.png differences") {
		t.Fatal("truncated marker must not match")
	}
}

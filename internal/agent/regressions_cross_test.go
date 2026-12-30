// cross regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"strings"
	"testing"
)

// ---- from zz_issue3046_test.go ----

func TestIssue3046_B1_CrossSegmentMajorBump(t *testing.T) {
	cases := []struct {
		name    string
		oldReq  string
		newReq  string
		wantSub string
	}{
		{
			name:    "v2 to v3",
			oldReq:  "require github.com/foo/bar/v2 v2.5.0",
			newReq:  "require github.com/foo/bar/v3 v3.0.0",
			wantSub: "upgraded v2 -> v3",
		},
		{
			name:    "v3 to v4",
			oldReq:  "require github.com/foo/bar/v3 v3.2.1",
			newReq:  "require github.com/foo/bar/v4 v4.0.0",
			wantSub: "upgraded v3 -> v4",
		},
		{
			name:    "v1 to v2 still detected",
			oldReq:  "require github.com/foo/bar v1.4.0",
			newReq:  "require github.com/foo/bar/v2 v2.0.1",
			wantSub: "upgraded v1 -> v2",
		},
		{
			name:   "v3 downgrade to v2 not warned",
			oldReq: "require github.com/foo/bar/v3 v3.0.0",
			newReq: "require github.com/foo/bar/v2 v2.9.9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warnings := checkBreakingChangeDep("go.mod", tc.oldReq, tc.newReq)
			if tc.wantSub == "" {
				for _, w := range warnings {
					if strings.Contains(w, "Major Version Bump") {
						t.Fatalf("unexpected major-bump warning: %q", w)
					}
				}
				return
			}
			found := false
			for _, w := range warnings {
				if strings.Contains(w, "[Major Version Bump]") && strings.Contains(w, tc.wantSub) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected major-bump warning containing %q, got %v", tc.wantSub, warnings)
			}
		})
	}
}

func TestIssue3046_B2_SafeUpgradeNoScanReminder(t *testing.T) {
	oldManifest := `{
  "dependencies": {
    "lodash": "4.16.0"
  }
}`
	newManifest := `{
  "dependencies": {
    "lodash": "4.17.21"
  }
}`
	warnings := checkDependencyVulns("package.json", oldManifest, newManifest)
	for _, w := range warnings {
		if strings.Contains(w, "Dependency Vulnerability") {
			t.Fatalf("safe version must not be flagged vulnerable: %q", w)
		}
		if strings.Contains(w, "consider running") {
			t.Fatalf("scan reminder right after a successful security upgrade is noise: %q", w)
		}
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings for a safe upgrade, got %v", warnings)
	}
}

func TestIssue3046_B2_UnrelatedChangeStillReminds(t *testing.T) {
	oldManifest := `{
  "dependencies": {
    "left-pad": "1.0.0"
  }
}`
	newManifest := `{
  "dependencies": {
    "left-pad": "1.3.0"
  }
}`
	warnings := checkDependencyVulns("package.json", oldManifest, newManifest)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "consider running") {
			found = true
		}
	}
	if !found {
		t.Fatalf("unrelated dependency change should still get the scan reminder, got %v", warnings)
	}
}

// ---- from zz_issue4637_test.go ----

func TestIssue4637_NegationEndingInDeclaredWordVetoes(t *testing.T) {
	const lower = "this part isn't done - i'll continue"
	declIdx := len("this part isn't")

	if !sdHasNegationBefore(lower, len("this part isn't "), len("this part isn't done")) {
		t.Fatal("negation ending in the declared word must veto the declaration (#4637)")
	}
	_ = declIdx
}

func TestIssue4637_PlainDeclarationNotVetoed(t *testing.T) {
	const lower = "the build passes and the task is done"
	decl := len("the build passes and the task is ")
	if sdHasNegationBefore(lower, decl, decl+len("done")) {
		t.Fatal("plain declaration must not be vetoed (#4637)")
	}
}

func TestIssue4637_CrossSentenceStillAllowed(t *testing.T) {
	const lower = "we fixed the bug that was not working. the task is done"
	decl := len("we fixed the bug that was not working. ")
	if sdHasNegationBefore(lower, decl, decl+len("done")) {
		t.Fatal("cross-sentence negation must not veto (#4539 contract)")
	}
}

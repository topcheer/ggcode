// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package notify

import (
	"strings"
	"testing"
)

// ---- from zz_issue3060_test.go ----

func TestIssue3060_AppleScriptEscape(t *testing.T) {
	evil := "done\" with title \"evil\n\\backslash"
	esc := appleScriptEscape(evil)

	trimmed := strings.ReplaceAll(esc, `\"`, "")
	if strings.Contains(trimmed, `"`) {
		t.Fatalf("unescaped quote in body literal: %q", esc)
	}
	if !strings.Contains(esc, `\\backslash`) {
		t.Fatalf("backslash must be doubled: %q", esc)
	}
}

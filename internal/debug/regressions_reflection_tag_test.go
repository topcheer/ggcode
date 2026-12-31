// reflection_tag regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package debug

import (
	"testing"
)

// ---- from zz_reflection_tag_test.go ----

// The run-reflection pipeline logs under the "reflection" category
// (internal/agentruntime). A tag filter only lets categories through whose
// tag is registered, so the tag must resolve - to the TUI logger, where the
// same diagnostics lived before the pipeline moved out of internal/tui
// (tui2-retirement Phase 0 B1).
func TestReflectionTagIsRegistered(t *testing.T) {
	if got := tagToCategory["reflection"]; got != "tui" {
		t.Fatalf(`tagToCategory["reflection"] = %q, want "tui"`, got)
	}
}

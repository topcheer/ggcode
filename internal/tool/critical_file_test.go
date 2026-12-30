package tool

import (
	"testing"
)

// Paths that merely mention a critical-file name (a backup, a doc, a readme)
// must not raise the warning; the category matchers anchor on the base name.
func TestCriticalFileWarning_NoFalsePositives(t *testing.T) {
	nonMatching := []string{
		"vendor/go.mod.backup",
		"docs/go.mod.txt",
		"some/path/Dockerfile.readme",
	}
	for _, p := range nonMatching {
		if got := criticalFileWarning(p); got != "" {
			t.Errorf("criticalFileWarning(%q) = %q, want no warning", p, got)
		}
	}
}

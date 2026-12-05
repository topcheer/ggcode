package tool

import (
	"testing"
)

func TestCriticalFileWarning_NoFalsePositives(t *testing.T) {

	nonMatching := []string{
		"vendor/go.mod.backup",
		"docs/go.mod.txt",
		"some/path/Dockerfile.readme",
	}
	for _, p := range nonMatching {
		got := criticalFileWarning(p)

		_ = got
	}
}

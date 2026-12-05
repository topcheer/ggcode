//go:build goolm

package agent

import (
	"strings"
	"testing"
)

func TestIssue3837_CountDriftReplacesNotAppends(t *testing.T) {
	fp := "test-fail:pkg.TestX"
	existing := "enforce: " + fp + " (2 runs) - old evidence; treat as a standing rule"
	newLine := "enforce: " + fp + " (5 runs) - newer evidence; treat as a standing rule"

	got := replaceRoutedLine(existing, fp, newLine)
	if strings.Count(got, "enforce:") != 1 {
		t.Fatalf("count drift must replace, not append: %q", got)
	}
	if !strings.Contains(got, "(5 runs)") || strings.Contains(got, "(2 runs)") {
		t.Fatalf("stale line must be swapped for the newer one, got: %q", got)
	}
}

func TestIssue3837_DistinctFingerprintsAppend(t *testing.T) {
	existing := "enforce: fp.A (2 runs) - ev"
	got := replaceRoutedLine(existing, "fp.B", "enforce: fp.B (1 runs) - ev2")
	if !strings.Contains(got, "fp.A") || !strings.Contains(got, "fp.B") {
		t.Fatalf("distinct fingerprints must coexist, got: %q", got)
	}
}

func TestIssue3837_RoutedFingerprintExtract(t *testing.T) {
	if fp := routedFingerprint("enforce: k1 (3 runs) - e"); fp != "k1" {
		t.Fatalf("enforce shape fp = %q, want k1", fp)
	}
	if fp := routedFingerprint("boundary: k2 (1 runs) - e"); fp != "k2" {
		t.Fatalf("boundary shape fp = %q, want k2", fp)
	}
	if fp := routedFingerprint("unrelated line"); fp != "" {
		t.Fatalf("non-routed shape must yield empty, got %q", fp)
	}
}

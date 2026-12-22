package subagent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// The idle-wake digest carries each child's FULL result: the 400-rune preview
// used to make the parent spend a whole extra turn on wait_agent for every
// child whose result mattered.
func TestIdleReportCarriesFullResult(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	id := m.Spawn("w", "task", "task", nil, context.Background())

	head := strings.Repeat("h", idleReportSummaryRunes*2)
	tail := "TAIL-MARKER " + strings.Repeat("t", 200)
	m.Complete(id, head+tail, nil)

	reports := m.DrainIdleReports()
	if len(reports) == 0 {
		t.Fatal("want the completion report, got none")
	}
	if reports[0].Result != head+tail {
		t.Fatalf("report result is not the full result: got %d runes, want %d", len([]rune(reports[0].Result)), len([]rune(head+tail)))
	}
	// The preview stays bounded for the UI listing.
	if got := len([]rune(reports[0].Summary)); got > idleReportSummaryRunes+20 {
		t.Fatalf("summary must stay bounded to ~%d runes, got %d", idleReportSummaryRunes, got)
	}

	digest := FormatIdleReportDigest(reports)
	if !strings.Contains(digest, "TAIL-MARKER") {
		t.Fatal("digest does not carry the full result (tail missing)")
	}
	if strings.Contains(digest, "harvest the full output") {
		t.Fatal("digest still sends the parent to wait_agent")
	}
	if !strings.Contains(digest, id) || !strings.Contains(digest, "completed") {
		t.Fatalf("digest lost the run header: %q", digest)
	}
}

// A failed run's full error text travels the same way; a run with neither
// result nor error says so instead of an empty body.
func TestIdleReportDigestFailureAndEmpty(t *testing.T) {
	m := NewManager(config.SubAgentConfig{})
	defer m.Shutdown()
	failed := m.Spawn("f", "task", "task", nil, context.Background())
	longErr := "boom: " + strings.Repeat("e", idleReportSummaryRunes*3)
	m.Complete(failed, "partial", errors.New(longErr))
	empty := m.Spawn("e", "task", "task", nil, context.Background())
	m.Cancel(empty)

	reports := m.DrainIdleReports()
	digest := FormatIdleReportDigest(reports)
	if !strings.Contains(digest, longErr) {
		t.Fatal("digest truncates the failed run's error text")
	}
	if !strings.Contains(digest, "no output was produced") {
		t.Fatalf("cancelled run without output should say so: %q", digest)
	}
}

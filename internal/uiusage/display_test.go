package uiusage

import (
	"testing"
)

func TestBuildContextDisplayMatchesTUISemantics(t *testing.T) {
	display, ok := BuildContextDisplay(1500, 2000, 1300)
	if !ok {
		t.Fatal("expected display")
	}
	if display.UsagePercent != 75 {
		t.Fatalf("usage_percent = %d, want 75", display.UsagePercent)
	}
	if display.RemainingPercent != 0 {
		t.Fatalf("remaining_percent = %d, want 0", display.RemainingPercent)
	}
	if display.UsedLabel != "1.50K" {
		t.Fatalf("used_label = %q, want 1.50K", display.UsedLabel)
	}
	if display.MaxLabel != "2.00K" {
		t.Fatalf("max_label = %q, want 2.00K", display.MaxLabel)
	}
}

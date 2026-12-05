package tool

import (
	"strings"
	"testing"
)

func TestIssue4691_YdoClickArgsRejectsUnknownButton(t *testing.T) {
	for _, bad := range []string{"lef", "back", "sideways"} {
		if _, err := ydoClickArgs(bad, 1); err == nil {
			t.Fatalf("button %q must be rejected, got argv", bad)
		} else if !strings.Contains(err.Error(), "unknown button") {
			t.Fatalf("button %q: unexpected error %v", bad, err)
		}
	}
}

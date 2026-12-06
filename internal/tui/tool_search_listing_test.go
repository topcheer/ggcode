package tui

import (
	"strings"
	"testing"
)

// /tools must show tool_search even though it is not a registry entry, or a
// user checking the list concludes the feature is not registered.
func TestToolSearchListing(t *testing.T) {
	if got := toolSearchListing(false, 34, 0, "cf (7)"); got != "" {
		t.Fatalf("disabled: want no section, got %q", got)
	}
	got := toolSearchListing(true, 34, 2, "cf (7), appstore-connect (4)")
	for _, want := range []string{
		"tool_search",
		"34 MCP tool schemas are hidden",
		"Deferred servers: cf (7), appstore-connect (4)",
		"Activated so far: 2",
		"GGCODE_TOOL_SEARCH=off",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("listing missing %q:\n%s", want, got)
		}
	}
}

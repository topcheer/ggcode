package config

import "strings"

// LookupSyncedContextWindow resolves a context window from the weekly
// models.dev-synced capability table (#5123) so the hand-maintained
// static table in internal/provider stops being the primary source and
// rotting at every new model generation. Resolution (exact key, @region
// strip, last-path-segment fallback) lives in lookupModelCapability so
// every reader - this one, ResolveEndpoint's inference, the vision and
// max-output readers - agrees on the same row for the same model.
// Returns 0 when unknown so callers can fall through to their own
// fallback chain.
func LookupSyncedContextWindow(model string) int {
	s := strings.ToLower(strings.TrimSpace(model))
	if s == "" {
		return 0
	}
	if cap, ok := lookupModelCapability(s); ok && cap.ContextWindow > 0 {
		return cap.ContextWindow
	}
	return 0
}

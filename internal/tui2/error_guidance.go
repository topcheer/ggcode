package tui2

import "strings"

// providerErrorGuidance maps common provider failures to a next step the user
// can take from the composer. It intentionally returns an empty string for
// unknown errors so the raw provider message stays the only row.
func providerErrorGuidance(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	auth := strings.Contains(msg, "401") ||
		strings.Contains(msg, "403") ||
		strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "forbidden") ||
		strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "authentication failed")
	if auth {
		return "Auth failed - check your API key or run /model to switch provider."
	}
	quota := strings.Contains(msg, "429") ||
		strings.Contains(msg, "rate limit") ||
		strings.Contains(msg, "too many requests") ||
		strings.Contains(msg, "quota")
	if quota {
		return "Rate/quota limited - wait a moment, /model to switch, or /retry."
	}
	return ""
}

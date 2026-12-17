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
	contextLimit := strings.Contains(msg, "context length") ||
		strings.Contains(msg, "context_length") ||
		strings.Contains(msg, "maximum context") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "token limit") ||
		strings.Contains(msg, "prompt is too long")
	if contextLimit {
		return "Context window exceeded - run /compact or start a new session."
	}
	notFound := strings.Contains(msg, "404") ||
		strings.Contains(msg, "model not found") ||
		strings.Contains(msg, "model_not_found") ||
		strings.Contains(msg, "does not exist")
	if notFound {
		return "Model or endpoint not found - run /model to pick another model."
	}
	network := strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "temporary failure")
	if network {
		return "Network or timeout failure - check connectivity, then /retry or /model."
	}
	server := strings.Contains(msg, "500") ||
		strings.Contains(msg, "502") ||
		strings.Contains(msg, "503") ||
		strings.Contains(msg, "504") ||
		strings.Contains(msg, "internal server error") ||
		strings.Contains(msg, "bad gateway") ||
		strings.Contains(msg, "service unavailable") ||
		strings.Contains(msg, "overloaded")
	if server {
		return "Provider temporarily unavailable - wait and /retry, or /model."
	}
	return ""
}

package tui2

import (
	"strings"
	"testing"
	"unicode"
)

// mcpOAuthHostTexts are the sentences cmd/ggcode/tui2_mcp_oauth.go maps
// OAuth failures (and login preconditions) to. The panel shows them through
// the failed state and the toast via trUI, so every one needs a zh entry -
// and the cmd/ggcode mapping table test pins the same literals.
var mcpOAuthHostTexts = []string{
	"Device code expired, please try again",
	"Authorization was denied",
	"This server does not support dynamic client registration and no client_id is configured; set oauth_client_id in your MCP server config",
	"This server does not advertise a device authorization endpoint",
	"This server does not support dynamic client registration",
	"No OAuth authorization server was found for this MCP server",
	"Dynamic client registration was refused by the authorization server",
	"OAuth discovery is incomplete; reconnect and try again",
	"Could not start the local OAuth callback listener",
	"The authorization server rejected the request",
	"Timed out waiting for authorization",
	"This server is not waiting for a login",
	"MCP server not found for reconnect",
	"MCP runtime unavailable",
}

func TestMCPOAuthHostTextsHaveChinese(t *testing.T) {
	for _, text := range mcpOAuthHostTexts {
		zh, ok := zhUIStrings[text]
		if !ok || strings.TrimSpace(zh) == "" {
			t.Errorf("host text %q has no zh entry", text)
			continue
		}
		if zh == text {
			t.Errorf("host text %q: zh entry is the English text", text)
		}
		if !strings.ContainsFunc(zh, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			t.Errorf("host text %q: zh entry %q has no Chinese", text, zh)
		}
		if strings.ContainsAny(text, "%") {
			t.Errorf("host text %q must be a fixed sentence (no verbs) so trUI can look it up", text)
		}
	}
}

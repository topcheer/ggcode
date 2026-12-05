package mcp

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestIssue3790_SSESignatureURLBased(t *testing.T) {
	a := config.MCPServerConfig{Type: "sse", URL: "https://a.example/sse"}
	b := config.MCPServerConfig{Type: "sse", URL: "https://b.example/sse"}
	sa, sb := serverSignature(a), serverSignature(b)
	if !strings.HasPrefix(sa, "sig-v2:sse:") {
		t.Fatalf("sse signature must be URL-based sse-prefixed, got %q", sa)
	}
	if sa == sb {
		t.Fatalf("different-URL sse servers must have different signatures, both %q", sa)
	}
	if sa == serverSignature(config.MCPServerConfig{Type: "stdio"}) {
		t.Fatal("sse signature must not collide with the empty-stdio signature")
	}
}

func TestIssue3790_SSESignatureCaseInsensitive(t *testing.T) {
	pairs := [][2]config.MCPServerConfig{
		{
			{Type: "SSE", URL: "https://x/sse"},
			{Type: "sse", URL: "https://x/sse"},
		},
		{
			{Type: " sse ", URL: "https://x/sse"},
			{Type: "sse", URL: "https://x/sse"},
		},
	}
	for i, p := range pairs {
		if serverSignature(p[0]) != serverSignature(p[1]) {
			t.Fatalf("pair %d: case-variant sse types must yield identical signatures: %q vs %q",
				i, serverSignature(p[0]), serverSignature(p[1]))
		}
	}
}

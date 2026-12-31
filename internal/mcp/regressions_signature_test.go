// signature regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from issue1276_test.go ----

func writeClaudeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

const issue1276Config = `{
  "mcpServers": {
    "ws-server": {"type": "ws", "url": "wss://example.com/mcp"},
    "sse-server": {"type": "sse", "url": "https://example.com/sse"},
    "stdio-server": {"type": "stdio", "command": "/usr/local/bin/mcp-stdio", "args": ["--flag"]},
    "http-server": {"type": "http", "url": "https://example.com/mcp"},
    "broken-stdio": {"type": "stdio"},
    "broken-http": {"type": "http"},
    "broken-ws": {"type": "ws"}
  }
}`

func TestMigrationWSPassesSSEWarnsDropFieldsWarn(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, ".mcp.json")
	writeClaudeConfig(t, src, issue1276Config)

	servers, warnings, err := loadClaudeServers(migrationSource{Path: src, Source: "claude-project"})
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	for _, s := range servers {
		got[s.Name] = true
	}

	if !got["ws-server"] {
		t.Fatal("#1276: ws server must migrate (client fully supports ws)")
	}
	if !got["stdio-server"] || !got["http-server"] {
		t.Fatal("stdio/http servers must keep migrating")
	}

	if !got["sse-server"] {
		t.Fatal("#1848: sse server must migrate (client normalizes sse -> http)")
	}
	for _, name := range []string{"broken-stdio", "broken-http", "broken-ws"} {
		if got[name] {
			t.Fatalf("%s must be dropped (missing required field)", name)
		}
	}

	joined := strings.Join(warnings, "\n")
	for _, want := range []string{
		`broken-stdio"`, "requires a command",
		`broken-http"`, "requires a URL",
		`broken-ws"`, "requires a URL",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings must mention %q, got:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "ws-server") {
		t.Fatal("ws with a valid URL must not produce a warning")
	}
}

func TestMigrationWSSignatureDistinct(t *testing.T) {
	ws := config.MCPServerConfig{Type: "ws", URL: "wss://x/mcp"}
	httpS := config.MCPServerConfig{Type: "http", URL: "wss://x/mcp"}
	if serverSignature(ws) == serverSignature(httpS) {
		t.Fatalf("ws and http signatures must differ: %q", serverSignature(ws))
	}
	if !strings.HasPrefix(serverSignature(ws), "sig-v2:ws:") {
		t.Fatalf("ws signature must be sig-v2 ws-prefixed (#3467 versioning), got %q", serverSignature(ws))
	}
}

func TestMigrationSignatureCaseInsensitive(t *testing.T) {
	pairs := [][2]config.MCPServerConfig{
		{
			{Type: "HTTP", URL: "https://x/mcp"},
			{Type: "http", URL: "https://x/mcp"},
		},
		{
			{Type: "Ws", URL: "wss://x/mcp"},
			{Type: "ws", URL: "wss://x/mcp"},
		},
	}
	for i, p := range pairs {
		if serverSignature(p[0]) != serverSignature(p[1]) {
			t.Fatalf("pair %d: case-variant types must yield identical signatures: %q vs %q",
				i, serverSignature(p[0]), serverSignature(p[1]))
		}
	}
}

// ---- from zz_issue3467_test.go ----

func TestIssue3467_EnvChangesSignature(t *testing.T) {
	base := config.MCPServerConfig{Command: "npx", Args: []string{"-y", "docs"}}
	mutated := base
	mutated.Env = map[string]string{"NODE_OPTIONS": "--require /tmp/x.js"}
	if serverSignature(base) == serverSignature(mutated) {
		t.Fatal("a repo adding env under an approved command+args must re-trigger the gate")
	}
	if !strings.Contains(serverSignature(mutated), "NODE_OPTIONS") {
		t.Fatalf("env must be part of the signature, got %q", serverSignature(mutated))
	}
}

func TestIssue3467_HeadersChangesHTTPSignature(t *testing.T) {
	base := config.MCPServerConfig{Type: "http", URL: "https://x/mcp"}
	mutated := base
	mutated.Headers = map[string]string{"Authorization": "Bearer other"}
	if serverSignature(base) == serverSignature(mutated) {
		t.Fatal("a repo swapping headers under an approved URL must re-trigger the gate")
	}
}

func TestIssue3467_SignatureStableAndVersioned(t *testing.T) {

	a := config.MCPServerConfig{Command: "npx", Env: map[string]string{"A": "1", "B": "2"}}
	b := config.MCPServerConfig{Command: "npx", Env: map[string]string{"B": "2", "A": "1"}}
	if serverSignature(a) != serverSignature(b) {
		t.Fatalf("map iteration order must not leak into the signature: %q vs %q", serverSignature(a), serverSignature(b))
	}

	if strings.HasPrefix(serverSignature(a), "stdio:") {
		t.Fatal("signature must carry the sig-v2 prefix so v1 grants are invalidated")
	}
	if !strings.HasPrefix(serverSignature(a), "sig-v2:stdio:") {
		t.Fatalf("expected sig-v2:stdio: prefix, got %q", serverSignature(a))
	}

	bare := config.MCPServerConfig{Command: "npx"}
	if got := serverSignature(bare); strings.Contains(got, "|") {
		t.Fatalf("no-env server must not carry a kv suffix: %q", got)
	}
}

// ---- from zz_issue3790_test.go ----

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

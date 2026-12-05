package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestSa144SameStringMap(t *testing.T) {
	if !sameStringMap(nil, nil) || !sameStringMap(nil, map[string]string{}) {
		t.Fatal("nil and empty maps must be equivalent")
	}
	a := map[string]string{"A": "1", "B": "2"}
	if !sameStringMap(a, map[string]string{"B": "2", "A": "1"}) {
		t.Fatal("order-independent equality expected")
	}
	if sameStringMap(a, map[string]string{"A": "1", "B": "3"}) {
		t.Fatal("value mismatch must differ")
	}
	if sameStringMap(a, map[string]string{"A": "1"}) {
		t.Fatal("missing key must differ")
	}
	if sameStringMap(a, map[string]string{"A": "1", "B": "2", "C": "3"}) {
		t.Fatal("extra key must differ")
	}
}

func TestSa144NormalizedTransport(t *testing.T) {
	if got := normalizedTransport(""); got != "stdio" {
		t.Fatalf("empty transport defaults to stdio, got %q", got)
	}
	if got := normalizedTransport("  HTTP "); got != "http" {
		t.Fatalf("expected trimmed lowercase http, got %q", got)
	}
}

func TestSa144SameServerConfig(t *testing.T) {
	base := config.MCPServerConfig{
		Name:    "srv",
		Type:    "stdio",
		Command: "cmd",
		URL:     "https://x",
		Args:    []string{"-a", "-b"},
		Env:     map[string]string{"K": "V"},
		Headers: map[string]string{"H": "1"},
	}
	if !sameServerConfig(base, base) {
		t.Fatal("identical configs must be equal")
	}

	trimmed := base
	trimmed.Name = "  srv  "
	if !sameServerConfig(base, trimmed) {
		t.Fatal("name comparison must trim whitespace")
	}

	noType := base
	noType.Type = ""
	if !sameServerConfig(base, noType) {
		t.Fatal("empty transport must normalize to stdio")
	}
	cases := []struct {
		name string
		mut  func(c *config.MCPServerConfig)
	}{
		{"name", func(c *config.MCPServerConfig) { c.Name = "other" }},
		{"type", func(c *config.MCPServerConfig) { c.Type = "http" }},
		{"command", func(c *config.MCPServerConfig) { c.Command = "cmd2" }},
		{"url", func(c *config.MCPServerConfig) { c.URL = "https://y" }},
		{"args-len", func(c *config.MCPServerConfig) { c.Args = []string{"-a"} }},
		{"args-elem", func(c *config.MCPServerConfig) { c.Args = []string{"-a", "-c"} }},
		{"env", func(c *config.MCPServerConfig) { c.Env = map[string]string{"K": "W"} }},
		{"headers", func(c *config.MCPServerConfig) { c.Headers = map[string]string{"H": "2"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mutated := base
			tc.mut(&mutated)
			if sameServerConfig(base, mutated) {
				t.Fatalf("configs must differ after mutating %s", tc.name)
			}
		})
	}
}

func TestSa144SameServerSet(t *testing.T) {
	a := []config.MCPServerConfig{{Name: "one", Command: "c"}, {Name: "two", Command: "d"}}
	b := []config.MCPServerConfig{{Name: "one", Command: "c"}, {Name: "two", Command: "d"}}
	if !sameServerSet(a, b) {
		t.Fatal("identical sets must be equal")
	}
	if sameServerSet(a, a[:1]) {
		t.Fatal("length mismatch must differ")
	}
	swapped := []config.MCPServerConfig{{Name: "one", Command: "c"}, {Name: "two", Command: "CHANGED"}}
	if sameServerSet(a, swapped) {
		t.Fatal("element mismatch must differ")
	}
}

func TestSa144SetMRTRRetryAllParams(t *testing.T) {
	responses := map[string]json.RawMessage{"req-1": json.RawMessage(`{"action":"accept"}`)}
	var params mrtrRetryParams
	params = &CallToolParams{}
	params.setMRTRRetry(responses, "s1")
	if got, ok := params.(*CallToolParams); !ok || got.RequestState != "s1" || len(got.InputResponses) != 1 {
		t.Fatalf("CallToolParams retry fields not set: %+v", params)
	}
	params = &GetPromptParams{}
	params.setMRTRRetry(responses, "s2")
	if got, ok := params.(*GetPromptParams); !ok || got.RequestState != "s2" || len(got.InputResponses) != 1 {
		t.Fatalf("GetPromptParams retry fields not set: %+v", params)
	}
	params = &ReadResourceParams{}
	params.setMRTRRetry(responses, "s3")
	if got, ok := params.(*ReadResourceParams); !ok || got.RequestState != "s3" || len(got.InputResponses) != 1 {
		t.Fatalf("ReadResourceParams retry fields not set: %+v", params)
	}
	if len(responses) != 1 {
		t.Fatal("responses map must not be mutated")
	}
}

func TestSa144ResolveMRTRoots(t *testing.T) {
	out, err := resolveMRTRoots()
	if err != nil {
		t.Fatalf("resolveMRTRoots: %v", err)
	}
	if !strings.Contains(string(out), `"roots"`) {
		t.Fatalf("expected roots array, got %s", out)
	}
}

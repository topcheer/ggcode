package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// S6#64: under tui2 the `runtime` tool must answer from live values - before
// this wiring the built-in tool kept a nil provider and reported "not
// configured", so the model reasoned about a degraded runtime.
func TestWireOpenTUIRuntimeToolFeedsLiveProvider(t *testing.T) {
	registry := toolpkg.NewRegistry()
	if err := registry.Register(toolpkg.RuntimeTool{}); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		t.Helper()
		tl, ok := registry.Get("runtime")
		if !ok {
			t.Fatal("runtime tool missing")
		}
		res, err := tl.Execute(context.Background(), json.RawMessage("{}"))
		if err != nil {
			t.Fatal(err)
		}
		return res.Content
	}
	if before := run(); !strings.Contains(before, "not configured") {
		t.Fatalf("non-vacuity: the unwired tool must report the missing provider, got %q", before)
	}

	cfg := &config.Config{Vendor: "zai", Endpoint: "cn-api-openai", Model: "glm-5.3", Language: "en", ETunnel: config.ETunnelConfig{Subdomain: "my-seat"}}
	wireOpenTUIRuntimeTool(registry, &openTUIRuntimeStatus{
		cfg:     cfg,
		session: func() string { return "sess-123" },
		mobile: func() toolpkg.RuntimeMobileInfo {
			return toolpkg.RuntimeMobileInfo{Connected: true, RelayURL: "https://relay.test", SessionID: "room-1"}
		},
		etunnel: func() toolpkg.RuntimeEtunnelInfo {
			return toolpkg.RuntimeEtunnelInfo{Active: true, URL: "https://seat.et.test", Subdomain: "my-seat"}
		},
	})
	after := run()
	for _, want := range []string{"sess-123", "zai", "cn-api-openai", "glm-5.3", "room-1", "https://relay.test", "https://seat.et.test", "my-seat"} {
		if !strings.Contains(after, want) {
			t.Fatalf("runtime output must contain %q, got:\n%s", want, after)
		}
	}
	if strings.Contains(after, "not configured") {
		t.Fatalf("the tool still reports a missing provider:\n%s", after)
	}
}

// A nil registry or status is a no-op, and a registry without the tool is
// left alone.
func TestWireOpenTUIRuntimeToolNoopCases(t *testing.T) {
	wireOpenTUIRuntimeTool(nil, &openTUIRuntimeStatus{})
	wireOpenTUIRuntimeTool(toolpkg.NewRegistry(), nil)
	registry := toolpkg.NewRegistry()
	wireOpenTUIRuntimeTool(registry, &openTUIRuntimeStatus{})
	if _, ok := registry.Get("runtime"); ok {
		t.Fatal("the tool must not be invented")
	}
}

// TestOpenTUIMobileInfoNoHost and the etunnel reader without a tunnel.
func TestOpenTUIStatusReadersWithoutTunnels(t *testing.T) {
	if got := openTUIMobileInfo(nil); got.Connected || got.RelayURL != "" {
		t.Fatalf("no host must yield an empty mobile info, got %+v", got)
	}
	got := openTUIEtunnelInfo(nil, &config.Config{ETunnel: config.ETunnelConfig{Subdomain: "seat-x"}})
	if got.Active || got.URL != "" || got.Subdomain != "seat-x" {
		t.Fatalf("etunnel without a tunnel: got %+v", got)
	}
}

// The wiring must live in runOpenTUI itself: the registry handed to the
// tui2 shell is built before the shell exists, so a provider attached
// anywhere else (or nowhere) leaves the tool on its nil-provider fallback.
func TestOpenTUIWiresRuntimeToolIntoTheShellRegistry(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	run := strings.Index(string(src), "func runOpenTUI(")
	wire := strings.Index(string(src), "wireOpenTUIRuntimeTool(registry, &openTUIRuntimeStatus{")
	if run < 0 || wire < run {
		t.Fatal("runOpenTUI must call wireOpenTUIRuntimeTool with the shell's registry")
	}
	call := string(src[wire:])
	if end := strings.Index(call, "\n\t})\n"); end > 0 {
		call = call[:end]
	}
	for _, want := range []string{"session: currentSessionID", "mobile:", "etunnel:"} {
		if !strings.Contains(call, want) {
			t.Fatalf("the runtime provider wiring must set %q, got:\n%s", want, call)
		}
	}
}

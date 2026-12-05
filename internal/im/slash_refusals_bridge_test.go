package im

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

type ledgerFile struct {
	Entries []struct {
		Excerpt string `json:"excerpt"`
	} `json:"entries"`
}

func readLedgerFile(t *testing.T, path string) ledgerFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lf ledgerFile
	if err := json.Unmarshal(raw, &lf); err != nil {
		t.Fatalf("ledger file %s is not JSON: %v", path, err)
	}
	return lf
}

// IM inbound /refusals must drive the real persisted ledger through the bridge
// with the same semantics as the TUI command: list, forget <n> (1-based), clear.
func TestDaemonBridgeInboundRefusalsCommand(t *testing.T) {
	ws := t.TempDir()
	now := time.Now().Unix()
	seed, _ := json.Marshal(map[string]any{"entries": []map[string]any{
		{"excerpt": "don't touch internal/auth/core.go", "source": "user", "kind": "user-direct", "ts": now},
		{"excerpt": "never run rm -rf", "source": "user", "kind": "user-direct", "ts": now},
	}})
	if err := os.MkdirAll(filepath.Join(ws, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(ws, ".ggcode", "refusals.json")
	if err := os.WriteFile(ledgerPath, seed, 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("openai", "api", "test-model")
	ag := agent.NewAgent(&daemonBridgeMetricsProvider{events: []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "unused"},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 1, OutputTokens: 1}},
	}}, tool.NewRegistry(), "", 1)
	ag.SetWorkingDir(ws) // binds the refusal ledger to the seeded workspace
	mgr := NewManager()
	bridge := NewDaemonBridge(mgr, ag, NewIMEmitter(mgr, "en", t.TempDir()), store, ses)
	defer bridge.Close()

	// The real inbound entry point, as an adapter would deliver it.
	inbound := func(text string) {
		t.Helper()
		err := bridge.SubmitInboundMessage(context.Background(), InboundMessage{
			Text:     text,
			Envelope: Envelope{Adapter: "test", Platform: PlatformTelegram},
		})
		if err != nil {
			t.Fatalf("SubmitInboundMessage(%q): %v", text, err)
		}
	}

	if s := ag.RefusalSummary(); !strings.Contains(s, "internal/auth/core.go") || !strings.Contains(s, "rm -rf") {
		t.Fatalf("seed not loaded: %q", s)
	}

	// Bare /refusals answers with the listing and leaves the ledger alone.
	resp, handled := ExecuteRegistrySlashCommand(bridge, "/refusals")
	if !handled || !strings.Contains(resp, "internal/auth/core.go") || !strings.Contains(resp, "rm -rf") {
		t.Fatalf("/refusals listing: handled=%v resp=%q", handled, resp)
	}
	if lf := readLedgerFile(t, ledgerPath); len(lf.Entries) != 2 {
		t.Fatalf("listing must not mutate the ledger: %d entries", len(lf.Entries))
	}

	// /refusals forget 1 drops exactly entry #1, in memory and on disk.
	inbound("/refusals forget 1")
	if s := ag.RefusalSummary(); strings.Contains(s, "internal/auth/core.go") || !strings.Contains(s, "rm -rf") {
		t.Fatalf("forget 1 did not drop entry #1: %q", s)
	}
	if lf := readLedgerFile(t, ledgerPath); len(lf.Entries) != 1 || lf.Entries[0].Excerpt != "never run rm -rf" {
		t.Fatalf("forget 1 not persisted: %+v", lf.Entries)
	}
	if resp, handled := ExecuteRegistrySlashCommand(bridge, "/refusals forget 5"); !handled || !strings.Contains(resp, "No refusal #5") {
		t.Fatalf("out-of-range forget: handled=%v resp=%q", handled, resp)
	}
	if lf := readLedgerFile(t, ledgerPath); len(lf.Entries) != 1 {
		t.Fatalf("out-of-range forget must not mutate the ledger: %d entries", len(lf.Entries))
	}

	// /refusals clear wipes the ledger, in memory and on disk.
	inbound("/REFUSALS CLEAR")
	if s := ag.RefusalSummary(); !strings.Contains(s, "No persisted user refusals") {
		t.Fatalf("clear left entries behind: %q", s)
	}
	if lf := readLedgerFile(t, ledgerPath); len(lf.Entries) != 0 {
		t.Fatalf("clear not persisted: %+v", lf.Entries)
	}

	// A usage mistake is answered, not forwarded to the model, and changes nothing.
	inbound("/refusals bogus")
	if lf := readLedgerFile(t, ledgerPath); len(lf.Entries) != 0 {
		t.Fatalf("invalid subcommand mutated the ledger: %+v", lf.Entries)
	}
	if len(ses.Messages) != 0 {
		t.Fatalf("slash command must not become an agent turn: %d messages", len(ses.Messages))
	}
}

// Without a live agent the command answers instead of panicking.
func TestDaemonBridgeRefusalsNoAgent(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	bridge := NewDaemonBridge(mgr, nil, NewIMEmitter(mgr, "en", t.TempDir()), store, session.NewSession("openai", "api", "test-model"))
	defer bridge.Close()

	if resp, handled := ExecuteRegistrySlashCommand(bridge, "/refusals"); !handled || resp != "No agent attached." {
		t.Fatalf("list without agent: handled=%v resp=%q", handled, resp)
	}
	for _, cmd := range []string{"/refusals forget 1", "/refusals clear"} {
		if resp, handled := ExecuteRegistrySlashCommand(bridge, cmd); !handled || !strings.Contains(resp, "refusals failed") || !strings.Contains(resp, "no agent attached") {
			t.Fatalf("%s without agent: handled=%v resp=%q", cmd, handled, resp)
		}
	}
}

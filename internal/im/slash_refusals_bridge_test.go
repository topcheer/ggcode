package im

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

func storedRules(t *testing.T, store *session.JSONLStore, id string) []session.RefusalRule {
	t.Helper()
	ses, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return ses.Refusals
}

// IM inbound /refusals drives the session's refusal rules through the bridge
// with the same semantics as the TUI command: list, forget <n> (1-based),
// clear - each change stored with the session.
func TestDaemonBridgeInboundRefusalsCommand(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("openai", "api", "test-model")
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(&daemonBridgeMetricsProvider{events: []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "unused"},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 1, OutputTokens: 1}},
	}}, tool.NewRegistry(), "", 1)
	ag.SetWorkingDir(t.TempDir())
	for _, ev := range []session.RefusalEvent{
		{ID: 1, Rule: "don't touch internal/auth/core.go"},
		{ID: 2, Rule: "never run rm -rf"},
	} {
		if err := store.AppendRefusalEvent(ses.ID, ev); err != nil {
			t.Fatal(err)
		}
	}
	// the session's rules as a resumed session hands them to the agent
	stored, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	ag.AttachSessionRefusals(ses.ID, stored.Refusals, store)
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
		t.Fatalf("rules not held: %q", s)
	}

	// Bare /refusals answers with the listing and leaves the rules alone.
	resp, handled := ExecuteRegistrySlashCommand(bridge, "/refusals")
	if !handled || !strings.Contains(resp, "internal/auth/core.go") || !strings.Contains(resp, "rm -rf") {
		t.Fatalf("/refusals listing: handled=%v resp=%q", handled, resp)
	}
	if got := storedRules(t, store, ses.ID); len(got) != 2 {
		t.Fatalf("listing must not change the rules: %d stored", len(got))
	}

	// /refusals forget 1 ends exactly rule 1, in memory and in the session.
	inbound("/refusals forget 1")
	if s := ag.RefusalSummary(); strings.Contains(s, "internal/auth/core.go") || !strings.Contains(s, "rm -rf") {
		t.Fatalf("forget 1 did not end rule 1: %q", s)
	}
	if got := storedRules(t, store, ses.ID); len(got) != 1 || got[0].Rule != "never run rm -rf" {
		t.Fatalf("forget 1 not stored with the session: %+v", got)
	}
	if resp, handled := ExecuteRegistrySlashCommand(bridge, "/refusals forget 5"); !handled || !strings.Contains(resp, "No refusal #5") {
		t.Fatalf("out-of-range forget: handled=%v resp=%q", handled, resp)
	}
	if got := storedRules(t, store, ses.ID); len(got) != 1 {
		t.Fatalf("out-of-range forget must not change the rules: %+v", got)
	}

	// /refusals clear ends every rule, in memory and in the session.
	inbound("/REFUSALS CLEAR")
	if s := ag.RefusalSummary(); !strings.Contains(s, "No refusal rules in this session") {
		t.Fatalf("clear left rules behind: %q", s)
	}
	if got := storedRules(t, store, ses.ID); len(got) != 0 {
		t.Fatalf("clear not stored with the session: %+v", got)
	}

	// A usage mistake is answered, not forwarded to the model, and changes nothing.
	inbound("/refusals bogus")
	if got := storedRules(t, store, ses.ID); len(got) != 0 {
		t.Fatalf("invalid subcommand changed the rules: %+v", got)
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

package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// leaderInboxTestProvider is the minimal provider needed to construct an
// Agent for leader-inbox wiring tests (no model call is made).
type leaderInboxTestProvider struct{}

func (leaderInboxTestProvider) Name() string { return "leader-inbox-test" }

func (leaderInboxTestProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (leaderInboxTestProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent)
	close(ch)
	return ch, nil
}

func (leaderInboxTestProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func leaderInboxJSON(t *testing.T, v map[string]string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	return b
}

// US2-1: the TUI2 wiring replaces the legacy zero-value leader instance and
// reuses the store the shared root path registered, so pushes, the manual
// pull and the agent feed share one queue.
func TestWireOpenTUILeaderInboxReusesStoreAndFixesLeader(t *testing.T) {
	reg := tool.NewRegistry()
	// Mimic the old root wiring: a zero-value LeaderInboxTool (leader=false).
	legacy := tool.NewLeaderInboxStore()
	if err := reg.Register(tool.NewReportToLeaderTool(legacy, func() string { return "s-1" })); err != nil {
		t.Fatalf("seed report_to_leader: %v", err)
	}
	if err := reg.Register(tool.LeaderInboxTool{Inbox: legacy, SessionID: func() string { return "s-1" }}); err != nil {
		t.Fatalf("seed leader_inbox: %v", err)
	}

	ag := agent.NewAgent(leaderInboxTestProvider{}, tool.NewRegistry(), "", 1)
	store := wireOpenTUILeaderInbox(reg, ag, func() string { return "s-1" })
	if store != legacy {
		t.Fatal("wiring must reuse the already-registered store, not split the inbox")
	}

	// The registered leader instance must now execute instead of refusing.
	leaderTool, ok := reg.Get("leader_inbox")
	if !ok {
		t.Fatal("leader_inbox not registered")
	}
	res, err := leaderTool.Execute(context.Background(), leaderInboxJSON(t, map[string]string{"description": "drain"}))
	if err != nil || res.IsError {
		t.Fatalf("leader_inbox must execute on the leader: err=%v res=%+v", err, res)
	}

	// US2-2: a worker clone pushes into the leader's session inbox.
	workerTool, ok := reg.Clone().Get("report_to_leader")
	if !ok {
		t.Fatal("worker toolset lost report_to_leader")
	}
	res, err = workerTool.Execute(context.Background(), leaderInboxJSON(t, map[string]string{
		"message": "need the API contract",
		"from":    "agent-1",
	}))
	if err != nil || res.IsError {
		t.Fatalf("worker report_to_leader failed: err=%v res=%+v", err, res)
	}
	// US2-4: manual pull drains (consume-once).
	res, err = leaderTool.Execute(context.Background(), leaderInboxJSON(t, map[string]string{"description": "drain"}))
	if err != nil || res.IsError {
		t.Fatalf("leader drain failed: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "need the API contract") {
		t.Fatalf("leader drain missing worker report: %s", res.Content)
	}
	res, err = leaderTool.Execute(context.Background(), leaderInboxJSON(t, map[string]string{"description": "drain"}))
	if err != nil || res.IsError {
		t.Fatalf("second drain failed: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "No pending") {
		t.Fatalf("second drain must be empty: %s", res.Content)
	}
}

// US2-3: the turn-start feed drains the session store once and maps every
// field; a second call sees nothing.
func TestOpenTUILeaderInboxFeedIsConsumeOnce(t *testing.T) {
	store := tool.NewLeaderInboxStore()
	if _, err := store.Push("s-1", "agent-1", "subagent", "parser moved", "parser now in internal/codegen"); err != nil {
		t.Fatalf("push agent: %v", err)
	}
	if _, err := store.Push("s-1", "tm-2", "teammate", "review done", "LGTM"); err != nil {
		t.Fatalf("push teammate: %v", err)
	}
	if _, err := store.Push("s-2", "agent-3", "subagent", "other session", "not for s-1"); err != nil {
		t.Fatalf("push other session: %v", err)
	}

	feed := openTUILeaderInboxFeed(store, func() string { return "s-1" })
	entries := feed()
	if len(entries) != 2 {
		t.Fatalf("feed returned %d entries, want 2 (session-scoped)", len(entries))
	}
	first := entries[0]
	if first.Seq == 0 || first.From != "agent-1" || first.Kind != "subagent" ||
		first.Summary != "parser moved" || !strings.Contains(first.Content, "internal/codegen") {
		t.Fatalf("entry not mapped: %+v", first)
	}
	if again := feed(); again != nil {
		t.Fatalf("second feed call = %+v, want nil (consume-once)", again)
	}
	if got := store.Len("s-1"); got != 0 {
		t.Fatalf("session s-1 queue len = %d after feed, want 0", got)
	}
	if got := store.Len("s-2"); got != 1 {
		t.Fatalf("session s-2 queue len = %d, want untouched", got)
	}
}

// The default frontend must install the leader-inbox wiring from the shared
// runtime assembly; removing the call silently re-breaks the loop.
func TestWireOpenTUIRuntimeInstallsLeaderInbox(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	if !strings.Contains(string(src), "wireOpenTUILeaderInbox(registry, ag, openTUISessionIDGetter(ag, resumeID))") {
		t.Fatal("wireOpenTUIRuntime no longer calls wireOpenTUILeaderInbox")
	}
}

// 3b: the default frontend must install the leader-inbox idle wake next to
// the inbox wiring; a removal silently re-breaks the idle-leader loop.
func TestWireOpenTUIRuntimeInstallsLeaderInboxIdleWake(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	if !strings.Contains(string(src), "StartLeaderInboxIdleWake(leaderInbox") {
		t.Fatal("wireOpenTUIRuntime no longer starts the leader inbox idle wake")
	}
}

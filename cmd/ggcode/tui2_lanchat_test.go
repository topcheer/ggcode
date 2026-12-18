package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

func TestWireOpenTUILanChatAutoApproveStartsTurn(t *testing.T) {
	receiver := lanchat.NewHub("receiver-node", "tui", "http://receiver", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(func() { receiver.Close() })
	receiver.SetRequireAgentApproval(false)

	var mu sync.Mutex
	var prompts []string
	wireOpenTUILanChat(receiver, func(prompt string) {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
	})

	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, receiver, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	sender := lanchat.NewHub("sender-node", "tui", "http://sender", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(func() { sender.Close() })
	sender.HandlePresence(lanchat.Participant{
		NodeID:    "receiver-node",
		HumanNick: "receiver",
		AgentNick: "receiver_agent",
		Endpoint:  srv.URL,
		Online:    true,
		LastSeen:  time.Now().Unix(),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sender.SendAsAgent(ctx, "receiver-node", lanchat.RoleAgent, "run the tests"); err != nil {
		t.Fatalf("SendAsAgent: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(prompts)
		mu.Unlock()
		if n > 0 || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	got := append([]string(nil), prompts...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("submitted prompts = %#v, want one agent turn", got)
	}
	if !strings.HasPrefix(got[0], "[LAN Chat from ") || !strings.Contains(got[0], "run the tests") {
		t.Fatalf("submitted prompt = %q, want a LAN chat agent message", got[0])
	}
}
